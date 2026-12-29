package pricing

import (
	"errors"
	"testing"
	"time"

	"ai-drama-studio-server/internal/wallet"
)

func TestCalculateUnitsAndTruncationOnce(t *testing.T) {
	for _, tc := range []struct {
		rule  Rule
		usage Usage
		want  string
	}{
		{Rule{Unit: Request, PerRequest: "0.000001"}, Usage{Requests: 2}, "0.000002"},
		{Rule{Unit: Image, PerImage: "1.234567"}, Usage{Images: 3}, "3.703701"},
		{Rule{Unit: Second, PerSecond: "0.000001"}, Usage{Seconds: 2}, "0.000002"},
		{Rule{Unit: Token, Per1000000UncachedInput: "0.001", Per1000000Output: "0.001", Per1000000CacheRead: "0", Per1000000CacheWrite: "0"}, Usage{UncachedInput: 500, Output: 500}, "0.000001"},
		{Rule{Unit: Token, Per1000000UncachedInput: "0.001", Per1000000Output: "0", Per1000000CacheRead: "0", Per1000000CacheWrite: "0"}, Usage{UncachedInput: 999}, "0.000000"},
		{Rule{Unit: Token, Per1000000UncachedInput: "2000", Per1000000Output: "3000", Per1000000CacheRead: "500", Per1000000CacheWrite: "1000"}, Usage{UncachedInput: 100, Output: 200, CacheRead: 300, CacheWrite: 400}, "1.350000"},
		{Rule{Unit: Token, Per1000000Input: "0.104", Per1000000Output: "0.52"}, Usage{UncachedInput: 1000, CacheRead: 200, CacheWrite: 300, Output: 200}, "0.000208"},
		{Rule{Unit: Token, Per1000000Input: "0.104", Per1000000Output: "0.52"}, Usage{UncachedInput: 5, Output: 1}, "0.000001"},
		{Rule{Unit: Token, Per1000000UncachedInput: "0.1859", Per1000000Output: "0.9295", Per1000000CacheRead: "0.009295"}, Usage{UncachedInput: 1688, Output: 68, CacheRead: 42996, CacheWrite: 100}, "0.000776"},
		{Rule{Unit: Token, Per1000000UncachedInput: "0.1859", Per1000000Output: "0.9295", Per1000000CacheRead: "0"}, Usage{UncachedInput: 1688, Output: 68, CacheRead: 42996, CacheWrite: 100}, "0.000377"},
		{Rule{Unit: Token, Per1000000UncachedInput: "2000", Per1000000Output: "3000"}, Usage{UncachedInput: 100, Output: 200, CacheRead: 300, CacheWrite: 400}, "0.800000"},
	} {
		got, err := Calculate(tc.rule, tc.usage)
		if err != nil || got.String() != tc.want {
			t.Errorf("%+v %+v => %s (%v), want %s", tc.rule, tc.usage, got.String(), err, tc.want)
		}
	}
}

func TestFailClosedUnknownRulesAndOverflow(t *testing.T) {
	for _, rule := range []Rule{
		{Unit: Tiered}, {Unit: Tiered, PerRequest: "1"}, {Unit: "", PerRequest: "1"},
		{Unit: Request, PerRequest: ""}, {Unit: Request, PerRequest: "-1"},
		{Unit: Request, PerRequest: "0.0000001"}, {Unit: Request, PerRequest: "1", PerImage: "1"},
		{Unit: Token, Per1000000UncachedInput: "1000", Per1000000Output: "1000", Per1000000Input: "1000"},
		{Unit: Token, Per1000000Input: "0.104"},
		{Unit: Token, Per1000000Input: "0.104", Per1000000Output: "0.52", Per1000000CacheRead: "0"},
		{Unit: Request, PerRequest: "1", Per1000000Input: "0.104"},
	} {
		if _, err := Calculate(rule, Usage{Requests: 1}); !errors.Is(err, ErrRule) {
			t.Errorf("rule %+v got %v", rule, err)
		}
	}
	if _, err := Calculate(Rule{Unit: Request, PerRequest: "1"}, Usage{Requests: 1, Images: 1}); !errors.Is(err, ErrUsage) {
		t.Fatal(err)
	}
	if _, err := Calculate(Rule{Unit: Request, PerRequest: "99999999999999.999999"}, Usage{Requests: 2}); !errors.Is(err, wallet.ErrAmount) {
		t.Fatal(err)
	}
}

func TestTwoRateTokenRejectsInvalidRatesAndAggregateUsageOverflow(t *testing.T) {
	rule := Rule{Unit: Token, Per1000000Input: "0.104", Per1000000Output: "0.52"}
	if _, err := Calculate(rule, Usage{UncachedInput: ^uint64(0), CacheRead: 1}); !errors.Is(err, ErrUsage) {
		t.Fatalf("input overflow: %v", err)
	}
	if _, err := Calculate(rule, Usage{UncachedInput: ^uint64(0) - 1, CacheRead: 1, CacheWrite: 1}); !errors.Is(err, ErrUsage) {
		t.Fatalf("input overflow with cache write: %v", err)
	}
	for _, value := range []string{"100000000000000", "0.000000000000001", "-0.1", "1e-3", " 0.52"} {
		rule.Per1000000Output = value
		if _, err := Calculate(rule, Usage{}); !errors.Is(err, ErrRule) {
			t.Errorf("rate %q: %v", value, err)
		}
	}
}

func TestTieredMarkerCannotProduceLocalQuote(t *testing.T) {
	rule := Rule{Unit: Tiered}
	if !rule.IsTiered() || (Rule{Unit: Tiered, Per1000000Output: "0"}).IsTiered() {
		t.Fatal("tiered rule must not contain local rates")
	}
	if _, err := Calculate(rule, Usage{}); !errors.Is(err, ErrRule) {
		t.Fatalf("ledger-only pricing must not be mistaken for a free local price: %v", err)
	}
	now := time.Now()
	v := Version{ID: "v", OfferingID: "model", Number: 1, EffectiveAt: now, Rule: rule}
	usage := Usage{UncachedInput: 100}
	if _, err := NewQuote(v, usage, usage, now, now.Add(time.Minute)); err == nil {
		t.Fatal("ledger-only pricing must not generate a reservation quote")
	}
}

func TestQuoteVersionAndSpecificationBound(t *testing.T) {
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	v := Version{ID: "version-1", OfferingID: "offering-1", Number: 1, EffectiveAt: now.Add(-time.Hour), Rule: Rule{Unit: Image, PerImage: "2"}}
	q, err := NewQuote(v, Usage{Images: 1}, Usage{Images: 3}, now, now.Add(time.Minute))
	if err != nil || q.QuotedPoints.String() != "2.000000" || q.MaxPoints.String() != "6.000000" {
		t.Fatalf("quote=%+v err=%v", q, err)
	}
	if err := ValidateQuoteUse(q, v, v.OfferingID, now.Add(time.Minute), false); !errors.Is(err, ErrQuote) {
		t.Fatal(err)
	}
	if err := ValidateQuoteUse(q, v, "other", now, false); !errors.Is(err, ErrQuote) {
		t.Fatal(err)
	}
	if err := ValidateQuoteUse(q, v, v.OfferingID, now, true); !errors.Is(err, ErrQuote) {
		t.Fatal(err)
	}
	if result, err := Settle(q, v, Usage{Images: 2}); err != nil || result.String() != "4.000000" {
		t.Fatalf("settle=%s err=%v", result, err)
	}
	if _, err := Settle(q, v, Usage{Images: 4}); !errors.Is(err, ErrUsage) {
		t.Fatal(err)
	}
	v.RetiredAt = now.Add(time.Second)
	if err := ValidateQuoteUse(q, v, v.OfferingID, now.Add(2*time.Second), false); err != nil {
		t.Fatal(err)
	}
	if _, err := NewQuote(v, Usage{Images: 1}, Usage{Images: 3}, now.Add(time.Second), now.Add(time.Hour)); !errors.Is(err, ErrVersion) {
		t.Fatal(err)
	}
	v.ID = "version-2"
	if _, err := Settle(q, v, Usage{Images: 1}); !errors.Is(err, ErrVersion) {
		t.Fatal(err)
	}
	if _, err := NewQuote(v, Usage{Images: 4}, Usage{Images: 3}, now, now.Add(time.Minute)); !errors.Is(err, ErrUsage) {
		t.Fatal(err)
	}
	if _, err := NewQuote(v, Usage{Images: 1}, Usage{}, now, now.Add(time.Minute)); !errors.Is(err, ErrUsage) {
		t.Fatal(err)
	}
}

func TestFourRateMillionTokens(t *testing.T) {
	legacy := Rule{Unit: Token, Per1000000UncachedInput: "0.16", Per1000000Output: "0.8", Per1000000CacheRead: "0.008", Per1000000CacheWrite: "0.2"}
	rule := legacy
	want := Rule{Unit: Token, Per1000000UncachedInput: "0.16", Per1000000Output: "0.8", Per1000000CacheRead: "0.008", Per1000000CacheWrite: "0.2"}
	if rule != want || !rule.IsFourRateMillionToken() {
		t.Fatalf("conversion: %+v", rule)
	}
	usage := Usage{UncachedInput: 1000000, Output: 1000000, CacheRead: 1000000, CacheWrite: 1000000}
	for _, r := range []Rule{legacy, rule} {
		got, err := Calculate(r, usage)
		if err != nil || got.String() != "1.168000" {
			t.Fatalf("charge: %s %v", got.String(), err)
		}
	}
	mixed := rule
	mixed.Per1000000Input = "1"
	if _, err := Calculate(mixed, usage); !errors.Is(err, ErrRule) {
		t.Fatalf("mixed units accepted: %v", err)
	}
}

func TestNormalizeTokenPrices(t *testing.T) {
	rule := (Rule{Unit: Token, Per1000000Input: "0.25", Per1000000Output: "1.5", Per1000000CacheRead: "0.025"}).NormalizeTokenPrices()
	want := Rule{Unit: Token, Per1000000UncachedInput: "0.25", Per1000000Output: "1.5", Per1000000CacheRead: "0.025", Per1000000CacheWrite: "0"}
	if rule != want || rule.NormalizeTokenPrices() != want {
		t.Fatalf("normalized rule = %+v", rule)
	}
	amount, err := Calculate(rule, Usage{UncachedInput: 1000000, Output: 1000000, CacheRead: 1000000, CacheWrite: 1000000})
	if err != nil || amount.String() != "1.775000" {
		t.Fatalf("charge = %s, %v", amount.String(), err)
	}
	zero := (Rule{Unit: Token}).NormalizeTokenPrices()
	if amount, err := Calculate(zero, Usage{UncachedInput: 100}); err != nil || amount.Sign() != 0 {
		t.Fatalf("zero price = %s, %v", amount.String(), err)
	}
}
