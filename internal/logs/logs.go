// Package logs provides separate, redacted log files per category.
package logs

import (
	"archive/zip"
	"bufio"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agentws/pkg/redact"
)

// Categories required by the specification.
const (
	Controller = "controller"
	Worker     = "worker"
	Agent      = "agent"
	Containers = "containers"
	Transfers  = "transfers"
	Connection = "connection"
)

var All = []string{Controller, Worker, Agent, Containers, Transfers, Connection}

type Logs struct {
	dir     string
	files   map[string]*os.File
	loggers map[string]*slog.Logger
}

func Open(dir string) (*Logs, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	l := &Logs{dir: dir, files: map[string]*os.File{}, loggers: map[string]*slog.Logger{}}
	for _, c := range All {
		p := filepath.Join(dir, c+".log")
		rotate(p, 5<<20)
		f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		l.files[c] = f
		l.loggers[c] = slog.New(redact.NewHandler(slog.NewJSONHandler(f, &slog.HandlerOptions{Level: slog.LevelInfo}))).With("category", c)
	}
	return l, nil
}

func rotate(p string, max int64) {
	if fi, err := os.Stat(p); err == nil && fi.Size() > max {
		os.Rename(p, p+".1")
	}
}

func (l *Logs) Get(category string) *slog.Logger {
	if lg, ok := l.loggers[category]; ok {
		return lg
	}
	return l.loggers[Controller]
}

// Tail returns the last n lines of a category log.
func (l *Logs) Tail(category string, n int) ([]string, error) {
	if _, ok := l.files[category]; !ok {
		return nil, fmt.Errorf("unknown log category %q", category)
	}
	f, err := os.Open(filepath.Join(l.dir, category+".log"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, _ := f.Stat(); fi != nil && fi.Size() > 4<<20 {
		f.Seek(fi.Size()-4<<20, io.SeekStart)
	}
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		lines = append(lines, sc.Text())
		if len(lines) > n {
			lines = lines[1:]
		}
	}
	return lines, sc.Err()
}

// ExportDiagnostics writes a zip with redacted logs and the given extra
// documents. Prompts and environment variables are not part of the logs.
func (l *Logs) ExportDiagnostics(w io.Writer, extra map[string]string) error {
	zw := zip.NewWriter(w)
	for _, c := range All {
		lines, err := l.Tail(c, 5000)
		if err != nil {
			continue
		}
		fw, err := zw.Create("logs/" + c + ".log")
		if err != nil {
			return err
		}
		for _, line := range lines {
			io.WriteString(fw, redact.String(line)+"\n")
		}
	}
	for name, content := range extra {
		fw, err := zw.Create(strings.TrimLeft(filepath.ToSlash(filepath.Clean(name)), "./"))
		if err != nil {
			return err
		}
		io.WriteString(fw, redact.String(content))
	}
	fw, _ := zw.Create("README.txt")
	fmt.Fprintf(fw, "Agent Workspace diagnostics exported %s.\nCredentials are redacted; prompts and environment variables are not included.\n", time.Now().Format(time.RFC3339))
	return zw.Close()
}

func (l *Logs) Close() {
	for _, f := range l.files {
		f.Close()
	}
}
