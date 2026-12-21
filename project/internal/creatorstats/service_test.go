package creatorstats

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestPlanWindow(t *testing.T) {
	now := time.Date(2026, 12, 18, 16, 32, 0, 0, time.UTC)
	for _, tc := range []struct {
		window, start, current, end string
		count                       int
	}{
		{"24h", "2026-12-17T01:00:00+08:00", "2026-12-18T01:00:00+08:00", "2026-12-19T01:00:00+08:00", 24},
		{"7d", "2026-12-06T00:00:00+08:00", "2026-12-13T00:00:00+08:00", "2026-12-20T00:00:00+08:00", 7},
	} {
		p := planWindow(now, tc.window)
		if p.start.Format(time.RFC3339) != tc.start || p.currentStart.Format(time.RFC3339) != tc.current ||
			p.end.Format(time.RFC3339) != tc.end || p.count != tc.count {
			t.Fatalf("%s: %+v", tc.window, p)
		}
		if got := p.today.Format(time.RFC3339); got != "2026-12-19T00:00:00+08:00" {
			t.Fatalf("local today = %s", got)
		}
	}
}

func TestReadRejectsMalformedFilters(t *testing.T) {
	s := New(nil)
	const owner = "12345678-1234-1234-1234-123456789012"
	for _, tt := range []struct {
		owner string
		query Query
	}{
		{"not-an-owner", Query{}},
		{owner, Query{Window: "30d"}},
		{owner, Query{KeyID: "12345678X1234X1234X1234X123456789012"}},
		{owner, Query{KeyID: " "}},
	} {
		if _, err := s.Read(context.Background(), tt.owner, tt.query); !errors.Is(err, ErrInvalid) {
			t.Fatalf("invalid input %+v: %v", tt, err)
		}
	}
}

func TestReportSeriesAndExactTotals(t *testing.T) {
	now := time.Date(2026, 12, 19, 0, 30, 0, 0, reportingLocation)
	p := planWindow(now, "7d")
	days := map[int64]bool{}
	for day := p.start; day.Before(p.today); day = day.AddDate(0, 0, 1) {
		days[day.Unix()] = true
	}
	rows := map[int64][]*reportRow{}
	add := func(at time.Time, model, key, charge, refund string, calls int64) {
		t.Helper()
		r := &reportRow{bucket: at, offeringID: model, callName: model, keyID: key, alias: "owned key"}
		r.value.calls = calls
		if err := r.setPoints(charge, refund); err != nil {
			t.Fatal(err)
		}
		rows[at.Unix()] = append(rows[at.Unix()], r)
	}
	add(p.today, "first", "actual-key", "99999999999999.999999", "0.000000", 4)
	add(p.today, "first", "", "99999999999999.999999", "0.000001", 1)
	for _, id := range []string{"d", "b", "e", "a", "c"} {
		add(p.today, id, "", "1.000000", "0.000000", 1)
	}
	add(p.today, "", "", "0.000000", "1.000002", 0)
	add(p.start, "previous", "", "100.000000", "0.000000", 50)
	add(p.start, "b", "", "1.000000", "0.000000", 1)
	current := buildPeriod(p, p.currentStart, p.end, days, rows)
	previous := buildPeriod(p, p.start, p.currentStart, days, rows)
	series := attachSeries(&current, &previous, "owner")
	if len(series) != 6 || *series[0].ModelID != "first" || *series[1].ModelID != "b" ||
		*series[2].ModelID != "a" || *series[4].ModelID != "d" || !series[5].Other || series[5].ModelID != nil {
		t.Fatalf("unstable series ranks: %+v", series)
	}
	got := current.period
	if !got.Complete || *got.ModelCount != 6 || got.Totals.Calls != 10 || got.API.Calls != 4 ||
		got.Totals.NetPoints != "200000000000003.999995" {
		t.Fatalf("bad totals: %+v %+v", got.Totals, got.API)
	}
	point := got.Trend[6]
	if point.Source != "live" || *point.APICalls != 4 || point.Series[5].Metrics.NetPoints != "-0.000002" {
		t.Fatalf("bad live point: %+v", point)
	}
	if len(point.KeyCalls) != 1 || point.KeyCalls[0] != (KeyCall{"actual-key", "owned key", 4}) || got.Trend[0].KeyCalls == nil || len(got.Trend[0].KeyCalls) != 0 {
		t.Fatalf("invalid key-level trend: %+v", got.Trend)
	}
	if previous.period.Trend[0].Series[5].Metrics.ChargedPoints != "100.000000" {
		t.Fatal("previous Other should include previous-only model")
	}
	delete(days, p.start.Unix()) // stale rows must not count without a coverage marker
	missing := buildPeriod(p, p.start, p.currentStart, days, rows).period
	if missing.Complete || missing.Totals != nil || missing.API != nil || missing.ModelCount != nil ||
		len(missing.Models) != 0 || missing.Trend[0].Source != "missing" || missing.Trend[0].Metrics != nil || missing.Trend[0].APICalls != nil || missing.Trend[0].KeyCalls != nil {
		t.Fatalf("missing coverage given numeric totals: %+v", missing)
	}
	if missing.Trend[1].Metrics.NetPoints != "0.000000" || missing.Trend[1].Source != "snapshot" {
		t.Fatal("marked empty day should be zero")
	}
}

func TestReportPublicModelNamesKeepUnnamedUsageInOther(t *testing.T) {
	now := time.Date(2026, 12, 19, 0, 30, 0, 0, reportingLocation)
	p := planWindow(now, "7d")
	days := map[int64]bool{}
	for day := p.start; day.Before(p.today); day = day.AddDate(0, 0, 1) {
		days[day.Unix()] = true
	}
	const known = "10000000-0000-0000-0000-000000000001"
	const hidden = "10000000-0000-0000-0000-000000000002"
	const hiddenToo = "10000000-0000-0000-0000-000000000003"
	const legacy = "10000000-0000-0000-0000-000000000004"
	slots := map[int64][]*reportRow{}
	add := func(at time.Time, id, amount string, calls int64) {
		t.Helper()
		r := &reportRow{bucket: at, offeringID: id}
		r.value.calls = calls
		if err := r.setPoints(amount, "0.000000"); err != nil {
			t.Fatal(err)
		}
		slots[at.Unix()] = append(slots[at.Unix()], r)
	}
	add(p.today, known, "1.250000", 1)
	add(p.today, hidden, "2.100000", 5)
	add(p.today, hidden, "3.000000", 3) // same model may have multiple keys
	add(p.today, hiddenToo, "4.100001", 2)
	add(p.start, known, "2.500000", 1)
	add(p.start, hidden, "0.250000", 1)
	add(p.start, legacy, "3.000000", 1)
	const callName = "image-preview"
	err := projectReportModels(context.Background(), slots, func(_ context.Context, ids []string) (map[string]string, error) {
		if len(ids) != 4 {
			t.Fatalf("expected distinct IDs across both periods: %v", ids)
		}
		// hidden previously owned callName before it was rebound to known.
		// An unmapped offering and a bad UUID-as-label are both private.
		return map[string]string{known: callName, hiddenToo: hiddenToo, legacy: "legacy"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	const owner = "10000000-0000-0000-0000-000000000005"
	data := reportData{plan: p, days: days, bySlot: slots}
	report := data.report("7d", now, owner)
	body, err := json.Marshal(report)
	if err != nil || strings.Contains(string(body), "10000000-0000-") {
		t.Fatalf("internal ID escaped into report: %v %s", err, body)
	}
	if len(report.Series) != 3 || *report.Series[0].ModelID != callName || report.Series[0].ModelName != callName || !report.Series[2].Other || report.Series[2].ModelID != nil {
		t.Fatalf("invalid public series: %+v", report.Series)
	}
	if len(report.Current.Models) != 1 || report.Current.Models[0].ModelID != callName || len(report.Previous.Models) != 2 || *report.Current.ModelCount != 3 || report.Current.Totals.NetPoints != "10.450001" {
		t.Fatalf("invalid rankings or totals: models=%+v previous=%+v totals=%+v", report.Current.Models, report.Previous.Models, report.Current.Totals)
	}
	if other := report.Current.Trend[6].Series[2]; other.ModelID != nil || other.Metrics.Calls != 10 || other.Metrics.ChargedPoints != "9.200001" {
		t.Fatalf("unresolved model totals lost or selectable: %+v", other)
	}
	if other := report.Previous.Trend[0].Series[2]; other.ModelID != nil || other.Metrics.Calls != 1 || other.Metrics.ChargedPoints != "0.250000" {
		t.Fatalf("previous period unresolved model totals lost: %+v", other)
	}
	if selected := report.Series[0].ModelFilter; len(selected) != 64 || report.Series[2].ModelFilter != "" ||
		selected == data.report("7d", now, legacy).Series[0].ModelFilter || report.Current.Trend[6].Series[0].Metrics.Calls != 1 {
		t.Fatalf("selector is not scoped to the offering and owner: %+v", report.Series)
	}
	// The public name can move to another offering while an open chart still
	// holds its original selector. The new name still maps to the old selector.
	if err := projectReportModels(t.Context(), slots, func(context.Context, []string) (map[string]string, error) {
		return map[string]string{known: "renamed-image", hidden: callName}, nil
	}); err != nil {
		t.Fatal(err)
	}
	rename := data.report("7d", now, owner)
	if *rename.Series[0].ModelID != callName || rename.Series[0].ModelFilter == report.Series[0].ModelFilter ||
		*rename.Series[1].ModelID != "renamed-image" || rename.Series[1].ModelFilter != report.Series[0].ModelFilter ||
		rename.Current.Trend[6].Series[0].Metrics.Calls != 8 || rename.Current.Trend[6].Series[1].Metrics.Calls != 1 {
		t.Fatalf("name rebind merged or redirected model history: %+v", rename.Series)
	}
}
