package generation

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestDispatchExpiryUsesThreeDayPlatformWindow(t *testing.T) {
	want := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	tx := &storeTx{t: t, steps: []storeStep{{
		sql: "clock_timestamp() + interval '3 days'",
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
	const sql = `UPDATE public.upstream_calls SET observed_result=$2
		WHERE id=$1 AND observed_result IS NULL AND status IN ('accepted','running','unknown')`
	tx := &storeTx{t: t, steps: []storeStep{{
		sql: sql,
		exec: func(args []any) (pgconn.CommandTag, error) {
			if len(args) != 2 || args[0] != testCall || string(args[1].([]byte)) != string(metadata) {
				t.Fatalf("unexpected observation arguments: %#v", args)
			}
			return pgconn.NewCommandTag("UPDATE 1"), nil
		},
	}}}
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
