package usage

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"time"

	"agentws/internal/usage/agentlog"
	"agentws/internal/usage/pricing"
	"agentws/internal/usage/store"
)

// Subscription is a manually configured recurring plan (e.g. Claude Max).
type Subscription struct {
	ID       string `json:"id"`
	Provider string `json:"provider"`
	Name     string `json:"name"`
	Price    string `json:"price"`    // decimal per billing interval
	Currency string `json:"currency"` // ISO 4217
	Interval string `json:"interval"` // monthly | yearly
	// CycleStart is the first day of a billing cycle (YYYY-MM-DD); later
	// cycles start on the same day of the month (clamped to the month's end).
	CycleStart string   `json:"cycleStart"`
	Agents     []string `json:"agents"` // empty = all agents of the provider
	// IncludedCredits are API credits that come with the plan. They are
	// accounted against API-key usage only, never against subscription usage.
	IncludedCredits string `json:"includedCredits,omitempty"`
}

var currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)
var idRe = regexp.MustCompile(`^[a-z]+-[0-9a-f]{12}$`)

func newID(prefix string) string {
	b := make([]byte, 6)
	rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

func (s *Subscription) validate() error {
	if s.Name == "" || len(s.Name) > 80 || len(s.Provider) == 0 || len(s.Provider) > 40 {
		return errors.New("name and provider are required")
	}
	if _, err := pricing.ParseMicros(s.Price); err != nil {
		return fmt.Errorf("price: %w", err)
	}
	if s.IncludedCredits != "" {
		if _, err := pricing.ParseMicros(s.IncludedCredits); err != nil {
			return fmt.Errorf("included credits: %w", err)
		}
	}
	if !currencyRe.MatchString(s.Currency) {
		return errors.New("currency must be a three-letter code such as USD")
	}
	if s.Interval != "monthly" && s.Interval != "yearly" {
		return errors.New("interval must be monthly or yearly")
	}
	if _, err := time.Parse("2006-01-02", s.CycleStart); err != nil {
		return errors.New("billing cycle start must be a date (YYYY-MM-DD)")
	}
	if len(s.Agents) > 10 {
		return errors.New("too many agents")
	}
	for _, a := range s.Agents {
		if agentlog.ByAgent(a) == nil {
			return fmt.Errorf("unknown agent %q", a)
		}
	}
	return nil
}

// addPeriods returns the start of the n-th cycle after the anchor, keeping
// the anchor's day of month (clamped to shorter months).
func addPeriods(anchor time.Time, interval string, n int) time.Time {
	y, m, d := anchor.Date()
	if interval == "yearly" {
		y += n
	} else {
		m += time.Month(n)
	}
	first := time.Date(y, m, 1, 0, 0, 0, 0, anchor.Location())
	last := first.AddDate(0, 1, -1).Day()
	return time.Date(first.Year(), first.Month(), min(d, last), 0, 0, 0, 0, anchor.Location())
}

// Period returns the billing period [start, end) that contains at.
func (s *Subscription) Period(at time.Time) (time.Time, time.Time) {
	anchor, _ := time.ParseInLocation("2006-01-02", s.CycleStart, at.Location())
	months := (at.Year()-anchor.Year())*12 + int(at.Month()-anchor.Month())
	n := months
	if s.Interval == "yearly" {
		n = at.Year() - anchor.Year()
	}
	n += 1
	for i := 0; i < 4; i++ {
		start := addPeriods(anchor, s.Interval, n)
		if !start.After(at) {
			return start, addPeriods(anchor, s.Interval, n+1)
		}
		n--
	}
	return addPeriods(anchor, s.Interval, n), addPeriods(anchor, s.Interval, n+1)
}

func (s *Service) Subscriptions() []Subscription {
	out := []Subscription{}
	for _, raw := range mustDocs(s.st, "usage_subscriptions") {
		var x Subscription
		if json.Unmarshal(raw, &x) == nil {
			out = append(out, x)
		}
	}
	return out
}

func (s *Service) SaveSubscription(x Subscription) (Subscription, error) {
	if err := x.validate(); err != nil {
		return x, err
	}
	if x.ID == "" {
		x.ID = newID("sub")
	} else if !idRe.MatchString(x.ID) {
		return x, errors.New("invalid id")
	}
	return x, s.st.PutDoc("usage_subscriptions", x.ID, x)
}

func (s *Service) DeleteSubscription(id string) error {
	return s.st.DeleteDoc("usage_subscriptions", id)
}

func (s *Service) subscription(id string) *Subscription {
	for _, x := range s.Subscriptions() {
		if x.ID == id {
			return &x
		}
	}
	return nil
}

// Comparison sets a subscription against the API-equivalent value of the
// usage it covered in one billing period.
type Comparison struct {
	Subscription       Subscription `json:"subscription"`
	PeriodStart        int64        `json:"periodStart"`
	PeriodEnd          int64        `json:"periodEnd"`
	ElapsedDays        float64      `json:"elapsedDays"`
	TotalDays          float64      `json:"totalDays"`
	SubscriptionNanos  int64        `json:"subscriptionNanos"`
	APIEquivalentNanos int64        `json:"apiEquivalentNanos"`
	SavingsNanos       int64        `json:"savingsNanos"` // > 0: the subscription cost less than the API would have
	Ratio              float64      `json:"ratio"`        // API-equivalent ÷ subscription price
	AvgDailyNanos      int64        `json:"avgDailyNanos"`
	ProjectedNanos     int64        `json:"projectedNanos"`
	BreakEven          int64        `json:"breakEven"`          // when API-equivalent usage reached the price (0 = not yet)
	ProjectedBreakEven int64        `json:"projectedBreakEven"` // at the current rate (0 = not within the period)
	Tokens             int64        `json:"tokens"`
	Currency           string       `json:"currency"` // of the API-equivalent figures
	Comparable         bool         `json:"comparable"`
	CreditsNanos       int64        `json:"creditsNanos,omitempty"`
	APICostNanos       int64        `json:"apiCostNanos,omitempty"` // API-key usage in the period
	CreditsRemaining   int64        `json:"creditsRemaining,omitempty"`
	Warnings           []string     `json:"warnings"`
}

// Compare computes the comparison for the period containing at (or the
// previous period when previous is set), within the given environment scope.
func (s *Service) Compare(id string, at time.Time, previous bool, envs []string) (*Comparison, error) {
	sub := s.subscription(id)
	if sub == nil {
		return nil, errors.New("unknown subscription")
	}
	start, end := sub.Period(at)
	if previous {
		start, end = sub.Period(start.Add(-time.Hour))
	}
	c := &Comparison{Subscription: *sub, PeriodStart: start.UnixMilli(), PeriodEnd: end.UnixMilli(), Warnings: []string{}}
	c.TotalDays = end.Sub(start).Hours() / 24
	elapsedEnd := at
	if at.After(end) {
		elapsedEnd = end
	}
	if at.Before(start) {
		elapsedEnd = start
	}
	if previous {
		elapsedEnd = end
	}
	c.ElapsedDays = elapsedEnd.Sub(start).Hours() / 24
	price, _ := pricing.ParseMicros(sub.Price)
	c.SubscriptionNanos = price * 1000
	f := store.Filter{From: start.UnixMilli(), To: end.UnixMilli(), Providers: []string{sub.Provider}, Agents: sub.Agents,
		AuthTypes: []string{store.AuthSub, store.AuthUnknown}, Environments: envs}
	tot, err := s.st.Overview(f)
	if err != nil {
		return nil, err
	}
	c.APIEquivalentNanos, c.Tokens = tot.CostNanos, tot.TotalTokens
	c.Currency = s.Registry().Currency()
	if len(tot.Currencies) == 1 {
		c.Currency = tot.Currencies[0]
	}
	c.Comparable = c.Currency == sub.Currency && len(tot.Currencies) <= 1
	if !c.Comparable {
		c.Warnings = append(c.Warnings, fmt.Sprintf("The subscription is priced in %s but API-equivalent costs are in %s; no exchange rates are applied, so savings and ratios are not shown.", sub.Currency, c.Currency))
	}
	if c.SubscriptionNanos > 0 && c.Comparable {
		c.Ratio = float64(c.APIEquivalentNanos) / float64(c.SubscriptionNanos)
		c.SavingsNanos = c.APIEquivalentNanos - c.SubscriptionNanos
	}
	if c.ElapsedDays > 0 {
		c.AvgDailyNanos = int64(float64(c.APIEquivalentNanos) / c.ElapsedDays)
		c.ProjectedNanos = int64(float64(c.AvgDailyNanos) * c.TotalDays)
	}
	if c.Comparable && c.SubscriptionNanos > 0 {
		c.BreakEven = s.breakEven(f, c.SubscriptionNanos)
		if c.BreakEven == 0 && c.AvgDailyNanos > 0 && !previous {
			need := float64(c.SubscriptionNanos-c.APIEquivalentNanos) / float64(c.AvgDailyNanos)
			t := elapsedEnd.Add(time.Duration(need * 24 * float64(time.Hour)))
			if t.Before(end) {
				c.ProjectedBreakEven = t.UnixMilli()
			}
		}
	}
	if tot.Unpriced > 0 {
		c.Warnings = append(c.Warnings, fmt.Sprintf("%d usage record(s) in this period have no pricing and are not included in the API-equivalent value.", tot.Unpriced))
	}
	if unk, _ := s.st.Overview(store.Filter{From: f.From, To: f.To, Providers: f.Providers, Agents: f.Agents, AuthTypes: []string{store.AuthUnknown}, Environments: envs}); unk != nil && unk.Records > 0 {
		c.Warnings = append(c.Warnings, fmt.Sprintf("%d record(s) have an unknown authentication type and are counted as subscription usage.", unk.Records))
	}
	if _, n, _ := s.st.Incomplete(1); n > 0 {
		c.Warnings = append(c.Warnings, "Some sessions may have incomplete usage records (see Diagnostics).")
	}
	if st := s.st.Stats(); st.Earliest == 0 || st.Earliest > start.UnixMilli() {
		c.Warnings = append(c.Warnings, "Usage collection started after this billing period began; earlier usage is missing.")
	}
	c.Warnings = append(c.Warnings, "Only usage recorded by J-AI-L is included. Usage elsewhere (other computers, the web or mobile apps, unmonitored agents) is not.")
	if sub.IncludedCredits != "" {
		cr, _ := pricing.ParseMicros(sub.IncludedCredits)
		c.CreditsNanos = cr * 1000
		api, err := s.st.Overview(store.Filter{From: f.From, To: f.To, Providers: f.Providers, Agents: f.Agents, AuthTypes: []string{store.AuthAPI}, Environments: envs})
		if err == nil {
			c.APICostNanos = api.CostNanos
			c.CreditsRemaining = c.CreditsNanos - api.CostNanos
		}
	}
	return c, nil
}

// breakEven finds the day on which cumulative API-equivalent cost reached
// the target.
func (s *Service) breakEven(f store.Filter, target int64) int64 {
	days, _, err := s.st.Groups(f, "day", store.Page{Limit: 1000})
	if err != nil {
		return 0
	}
	var sum int64
	for _, d := range days {
		sum += d.CostNanos
		if sum >= target {
			t, err := time.ParseInLocation("2006-01-02", d.Key, time.Local)
			if err != nil {
				return d.Last
			}
			return t.UnixMilli()
		}
	}
	return 0
}

// ---- budgets -----------------------------------------------------------------------

// Budget is an optional local usage limit with notification thresholds.
// Budgets never stop agents.
type Budget struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Metric string `json:"metric"` // api_cost (estimated API expenditure) | api_equivalent | tokens
	Limit  string `json:"limit"`  // decimal currency amount, or a token count
	// Scope (empty = everything).
	Provider     string   `json:"provider,omitempty"`
	Agent        string   `json:"agent,omitempty"`
	WorkspaceID  string   `json:"workspaceId,omitempty"`
	Environments []string `json:"environments,omitempty"`
	// Period: month (calendar) or subscription (that subscription's cycle).
	Period         string `json:"period"`
	SubscriptionID string `json:"subscriptionId,omitempty"`
	Thresholds     []int  `json:"thresholds"` // percent
}

func (b *Budget) validate(subs []Subscription) error {
	if b.Name == "" || len(b.Name) > 80 {
		return errors.New("name required")
	}
	switch b.Metric {
	case "api_cost", "api_equivalent":
		if _, err := pricing.ParseMicros(b.Limit); err != nil {
			return fmt.Errorf("limit: %w", err)
		}
	case "tokens":
		if n, err := strconv.ParseInt(b.Limit, 10, 64); err != nil || n <= 0 {
			return errors.New("token limit must be a positive whole number")
		}
	default:
		return errors.New("invalid budget type")
	}
	switch b.Period {
	case "month":
	case "subscription":
		if !slices.ContainsFunc(subs, func(s Subscription) bool { return s.ID == b.SubscriptionID }) {
			return errors.New("choose a subscription for its billing period")
		}
	default:
		return errors.New("invalid period")
	}
	if len(b.Thresholds) == 0 || len(b.Thresholds) > 10 {
		return errors.New("one to ten thresholds required")
	}
	for _, t := range b.Thresholds {
		if t <= 0 || t > 1000 {
			return errors.New("thresholds must be between 1 and 1000 percent")
		}
	}
	if b.Agent != "" && agentlog.ByAgent(b.Agent) == nil {
		return errors.New("unknown agent")
	}
	if len(b.Provider) > 40 || len(b.WorkspaceID) > 64 {
		return errors.New("invalid scope")
	}
	for _, e := range b.Environments {
		if e != store.EnvContainer && e != store.EnvHost && e != store.EnvUnknown {
			return errors.New("invalid environment")
		}
	}
	return nil
}

func (s *Service) Budgets() []Budget {
	out := []Budget{}
	for _, raw := range mustDocs(s.st, "usage_budgets") {
		var x Budget
		if json.Unmarshal(raw, &x) == nil {
			out = append(out, x)
		}
	}
	return out
}

func (s *Service) SaveBudget(b Budget) (Budget, error) {
	if err := b.validate(s.Subscriptions()); err != nil {
		return b, err
	}
	slices.Sort(b.Thresholds)
	b.Thresholds = slices.Compact(b.Thresholds)
	if b.ID == "" {
		b.ID = newID("bud")
	} else if !idRe.MatchString(b.ID) {
		return b, errors.New("invalid id")
	}
	return b, s.st.PutDoc("usage_budgets", b.ID, b)
}

func (s *Service) DeleteBudget(id string) error { return s.st.DeleteDoc("usage_budgets", id) }

type BudgetStatus struct {
	Budget      Budget  `json:"budget"`
	PeriodStart int64   `json:"periodStart"`
	PeriodEnd   int64   `json:"periodEnd"`
	Used        int64   `json:"used"`  // nanos or tokens
	Limit       int64   `json:"limit"` // nanos or tokens
	Percent     float64 `json:"percent"`
	Unpriced    int64   `json:"unpriced"`
	Currency    string  `json:"currency"`
	Reached     []int   `json:"reached"`
}

func (s *Service) budgetStatus(b Budget, at time.Time) (*BudgetStatus, error) {
	var start, end time.Time
	if b.Period == "subscription" {
		sub := s.subscription(b.SubscriptionID)
		if sub == nil {
			return nil, errors.New("subscription removed")
		}
		start, end = sub.Period(at)
	} else {
		start = time.Date(at.Year(), at.Month(), 1, 0, 0, 0, 0, at.Location())
		end = start.AddDate(0, 1, 0)
	}
	f := store.Filter{From: start.UnixMilli(), To: end.UnixMilli(), Environments: b.Environments}
	if b.Provider != "" {
		f.Providers = []string{b.Provider}
	}
	if b.Agent != "" {
		f.Agents = []string{b.Agent}
	}
	if b.WorkspaceID != "" {
		f.Workspaces = []string{b.WorkspaceID}
	}
	if b.Metric == "api_cost" {
		f.AuthTypes = []string{store.AuthAPI}
	}
	tot, err := s.st.Overview(f)
	if err != nil {
		return nil, err
	}
	st := &BudgetStatus{Budget: b, PeriodStart: start.UnixMilli(), PeriodEnd: end.UnixMilli(), Unpriced: tot.Unpriced, Currency: s.Registry().Currency(), Reached: []int{}}
	if b.Metric == "tokens" {
		st.Used = tot.TotalTokens
		st.Limit, _ = strconv.ParseInt(b.Limit, 10, 64)
	} else {
		st.Used = tot.CostNanos
		l, _ := pricing.ParseMicros(b.Limit)
		st.Limit = l * 1000
	}
	if st.Limit > 0 {
		st.Percent = float64(st.Used) * 100 / float64(st.Limit)
	}
	for _, t := range b.Thresholds {
		if st.Percent >= float64(t) {
			st.Reached = append(st.Reached, t)
		}
	}
	return st, nil
}

func (s *Service) BudgetStatuses() []BudgetStatus {
	out := []BudgetStatus{}
	for _, b := range s.Budgets() {
		if st, err := s.budgetStatus(b, time.Now()); err == nil {
			out = append(out, *st)
		}
	}
	return out
}

// BudgetAlert is sent once per budget, period and threshold.
type BudgetAlert struct {
	BudgetID  string  `json:"budgetId"`
	Name      string  `json:"name"`
	Threshold int     `json:"threshold"`
	Percent   float64 `json:"percent"`
	Metric    string  `json:"metric"`
}

// CheckBudgets sends local notifications for newly reached thresholds. It
// never interrupts agents.
func (s *Service) CheckBudgets() []BudgetAlert {
	var out []BudgetAlert
	for _, st := range s.BudgetStatuses() {
		period := strconv.FormatInt(st.PeriodStart, 10)
		for _, t := range st.Reached {
			if ok, _ := s.st.FireAlert(st.Budget.ID, period, t); ok {
				a := BudgetAlert{BudgetID: st.Budget.ID, Name: st.Budget.Name, Threshold: t, Percent: st.Percent, Metric: st.Budget.Metric}
				out = append(out, a)
				s.host.Notify(EventBudget, a)
			}
		}
	}
	return out
}
