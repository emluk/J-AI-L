// Package agentlog extracts token usage from the session records that coding
// agents write locally (Claude Code transcripts, Codex rollout files).
//
// Agent-written files are untrusted input: parsers only extract counters and
// identifiers, never conversation content, and every read is bounded. The
// package is used both by the worker (for agent volumes) and by the desktop
// controller (for agents installed on the host); it has no side effects
// besides reading the files it is given.
package agentlog

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"agentws/pkg/protocol"
)

// Agent names used in usage records.
const (
	AgentClaude = "claude-code"
	AgentCodex  = "codex"
)

// Parser turns lines of one file into usage records. Parsers are stateful
// within a file; State/restore lets a later read continue where the last one
// stopped.
type Parser interface {
	// Line processes one complete line. ok is false when the line carries no
	// usage; err reports a malformed usage line.
	Line(line []byte) (recs []protocol.UsageRecord, ok bool, err error)
	State() string
}

// Adapter describes one supported agent. New agents are added by implementing
// this interface and listing them in Adapters; nothing else has to change.
type Adapter interface {
	Agent() string
	Provider() string
	// Matches reports whether a path (slash-separated, relative to one of the
	// agent's usage roots) is a usage file.
	Matches(rel string) bool
	// Prefilter returns byte strings of which a line must contain at least one
	// to be decoded at all (cheap skip of content-only lines).
	Prefilter() [][]byte
	NewParser(rel, state string) Parser
}

// Adapters lists the supported agents.
var Adapters = []Adapter{claudeAdapter{}, codexAdapter{}}

// ByAgent returns the adapter of an agent, or nil.
func ByAgent(name string) Adapter {
	for _, a := range Adapters {
		if a.Agent() == name {
			return a
		}
	}
	return nil
}

// Limits bound the resources one read may use.
type Limits struct {
	MaxLine  int   // longer lines are skipped as invalid
	MaxBytes int64 // bytes processed per read; the caller continues with More
}

var DefaultLimits = Limits{MaxLine: 8 << 20, MaxBytes: 32 << 20}

// Checkpoint is the persisted read position of one file.
type Checkpoint struct {
	Offset int64
	Head   string
	State  string
}

const headLen = 1024

// head fingerprints the start of a file as "<n>:<hash of the first n bytes>".
func head(r io.ReaderAt, size int64) string {
	n := min(size, headLen)
	buf := make([]byte, n)
	if _, err := r.ReadAt(buf, 0); err != nil && !errors.Is(err, io.EOF) {
		return ""
	}
	h := sha256.Sum256(buf)
	return strconv.FormatInt(n, 10) + ":" + hex.EncodeToString(h[:12])
}

// sameHead reports whether the file still starts like the checkpointed one.
func sameHead(r io.ReaderAt, size int64, old string) bool {
	ns, _, ok := strings.Cut(old, ":")
	n, err := strconv.ParseInt(ns, 10, 64)
	if !ok || err != nil || n < 0 || n > headLen || n > size {
		return false
	}
	buf := make([]byte, n)
	if _, err := r.ReadAt(buf, 0); err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	h := sha256.Sum256(buf)
	return old == ns+":"+hex.EncodeToString(h[:12])
}

// Read continues reading a file from a checkpoint. Only complete lines are
// consumed; a partially written last line is left for the next read.
func Read(f io.ReaderAt, size int64, a Adapter, rel string, cp Checkpoint, lim Limits) protocol.UsageReadResult {
	if lim.MaxLine <= 0 {
		lim = DefaultLimits
	}
	res := protocol.UsageReadResult{Size: size}
	if cp.Offset < 0 || cp.Offset > size || (cp.Head != "" && !sameHead(f, size, cp.Head)) || (cp.Head == "" && cp.Offset != 0) {
		cp = Checkpoint{}
		res.Reset = true
	}
	res.Head = head(f, size)
	p := a.NewParser(rel, cp.State)
	pre := a.Prefilter()
	br := bufio.NewReaderSize(io.NewSectionReader(f, cp.Offset, size-cp.Offset), 256<<10)
	off := cp.Offset
	var line []byte
	tooLong := false
	for {
		if len(line) == 0 && !tooLong && off-cp.Offset >= lim.MaxBytes { // only between lines
			res.More = true
			break
		}
		chunk, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if !tooLong && len(line)+len(chunk) <= lim.MaxLine {
				line = append(line, chunk...)
			} else {
				tooLong, line = true, nil
			}
			off += int64(len(chunk))
			continue
		}
		if err != nil { // EOF: an incomplete line stays unread
			// res.Offset stays at the end of the last complete line, so the
			// partial line is read again once it is complete.
			res.Partial = len(chunk) > 0 || len(line) > 0 || tooLong
			break
		}
		off += int64(len(chunk))
		full := chunk
		if len(line) > 0 {
			full = append(line, chunk...)
		}
		long := tooLong || len(full) > lim.MaxLine
		line, tooLong = nil, false
		res.Offset = off
		if long {
			res.Invalid++
			continue
		}
		full = bytes.TrimSpace(full)
		if len(full) == 0 {
			continue
		}
		if !containsAny(full, pre) {
			res.Skipped++
			continue
		}
		recs, ok, perr := safeLine(p, full)
		switch {
		case perr != nil:
			res.Invalid++
		case !ok:
			res.Skipped++
		default:
			for i := range recs {
				if recs[i].Validate() != nil {
					res.Invalid++
					continue
				}
				res.Records = append(res.Records, recs[i])
			}
		}
	}
	if res.Offset < cp.Offset {
		res.Offset = cp.Offset
	}
	res.State = p.State()
	return res
}

// safeLine shields the reader from parser panics on hostile input.
func safeLine(p Parser, b []byte) (recs []protocol.UsageRecord, ok bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			recs, ok, err = nil, false, fmt.Errorf("parser panic: %v", r)
		}
	}()
	return p.Line(b)
}

func containsAny(b []byte, subs [][]byte) bool {
	if len(subs) == 0 {
		return true
	}
	for _, s := range subs {
		if bytes.Contains(b, s) {
			return true
		}
	}
	return false
}

// File is a usage file found below a root.
type File struct {
	Rel   string
	Size  int64
	MTime time.Time
}

// Walk lists the usage files of an agent below dir without following symbolic
// links and without leaving dir. It stops after maxFiles entries.
func Walk(dir string, a Adapter, maxFiles int) ([]File, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var out []File
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == "." {
				return err
			}
			return nil // unreadable entries are skipped
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			if strings.Count(p, "/") >= 8 {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !a.Matches(p) {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		out = append(out, File{Rel: p, Size: fi.Size(), MTime: fi.ModTime()})
		if maxFiles > 0 && len(out) >= maxFiles {
			return fs.SkipAll
		}
		return nil
	})
	return out, err
}

// ReadFile opens rel below dir (confined, see os.Root) and reads it from the
// checkpoint.
func ReadFile(dir, rel string, a Adapter, cp Checkpoint, lim Limits) (protocol.UsageReadResult, error) {
	if !fs.ValidPath(rel) || !a.Matches(rel) {
		return protocol.UsageReadResult{}, errors.New("not a usage file of this agent")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return protocol.UsageReadResult{}, err
	}
	defer root.Close()
	if fi, err := root.Lstat(rel); err != nil {
		return protocol.UsageReadResult{}, err
	} else if !fi.Mode().IsRegular() {
		return protocol.UsageReadResult{}, errors.New("not a regular file")
	}
	f, err := root.Open(rel)
	if err != nil {
		return protocol.UsageReadResult{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return protocol.UsageReadResult{}, errors.New("not a regular file")
	}
	return Read(f, fi.Size(), a, rel, cp, lim), nil
}

func i64(v int64) *int64 { return &v }

func base(rel string) string { return path.Base(rel) }

func parseTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

func fingerprint(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x1f")))
	return hex.EncodeToString(h[:16])
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
