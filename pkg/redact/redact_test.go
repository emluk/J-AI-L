package redact

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestString(t *testing.T) {
	cases := []string{
		"key sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123",
		"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig",
		`{"accessToken":"abc123secretvalue","x":1}`,
		"ANTHROPIC_API_KEY=sk-ant-xyz12345678",
		"token=ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----",
	}
	secrets := []string{"abcdefghijklmnopqrstuvwxyz0123", "eyJhbGciOiJIUzI1NiJ9", "abc123secretvalue", "xyz12345678", "ghp_abc", "AAAA"}
	for i, c := range cases {
		out := String(c)
		if strings.Contains(out, secrets[i]) {
			t.Errorf("case %d leaked: %q", i, out)
		}
		if !strings.Contains(out, Mask) {
			t.Errorf("case %d not masked: %q", i, out)
		}
	}
	if String("hello world") != "hello world" {
		t.Error("benign text changed")
	}
}

func TestEnv(t *testing.T) {
	out := Env([]string{"PATH=/usr/bin", "ANTHROPIC_API_KEY=sk-1", "DB_PASSWORD=hunter2"})
	if out[0] != "PATH=/usr/bin" || out[1] != "ANTHROPIC_API_KEY="+Mask || out[2] != "DB_PASSWORD="+Mask {
		t.Fatal(out)
	}
}

func TestHandler(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(NewHandler(slog.NewJSONHandler(&buf, nil)))
	log.With("password", "hunter2").Info("login with sk-ant-api03-SECRETSECRETSECRET",
		"apiKey", "sk-ant-zzz", "user", "bob", slog.Group("ssh", "passphrase", "pp"))
	s := buf.String()
	for _, leak := range []string{"hunter2", "SECRETSECRET", "sk-ant-zzz", `"pp"`} {
		if strings.Contains(s, leak) {
			t.Fatalf("leaked %q in %s", leak, s)
		}
	}
	if !strings.Contains(s, "bob") {
		t.Fatal("non-sensitive attr dropped")
	}
}
