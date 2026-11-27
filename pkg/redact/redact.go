// Package redact removes credentials from log lines and diagnostic exports.
package redact

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
)

const Mask = "[REDACTED]"

var sensitiveKeys = []string{
	"apikey", "api_key", "authorization", "token", "secret", "password",
	"passphrase", "credential", "cookie", "privatekey", "private_key",
	"anthropic_api_key", "openai_api_key", "access_token", "refresh_token",
}

// IsSensitiveKey reports whether a field name is known to hold credentials.
func IsSensitiveKey(k string) bool {
	k = strings.ToLower(strings.NewReplacer("-", "", ".", "").Replace(k))
	for _, s := range sensitiveKeys {
		if strings.Contains(k, strings.ReplaceAll(s, "-", "")) {
			return true
		}
	}
	return false
}

var patterns = []*regexp.Regexp{
	regexp.MustCompile(`sk-ant-[A-Za-z0-9_\-]{8,}`),
	regexp.MustCompile(`sk-[A-Za-z0-9_\-]{20,}`),
	regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._\-+/=]{8,}`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`(?i)("?(?:api[_-]?key|token|secret|password|passphrase|access_token|refresh_token|accessToken|refreshToken)"?\s*[:=]\s*)("[^"]*"|[^\s,}&]+)`),
}

// String redacts known credential patterns from s.
func String(s string) string {
	for i, p := range patterns {
		if i == len(patterns)-1 {
			s = p.ReplaceAllString(s, "${1}"+Mask)
			continue
		}
		s = p.ReplaceAllString(s, Mask)
	}
	return s
}

// Env redacts the values of sensitive KEY=VALUE entries.
func Env(env []string) []string {
	out := make([]string, len(env))
	for i, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if ok && IsSensitiveKey(k) {
			out[i] = k + "=" + Mask
		} else {
			out[i] = String(kv)
		}
	}
	return out
}

// Handler wraps an slog.Handler and redacts sensitive attributes and
// credential-shaped substrings in messages and string values.
type Handler struct{ inner slog.Handler }

func NewHandler(h slog.Handler) *Handler { return &Handler{h} }

func (h *Handler) Enabled(ctx context.Context, l slog.Level) bool { return h.inner.Enabled(ctx, l) }

func (h *Handler) Handle(ctx context.Context, r slog.Record) error {
	nr := slog.NewRecord(r.Time, r.Level, String(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		nr.AddAttrs(Attr(a))
		return true
	})
	return h.inner.Handle(ctx, nr)
}

func (h *Handler) WithAttrs(as []slog.Attr) slog.Handler {
	out := make([]slog.Attr, len(as))
	for i, a := range as {
		out[i] = Attr(a)
	}
	return &Handler{h.inner.WithAttrs(out)}
}

func (h *Handler) WithGroup(name string) slog.Handler { return &Handler{h.inner.WithGroup(name)} }

// Attr redacts a single attribute (recursively for groups).
func Attr(a slog.Attr) slog.Attr {
	if IsSensitiveKey(a.Key) {
		return slog.String(a.Key, Mask)
	}
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return slog.String(a.Key, String(v.String()))
	case slog.KindGroup:
		g := v.Group()
		out := make([]any, len(g))
		for i, ga := range g {
			out[i] = Attr(ga)
		}
		return slog.Group(a.Key, out...)
	case slog.KindAny:
		return slog.String(a.Key, String(fmt.Sprint(v.Any())))
	}
	return a
}
