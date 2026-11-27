// Package system abstracts the operating-system operations used by the
// provisioner so that every step can be planned and tested against a fake.
package system

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

var ErrNotFound = errors.New("not found")

// Command is a program invocation. Path must be a bare program name resolved
// from the trusted PATH, or an absolute path.
type Command struct {
	Path  string
	Args  []string
	User  string   // run as this user (via runuser); empty = current user
	Env   []string // extra environment; the base environment is minimal
	Stdin []byte
	Dir   string
}

func (c Command) String() string { return strings.TrimSpace(c.Path + " " + strings.Join(c.Args, " ")) }

type Output struct {
	Stdout, Stderr string
	Code           int
}

type User struct {
	Name     string
	UID, GID int
	Home     string
	Shell    string
}

type FileInfo struct {
	Mode     fs.FileMode
	UID, GID int
	IsDir    bool
}

type System interface {
	Run(ctx context.Context, c Command) (Output, error)
	LookupUser(name string) (*User, error)
	LookupGroup(name string) (gid int, err error)
	UserGroups(name string) ([]string, error)
	ReadFile(path string) ([]byte, error)
	WriteFile(path string, data []byte, perm fs.FileMode) error
	Stat(path string) (*FileInfo, error)
	MkdirAll(path string, perm fs.FileMode) error
	Chmod(path string, perm fs.FileMode) error
	Chown(path string, uid, gid int) error
	Remove(path string) error
	LookPath(name string) (string, error)
	IsRoot() bool
	OS() string
	Arch() string
}

// TrustedPath is the only PATH used to resolve programs.
const TrustedPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// Real implements System on the host.
type Real struct{}

func (Real) OS() string   { return runtime.GOOS }
func (Real) Arch() string { return runtime.GOARCH }
func (Real) IsRoot() bool { return os.Geteuid() == 0 }

func (Real) LookPath(name string) (string, error) {
	if filepath.IsAbs(name) {
		if _, err := os.Stat(name); err != nil {
			return "", err
		}
		return name, nil
	}
	for _, dir := range filepath.SplitList(TrustedPath) {
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s: %w", name, ErrNotFound)
}

func (r Real) Run(ctx context.Context, c Command) (Output, error) {
	prog, err := r.LookPath(c.Path)
	if err != nil {
		return Output{Code: -1}, err
	}
	args := c.Args
	env := []string{"PATH=" + TrustedPath, "LANG=C.UTF-8", "LC_ALL=C.UTF-8"}
	if c.User != "" {
		u, err := r.LookupUser(c.User)
		if err != nil {
			return Output{Code: -1}, err
		}
		runuser, err := r.LookPath("runuser")
		if err != nil {
			return Output{Code: -1}, err
		}
		// A clean login-less environment; no shell startup files are used, so
		// Fish and Bash accounts behave the same.
		inner := append([]string{"HOME=" + u.Home, "USER=" + u.Name, "LOGNAME=" + u.Name,
			fmt.Sprintf("XDG_RUNTIME_DIR=/run/user/%d", u.UID), "PATH=" + TrustedPath}, c.Env...)
		args = append(append(append([]string{"-u", u.Name, "--", "/usr/bin/env", "-i"}, inner...), prog), c.Args...)
		prog = runuser
	} else {
		env = append(env, c.Env...)
	}
	cmd := exec.CommandContext(ctx, prog, args...)
	cmd.Env, cmd.Dir = env, c.Dir
	if c.Stdin != nil {
		cmd.Stdin = bytes.NewReader(c.Stdin)
	}
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err = cmd.Run()
	out := Output{Stdout: so.String(), Stderr: se.String()}
	if cmd.ProcessState != nil {
		out.Code = cmd.ProcessState.ExitCode()
	}
	if err != nil {
		return out, fmt.Errorf("%s: %w: %s", c, err, strings.TrimSpace(out.Stderr))
	}
	return out, nil
}

func (Real) LookupUser(name string) (*User, error) {
	u, err := user.Lookup(name)
	if err != nil {
		var unk user.UnknownUserError
		if errors.As(err, &unk) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	shell := ""
	if b, err := os.ReadFile("/etc/passwd"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Split(l, ":"); len(f) == 7 && f[0] == name {
				shell = f[6]
			}
		}
	}
	return &User{Name: u.Username, UID: uid, GID: gid, Home: u.HomeDir, Shell: shell}, nil
}

func (Real) LookupGroup(name string) (int, error) {
	g, err := user.LookupGroup(name)
	if err != nil {
		var unk user.UnknownGroupError
		if errors.As(err, &unk) {
			return 0, ErrNotFound
		}
		return 0, err
	}
	return strconv.Atoi(g.Gid)
}

func (Real) UserGroups(name string) ([]string, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return nil, err
	}
	gids, err := u.GroupIds()
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, gid := range gids {
		if g, err := user.LookupGroupId(gid); err == nil {
			out = append(out, g.Name)
		}
	}
	return out, nil
}

func (Real) ReadFile(p string) ([]byte, error) {
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	return b, err
}

// WriteFile writes atomically (temp file + rename) and never follows a
// symlink at the destination.
func (Real) WriteFile(p string, data []byte, perm fs.FileMode) error {
	if fi, err := os.Lstat(p); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("refusing to write through symbolic link %s", p)
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".aw-tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p)
}

func (Real) Stat(p string) (*FileInfo, error) {
	fi, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	out := &FileInfo{Mode: fi.Mode(), IsDir: fi.IsDir()}
	out.UID, out.GID = owner(fi)
	return out, nil
}

func (Real) MkdirAll(p string, perm fs.FileMode) error { return os.MkdirAll(p, perm) }
func (Real) Chmod(p string, perm fs.FileMode) error    { return os.Chmod(p, perm) }
func (Real) Chown(p string, uid, gid int) error        { return os.Lchown(p, uid, gid) }

func (Real) Remove(p string) error {
	err := os.Remove(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
