package models

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

type availabilityRow struct {
	available bool
	err       error
}

func (r availabilityRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*(dest[0].(*bool)) = r.available
	return nil
}

type unavailableReader struct{ row availabilityRow }

func (r unavailableReader) QueryRow(_ context.Context, _ string, _ ...any) pgx.Row { return r.row }
func (r unavailableReader) Query(_ context.Context, _ string, _ ...any) (pgx.Rows, error) {
	panic("legacy or failed schema must not query published offerings")
}

func TestEligibleIDsFailClosedOnLegacySchema(t *testing.T) {
	for _, reader := range []unavailableReader{
		{row: availabilityRow{available: false}},
		{row: availabilityRow{err: errors.New("missing table")}},
	} {
		ids, err := EligibleIDs(context.Background(), reader, []string{"00000000-0000-4000-8000-000000000001"}, time.Now())
		if !errors.Is(err, ErrReviewUnavailable) || len(ids) != 0 {
			t.Fatalf("legacy schema must not authorize anything: ids=%v err=%v", ids, err)
		}
	}
}

func TestEligibleIDsRejectsMissingReaderOrTime(t *testing.T) {
	for _, tc := range []struct {
		reader EligibilityReader
		now    time.Time
	}{
		{reader: nil, now: time.Now()},
		{reader: unavailableReader{}, now: time.Time{}},
	} {
		ids, err := EligibleIDs(context.Background(), tc.reader, nil, tc.now)
		if !errors.Is(err, ErrReviewUnavailable) || len(ids) != 0 {
			t.Fatalf("unverifiable review must fail closed: ids=%v err=%v", ids, err)
		}
	}
}
