package claude

import (
	"net"
	"net/url"
	"strings"
)

// manualRedirect is Claude's out-of-band OAuth callback: after signing in, the
// page shows a code that the user pastes into the waiting `claude` process.
const manualRedirect = "https://platform.claude.com/oauth/code/callback"

// DesktopLoginURL adapts a login URL that Claude Code inside the sandbox asks
// to open in a browser. Claude's automatic flow redirects back to a callback
// listener on localhost — inside the container, which the desktop browser
// cannot reach. The same authorization request with the manual redirect shows
// a code instead; Claude accepts either while it waits. Other URLs are returned
// unchanged.
func DesktopLoginURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !claudeHost(u.Hostname()) || !strings.HasSuffix(u.Path, "/oauth/authorize") {
		return raw
	}
	q := u.Query()
	r, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || !loopback(r.Hostname()) {
		return raw
	}
	q.Set("redirect_uri", manualRedirect)
	u.RawQuery = q.Encode()
	return u.String()
}

func claudeHost(h string) bool {
	for _, d := range []string{"claude.ai", "claude.com", "anthropic.com"} {
		if h == d || strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	return false
}

func loopback(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}
