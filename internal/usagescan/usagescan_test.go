package usagescan

import "testing"

func TestPathConfinement(t *testing.T) {
	roots := []root{{"claude-code", ".claude/projects"}, {"codex", ".codex/sessions"}}
	if _, rel, ok := rootOf(roots, "claude-code", ".claude/projects/p/s.jsonl"); !ok || rel != "p/s.jsonl" {
		t.Fatal("valid path rejected")
	}
	for _, p := range []string{".claude/projects/../.credentials.json", ".claude/projects/", ".claude/.credentials.json",
		"/etc/passwd", ".claude/projects/p//s.jsonl", ".codex/sessions/a.jsonl"} {
		if _, _, ok := rootOf(roots, "claude-code", p); ok {
			t.Errorf("%q accepted", p)
		}
	}
}

func TestChunkView(t *testing.T) {
	v := &chunkView{head: []byte("0123456789"), off: 100, data: []byte("abcdef")}
	b := make([]byte, 4)
	if n, err := v.ReadAt(b, 0); n != 4 || err != nil || string(b) != "0123" {
		t.Fatal(n, err)
	}
	if n, err := v.ReadAt(b, 103); n != 3 || err == nil || string(b[:3]) != "def" {
		t.Fatal(n, err)
	}
	if _, err := v.ReadAt(b, 50); err == nil {
		t.Fatal("unfetched range readable")
	}
}
