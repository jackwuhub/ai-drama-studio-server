package pricing

import (
	"errors"
	"testing"
	"time"
)

func boundedFixture(unit Unit) (Contract, Version) {
	c := Contract{ID: "reviewed-model-1", Reviewed: true, TestPassed: true, Unit: unit,
		FixedMaximum: 4, PlatformMaximum: 8, ReviewMaxPoints: "8",
		AllowedParameters: map[string]ParameterSpec{"size": {Values: []string{"small", "large"}}, "count": {Maximum: 4}}}
	v := Version{ID: "version-1", OfferingID: "offering-1", Number: 1,
		EffectiveAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Rule: Rule{Unit: unit}}
	switch unit {
	case Image:
		v.Rule.PerImage = "2"
	case Second:
		v.Rule.PerSecond = "2"
	case Request:
		c.FixedMaximum = 1
		delete(c.AllowedParameters, "count")
		v.Rule.PerRequest = "2"
	}
	return c, v
}

func TestReviewedBoundsQuoteAndCanonicalFingerprint(t *testing.T) {
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	for _, unit := range []Unit{Image, Second, Request} {
		c, v := boundedFixture(unit)
		first := `{"size":"small","count":2}`
		second := `{"count":2,"size":"small"}`
		if unit == Request {
			first, second = `{"size":"small"}`, `{"size":"small"}`
		}
		q, fingerprint, err := NewBoundedQuote(c, v, []byte(first), now, now.Add(time.Minute))
		if err != nil || len(fingerprint) != 64 {
			t.Fatalf("unit %s quote=%+v fingerprint=%s err=%v", unit, q, fingerprint, err)
		}
		other, err := DeriveBounds(c, v, []byte(second))
		if err != nil || other.Fingerprint != fingerprint || q.Maximum != other.Maximum || q.Expected != other.Expected {
			t.Fatalf("unit %s canonical mismatch: %+v %v", unit, other, err)
		}
		if q.QuotedPoints.Cmp(q.MaxPoints) > 0 || q.MaxPoints.String() != map[Unit]string{Image: "8.000000", Second: "8.000000", Request: "2.000000"}[unit] {
			t.Fatalf("unit %s escaped approved maximum: %+v", unit, q)
		}
	}
}

func TestBoundsFailClosedContractsAndUntrustedUnits(t *testing.T) {
	good := []byte(`{"size":"small","count":2}`)
	for name, change := range map[string]func(*Contract, *Version){
		"unreviewed":       func(c *Contract, _ *Version) { c.Reviewed = false },
		"untested":         func(c *Contract, _ *Version) { c.TestPassed = false },
		"missing allowed":  func(c *Contract, _ *Version) { c.AllowedParameters = nil },
		"zero limit":       func(c *Contract, _ *Version) { c.FixedMaximum = 0 },
		"platform limit":   func(c *Contract, _ *Version) { c.PlatformMaximum = 3 },
		"fixed mismatch":   func(c *Contract, _ *Version) { c.FixedMaximum = 3 },
		"review cap":       func(c *Contract, _ *Version) { c.ReviewMaxPoints = "7.999999" },
		"price mismatch":   func(_ *Contract, v *Version) { v.Rule.PerImage = "3" },
		"unit mismatch":    func(_ *Contract, v *Version) { v.Rule.Unit = Second },
		"missing offering": func(_ *Contract, v *Version) { v.OfferingID = "" },
		"unknown":          func(c *Contract, v *Version) { c.Unit, v.Rule.Unit = "unknown", "unknown" },
		"tiered":           func(c *Contract, v *Version) { c.Unit, v.Rule.Unit = "tiered", "tiered" },
		"token":            func(c *Contract, v *Version) { c.Unit, v.Rule.Unit = Token, Token },
		"reserved name": func(c *Contract, _ *Version) {
			c.AllowedParameters["reviewed"] = ParameterSpec{Values: []string{"true"}}
		},
		"untrusted usage field": func(c *Contract, _ *Version) {
			c.AllowedParameters["maximum_usage"] = ParameterSpec{Values: []string{"override"}}
		},
	} {
		cc, vv := boundedFixture(Image)
		change(&cc, &vv)
		if _, err := DeriveBounds(cc, vv, good); !errors.Is(err, ErrBounds) {
			t.Errorf("%s got %v", name, err)
		}
	}
}

func TestConfiguredBoundsPreserveLegacyFingerprint(t *testing.T) {
	c, v := boundedFixture(Image)
	parameters := []byte(`{"size":"small","count":2}`)
	legacy, err := DeriveBounds(c, v, parameters)
	const oldFingerprint = "a4a90157551754955a035a11af9791c718527dd905afd608844ab1caaa0d51b4"
	if err != nil || legacy.Fingerprint != oldFingerprint {
		t.Fatalf("legacy fingerprint changed: %q, %v", legacy.Fingerprint, err)
	}

	c.Configured = true
	c.Reviewed = false
	c.TestPassed = false
	configured, err := DeriveBounds(c, v, parameters)
	if err != nil || configured.Expected != legacy.Expected || configured.Maximum != legacy.Maximum || configured.Fingerprint == legacy.Fingerprint {
		t.Fatalf("activation did not preserve bounds with distinct evidence: %+v, %v", configured, err)
	}
	c.ReviewMaxPoints = "7"
	if _, err := DeriveBounds(c, v, parameters); !errors.Is(err, ErrBounds) {
		t.Fatalf("activation bypassed the quote cap: %v", err)
	}
}

func TestBoundsRejectUntrustedJSON(t *testing.T) {
	c, v := boundedFixture(Image)
	for _, raw := range []string{
		`{"size":"small","count":2,"reviewed":true}`,
		`{"size":"small","count":2,"count":3}`,
		`{"size":"small"}`,
		`{"size":"small","count":0}`,
		`{"size":"small","count":-1}`,
		`{"size":"small","count":5}`,
		`{"size":"small","count":18446744073709551616}`,
		`{"size":"small","count":2.0}`,
		`{"size":"small","count":2e0}`,
		`{"size":"small","count":"2"}`,
		`{"size":"huge","count":2}`,
		`{"size":{"name":"small"},"count":2}`,
		`{"size":"small","count":2} {}`,
		`null`,
	} {
		if _, err := DeriveBounds(c, v, []byte(raw)); !errors.Is(err, ErrBounds) {
			t.Errorf("accepted %s: %v", raw, err)
		}
	}
}

func TestBoundsFingerprintInvalidatesChangedReviewOrTariff(t *testing.T) {
	c, v := boundedFixture(Image)
	raw := []byte(`{"count":2,"size":"small"}`)
	initial, err := DeriveBounds(c, v, raw)
	if err != nil {
		t.Fatal(err)
	}
	variants := []struct {
		name   string
		mutate func(*Contract, *Version)
	}{
		{"offering", func(_ *Contract, v *Version) { v.OfferingID = "other" }},
		{"rate", func(_ *Contract, v *Version) { v.Rule.PerImage = "1" }},
		{"cap", func(c *Contract, _ *Version) { c.ReviewMaxPoints = "9" }},
		{"contract id", func(c *Contract, _ *Version) { c.ID = "new-review" }},
		{"allowed enum", func(c *Contract, _ *Version) {
			c.AllowedParameters["size"] = ParameterSpec{Values: []string{"small", "large", "medium"}}
		}},
	}
	for _, tc := range variants {
		cc, vv := boundedFixture(Image)
		tc.mutate(&cc, &vv)
		b, e := DeriveBounds(cc, vv, raw)
		if e != nil || b.Fingerprint == initial.Fingerprint {
			t.Errorf("%s did not invalidate fingerprint: %v", tc.name, e)
		}
	}
}

func TestMediaReservationUsesMatchOrSafeUpperBound(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		change           func(*Contract, *Version)
	}{
		{"exact tier", `{"resolution":"480p","count":3}`, "3.300000", nil},
		{"omitted tier", `{"count":3}`, "6.600000", nil},
		{"both omitted", `{}`, "8.800000", nil},
		{"omitted duration known tier", `{"resolution":"480p"}`, "4.400000", nil},
		{"unbound default tier", `{"count":3}`, "6.600000", func(c *Contract, _ *Version) {
			spec := c.AllowedParameters["resolution"]
			spec.Default = "480p"
			c.AllowedParameters["resolution"] = spec
		}},
		{"unknown explicit tier", `{"resolution":"4k","count":3}`, "", nil},
		{"invalid duration", `{"resolution":"480p","count":7}`, "", nil},
		{"missing tariff row", `{"count":3}`, "", func(c *Contract, _ *Version) {
			delete(c.CatalogVideoQuoteRates, "1080p")
		}},
		{"highest row exceeds reserve", `{"resolution":"480p","count":3}`, "", func(c *Contract, _ *Version) {
			c.CatalogVideoQuoteRates["1080p"] = "3"
		}},
		{"missing duration bound", `{}`, "", func(c *Contract, _ *Version) {
			c.FixedMaximum = 0
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, v := boundedFixture(Second)
			c.Configured, c.StatementOnly, c.RequestSeconds, c.OptionalSeconds = true, true, true, true
			c.AllowedParameters = map[string]ParameterSpec{
				"count": {Maximum: 4, Optional: true}, "resolution": {Values: []string{"480p", "1080p"}, Optional: true},
			}
			c.ReviewMaxPoints = "8.8"
			c.CatalogVideoQuoteRates = map[string]string{"480p": "1", "1080p": "2"}
			c.CatalogQuoteMarkup, v.Rule.PerSecond = "10", "2.2"
			if tc.change != nil {
				tc.change(&c, &v)
			}
			bounds, err := DeriveBounds(c, v, []byte(tc.body))
			if err != nil {
				if tc.want != "" || !errors.Is(err, ErrBounds) {
					t.Fatal(err)
				}
				return
			}
			got, err := MediaReservation(c, v, []byte(tc.body), bounds.Expected, bounds.Maximum)
			if tc.want == "" && !errors.Is(err, ErrBounds) || tc.want != "" && (err != nil || got.String() != tc.want) {
				t.Fatalf("got %v err %v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestMediaReservationAllowsZeroPricesButNotTextBounds(t *testing.T) {
	c, v := boundedFixture(Request)
	p := []byte(`{"size":"small"}`)
	b, err := DeriveBounds(c, v, p)
	if err != nil {
		t.Fatal(err)
	}
	if fee, err := MediaReservation(c, v, p, b.Expected, b.Maximum); err != nil || fee.String() != "2.000000" {
		t.Fatalf("fixed image fee %s err %v", fee.String(), err)
	}
	v.Rule.PerRequest = "0"
	if fee, err := MediaReservation(c, v, p, b.Expected, b.Maximum); err != nil || fee.Sign() != 0 {
		t.Fatalf("zero fee: %s %v", fee, err)
	}
	c.Unit, v.Rule = Token, Rule{Unit: Token}
	if _, err := MediaReservation(c, v, p, b.Expected, b.Maximum); !errors.Is(err, ErrBounds) {
		t.Fatalf("token unit: %v", err)
	}
}
