package models

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/pricing"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type reviewTestRow struct {
	values []any
	err    error
}

func TestLedgerPublicationRequiresPricedExecutionChannel(t *testing.T) {
	const snapshot = "00000000-0000-4000-8000-000000000001"
	source := PriceSource{
		Provider: "aicost", SnapshotID: snapshot, ModelID: "image", Group: "primary", PriceMultiplier: "1",
		Specification: json.RawMessage(`{"model_name":"image","model_type":"image","quota_type":1,"enable_groups":["primary","backup","default","警"],"group_ratios":{"primary":1,"backup":2},"model_price":0.01}`),
		AICostBilling: &AICostBilling{Group: "primary", MarkupPercent: "12.5", PointsPerUSD: "7.2", QuotaPerUSD: 500000},
	}
	rule, group, err := source.AICostBilling.lowestPricingRule(source.Specification, source.PriceMultiplier)
	if err != nil || group != "primary" {
		t.Fatalf("estimate: group=%q err=%v", group, err)
	}
	encoded, err := json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		group string
		valid bool
	}{{"primary", true}, {"backup", true}, {"default", false}, {"警", false}, {"missing", false}} {
		t.Run(tc.group, func(t *testing.T) {
			constraints, err := json.Marshal(map[string]any{"aicost_billing": map[string]any{"group": tc.group, "quota_per_usd": 500000}})
			if err != nil {
				t.Fatal(err)
			}
			if got := validPublicationBilling(encoded, constraints, snapshot, "image", "real-test", snapshot, true, rule); got != tc.valid {
				t.Fatalf("execution channel %q admissible=%t, want %t", tc.group, got, tc.valid)
			}
		})
	}
}

func (r reviewTestRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != len(r.values) {
		return errors.New("unexpected scan projection width")
	}
	for i := range dest {
		if err := assignReviewScan(dest[i], r.values[i]); err != nil {
			return err
		}
	}
	return nil
}

type reviewTestRows struct {
	rows   [][]any
	index  int
	closed bool
	err    error
}

func (r *reviewTestRows) Close()                                       { r.closed = true }
func (r *reviewTestRows) Err() error                                   { return r.err }
func (r *reviewTestRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *reviewTestRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *reviewTestRows) Next() bool {
	if r.index >= len(r.rows) {
		return false
	}
	r.index++
	return true
}
func (r *reviewTestRows) Scan(dest ...any) error {
	if len(dest) != len(r.rows[r.index-1]) {
		return errors.New("unexpected scan projection width")
	}
	for i := range dest {
		if err := assignReviewScan(dest[i], r.rows[r.index-1][i]); err != nil {
			return err
		}
	}
	return nil
}
func (r *reviewTestRows) Values() ([]any, error) { return r.rows[r.index-1], nil }
func (r *reviewTestRows) RawValues() [][]byte    { return nil }
func (r *reviewTestRows) Conn() *pgx.Conn        { return nil }

func assignReviewScan(dest, value any) error {
	switch d := dest.(type) {
	case *string:
		*d = value.(string)
	case **string:
		*d = value.(*string)
	case *bool:
		*d = value.(bool)
	case *[]byte:
		*d = append((*d)[:0], value.([]byte)...)
	case *int:
		*d = value.(int)
	case *time.Time:
		*d = value.(time.Time)
	case **time.Time:
		switch v := value.(type) {
		case nil:
			*d = nil
		case time.Time:
			*d = &v
		case *time.Time:
			*d = v
		default:
			return errors.New("invalid nullable time scan value")
		}
	default:
		return errors.New("unsupported scan destination")
	}
	return nil
}

type reviewTestQueryer struct {
	active, available bool
	rowErr            error
	queries           []string
	args              [][]any
	rows              *reviewTestRows
	queryErr          error
}

func (q *reviewTestQueryer) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	q.queries = append(q.queries, sql)
	q.args = append(q.args, args)
	if strings.Contains(sql, "public.operators") {
		return reviewTestRow{values: []any{q.active}, err: q.rowErr}
	}
	return reviewTestRow{values: []any{q.available}, err: q.rowErr}
}
func (q *reviewTestQueryer) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	q.queries = append(q.queries, sql)
	q.args = append(q.args, args)
	return q.rows, q.queryErr
}

func TestReviewRepositoryPreflightFilterLimitAndSafeProjection(t *testing.T) {
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	rows := &reviewTestRows{rows: [][]any{{
		"offering", "public-id", "draft", true, "capability", []byte(`{"safe":true}`), "test", "price-version", "video_generation", "second", true, false, []byte(nil), false,
	}}}
	db := &reviewTestQueryer{active: true, available: true, rows: rows}
	repo := postgresReviewRepository{pool: db}
	// Authorization is covered by the shared CatalogStore path; exercise repository SQL directly.
	items, err := repo.preflight(context.Background(), now, "offering-id", 7)
	if err != nil || len(items) != 1 {
		t.Fatalf("preflight items=%v err=%v", items, err)
	}
	legacy := append([]any(nil), rows.rows[0]...)
	legacy[10] = false
	other := &reviewTestQueryer{rows: &reviewTestRows{rows: [][]any{legacy}}}
	blocked, err := (postgresReviewRepository{pool: other}).preflight(context.Background(), now, "offering-id", 7)
	if err != nil || len(blocked) != 1 || !reflect.DeepEqual(blocked[0].Missing, []string{"publication_state", "unsupported_dispatch_billing"}) {
		t.Fatalf("legacy billing preflight items=%v err=%v", blocked, err)
	}
	if rows.closed != true {
		t.Fatal("preflight rows were not closed")
	}
	if !reflect.DeepEqual(db.args[0], []any{now, "offering-id", 7}) {
		t.Fatalf("preflight args: %#v", db.args[0])
	}
	if strings.Contains(modelReviewPreflightQuery, "s.payload,") || strings.Contains(modelReviewPreflightQuery, "t.evidence,") || strings.Contains(modelReviewPreflightQuery, "r.evidence_summary,") || strings.Contains(modelReviewPreflightQuery, "s.source_scope,") {
		t.Fatal("preflight projection contains raw payload, evidence, or price data")
	}
	if strings.Contains(modelReviewPreflightQuery, "p.amount") || strings.Contains(modelReviewPreflightQuery, "p.price") {
		t.Fatal("preflight projection includes price amount")
	}
	bad := append([]any(nil), rows.rows[0]...)
	bad[12] = []byte(`{"source":{"provider":"aicost","aicost_billing":{"group":"unpriced"}},"rule":{"unit":"second","per_second":"1"}}`)
	blocked, err = (postgresReviewRepository{pool: &reviewTestQueryer{rows: &reviewTestRows{rows: [][]any{bad}}}}).preflight(context.Background(), now, "offering-id", 7)
	if err != nil || len(blocked) != 1 || !reflect.DeepEqual(blocked[0].Missing, []string{"publication_state", "billing_evidence_mismatch"}) {
		t.Fatalf("billing evidence preflight items=%v err=%v", blocked, err)
	}
	listed := append([]any(nil), rows.rows[0]...)
	listed[2], listed[4], listed[5], listed[6], listed[13] = "published", "", []byte(nil), "", true
	blocked, err = (postgresReviewRepository{pool: &reviewTestQueryer{rows: &reviewTestRows{rows: [][]any{listed}}}}).preflight(context.Background(), now, "offering-id", 7)
	if err != nil || len(blocked) != 1 || !blocked[0].ListedOnly || blocked[0].Status != "published" ||
		!reflect.DeepEqual(blocked[0].Missing, []string{"publication_evidence", "capability_contract", "matching_real_test"}) {
		t.Fatalf("listing without invocation preflight items=%v err=%v", blocked, err)
	}
}

func TestReviewRepositoryPendingSnapshotsLimitAndProjection(t *testing.T) {
	fetched := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	rows := &reviewTestRows{rows: [][]any{{"snapshot", "v1", "digest", 2, 1, fetched}}}
	db := &reviewTestQueryer{rows: rows}
	items, err := (postgresReviewRepository{pool: db}).pendingSnapshots(context.Background(), 9)
	if err != nil || len(items) != 1 || items[0].ModelCount != 2 {
		t.Fatalf("pending snapshots=%v err=%v", items, err)
	}
	if !rows.closed {
		t.Fatal("pending snapshot rows were not closed")
	}
	if !reflect.DeepEqual(db.args[0], []any{9}) {
		t.Fatalf("pending args: %#v", db.args[0])
	}
	if strings.Contains(pendingSourceSnapshotsQuery, "SELECT s.payload,") || strings.Contains(pendingSourceSnapshotsQuery, "price") || strings.Contains(pendingSourceSnapshotsQuery, "amount") {
		t.Fatal("pending snapshot projection includes private payload or price fields")
	}
}

type publicationEvidenceTx struct {
	pgx.Tx
	row      pgx.Row
	inserted []any
}

func TestPublicationRejectsBillingThatDispatchCannotExecute(t *testing.T) {
	for _, tc := range []struct {
		capability, unit, rule string
	}{
		{"text", "request", `{"unit":"request","per_request":"1"}`},
		{"image_generation", "image", `{"unit":"image","per_image":"1"}`},
		{"video_generation", "second", `{"unit":"second","per_second":"1"}`},
	} {
		t.Run(tc.capability, func(t *testing.T) {
			row := []any{"snapshot", "scope", "model", "Model", "", "model-public", tc.capability, "endpoint",
				[]byte(`{}`), []byte(`{}`), []byte(`{}`), tc.unit, []byte(tc.rule), "capability", "test", "price",
				"Tested", []byte(`{}`), "reference", "snapshot", "token-limits", true}
			tx := &publicationEvidenceTx{row: reviewTestRow{values: row}}
			if err := recordPublicationEvidence(context.Background(), tx, "operator", "offering", time.Now()); !errors.Is(err, ErrReviewConflict) || tx.inserted != nil {
				t.Fatalf("unexecutable price was reviewed: err=%v inserted=%v", err, tx.inserted != nil)
			}
		})
	}
}

func (tx *publicationEvidenceTx) QueryRow(_ context.Context, query string, _ ...any) pgx.Row {
	if query != publicationEvidence {
		return reviewTestRow{err: errors.New("unexpected publication query")}
	}
	return tx.row
}

func (tx *publicationEvidenceTx) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	if query != insertPublicationEvidence {
		return pgconn.CommandTag{}, errors.New("unexpected publication write")
	}
	tx.inserted = args
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

func TestRecordTextPublicationEvidence(t *testing.T) {
	const maxima = `"token_maximum_usage":{"uncached_input":1000,"output":1000,"cache_read":1000,"cache_write":1000}`
	const billing = `"aicost_billing":{"group":"g","quota_per_usd":500000}`
	const constraints = `{"result_hosts":["media.example.com"],"reviewed_public_parameters":{"stream":true},` + billing + `,` + maxima + `}`
	const snapshot = "12345678-1234-4234-8234-123456789abc"
	const reference = "reconciled-test-1"
	source := PriceSource{
		Provider: "aicost", SnapshotID: snapshot, ModelID: "text", Group: "g",
		Specification: json.RawMessage(aicostTextPricingSpec + `,"cache_ratio":0.25,"create_cache_ratio":1.25}`),
		AICostBilling: &AICostBilling{Group: "g", QuotaPerUSD: 500000, PointsPerUSD: "1000", EvidenceReference: reference},
	}
	rule, err := source.AICostBilling.pricingRule(source.Specification)
	if err != nil {
		t.Fatal(err)
	}
	ruleJSON, err := json.Marshal(rule)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name        string
		constraints string
		mutate      func([]any)
	}{
		{name: "valid", constraints: constraints},
		{name: "missing billing", constraints: strings.Replace(constraints, billing+`,`, "", 1)},
		{name: "mismatched group", constraints: strings.Replace(constraints, `"g"`, `"other"`, 1)},
		{name: "mismatched denominator", constraints: strings.Replace(constraints, `500000`, `1000000`, 1)},
		{name: "string denominator", constraints: strings.Replace(constraints, `500000`, `"500000"`, 1)},
		{name: "null denominator", constraints: strings.Replace(constraints, `500000`, `null`, 1)},
		{name: "missing maxima", constraints: strings.Replace(constraints, `,`+maxima, "", 1)},
		{name: "null maximum", constraints: strings.Replace(constraints, `"cache_read":1000`, `"cache_read":null`, 1)},
		{name: "duplicate maximum", constraints: strings.Replace(constraints, `"cache_read":1000`, `"cache_read":1,"cache_read":1000`, 1)},
		{name: "different endpoint", constraints: constraints, mutate: func(row []any) { row[7] = "image_generation" }},
		{name: "different test reference", constraints: constraints, mutate: func(row []any) { row[18] = "other-test" }},
		{name: "different test snapshot", constraints: constraints, mutate: func(row []any) { row[19] = "other-snapshot" }},
		{name: "missing upper bound evidence", constraints: constraints, mutate: func(row []any) { row[20] = "" }},
		{name: "different catalog specification", constraints: constraints, mutate: func(row []any) { row[21] = false }},
		{name: "different price rule", constraints: constraints, mutate: func(row []any) {
			modified := rule
			modified.Per1000Output = "99"
			row[12], _ = json.Marshal(modified)
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sourceJSON, err := json.Marshal(source)
			if err != nil {
				t.Fatal(err)
			}
			row := []any{snapshot, "scope", "text", "Text", "", "text-public", "text", "chat",
				[]byte(`{}`), []byte(`{}`), []byte(tt.constraints), "token", ruleJSON, "capability", "test", "price",
				"Tested", sourceJSON, reference, snapshot, "reviewed-token-limits", true}
			if tt.mutate != nil {
				tt.mutate(row)
			}
			tx := &publicationEvidenceTx{row: reviewTestRow{values: row}}
			err = recordPublicationEvidence(context.Background(), tx, "operator", "offering", time.Now())
			if tt.name != "valid" {
				if !errors.Is(err, ErrReviewConflict) || tx.inserted != nil {
					t.Fatalf("recordPublicationEvidence error=%v, inserted=%v", err, tx.inserted != nil)
				}
				return
			}
			if err != nil || len(tx.inserted) != 22 {
				t.Fatalf("recordPublicationEvidence error=%v, args=%d", err, len(tx.inserted))
			}
			if got := string(tx.inserted[14].([]byte)); got != constraints {
				t.Fatalf("reviewed constraints changed: %s", got)
			}
			maximum, err := pricing.Calculate(rule, pricing.Usage{UncachedInput: 1000, Output: 1000, CacheRead: 1000, CacheWrite: 1000})
			if err != nil || tx.inserted[20] != maximum.String() || !strings.Contains(tx.inserted[21].(string), "每千 token 积分") {
				t.Fatalf("recorded maximum=%v, public pricing=%v, calculate error=%v", tx.inserted[20], tx.inserted[21], err)
			}
		})
	}
}
