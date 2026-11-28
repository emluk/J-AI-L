package controller

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"agentws/internal/logs"
	"agentws/internal/storage"
	"agentws/pkg/pathsafe"
	"agentws/pkg/protocol"
)

// All paths below are workspace-relative and validated on both sides. They
// are only ever resolved by the worker; agent-controlled paths never touch the
// desktop filesystem except as the *name* of a file the user saves through a
// native dialog.

func cleanRel(p string) (string, error) {
	c, err := pathsafe.Clean(p)
	if err != nil {
		return "", fmt.Errorf("invalid path %q: %w", p, err)
	}
	return c, nil
}

func (a *App) ListDir(workspaceID, dir string) ([]protocol.FileEntry, error) {
	rel, err := cleanRel(dir)
	if err != nil {
		return nil, err
	}
	var out []protocol.FileEntry
	err = a.workspaceCall(workspaceID, time.Minute, protocol.MFsList, protocol.FsPath{WorkspaceID: workspaceID, Path: rel}, &out)
	return out, err
}

type FilePreview struct {
	Path      string `json:"path"`
	Kind      string `json:"kind"` // text | image | binary
	MediaType string `json:"mediaType"`
	Text      string `json:"text,omitempty"`
	Data      []byte `json:"data,omitempty"`
	Size      int64  `json:"size"`
	Truncated bool   `json:"truncated"`
}

const maxPreview = 2 << 20

func (a *App) ReadFile(workspaceID, p string) (*FilePreview, error) {
	rel, err := cleanRel(p)
	if err != nil {
		return nil, err
	}
	var r protocol.FsReadResult
	if err := a.workspaceCall(workspaceID, time.Minute, protocol.MFsRead, protocol.FsReadParams{WorkspaceID: workspaceID, Path: rel, Length: maxPreview}, &r); err != nil {
		return nil, err
	}
	fp := &FilePreview{Path: rel, Size: r.Size, Truncated: !r.EOF, MediaType: mediaType(rel)}
	switch {
	case strings.HasPrefix(fp.MediaType, "image/") && fp.MediaType != "image/svg+xml":
		// SVG is shown as source text: it can carry script.
		fp.Kind, fp.Data = "image", r.Data
	case looksText(r.Data):
		fp.Kind, fp.Text = "text", string(r.Data)
	default:
		fp.Kind = "binary"
	}
	return fp, nil
}

func mediaType(p string) string {
	switch strings.ToLower(path.Ext(p)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".svg":
		return "image/svg+xml"
	case ".md", ".markdown":
		return "text/markdown"
	}
	return "application/octet-stream"
}

func looksText(b []byte) bool {
	if len(b) > 8192 {
		b = b[:8192]
	}
	for _, c := range b {
		if c == 0 {
			return false
		}
	}
	// Tolerate a multibyte sequence cut at the end of the sample.
	for i := 0; i < 4 && len(b) > 0; i++ {
		if utf8.Valid(b) {
			return true
		}
		b = b[:len(b)-1]
	}
	return len(b) == 0
}

func (a *App) WriteTextFile(workspaceID, p, content string) error {
	rel, err := pathsafe.MustBeChild(p)
	if err != nil {
		return err
	}
	if len(content) > 4<<20 {
		return errors.New("file too large for the editor; upload it instead")
	}
	return a.workspaceCall(workspaceID, time.Minute, protocol.MFsWrite,
		protocol.FsWriteParams{WorkspaceID: workspaceID, Path: rel, Data: []byte(content), Truncate: true, Final: true}, nil)
}

func (a *App) Mkdir(workspaceID, p string) error {
	rel, err := pathsafe.MustBeChild(p)
	if err != nil {
		return err
	}
	return a.workspaceCall(workspaceID, time.Minute, protocol.MFsMkdir, protocol.FsPath{WorkspaceID: workspaceID, Path: rel}, nil)
}

func (a *App) RenamePath(workspaceID, from, to string) error {
	f, err := pathsafe.MustBeChild(from)
	if err != nil {
		return err
	}
	t, err := pathsafe.MustBeChild(to)
	if err != nil {
		return err
	}
	return a.workspaceCall(workspaceID, time.Minute, protocol.MFsRename, protocol.FsRenameParams{WorkspaceID: workspaceID, From: f, To: t}, nil)
}

func (a *App) DeletePath(workspaceID, p string) error {
	rel, err := pathsafe.MustBeChild(p)
	if err != nil {
		return err
	}
	if !a.ui.Confirm("Delete", fmt.Sprintf("Permanently delete %q from the workspace?\n\nThis cannot be undone (unless the file is tracked by Git).", rel)) {
		return errCancelled
	}
	return a.workspaceCall(workspaceID, time.Minute, protocol.MFsDelete, protocol.FsPath{WorkspaceID: workspaceID, Path: rel}, nil)
}

// UploadFiles uploads files the user selects in a native dialog.
func (a *App) UploadFiles(workspaceID, destDir string) (int, error) {
	dest, err := cleanRel(destDir)
	if err != nil {
		return 0, err
	}
	paths, err := a.ui.OpenFiles("Upload files to " + dest)
	if err != nil || len(paths) == 0 {
		return 0, err
	}
	return a.uploadPaths(workspaceID, dest, paths)
}

// UploadFolder uploads a folder the user selects in a native dialog, with its
// contents, into destDir. Symlinks and dependency/build folders are skipped
// (see uploadTree).
func (a *App) UploadFolder(workspaceID, destDir string) (int, error) {
	dest, err := cleanRel(destDir)
	if err != nil {
		return 0, err
	}
	dir, err := a.ui.OpenDirectory("Upload folder to " + dest)
	if err != nil || dir == "" {
		return 0, err
	}
	return a.uploadPaths(workspaceID, dest, []string{dir})
}

func (a *App) uploadPaths(ws, dest string, paths []string) (int, error) {
	n := 0
	for _, p := range paths {
		fi, err := os.Lstat(p)
		if err != nil {
			return n, err
		}
		target := path.Join(dest, filepath.Base(p))
		switch {
		case fi.IsDir():
			c, err := a.uploadTree(ws, p, target)
			n += c
			if err != nil {
				return n, err
			}
		case fi.Mode().IsRegular():
			if err := a.uploadFile(ws, p, target); err != nil {
				return n, err
			}
			n++
		}
	}
	a.logs.Get(logs.Transfers).Info("upload", "workspace", ws, "dest", dest, "files", n)
	return n, nil
}

// ---- drag and drop ----

type dropToken struct {
	paths   []string
	created time.Time
}

// registerDrop is called by the native shell when files are dropped onto the
// window. The frontend only receives an opaque token, never a way to name
// arbitrary host paths.
func (a *App) registerDrop(paths []string) {
	if len(paths) == 0 {
		return
	}
	tok := newID("drop-", 12)
	a.mu.Lock()
	for k, v := range a.drops {
		if time.Since(v.created) > 10*time.Minute {
			delete(a.drops, k)
		}
	}
	a.drops[tok] = dropToken{paths: paths, created: time.Now()}
	a.mu.Unlock()
	names := make([]string, len(paths))
	for i, p := range paths {
		names[i] = filepath.Base(p)
	}
	a.ui.Emit("file:drop", map[string]any{"token": tok, "names": names})
}

func (a *App) takeDrop(token string) ([]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	d, ok := a.drops[token]
	delete(a.drops, token)
	if !ok {
		return nil, errors.New("drop expired")
	}
	return d.paths, nil
}

func (a *App) UploadDrop(token, workspaceID, destDir string) (int, error) {
	dest, err := cleanRel(destDir)
	if err != nil {
		return 0, err
	}
	paths, err := a.takeDrop(token)
	if err != nil {
		return 0, err
	}
	return a.uploadPaths(workspaceID, dest, paths)
}

func (a *App) AttachDrop(token string) ([]AttachmentRef, error) {
	paths, err := a.takeDrop(token)
	if err != nil {
		return nil, err
	}
	return a.registerAttachments(paths)
}

// ---- downloads and artifacts ----

func (a *App) downloadTo(ws, rel, local string) error {
	f, err := os.OpenFile(local, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	var off int64
	for {
		var r protocol.FsReadResult
		if err := a.workspaceCall(ws, 2*time.Minute, protocol.MFsRead, protocol.FsReadParams{WorkspaceID: ws, Path: rel, Offset: off, Length: chunk}, &r); err != nil {
			return err
		}
		if _, err := f.Write(r.Data); err != nil {
			return err
		}
		off += int64(len(r.Data))
		if r.EOF || len(r.Data) == 0 {
			return nil
		}
	}
}

// safeLocalName turns an agent-controlled file name into a harmless local
// base name.
func safeLocalName(rel string) string {
	n := path.Base(rel)
	n = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, n)
	n = strings.TrimLeft(n, ".")
	if n == "" {
		n = "download"
	}
	return n
}

func (a *App) DownloadFile(workspaceID, p string) (string, error) {
	rel, err := pathsafe.MustBeChild(p)
	if err != nil {
		return "", err
	}
	local, err := a.ui.SaveFile("Save file", safeLocalName(rel))
	if err != nil || local == "" {
		return "", err
	}
	err = a.downloadTo(workspaceID, rel, local)
	a.logs.Get(logs.Transfers).Info("download", "workspace", workspaceID, "path", rel, "err", err)
	return local, err
}

// ExportArtifacts copies selected files into a directory chosen by the user.
func (a *App) ExportArtifacts(workspaceID string, paths []string) (int, error) {
	if len(paths) == 0 || len(paths) > 1000 {
		return 0, errors.New("select between 1 and 1000 files")
	}
	dir, err := a.ui.OpenDirectory("Export artifacts to")
	if err != nil || dir == "" {
		return 0, err
	}
	n := 0
	for _, p := range paths {
		rel, err := pathsafe.MustBeChild(p)
		if err != nil {
			return n, err
		}
		// Flatten into the chosen directory; never recreate agent-chosen
		// directory structures outside it.
		target := filepath.Join(dir, safeLocalName(rel))
		if _, err := os.Lstat(target); err == nil {
			target = filepath.Join(dir, fmt.Sprintf("%d-%s", time.Now().UnixNano(), safeLocalName(rel)))
		}
		if err := a.downloadTo(workspaceID, rel, target); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func (a *App) ListArtifacts(workspaceID string) ([]storage.Artifact, error) {
	if _, err := a.workspace(workspaceID); err != nil {
		return nil, err
	}
	return a.db.Artifacts(workspaceID)
}

// OpenInEditor copies the file into a private cache directory and opens it
// with the user's configured editor command. Files are never executed or
// opened via the system's default handler (which could run them).
func (a *App) OpenInEditor(workspaceID, p string) error {
	rel, err := pathsafe.MustBeChild(p)
	if err != nil {
		return err
	}
	editor := a.settings().ExternalEditor
	if len(editor) == 0 {
		return errors.New("configure an external editor command in Settings first")
	}
	dir := filepath.Join(a.dataDir, "cache", "open", workspaceID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	local := filepath.Join(dir, safeLocalName(rel))
	if err := a.downloadTo(workspaceID, rel, local); err != nil {
		return err
	}
	cmd := exec.Command(editor[0], append(append([]string{}, editor[1:]...), local)...)
	return cmd.Start()
}

// externalURL accepts absolute http(s) links without credentials or control
// characters and returns them normalized.
func externalURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 8<<10 || strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r == 0x7f }) ||
		(u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return "", errors.New("only http and https links can be opened")
	}
	return u.String(), nil
}

// OpenExternalURL opens http(s) links after native confirmation.
func (a *App) OpenExternalURL(raw string) error {
	u, err := externalURL(raw)
	if err != nil {
		return err
	}
	if !a.ui.Confirm("Open link", "Open this link in your browser?\n\n"+u) {
		return errCancelled
	}
	a.ui.OpenURL(u)
	return nil
}
