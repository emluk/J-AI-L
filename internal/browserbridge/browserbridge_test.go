package browserbridge

import (
	"os/exec"
	"strings"
	"testing"
)

const login = "https://claude.ai/oauth/authorize?code=true&client_id=abc&state=xyz"

func TestFilterSplitAcrossReads(t *testing.T) {
	stream := "hello \x1b[1mbold\x1b[0m " + oscPrefix + login + "\a and more\r\n"
	for cut := 0; cut <= len(stream); cut++ {
		var f Filter
		a, u1 := f.Write([]byte(stream[:cut]))
		b, u2 := f.Write([]byte(stream[cut:]))
		got := string(a) + string(b) + string(f.Flush())
		urls := append(u1, u2...)
		if got != "hello \x1b[1mbold\x1b[0m  and more\r\n" || len(urls) != 1 || urls[0] != login {
			t.Fatalf("cut %d: %q %v", cut, got, urls)
		}
	}
}

func TestFilterRejectsBadURLs(t *testing.T) {
	for _, bad := range []string{"file:///etc/passwd", "javascript:alert(1)", "https://user:pw@host/", "https://", "https://a b/"} {
		var f Filter
		out, urls := f.Write([]byte("x" + oscPrefix + bad + "\ay"))
		if len(urls) != 0 || string(out) != "xy" {
			t.Errorf("%q: %q %v", bad, out, urls)
		}
	}
}

func TestFilterPassesUnterminatedLongSequence(t *testing.T) {
	var f Filter
	junk := oscPrefix + strings.Repeat("a", maxURL+10)
	out, urls := f.Write([]byte(junk))
	if string(out) != junk || urls != nil {
		t.Fatalf("held back %d bytes", len(junk)-len(out))
	}
}

// The shell helper must produce exactly what Filter parses.
func TestHelperOutput(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	// Replace /dev/tty with stdout for the test.
	script := strings.Replace(helper, "> /dev/tty", "", 1)
	out, err := exec.Command(sh, "-c", script, "aw-open", login+"\x1b[31m").Output()
	if err != nil {
		t.Fatal(err)
	}
	var f Filter
	rest, urls := f.Write(out)
	if len(rest) != 0 || len(urls) != 1 || urls[0] != login+"[31m" {
		t.Fatalf("%q %v", rest, urls)
	}
	if err := exec.Command(sh, "-c", script, "aw-open", "file:///etc/passwd").Run(); err == nil {
		t.Fatal("helper accepted a non-http URL")
	}
}
