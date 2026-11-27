package security

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestOwnSessionBus(t *testing.T) {
	if !ownSessionBus("unix:path=/run/user/1001/bus", 1001) {
		t.Fatal("own user bus flagged")
	}
	if ownSessionBus("unix:path=/run/user/1000/bus", 1001) || ownSessionBus("unix:abstract=/tmp/dbus-x", 1001) {
		t.Fatal("foreign bus accepted")
	}
}

// The probe is a shell script; check it parses and judges a Docker socket by
// its daemon. Runs where this host has a Docker socket.
func TestContainerProbe(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		out, err := exec.Command("sh", "-n", "-c", containerProbe(allowed)).CombinedOutput()
		if err != nil {
			t.Fatalf("probe does not parse: %v %s", err, out)
		}
	}
	if _, err := os.Stat("/var/run/docker.sock"); err != nil {
		t.Skip("no Docker socket on this host")
	}
	out, _ := exec.Command("sh", "-c", containerProbe(false)).Output()
	if !strings.Contains(string(out), "docker-socket:/var/run/docker.sock") {
		t.Fatalf("socket without Docker access not reported: %q", out)
	}
	rootless, _ := exec.Command("docker", "info", "--format", "{{.SecurityOptions}}").Output()
	out, _ = exec.Command("sh", "-c", containerProbe(true)).Output()
	if _, err := exec.LookPath("docker"); err == nil && len(rootless) > 0 {
		if got := strings.Contains(string(out), "rootful-socket:"); got == strings.Contains(string(rootless), "rootless") {
			t.Fatalf("daemon judged wrongly: %q (daemon %q)", out, rootless)
		}
	}
}
