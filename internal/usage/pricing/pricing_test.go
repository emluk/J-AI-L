package pricing

import (
	"errors"
	"testing"
	"time"
)

func p(v int64) *int64 { return &v }

var day = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

func TestDefaultIsValid(t *testing.T) {
	c := Default()
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.Version == "" || c.Currency != "USD" {
		t.Fatal("version/currency")
	}
}

func TestCalculateAnthropic(t *testing.T) {
	r := NewRegistry(Default(), nil)
	// Opus 5.5: 1M input $4, 1M output $20, 1M cache read $0.20, cache writes
	// 400k at 5m ($5) + 600k at 1h ($8).
	c, err := r.Calculate(Usage{Provider: "anthropic", Model: "claude-opus-5-5", At: day,
		Input: p(1_000_000), Output: p(1_000_000), CacheRead: p(1_000_000), CacheWrite: p(1_000_000), CacheWrite5m: p(400_000), CacheWrite1h: p(600_000)})
	if err != nil {
		t.Fatal(err)
	}
	want := int64((4 + 20 + 0.2 + 2 + 4.8) * 1e9)
	if c.Nanos != want || c.Currency != "USD" || c.Version != "default-2026-11-30" {
		t.Fatalf("got %d want %d", c.Nanos, want)
	}
	// Unknown TTL split: priced as 5-minute writes.
	c, _ = r.Calculate(Usage{Provider: "anthropic", Model: "claude-opus-5-5-20260401", At: day, Input: p(0), Output: p(0), CacheWrite: p(1_000_000)})
	if c.Nanos != 5e9 {
		t.Fatalf("date suffix / 5m default: %d", c.Nanos)
	}
	// Exact small amounts stay exact (no floating point): 3 tokens of Haiku
	// 5.5 output at $0.50/MTok = 1.5e-6 USD = 1500 nano.
	c, _ = r.Calculate(Usage{Provider: "anthropic", Model: "claude-haiku-5-5", At: day, Input: p(0), Output: p(3)})
	if c.Nanos != 1500 {
		t.Fatalf("%d", c.Nanos)
	}
	// Prompt-length tier: >100k prompt tokens on Haiku 5.5.
	c, _ = r.Calculate(Usage{Provider: "anthropic", Model: "claude-haiku-5-5", At: day, Input: p(1_000), CacheRead: p(100_000), Output: p(0)})
	if c.Nanos != 1_000*500+100_000*50 {
		t.Fatalf("tier: %d", c.Nanos)
	}
	// Fast mode and US inference.
	c, _ = r.Calculate(Usage{Provider: "anthropic", Model: "claude-opus-5-5", At: day, Input: p(1_000_000), Output: p(0), Dimensions: map[string]string{"speed": "fast", "inference_geo": "us"}})
	if c.Nanos != 8_800_000_000 {
		t.Fatalf("fast+geo: %d", c.Nanos)
	}
	// Claude Code's "[1m]" model marker.
	if r.Lookup("anthropic", "claude-sonnet-4-5[1m]", day) == nil {
		t.Fatal("[1m] alias")
	}
}

func TestCalculateOpenAI(t *testing.T) {
	r := NewRegistry(Default(), nil)
	c, err := r.Calculate(Usage{Provider: "openai", Model: "gpt-5.3-codex", At: day, Input: p(400), CacheRead: p(600), Output: p(200), CacheWrite: p(0)})
	if err != nil {
		t.Fatal(err)
	}
	// 400×$1.75 + 600×$0.175 + 200×$14 per MTok = $0.003605
	if c.Nanos != 3_605_000 {
		t.Fatalf("%d", c.Nanos)
	}
}

func TestUnknownModelIsNotZero(t *testing.T) {
	r := NewRegistry(Default(), nil)
	if _, err := r.Calculate(Usage{Provider: "anthropic", Model: "claude-unknown-9", At: day, Input: p(5), Output: p(5)}); !errors.Is(err, ErrUnknownModel) {
		t.Fatal(err)
	}
	// Cache writes without a cache write rate cannot be priced.
	if _, err := r.Calculate(Usage{Provider: "openai", Model: "gpt-5", At: day, Input: p(5), Output: p(5), CacheWrite: p(5)}); !errors.Is(err, ErrMissingRate) {
		t.Fatal(err)
	}
	if _, err := r.Calculate(Usage{Provider: "openai", Model: "gpt-5", At: day}); !errors.Is(err, ErrUnknownUsage) {
		t.Fatal(err)
	}
}

func TestOverridesAndEffectiveDates(t *testing.T) {
	ov := []Entry{
		{Provider: "anthropic", Model: "claude-opus-5-5", Rates: Rates{Input: "1", Output: "1"}},
		{Provider: "anthropic", Model: "claude-opus-5-5", EffectiveFrom: "2026-12-01", Rates: Rates{Input: "2", Output: "2"}},
		{Provider: "local", Model: "my-model", Rates: Rates{Input: "0.5", Output: "0.5"}},
	}
	r := NewRegistry(Default(), ov)
	if r.Version() == Default().Version {
		t.Fatal("custom pricing must change the version")
	}
	c, _ := r.Calculate(Usage{Provider: "anthropic", Model: "claude-opus-5-5", At: day, Input: p(1_000_000), Output: p(0)})
	if c.Nanos != 1e9 {
		t.Fatalf("override: %d", c.Nanos)
	}
	c, _ = r.Calculate(Usage{Provider: "anthropic", Model: "claude-opus-5-5", At: day.AddDate(0, 1, 0), Input: p(1_000_000), Output: p(0)})
	if c.Nanos != 2e9 {
		t.Fatalf("effective date: %d", c.Nanos)
	}
	if r.Lookup("local", "my-model", day) == nil {
		t.Fatal("added model")
	}
	bad := Config{Entries: []Entry{{Provider: "x", Model: "../../etc", Rates: Rates{Input: "1"}}}}
	if bad.Validate() == nil {
		t.Fatal("invalid model id accepted")
	}
	for _, s := range []string{"-1", "1e3", "0.0000001", "abc", ""} {
		if _, err := ParseMicros(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}

func TestFormatNanos(t *testing.T) {
	for n, want := range map[int64]string{1_825_000_000: "1.83", 5_000_000: "0.01", 4_999_999: "0.00", 0: "0.00", -1_500_000_000: "-1.50"} {
		if got := FormatNanos(n, 2); got != want {
			t.Errorf("%d: %s want %s", n, got, want)
		}
	}
}
