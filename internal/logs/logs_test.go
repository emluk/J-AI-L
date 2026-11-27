package logs

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestNoCredentialLeakage(t *testing.T) {
	l, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.Get(Connection).Info("ssh auth", "password", "hunter2", "detail", "using key sk-ant-api03-LEAKLEAKLEAKLEAK")
	l.Get(Agent).Warn("failed", "payload", `{"apiKey":"sk-ant-zzzzzzzzzzzzz"}`)
	var buf bytes.Buffer
	if err := l.ExportDiagnostics(&buf, map[string]string{"env.json": `{"token":"ghp_abcdefghijklmnopqrstuvwxyz012345"}`}); err != nil {
		t.Fatal(err)
	}
	zr, _ := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	var all strings.Builder
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		all.Write(b)
	}
	for _, leak := range []string{"hunter2", "LEAKLEAK", "sk-ant-zzz", "ghp_abc"} {
		if strings.Contains(all.String(), leak) {
			t.Errorf("leaked %q", leak)
		}
	}
	if lines, _ := l.Tail(Connection, 10); len(lines) != 1 {
		t.Fatalf("tail: %v", lines)
	}
}
