// Package browserbridge lets programs inside the sandbox ask the desktop to
// open a web page (for example Claude's login page). The sandbox has no
// browser and must not reach the desktop session, so instead:
//
//  1. Agent terminals run with BROWSER pointing at a small helper script.
//  2. The helper writes the URL to its terminal as a private OSC sequence.
//  3. The terminal manager strips the sequence from the output (Filter) and
//     reports the URL beside the output.
//  4. The desktop shows the URL and opens it only when the user asks, after a
//     native confirmation.
//
// Anything running in the container can emit the sequence, so a reported URL
// is untrusted input: it is validated here and never opened automatically.
package browserbridge

import (
	"bytes"
	"context"
	"net/url"
	"unicode"
)

// HelperPath is where the helper is installed in agent containers.
const HelperPath = "/usr/local/bin/aw-open"

// Env is the environment that makes programs use the helper.
var Env = []string{"BROWSER=" + HelperPath}

// oscPrefix starts the private sequence; BEL ends it.
const oscPrefix = "\x1b]7770;open;"

// helper only accepts http(s) URLs and strips control characters, so it can
// never inject other terminal sequences. It fails when there is no terminal
// (e.g. structured sessions), so callers fall back to printing the URL.
const helper = `#!/bin/sh
# Agent Workspace: asks the desktop to offer opening a URL (see BROWSER).
case "$1" in http://*|https://*) ;; *) exit 1 ;; esac
url=$(printf '%s' "$1" | tr -d '\000-\037\177')
{ printf '\033]7770;open;%s\007' "$url" > /dev/tty; } 2>/dev/null || exit 1
`

// Runner runs a command with stdin in a container (docker.Client.Run).
type Runner func(ctx context.Context, container string, cmd []string, workdir string, env []string, stdin []byte) (string, string, int, error)

// Install writes the helper into a container. It is idempotent.
func Install(ctx context.Context, run Runner, container string) error {
	_, _, _, err := run(ctx, container, []string{"sh", "-c", "cat > " + HelperPath + ".tmp && chmod 755 " + HelperPath + ".tmp && mv -f " + HelperPath + ".tmp " + HelperPath}, "", nil, []byte(helper))
	return err
}

const maxURL = 8 << 10

// Filter removes open-URL sequences from a terminal byte stream. Sequences
// may be split across reads; an incomplete one is held back until the next
// read. Not safe for concurrent use (one per terminal reader).
type Filter struct{ carry []byte }

// Write filters one read and returns the remaining output and any URLs.
func (f *Filter) Write(p []byte) (out []byte, urls []string) {
	data := p
	if len(f.carry) > 0 {
		data = append(f.carry, p...)
		f.carry = nil
	}
	for {
		i := bytes.Index(data, []byte(oscPrefix))
		if i < 0 {
			k := partialPrefix(data)
			out = append(out, data[:len(data)-k]...)
			if k > 0 {
				f.carry = append([]byte(nil), data[len(data)-k:]...)
			}
			return out, urls
		}
		out = append(out, data[:i]...)
		rest := data[i+len(oscPrefix):]
		j := bytes.IndexByte(rest, '\a')
		if j < 0 {
			if len(rest) > maxURL { // not ours after all: pass it through
				return append(out, data[i:]...), urls
			}
			f.carry = append([]byte(nil), data[i:]...)
			return out, urls
		}
		if u, ok := Validate(string(rest[:j])); ok {
			urls = append(urls, u)
		}
		data = rest[j+1:]
	}
}

// Flush returns output held back at the end of the stream.
func (f *Filter) Flush() []byte {
	c := f.carry
	f.carry = nil
	return c
}

// partialPrefix is the length of the longest suffix of data that is a proper
// prefix of the sequence start.
func partialPrefix(data []byte) int {
	for k := min(len(oscPrefix)-1, len(data)); k > 0; k-- {
		if bytes.HasSuffix(data, []byte(oscPrefix[:k])) {
			return k
		}
	}
	return 0
}

// Validate accepts absolute http(s) URLs with a host and no control or space
// characters, and returns them normalized.
func Validate(raw string) (string, bool) {
	if raw == "" || len(raw) > maxURL {
		return "", false
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return "", false
	}
	return u.String(), true
}
