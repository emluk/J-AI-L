package wsl

import (
	"strings"
	"testing"
)

func TestWSLConfAndUsers(t *testing.T) {
	for _, want := range []string{"[automount]\nenabled = false", "[interop]\nenabled = false", "appendWindowsPath = false", "systemd = true"} {
		if !strings.Contains(WSLConf, want) {
			t.Errorf("wsl.conf missing %q", want)
		}
	}
	cases := map[string]string{"Lukas Emmerich": "lukas-emmerich", "root": "desktop", "claude": "desktop", "ÄÖ": "desktop"}
	for in, want := range cases {
		if got := GuestDesktopUser(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
	if decodeWSL("A\x00B\x00") != "AB" {
		t.Error("UTF-16 output not decoded")
	}
}
