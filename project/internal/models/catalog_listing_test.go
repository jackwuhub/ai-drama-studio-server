package models

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type listingStep struct {
	query string
	row   pgx.Row
	err   error
}

type listingTestTx struct {
	pgx.Tx
	t           *testing.T
	steps       []listingStep
	child       *listingTestTx
	ended       string
	rollbackErr error
}

func (tx *listingTestTx) take(query string) listingStep {
	tx.t.Helper()
	if len(tx.steps) == 0 || !strings.Contains(query, tx.steps[0].query) {
		tx.t.Fatalf("unexpected query %q; expecting %v", query, tx.steps)
	}
	step := tx.steps[0]
	tx.steps = tx.steps[1:]
	return step
}

func (tx *listingTestTx) QueryRow(_ context.Context, query string, _ ...any) pgx.Row {
	return tx.take(query).row
}

func (tx *listingTestTx) Exec(_ context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	if strings.HasPrefix(query, "UPDATE public.model_offerings") && !reflect.DeepEqual(args, []any{"offering", "operator"}) {
		tx.t.Fatalf("unexpected listing write args %v", args)
	}
	return pgconn.NewCommandTag("UPDATE 1"), tx.take(query).err
}

func (tx *listingTestTx) Begin(context.Context) (pgx.Tx, error) {
	if tx.child == nil {
		tx.t.Fatal("unexpected activation attempt")
	}
	return tx.child, nil
}

func (tx *listingTestTx) Rollback(context.Context) error {
	if tx.ended == "" {
		tx.ended = "rollback"
	}
	return tx.rollbackErr
}

func (tx *listingTestTx) Commit(context.Context) error {
	tx.ended = "commit"
	return nil
}

func TestExplicitOperatorListing(t *testing.T) {
	now := time.Now()
	row := func(query string, values ...any) listingStep {
		return listingStep{query: query, row: reviewTestRow{values: values}}
	}
	offering := func(status string, listed bool) listingStep {
		return row("listed_at IS NOT NULL FROM public.model_offerings", status, "public-model", "image_generation", listed)
	}
	price := func(unit, rule string) listingStep {
		return row("retired_at IS NULL AND effective_at<=clock_timestamp() FOR SHARE", unit, []byte(rule))
	}
	valid := price("request", `{"unit":"request","per_request":"1"}`)
	missing := listingStep{query: valid.query, row: reviewTestRow{err: pgx.ErrNoRows}}
	noTest := []listingStep{
		row("public.quote_usage_evidence", true),
		row("clock_timestamp()", now),
		{query: "FOR SHARE OF s,c,t,p", row: reviewTestRow{err: pgx.ErrNoRows}},
	}
	badActivation := []listingStep{
		row("public.quote_usage_evidence", true), row("clock_timestamp()", now),
		row("FOR SHARE OF s,c,t,p", "snapshot", "scope", "model", "Model", "", "public-model", "image_generation", "image_generation",
			[]byte(`{}`), []byte(`{}`), draftImageStoredConstraints(draftImageReviewCapability("test-group", 500000)),
			"request", []byte(`{"unit":"request","per_request":"1"}`), "capability", "test", "price", "Tested", []byte(`{}`), "reference", "snapshot", "", true),
		{query: "INSERT INTO public.model_publication_reviews"},
		{query: "status='published', listed_at=NULL", err: &pgconn.PgError{Code: "P0001", Routine: "exec_stmt_raise", Message: "model publication requires matching approved review and current evidence"}},
	}
	for _, tc := range []struct {
		name          string
		disable       bool
		outer, review []listingStep
		want          error
		rollbackErr   error
	}{
		{name: "cannot list before a real test", outer: []listingStep{offering("draft", false), valid}, review: noTest, want: ErrOfferingUnavailable},
		{name: "legacy listing cannot bypass activation", outer: []listingStep{offering("draft", true), valid}, review: noTest, want: ErrOfferingUnavailable},
		{name: "approval rolled back when SQL gate rejects activation", outer: []listingStep{offering("draft", false), valid}, review: badActivation, want: ErrOfferingUnavailable},
		{name: "rollback failure never falls back to a listing", outer: []listingStep{offering("draft", false), valid}, review: badActivation, want: ErrCatalogStorage, rollbackErr: ErrCatalogStorage},
		{name: "missing or retired price", outer: []listingStep{offering("draft", false), missing}, want: ErrOfferingUnavailable},
		{name: "invalid saved rule", outer: []listingStep{offering("draft", false), price("request", `{"unit":"request"}`)}, want: ErrOfferingUnavailable},
		{name: "billing unit conflicts", outer: []listingStep{offering("draft", false), price("image", `{"unit":"request","per_request":"1"}`)}, want: ErrOfferingUnavailable},
		{name: "retired offering", outer: []listingStep{offering("retired", false)}, want: ErrOfferingUnavailable},
		{name: "unlisting removes listing only", disable: true, outer: []listingStep{offering("draft", true), {query: "status='unpublished', listed_at=NULL"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := &listingTestTx{t: t, steps: tc.outer}
			if tc.review != nil {
				tx.child = &listingTestTx{t: t, steps: tc.review, rollbackErr: tc.rollbackErr}
			}
			if err := setOfferingEnabledTx(context.Background(), tx, "operator", "offering", !tc.disable); !errors.Is(err, tc.want) {
				t.Fatalf("listing error %v; want %v", err, tc.want)
			}
			if len(tx.steps) != 0 || tx.child != nil && (len(tx.child.steps) != 0 || tx.child.ended != "rollback") {
				t.Fatal("incomplete listing or failed activation was not rolled back")
			}
		})
	}
}
