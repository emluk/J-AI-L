// Package pricing is the versioned model pricing registry and the
// API-equivalent cost calculation. Prices are kept as decimal strings (USD per
// million tokens) and costs are computed in integer nano-units, so no
// floating-point rounding enters monetary values.
package pricing

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Rates are prices per million tokens as decimal strings ("" = not priced).
type Rates struct {
	Input        string `json:"input,omitempty"`
	Output       string `json:"output,omitempty"`
	CacheRead    string `json:"cacheRead,omitempty"`
	CacheWrite5m string `json:"cacheWrite5m,omitempty"`
	CacheWrite1h string `json:"cacheWrite1h,omitempty"`
}

// Tier replaces the rates of requests whose prompt (uncached input + cache
// reads + cache writes) is larger than AbovePromptTokens.
type Tier struct {
	AbovePromptTokens int64 `json:"abovePromptTokens"`
	Rates
}

// Variant replaces the rates when all Match dimensions equal the record's
// (e.g. speed=fast).
type Variant struct {
	Match map[string]string `json:"match"`
	Rates
}

// Multiplier scales the cost when all Match dimensions equal the record's
// (e.g. inference_geo=us → 1.1).
type Multiplier struct {
	Match  map[string]string `json:"match"`
	Factor string            `json:"factor"`
}

type Entry struct {
	Provider string   `json:"provider"`
	Model    string   `json:"model"`
	Aliases  []string `json:"aliases,omitempty"`
	// EffectiveFrom (YYYY-MM-DD, UTC) is the first day the entry applies; ""
	// means always. The newest applicable entry is used.
	EffectiveFrom string `json:"effectiveFrom,omitempty"`
	Currency      string `json:"currency,omitempty"`
	Rates
	Tiers       []Tier       `json:"tiers,omitempty"`
	Variants    []Variant    `json:"variants,omitempty"`
	Multipliers []Multiplier `json:"multipliers,omitempty"`
	Source      string       `json:"source,omitempty"`
	Note        string       `json:"note,omitempty"`
	// Custom marks user-added or user-changed entries (set by the registry).
	Custom bool `json:"custom,omitempty"`
}

type Config struct {
	Version  string  `json:"version"`
	Currency string  `json:"currency"`
	Entries  []Entry `json:"entries"`
}

//go:embed default.json
var defaultJSON []byte

// Default returns the shipped pricing configuration.
func Default() Config {
	var c Config
	if err := json.Unmarshal(defaultJSON, &c); err != nil {
		panic("pricing: invalid default.json: " + err.Error())
	}
	return c
}

// ---- validation -------------------------------------------------------------

const maxEntries = 2000

var modelRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@\-\[\]]{0,119}$`)
var providerRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._\-]{0,39}$`)
var currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)
var dateRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

func (r Rates) validate() error {
	for _, s := range []string{r.Input, r.Output, r.CacheRead, r.CacheWrite5m, r.CacheWrite1h} {
		if s == "" {
			continue
		}
		v, err := ParseMicros(s)
		if err != nil {
			return err
		}
		if v > 1_000_000_000 { // $1000 per MTok
			return fmt.Errorf("price %s is implausibly high", s)
		}
	}
	return nil
}

func validDims(m map[string]string) error {
	if len(m) == 0 || len(m) > 4 {
		return errors.New("match needs 1-4 dimensions")
	}
	for k, v := range m {
		if len(k) == 0 || len(k) > 32 || len(v) == 0 || len(v) > 64 {
			return errors.New("invalid match dimension")
		}
	}
	return nil
}

// Validate checks one entry (user input or an imported file).
func (e *Entry) Validate() error {
	if !providerRe.MatchString(e.Provider) {
		return fmt.Errorf("invalid provider %q", e.Provider)
	}
	if !modelRe.MatchString(e.Model) {
		return fmt.Errorf("invalid model id %q", e.Model)
	}
	if len(e.Aliases) > 20 {
		return errors.New("too many aliases")
	}
	for _, a := range e.Aliases {
		if !modelRe.MatchString(a) {
			return fmt.Errorf("invalid alias %q", a)
		}
	}
	if e.EffectiveFrom != "" {
		if _, err := time.Parse("2006-01-02", e.EffectiveFrom); err != nil || !dateRe.MatchString(e.EffectiveFrom) {
			return fmt.Errorf("invalid effective date %q", e.EffectiveFrom)
		}
	}
	if e.Currency != "" && !currencyRe.MatchString(e.Currency) {
		return fmt.Errorf("invalid currency %q", e.Currency)
	}
	if len(e.Source) > 300 || len(e.Note) > 500 {
		return errors.New("source or note too long")
	}
	if err := e.Rates.validate(); err != nil {
		return err
	}
	if e.Input == "" && e.Output == "" {
		return errors.New("input or output price required")
	}
	if len(e.Tiers) > 8 || len(e.Variants) > 8 || len(e.Multipliers) > 8 {
		return errors.New("too many tiers, variants or multipliers")
	}
	for _, t := range e.Tiers {
		if t.AbovePromptTokens <= 0 {
			return errors.New("tier threshold must be positive")
		}
		if err := t.Rates.validate(); err != nil {
			return err
		}
	}
	for _, v := range e.Variants {
		if err := validDims(v.Match); err != nil {
			return err
		}
		if err := v.Rates.validate(); err != nil {
			return err
		}
	}
	for _, m := range e.Multipliers {
		if err := validDims(m.Match); err != nil {
			return err
		}
		f, err := ParseMicros(m.Factor)
		if err != nil || f <= 0 || f > 100_000_000 {
			return fmt.Errorf("invalid factor %q", m.Factor)
		}
	}
	return nil
}

// Validate checks a whole configuration.
func (c *Config) Validate() error {
	if len(c.Entries) > maxEntries {
		return errors.New("too many pricing entries")
	}
	if c.Currency != "" && !currencyRe.MatchString(c.Currency) {
		return errors.New("invalid currency")
	}
	seen := map[string]bool{}
	for i := range c.Entries {
		if err := c.Entries[i].Validate(); err != nil {
			return fmt.Errorf("entry %d (%s): %w", i+1, c.Entries[i].Model, err)
		}
		k := c.Entries[i].key()
		if seen[k] {
			return fmt.Errorf("duplicate entry for %s", c.Entries[i].Model)
		}
		seen[k] = true
	}
	return nil
}

func (e *Entry) key() string {
	return e.Provider + "\x00" + NormalizeModel(e.Model) + "\x00" + e.EffectiveFrom
}

// ---- registry ---------------------------------------------------------------

// Registry is the effective pricing: defaults with user overrides applied.
type Registry struct {
	version  string
	currency string
	entries  []Entry
	byModel  map[string][]int // provider\x00model → entry indexes, newest first
}

// NewRegistry merges overrides into the defaults. An override replaces the
// default entry with the same provider, model and effective date.
func NewRegistry(def Config, overrides []Entry) *Registry {
	r := &Registry{currency: def.Currency, byModel: map[string][]int{}}
	if r.currency == "" {
		r.currency = "USD"
	}
	idx := map[string]int{}
	for _, e := range def.Entries {
		idx[e.key()] = len(r.entries)
		r.entries = append(r.entries, e)
	}
	for _, e := range overrides {
		e.Custom = true
		if i, ok := idx[e.key()]; ok {
			r.entries[i] = e
		} else {
			idx[e.key()] = len(r.entries)
			r.entries = append(r.entries, e)
		}
	}
	for i := range r.entries {
		e := &r.entries[i]
		if e.Currency == "" {
			e.Currency = r.currency
		}
		for _, m := range append([]string{e.Model}, e.Aliases...) {
			k := e.Provider + "\x00" + NormalizeModel(m)
			r.byModel[k] = append(r.byModel[k], i)
		}
	}
	for k, list := range r.byModel {
		sort.SliceStable(list, func(a, b int) bool { return r.entries[list[a]].EffectiveFrom > r.entries[list[b]].EffectiveFrom })
		r.byModel[k] = list
	}
	r.version = def.Version
	if len(overrides) > 0 {
		b, _ := json.Marshal(overrides)
		h := sha256.Sum256(b)
		r.version = def.Version + "+custom-" + hex.EncodeToString(h[:4])
	}
	return r
}

func (r *Registry) Version() string  { return r.version }
func (r *Registry) Currency() string { return r.currency }
func (r *Registry) Entries() []Entry { return append([]Entry(nil), r.entries...) }

var dateSuffix = regexp.MustCompile(`[-@]\d{8}$`)

// NormalizeModel maps provider-specific spellings onto the canonical model id:
// lower case, without platform prefixes, dated snapshot suffixes, "-latest" or
// Claude Code's "[1m]" context marker.
func NormalizeModel(m string) string {
	m = strings.ToLower(strings.TrimSpace(m))
	for _, p := range []string{"anthropic.", "anthropic/", "openai/", "us.anthropic.", "eu.anthropic.", "global.anthropic."} {
		m = strings.TrimPrefix(m, p)
	}
	if i := strings.Index(m, "["); i > 0 {
		m = m[:i]
	}
	m = strings.TrimSuffix(m, "-latest")
	m = dateSuffix.ReplaceAllString(m, "")
	m = strings.TrimSuffix(m, "-v1:0")
	return m
}

// Lookup returns the entry that applies to a model at a time, or nil.
func (r *Registry) Lookup(provider, model string, at time.Time) *Entry {
	list := r.byModel[provider+"\x00"+NormalizeModel(model)]
	day := at.UTC().Format("2006-01-02")
	for _, i := range list {
		if r.entries[i].EffectiveFrom <= day {
			return &r.entries[i]
		}
	}
	return nil
}

// ---- cost -------------------------------------------------------------------

// Usage is the token input of a cost calculation (nil = unknown).
type Usage struct {
	Provider, Model                      string
	At                                   time.Time
	Input, Output, CacheRead, CacheWrite *int64
	CacheWrite5m, CacheWrite1h           *int64
	Dimensions                           map[string]string
}

// Cost is a calculated API-equivalent cost.
type Cost struct {
	Nanos    int64 // 1e-9 currency units
	Currency string
	Version  string
}

var (
	ErrUnknownModel = errors.New("no pricing for this model")
	ErrMissingRate  = errors.New("pricing lacks a rate for reported tokens")
	ErrUnknownUsage = errors.New("token counts unknown")
)

func matches(m, dims map[string]string) bool {
	for k, v := range m {
		if dims[k] != v {
			return false
		}
	}
	return true
}

func v(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// Calculate prices one record. Unknown models and missing rates are errors,
// never zero cost.
func (r *Registry) Calculate(u Usage) (Cost, error) {
	e := r.Lookup(u.Provider, u.Model, u.At)
	if e == nil {
		return Cost{}, ErrUnknownModel
	}
	if u.Input == nil && u.Output == nil {
		return Cost{}, ErrUnknownUsage
	}
	rates := e.Rates
	prompt := v(u.Input) + v(u.CacheRead) + v(u.CacheWrite)
	var best int64 = -1
	for _, t := range e.Tiers {
		if prompt > t.AbovePromptTokens && t.AbovePromptTokens > best {
			best, rates = t.AbovePromptTokens, t.Rates
		}
	}
	for _, vr := range e.Variants {
		if matches(vr.Match, u.Dimensions) {
			rates = vr.Rates
			break
		}
	}
	total := new(big.Int) // pico units: tokens × micro-units per MTok
	add := func(tokens int64, rate string) error {
		if tokens == 0 {
			return nil
		}
		if rate == "" {
			return ErrMissingRate
		}
		m, err := ParseMicros(rate)
		if err != nil {
			return err
		}
		total.Add(total, new(big.Int).Mul(big.NewInt(tokens), big.NewInt(m)))
		return nil
	}
	cw := v(u.CacheWrite)
	w1h := min(v(u.CacheWrite1h), cw)
	w5m := cw - w1h // unknown TTL split is priced as the default 5-minute TTL
	for _, p := range []struct {
		n    int64
		rate string
	}{{v(u.Input), rates.Input}, {v(u.Output), rates.Output}, {v(u.CacheRead), rates.CacheRead}, {w5m, rates.CacheWrite5m}, {w1h, rates.CacheWrite1h}} {
		if err := add(p.n, p.rate); err != nil {
			return Cost{}, err
		}
	}
	for _, m := range e.Multipliers {
		if matches(m.Match, u.Dimensions) {
			f, _ := ParseMicros(m.Factor)
			total.Mul(total, big.NewInt(f))
			total.Quo(total, big.NewInt(1_000_000))
		}
	}
	// pico → nano, rounded half up.
	total.Add(total, big.NewInt(500))
	total.Quo(total, big.NewInt(1000))
	if !total.IsInt64() {
		return Cost{}, errors.New("cost out of range")
	}
	return Cost{Nanos: total.Int64(), Currency: e.Currency, Version: r.version}, nil
}

// ParseMicros parses a non-negative decimal with up to 6 fractional digits
// into millionths.
func ParseMicros(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 24 || strings.HasPrefix(s, "-") || strings.HasPrefix(s, "+") {
		return 0, fmt.Errorf("invalid amount %q", s)
	}
	ip, fp, _ := strings.Cut(s, ".")
	if ip == "" {
		ip = "0"
	}
	if len(fp) > 6 {
		return 0, fmt.Errorf("amount %q has more than 6 decimals", s)
	}
	for _, c := range ip + fp {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("invalid amount %q", s)
		}
	}
	if len(ip) > 12 {
		return 0, fmt.Errorf("amount %q too large", s)
	}
	fp += strings.Repeat("0", 6-len(fp))
	var n int64
	for _, c := range ip + fp {
		n = n*10 + int64(c-'0')
	}
	return n, nil
}

// FormatNanos renders nano-units as a decimal string with the given number of
// fractional digits (rounded half up).
func FormatNanos(n int64, digits int) string {
	neg := n < 0
	if neg {
		n = -n
	}
	if digits < 0 {
		digits = 0
	}
	if digits > 9 {
		digits = 9
	}
	div := int64(1)
	for i := 0; i < 9-digits; i++ {
		div *= 10
	}
	q := (n + div/2) / div
	unit := int64(1)
	for i := 0; i < digits; i++ {
		unit *= 10
	}
	s := fmt.Sprintf("%d", q/unit)
	if digits > 0 {
		s += fmt.Sprintf(".%0*d", digits, q%unit)
	}
	if neg {
		s = "-" + s
	}
	return s
}
