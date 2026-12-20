package jobs

import (
	"errors"
	"strings"
	"testing"

	"ai-drama-studio-server/internal/auth"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestCloseGenerationPreservesChargesAndProviderEvidence(t *testing.T) {
	tx := &refundTestTx{t: t, steps: []refundStep{
		{sql: "FOR NO KEY UPDATE OF u", args: []any{refundJobID}, row: mockReadRow{owner}},
		{sql: "FOR UPDATE", args: []any{refundJobID, owner}, row: mockReadRow{"submit_unknown", "UPSTREAM_RESPONSE_INCOMPLETE"}},
		{sql: "ORDER BY sequence_no FOR UPDATE", args: []any{refundJobID}},
		{sql: closeGenerationSQL, args: []any{refundJobID}, row: mockReadRow{refundJobID}},
		{sql: "'generation.closed'", args: []any{"operator", refundActor, refundJobID, "关单原因", "UPSTREAM_RESPONSE_INCOMPLETE"}, tag: "INSERT 0 1"},
	}}
	want := CloseResult{ID: refundJobID, Status: "expired", StatusReason: "operator_closed"}
	if got, err := closeGeneration(t.Context(), tx, refundJobID, "关单原因", "operator", refundActor); err != nil || got != want || len(tx.steps) != 0 {
		t.Fatalf("close = %+v, %v; remaining statements=%d", got, err, len(tx.steps))
	}
}

func TestCloseGenerationRechecksStateAndReplaysWithoutWrite(t *testing.T) {
	for _, tc := range []struct {
		status, code string
		want         error
	}{
		{"expired", "OPERATOR_CLOSED", nil},
		{"expired", "SUBMIT_TIMEOUT_UNCONFIRMED", ErrNotClosable},
		{"running", "", ErrNotClosable},
		{"succeeded", "", ErrNotClosable},
		{"settlement_pending", "", ErrNotClosable},
		{"submit_unknown", "", ErrNotClosable}, // changed evidence, reservation, or billing
	} {
		t.Run(tc.status+tc.code, func(t *testing.T) {
			steps := []refundStep{
				{sql: "FOR NO KEY UPDATE OF u", args: []any{refundJobID}, row: mockReadRow{owner}},
				{sql: "FOR UPDATE", args: []any{refundJobID, owner}, row: mockReadRow{tc.status, tc.code}},
			}
			if tc.status == "submit_unknown" {
				steps = append(steps, refundStep{sql: "ORDER BY sequence_no FOR UPDATE", args: []any{refundJobID}},
					refundStep{sql: closeGenerationSQL, args: []any{refundJobID}, row: mockErrorRow{pgx.ErrNoRows}})
			}
			tx := &refundTestTx{t: t, steps: steps}
			got, err := closeGeneration(t.Context(), tx, refundJobID, "不同原因", "operator", refundActor)
			if !errors.Is(err, tc.want) || got.Replayed != (tc.want == nil) || len(tx.steps) != 0 {
				t.Fatalf("close = %+v, %v; remaining statements=%d", got, err, len(tx.steps))
			}
		})
	}
}

func TestCloseValidatesBeforeWrite(t *testing.T) {
	s := New(&pgxpool.Pool{})
	op := auth.Principal{Domain: auth.Operator, ID: refundActor}
	for _, reason := range []string{"　", strings.Repeat("关", 257), "关\x00"} {
		if _, err := s.Close(t.Context(), op, refundJobID, reason); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	if _, err := s.Close(t.Context(), auth.Principal{Domain: auth.User, ID: owner}, refundJobID, "原因"); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatal(err)
	}
	if _, err := s.CloseReviewedBatch(t.Context(), []string{refundJobID, refundJobID}, "原因"); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}
