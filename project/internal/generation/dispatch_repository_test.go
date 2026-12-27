package generation

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"ai-drama-studio-server/internal/models"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type billingReadTx struct {
	*storeTx
	required []string
}

func (tx billingReadTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.Contains(sql, "FROM public.generation_jobs j") {
		for _, fragment := range tx.required {
			if !strings.Contains(sql, fragment) {
				tx.t.Errorf("read SQL missing %q", fragment)
			}
		}
	}
	return tx.storeTx.QueryRow(ctx, sql, args...)
}

func TestDispatchAndSettlementSelectFrozenBilling(t *testing.T) {
	const source = `COALESCE(p.upstream_reference,to_jsonb(j)->'model_billing_snapshot'->'upstream_reference')`
	legacyFallback := []string{
		`LEFT JOIN public.price_versions p ON p.id=j.price_version_id AND p.offering_id=j.offering_id`,
		`(to_jsonb(j)->>'model_billing_snapshot' IS NOT NULL OR p.id IS NOT NULL)`,
		`COALESCE(` + source + `->>'price_multiplier','') <> ''`,
	}
	call := rowStep(`c.dispatch_pricing,CASE WHEN`, testCall, "video_generation", "upstream", "running", "request", "task", "scope",
		json.RawMessage(`{}`), json.RawMessage(`{}`), json.RawMessage(`{}`), json.RawMessage(nil), []byte(nil), "0", "0", false, true, false, false, (*xiaoxiaoStatementTerms)(nil), false, json.RawMessage(nil), json.RawMessage(nil))
	tx := &storeTx{t: t, steps: []storeStep{call}}
	dispatch, err := (repository{tx: billingReadTx{tx, legacyFallback}}).readDispatch(t.Context(), testUser, testKey, testJob, false)
	if err != nil || dispatch.CallID != testCall || !dispatch.LedgerPriced || len(tx.steps) != 0 {
		t.Fatalf("dispatch = %+v, %v (unused steps %d)", dispatch, err, len(tx.steps))
	}
	priceSource := models.PriceSource{PriceMultiplier: "2"}
	tx = &storeTx{t: t, steps: []storeStep{rowStep("FOR NO KEY UPDATE", testUser),
		rowStep("FOR UPDATE OF j,c", "running", "running", testKey, "request", "second", []byte(`{"unit":"second"}`),
			(*string)(nil), (*string)(nil), priceSource, "2.000000", "execution")}}
	settlementRequirements := append(legacyFallback,
		`COALESCE(p.billing_unit,to_jsonb(j)->'model_billing_snapshot'->>'billing_unit')`,
		`COALESCE(p.pricing_rule,to_jsonb(j)->'model_billing_snapshot'->'pricing_rule')`, source+`,j.reserved_points::text`)
	job, err := (repository{tx: billingReadTx{tx, settlementRequirements}}).lockPostpayJob(t.Context(), PostpaySettlementRequest{UserID: testUser, JobID: testJob, CallID: testCall})
	if err != nil || job.billingUnit != "second" || job.priceSource.PriceMultiplier != "2" || len(tx.steps) != 0 {
		t.Fatalf("settlement = %+v, %v (unused steps %d)", job, err, len(tx.steps))
	}
}

func TestDispatchExpiryUsesOneHourPlatformWindow(t *testing.T) {
	want := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	tx := &storeTx{t: t, steps: []storeStep{{
		sql: "clock_timestamp() + interval '1 hour'",
		row: storeRow{values: []any{want}},
	}}}

	got, err := (repository{tx: tx}).dispatchExpiry(context.Background())
	if err != nil || !got.Equal(want) {
		t.Fatalf("dispatch expiry = %v, %v; want %v", got, err, want)
	}
	if len(tx.steps) != 0 {
		t.Fatalf("unused query steps: %d", len(tx.steps))
	}
}

func TestRecordObservationPersistsMetadataWithoutMediaBytes(t *testing.T) {
	metadata := json.RawMessage(`{"Reference":"aicost-video:task_1","RequestedSeconds":5}`)
	const sql = deliveryDeadlineElapsedSQL
	tx := &storeTx{t: t, steps: []storeStep{{
		sql: sql,
		exec: func(args []any) (pgconn.CommandTag, error) {
			if len(args) != 2 || args[0] != testCall || string(args[1].([]byte)) != string(metadata) {
				t.Fatalf("unexpected observation arguments: %#v", args)
			}
			return pgconn.NewCommandTag("UPDATE 1"), nil
		},
	}, {sql: "UPDATE public.upstream_calls c SET status='succeeded'", exec: func(args []any) (pgconn.CommandTag, error) {
		if len(args) != 1 || args[0] != testCall {
			t.Fatalf("unexpected call completion arguments: %v", args)
		}
		return pgconn.NewCommandTag("UPDATE 0"), nil
	}}}}
	if err := (repository{tx: tx}).recordObservation(context.Background(), dispatchRecord{CallID: testCall}, metadata); err != nil {
		t.Fatal(err)
	}
	if len(tx.steps) != 0 {
		t.Fatalf("unused query steps: %d", len(tx.steps))
	}
}

func TestRequestedVideoSecondsUsesValidatedNumericParameter(t *testing.T) {
	for raw, want := range map[string]uint64{
		`{"count":5}`:    5,
		`{"duration":8}`: 8,
		`{"seconds":3}`:  3,
	} {
		got, ok := requestedVideoSeconds(json.RawMessage(raw))
		if !ok || got != want {
			t.Errorf("requestedVideoSeconds(%s) = %d, %t; want %d, true", raw, got, ok, want)
		}
	}
	for _, raw := range []string{`{}`, `{"count":"5"}`, `{"count":0}`, `[]`, `null`} {
		if _, ok := requestedVideoSeconds(json.RawMessage(raw)); ok {
			t.Errorf("requestedVideoSeconds(%s) unexpectedly succeeded", raw)
		}
	}
}
