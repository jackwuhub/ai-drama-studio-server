package creatorstats

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

const (
	seriesLimit = 5
	rankLimit   = 20
)

// Model and wallet values may sum past a single ledger row's numeric(20,6)
// limits. Add unbounded integer millionths; no float or rounding in Go.
type aggregate struct {
	calls             int64
	charged, refunded big.Int
}

func (a *aggregate) add(b *aggregate) {
	a.calls += b.calls
	a.charged.Add(&a.charged, &b.charged)
	a.refunded.Add(&a.refunded, &b.refunded)
}

func (a *aggregate) metrics() Metrics {
	var net big.Int
	net.Sub(&a.charged, &a.refunded)
	return Metrics{a.calls, points(&a.charged), points(&a.refunded), points(&net)}
}

func points(n *big.Int) string {
	s := n.Text(10)
	negative := n.Sign() < 0
	if negative {
		s = s[1:]
	}
	if len(s) < 7 {
		s = strings.Repeat("0", 7-len(s)) + s
	}
	s = s[:len(s)-6] + "." + s[len(s)-6:]
	if negative {
		s = "-" + s
	}
	return s
}

type reportRow struct {
	bucket                             time.Time
	offeringID, callName, keyID, alias string
	value                              aggregate
}

// Project before ranking so unnamed historical models go into the existing
// non-selectable Other series without dropping their calls or wallet amounts.
func projectReportModels(ctx context.Context, slots map[int64][]*reportRow, project modelNameProjection) error {
	ids := make([]string, 0)
	seen := make(map[string]bool)
	for _, rows := range slots {
		for _, row := range rows {
			if row.offeringID != "" && !seen[row.offeringID] {
				seen[row.offeringID] = true
				ids = append(ids, row.offeringID)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	names, err := project(ctx, ids)
	if err != nil {
		return err
	}
	for _, rows := range slots {
		for _, row := range rows {
			name := names[row.offeringID]
			var uuid pgtype.UUID
			lower := strings.ToLower(name)
			row.callName = ""
			if name != "" && !parseUUID(name, &uuid) && !strings.HasPrefix(lower, "mdl-") && !strings.HasPrefix(lower, "mdl_") {
				row.callName = name
			}
		}
	}
	return nil
}

func (r *reportRow) setPoints(charged, refunded string) error {
	if _, ok := r.value.charged.SetString(strings.ReplaceAll(charged, ".", ""), 10); !ok {
		return fmt.Errorf("invalid charged points in creator statistics")
	}
	if _, ok := r.value.refunded.SetString(strings.ReplaceAll(refunded, ".", ""), 10); !ok {
		return fmt.Errorf("invalid refunded points in creator statistics")
	}
	return nil
}

type dimension struct {
	label string
	aggregate
}

func accumDimension(list map[string]*dimension, id, label string, m *aggregate) {
	d := list[id]
	if d == nil {
		d = &dimension{label: label}
		list[id] = d
	}
	d.add(m)
}

func rankKeys(list map[string]*dimension, secondary map[string]*dimension) []string {
	ids := make([]string, 0, len(list))
	for id := range list {
		if id != "" {
			ids = append(ids, id)
		}
	}
	if secondary != nil {
		for id := range secondary {
			if id != "" && list[id] == nil {
				ids = append(ids, id)
			}
		}
	}
	var zero dimension
	orZero := func(d *dimension) *dimension {
		if d != nil {
			return d
		}
		return &zero
	}
	sort.Slice(ids, func(i, j int) bool {
		x, y := ids[i], ids[j]
		for _, l := range []map[string]*dimension{list, secondary} {
			a, b := orZero(l[x]), orZero(l[y])
			if a.calls != b.calls {
				return a.calls > b.calls
			}
			if cmp := a.charged.Cmp(&b.charged); cmp != 0 {
				return cmp > 0
			}
			// Keep refund-only current-period models ahead of models with no current activity.
			if cmp := a.refunded.Cmp(&b.refunded); cmp != 0 {
				return cmp > 0
			}
		}
		return x < y
	})
	return ids
}

type periodBuilder struct {
	period       Period
	all, api     aggregate
	models, keys map[string]*dimension
	byBucket     []map[string]*dimension
}

func buildPeriod(p windowPlan, start, end time.Time, days map[int64]bool, rows map[int64][]*reportRow) periodBuilder {
	b := periodBuilder{
		period: Period{Start: start, End: end, Complete: true,
			Trend: make([]Bucket, 0, p.count), Models: []Model{}, Keys: []Key{}},
		models: make(map[string]*dimension), keys: make(map[string]*dimension),
		byBucket: make([]map[string]*dimension, 0, p.count),
	}
	offeringsWithCalls := make(map[string]bool)
	for at := start; at.Before(end); at = p.next(at) {
		row := Bucket{Start: at, End: p.next(at), Series: []SeriesPoint{}}
		models := make(map[string]*dimension)
		var metrics aggregate
		var apiCalls int64
		switch {
		case !at.Before(p.today):
			row.Source = "live"
		case days[dayFloor(at).Unix()]:
			row.Source = "snapshot"
		default:
			row.Source = "missing"
			b.period.Complete = false
		}
		if row.Source != "missing" {
			keyCalls := make(map[string]KeyCall)
			for _, r := range rows[at.Unix()] {
				metrics.add(&r.value)
				// Keep the offering key behind the DTO. Unnamed offerings share
				// only the non-selectable Other display series, not the model count.
				id := r.offeringID
				if r.callName == "" {
					id = ""
				}
				accumDimension(models, id, r.callName, &r.value)
				accumDimension(b.models, id, r.callName, &r.value)
				if r.offeringID != "" && r.value.calls > 0 {
					offeringsWithCalls[r.offeringID] = true
				}
				if r.keyID != "" {
					apiCalls += r.value.calls
					if r.value.calls > 0 {
						key := keyCalls[r.keyID]
						key.KeyID, key.Alias = r.keyID, r.alias
						key.Calls += r.value.calls
						keyCalls[r.keyID] = key
					}
					b.api.add(&r.value)
					accumDimension(b.keys, r.keyID, r.alias, &r.value)
				}
			}
			b.all.add(&metrics)
			v := metrics.metrics()
			row.Metrics, row.APICalls = &v, &apiCalls
			row.KeyCalls = make([]KeyCall, 0, len(keyCalls))
			for _, key := range keyCalls {
				row.KeyCalls = append(row.KeyCalls, key)
			}
			sort.Slice(row.KeyCalls, func(i, j int) bool { return row.KeyCalls[i].KeyID < row.KeyCalls[j].KeyID })
		}
		b.period.Trend = append(b.period.Trend, row)
		b.byBucket = append(b.byBucket, models)
	}
	if b.period.Complete {
		metrics, api := b.all.metrics(), b.api.metrics()
		b.period.Totals, b.period.API = &metrics, &api
		modelCount := int64(len(offeringsWithCalls))
		b.period.ModelCount = &modelCount
		for _, id := range first(rankKeys(b.models, nil), rankLimit) {
			m := b.models[id]
			b.period.Models = append(b.period.Models, Model{m.label, m.label, m.metrics()})
		}
		for _, id := range first(rankKeys(b.keys, nil), rankLimit) {
			k := b.keys[id]
			b.period.Keys = append(b.period.Keys, Key{id, k.label, k.metrics()})
		}
	}
	return b
}

func first(ids []string, n int) []string { return ids[:min(n, len(ids))] }

func attachSeries(current, previous *periodBuilder, ownerID string) []Series {
	ids := rankKeys(current.models, previous.models)
	other := len(ids) > seriesLimit || current.models[""] != nil || previous.models[""] != nil
	selected := first(ids, seriesLimit)
	series := make([]Series, 0, seriesLimit+1)
	top := make(map[string]bool)
	for _, id := range selected {
		d := current.models[id]
		if d == nil {
			d = previous.models[id]
		}
		name := d.label
		// The selector is scoped to the owner and offering, not the current
		// binding of the display name. It is not an authorization credential.
		selector := sha256.Sum256([]byte(ownerID + ":" + id))
		series = append(series, Series{ModelID: &name, ModelName: name, ModelFilter: hex.EncodeToString(selector[:])})
		top[id] = true
	}
	if other {
		series = append(series, Series{ModelName: "其他", Other: true})
	}
	for _, b := range []*periodBuilder{current, previous} {
		for i, models := range b.byBucket {
			if b.period.Trend[i].Source == "missing" {
				continue
			}
			var remainder, zero aggregate
			if other {
				for id, m := range models {
					if !top[id] {
						remainder.add(&m.aggregate)
					}
				}
			}
			for j, s := range series {
				m := &zero
				if s.Other {
					m = &remainder
				} else if d := models[selected[j]]; d != nil {
					m = &d.aggregate
				}
				b.period.Trend[i].Series = append(b.period.Trend[i].Series, SeriesPoint{s.ModelID, m.metrics()})
			}
		}
	}
	return series
}
