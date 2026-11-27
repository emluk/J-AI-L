package pathsafe

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClean(t *testing.T) {
	ok := map[string]string{
		"":             ".",
		"/":            ".",
		"a/b":          "a/b",
		"/src/main.go": "src/main.go",
		"a/./b//c":     "a/b/c",
		"a/../b":       "b",
		"a/b/..":       "a",
		"...":          "...",
		"..foo":        "..foo",
	}
	for in, want := range ok {
		got, err := Clean(in)
		if err != nil || got != want {
			t.Errorf("Clean(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{"..", "../x", "a/../../x", "/../etc/passwd", "a\\..\\b", "a\x00b", string([]byte{0xff})}
	for _, in := range bad {
		if _, err := Clean(in); err == nil {
			t.Errorf("Clean(%q) should fail", in)
		}
	}
	if _, err := MustBeChild("/"); err == nil {
		t.Error("MustBeChild(/) should fail")
	}
}

func TestRel(t *testing.T) {
	if r, ok := Rel("/w/p", "/w/p/src/a.go"); !ok || r != "src/a.go" {
		t.Fatal(r, ok)
	}
	if _, ok := Rel("/w/p", "/w/pp/a"); ok {
		t.Fatal("prefix sibling must not match")
	}
	if _, ok := Rel("/w/p", "/etc/passwd"); ok {
		t.Fatal("outside path must not match")
	}
}

func TestSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "ws")
	secret := filepath.Join(base, "secret")
	must(t, os.Mkdir(root, 0o755))
	must(t, os.WriteFile(secret, []byte("top secret"), 0o600))
	must(t, os.Symlink(secret, filepath.Join(root, "link")))
	must(t, os.Symlink("..", filepath.Join(root, "up")))
	must(t, os.WriteFile(filepath.Join(root, "ok.txt"), []byte("ok"), 0o644))

	r, err := Open(root)
	must(t, err)
	defer r.Close()

	if _, err := r.ReadFile("ok.txt"); err != nil {
		t.Fatalf("inside read failed: %v", err)
	}
	for _, p := range []string{"link", "up/secret"} {
		c, err := Clean(p)
		must(t, err)
		if b, err := r.ReadFile(c); err == nil {
			t.Fatalf("read through %q escaped root: %q", p, b)
		}
	}
	if err := r.WriteFile("up/evil", []byte("x"), 0o644); err == nil {
		t.Fatal("write through symlinked dir escaped root")
	}
	if _, err := os.Stat(filepath.Join(base, "evil")); err == nil {
		t.Fatal("file created outside root")
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
