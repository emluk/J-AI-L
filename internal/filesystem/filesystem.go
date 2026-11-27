// Package filesystem provides workspace-confined file operations. All access
// goes through os.Root, which is traversal- and symlink-escape-safe.
package filesystem

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"

	"agentws/internal/rpc"
	"agentws/pkg/pathsafe"
	"agentws/pkg/protocol"
)

const (
	maxReadChunk  = 4 << 20
	maxWriteChunk = 4 << 20
	maxDirEntries = 5000
)

// Projects resolves workspace project directories.
type Projects interface {
	ProjectDir(id string) (string, error)
}

type Service struct{ projects Projects }

func New(p Projects) *Service { return &Service{projects: p} }

// withRoot opens the workspace project directory as an os.Root so that all
// operations are confined to it, including through symbolic links.
func (s *Service) withRoot(ws, p string, child bool, fn func(r *os.Root, rel string) error) error {
	dir, err := s.projects.ProjectDir(ws)
	if err != nil {
		return err
	}
	clean := pathsafe.Clean
	if child {
		clean = pathsafe.MustBeChild
	}
	rel, err := clean(p)
	if err != nil {
		return protocol.Errorf(protocol.ErrPathEscape, "%v: %q", err, p)
	}
	r, err := pathsafe.Open(dir)
	if err != nil {
		return err
	}
	defer r.Close()
	return mapFsErr(fn(r, rel))
}

func mapFsErr(err error) error {
	if err == nil {
		return nil
	}
	var re *protocol.RPCError
	if errors.As(err, &re) {
		return err
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return protocol.NewError(protocol.ErrNotFound, err.Error())
	case errors.Is(err, fs.ErrPermission):
		return protocol.NewError(protocol.ErrForbidden, err.Error())
	case errors.Is(err, fs.ErrExist):
		return protocol.NewError(protocol.ErrConflict, err.Error())
	}
	// os.Root reports escapes as "path escapes from parent".
	if pe := (*fs.PathError)(nil); errors.As(err, &pe) && pe.Err != nil && pe.Err.Error() == "path escapes from parent" {
		return protocol.NewError(protocol.ErrPathEscape, err.Error())
	}
	return err
}

func entry(dir string, fi fs.FileInfo) protocol.FileEntry {
	return protocol.FileEntry{Name: fi.Name(), Path: path.Join(dir, fi.Name()), Dir: fi.IsDir(),
		Symlink: fi.Mode()&fs.ModeSymlink != 0, Size: fi.Size(), ModTime: fi.ModTime()}
}

func (s *Service) List(p protocol.FsPath) ([]protocol.FileEntry, error) {
	var out []protocol.FileEntry
	err := s.withRoot(p.WorkspaceID, p.Path, false, func(r *os.Root, rel string) error {
		f, err := r.Open(rel)
		if err != nil {
			return err
		}
		defer f.Close()
		names, err := f.Readdirnames(maxDirEntries)
		if err != nil && err != io.EOF {
			return err
		}
		for _, n := range names {
			fi, err := r.Lstat(path.Join(rel, n))
			if err != nil {
				continue
			}
			e := entry(rel, fi)
			if e.Symlink {
				// Report whether the link target is a directory inside the root.
				if ti, err := r.Stat(e.Path); err == nil {
					e.Dir = ti.IsDir()
				}
			}
			out = append(out, e)
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		return out[i].Name < out[j].Name
	})
	if out == nil {
		out = []protocol.FileEntry{}
	}
	return out, err
}

func (s *Service) Stat(p protocol.FsPath) (*protocol.FileEntry, error) {
	var e protocol.FileEntry
	err := s.withRoot(p.WorkspaceID, p.Path, false, func(r *os.Root, rel string) error {
		fi, err := r.Stat(rel)
		if err != nil {
			return err
		}
		e = entry(path.Dir(rel), fi)
		return nil
	})
	return &e, err
}

func (s *Service) Read(p protocol.FsReadParams) (*protocol.FsReadResult, error) {
	if p.Length <= 0 || p.Length > maxReadChunk {
		p.Length = maxReadChunk
	}
	var res protocol.FsReadResult
	err := s.withRoot(p.WorkspaceID, p.Path, true, func(r *os.Root, rel string) error {
		f, err := r.Open(rel)
		if err != nil {
			return err
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return protocol.NewError(protocol.ErrBadRequest, "not a regular file")
		}
		res.Size = fi.Size()
		buf := make([]byte, p.Length)
		n, err := f.ReadAt(buf, p.Offset)
		if err != nil && err != io.EOF {
			return err
		}
		res.Data = buf[:n]
		res.EOF = p.Offset+int64(n) >= fi.Size()
		return nil
	})
	return &res, err
}

func (s *Service) Write(p protocol.FsWriteParams) error {
	if len(p.Data) > maxWriteChunk {
		return protocol.NewError(protocol.ErrBadRequest, "chunk too large")
	}
	if p.Offset < 0 {
		return protocol.NewError(protocol.ErrBadRequest, "invalid offset")
	}
	return s.withRoot(p.WorkspaceID, p.Path, true, func(r *os.Root, rel string) error {
		if dir := path.Dir(rel); dir != "." {
			if err := r.MkdirAll(dir, 0o750); err != nil {
				return err
			}
		}
		flags := os.O_CREATE | os.O_WRONLY
		if p.Truncate {
			flags |= os.O_TRUNC
		}
		// Refuse to write through a symlink, even one pointing inside the root.
		if fi, err := r.Lstat(rel); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
			return protocol.NewError(protocol.ErrForbidden, "refusing to write through a symbolic link")
		}
		f, err := r.OpenFile(rel, flags, 0o640)
		if err != nil {
			return err
		}
		if _, err := f.WriteAt(p.Data, p.Offset); err != nil {
			f.Close()
			return err
		}
		return f.Close()
	})
}

func (s *Service) Mkdir(p protocol.FsPath) error {
	return s.withRoot(p.WorkspaceID, p.Path, true, func(r *os.Root, rel string) error {
		return r.MkdirAll(rel, 0o750)
	})
}

func (s *Service) Rename(p protocol.FsRenameParams) error {
	to, err := pathsafe.MustBeChild(p.To)
	if err != nil {
		return protocol.Errorf(protocol.ErrPathEscape, "%v: %q", err, p.To)
	}
	return s.withRoot(p.WorkspaceID, p.From, true, func(r *os.Root, from string) error {
		if _, err := r.Lstat(to); err == nil {
			return protocol.NewError(protocol.ErrConflict, "destination already exists")
		}
		return r.Rename(from, to)
	})
}

func (s *Service) Delete(p protocol.FsPath) error {
	return s.withRoot(p.WorkspaceID, p.Path, true, func(r *os.Root, rel string) error {
		if _, err := r.Lstat(rel); err != nil {
			return err
		}
		return r.RemoveAll(rel)
	})
}

// Register exposes file operations.
func (s *Service) Register(r *rpc.Router) {
	rpc.Handle(r, protocol.MFsList, func(_ context.Context, p protocol.FsPath) (any, error) { return s.List(p) })
	rpc.Handle(r, protocol.MFsStat, func(_ context.Context, p protocol.FsPath) (any, error) { return s.Stat(p) })
	rpc.Handle(r, protocol.MFsRead, func(_ context.Context, p protocol.FsReadParams) (any, error) { return s.Read(p) })
	rpc.Handle(r, protocol.MFsWrite, func(_ context.Context, p protocol.FsWriteParams) (any, error) { return nil, s.Write(p) })
	rpc.Handle(r, protocol.MFsMkdir, func(_ context.Context, p protocol.FsPath) (any, error) { return nil, s.Mkdir(p) })
	rpc.Handle(r, protocol.MFsRename, func(_ context.Context, p protocol.FsRenameParams) (any, error) { return nil, s.Rename(p) })
	rpc.Handle(r, protocol.MFsDelete, func(_ context.Context, p protocol.FsPath) (any, error) { return nil, s.Delete(p) })
}
