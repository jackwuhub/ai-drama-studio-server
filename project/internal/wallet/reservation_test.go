package wallet

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	testUser  = "00000000-0000-4000-8000-000000000001"
	testKey   = "00000000-0000-4000-8000-000000000002"
	testID    = "00000000-0000-4000-8000-000000000003"
	testModel = "00000000-0000-4000-8000-000000000004"
)

type fakeRow struct {
	values []any
	err    error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != len(r.values) {
		return fmt.Errorf("scan count %d != %d", len(dest), len(r.values))
	}
	for i, value := range r.values {
		p, ok := dest[i].(*string)
		if ok {
			*p = value.(string)
			continue
		}
		q, ok := dest[i].(**string)
		if !ok {
			return fmt.Errorf("unknown scan type %T", dest[i])
		}
		if value == nil {
			*q = nil
		} else {
			v := value.(string)
			*q = &v
		}
	}
	return nil
}

type fakeReservationTx struct {
	pgx.Tx
	available, reserved                         string
	status, key, amount, settlementKey, charged string
	ledger                                      []string
	queries                                     []string
	sequence                                    []string
	failSQL                                     string
	failErr                                     error
}

func (f *fakeReservationTx) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	f.queries = append(f.queries, sql)
	if strings.Contains(sql, "FROM public.wallets") {
		f.sequence = append(f.sequence, "wallet_lock")
	} else if strings.Contains(sql, "FROM public.wallet_reservations") {
		f.sequence = append(f.sequence, "reservation_lock")
	}
	if f.failSQL != "" && strings.Contains(sql, f.failSQL) {
		return fakeRow{err: f.failErr}
	}
	switch {
	case strings.Contains(sql, "FROM public.wallets"):
		return fakeRow{values: []any{f.available, f.reserved}}
	case strings.Contains(sql, "FROM public.wallet_reservations"):
		if f.status == "" {
			return fakeRow{err: pgx.ErrNoRows}
		}
		if strings.Contains(sql, "settled_amount::text") {
			var charged any
			if f.status == "settled" {
				charged = f.charged
			}
			return fakeRow{values: []any{testUser, f.key, f.amount, f.status, f.settlementKey, charged}}
		}
		return fakeRow{values: []any{testUser, f.key, "", f.amount, f.status}}
	}
	return fakeRow{err: fmt.Errorf("unexpected query %q", sql)}
}

func (f *fakeReservationTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	f.queries = append(f.queries, sql)
	if f.failSQL != "" && strings.Contains(sql, f.failSQL) {
		return pgconn.CommandTag{}, f.failErr
	}
	switch {
	case strings.Contains(sql, "INSERT INTO public.wallets"):
	case strings.Contains(sql, "INSERT INTO public.wallet_reservations"):
		f.sequence = append(f.sequence, "reservation_insert")
		f.status, f.key, f.amount = "reserved", args[2].(string), args[4].(string)
	case strings.Contains(sql, "UPDATE public.wallet_reservations"):
		f.sequence = append(f.sequence, "reservation_update")
		f.settlementKey = args[1].(string)
		if strings.Contains(sql, "status='settled'") {
			f.status, f.charged = "settled", args[2].(string)
		} else {
			f.status = "released"
		}
	case strings.Contains(sql, "UPDATE public.wallets"):
		f.sequence = append(f.sequence, "wallet_update")
		f.available, f.reserved = args[1].(string), args[2].(string)
	case strings.Contains(sql, "INSERT INTO public.wallet_ledger"):
		f.sequence = append(f.sequence, "ledger_insert")
		f.ledger = append(f.ledger, args[2].(string)+":"+args[4].(string)+":"+args[5].(string))
	default:
		return pgconn.CommandTag{}, fmt.Errorf("unexpected exec %q", sql)
	}
	return pgconn.NewCommandTag("INSERT 0 1"), nil
}

func TestReservationStateMachineAndKeyAccounting(t *testing.T) {
	for _, release := range []bool{false, true} {
		tx := &fakeReservationTx{available: "3.000000", reserved: "0.000000"}
		calls := []string{}
		key := KeyAccounting{
			Reserve: func(_ context.Context, _ pgx.Tx, _, _, _ string, amount Amount) error {
				tx.sequence = append(tx.sequence, "key_reserve")
				calls = append(calls, "reserve:"+amount.String())
				return nil
			},
			Settle: func(_ context.Context, _ pgx.Tx, _, _ string, original, charged Amount) error {
				tx.sequence = append(tx.sequence, "key_settle")
				calls = append(calls, "settle:"+original.String()+":"+charged.String())
				return nil
			},
			Release: func(_ context.Context, _ pgx.Tx, _, _ string, original Amount) error {
				tx.sequence = append(tx.sequence, "key_release")
				calls = append(calls, "release:"+original.String())
				return nil
			},
		}
		svc := ReservationService{Key: key}
		in := ReserveInput{ID: testID, UserID: testUser, KeyID: testKey, OfferingID: testModel, Points: "1.000001"}
		r, err := svc.ReserveTx(t.Context(), tx, in)
		if err != nil || r.Replayed || r.AvailableAfter != "1.999999" || r.ReservedAfter != "1.000001" {
			t.Fatalf("reserve %+v: %v", r, err)
		}
		wantSequence := []string{"wallet_lock", "reservation_lock", "key_reserve", "reservation_insert", "wallet_update", "ledger_insert"}
		if fmt.Sprint(tx.sequence) != fmt.Sprint(wantSequence) {
			t.Fatalf("reserve order %v, want %v", tx.sequence, wantSequence)
		}
		r, err = svc.ReserveTx(t.Context(), tx, in)
		if err != nil || !r.Replayed || len(calls) != 1 || len(tx.ledger) != 1 {
			t.Fatalf("reserve replay %+v, calls %v, ledger %v: %v", r, calls, tx.ledger, err)
		}
		if release {
			r, err = svc.ReleaseTx(t.Context(), tx, testID, testUser, "outcome-1")
			if err != nil || r.AvailableAfter != "3.000000" || r.ReservedAfter != "0.000000" || calls[1] != "release:1.000001" || tx.ledger[1] != "generation_release:1.000001:-1.000001" {
				t.Fatalf("release %+v calls %v ledger %v: %v", r, calls, tx.ledger, err)
			}
			r, err = svc.ReleaseTx(t.Context(), tx, testID, testUser, "outcome-1")
		} else {
			r, err = svc.SettleTx(t.Context(), tx, SettleInput{ID: testID, UserID: testUser, SettlementKey: "usage-1", TrustedCalculatedPoints: "0.00000099"})
			if err != nil || r.Charged != "0.000000" || r.AvailableAfter != "3.000000" || calls[1] != "settle:1.000001:0.000000" {
				t.Fatalf("settle %+v calls %v: %v", r, calls, err)
			}
			r, err = svc.SettleTx(t.Context(), tx, SettleInput{ID: testID, UserID: testUser, SettlementKey: "usage-1", TrustedCalculatedPoints: "0.00000099"})
		}
		if err != nil || !r.Replayed || len(calls) != 2 || len(tx.ledger) != 2 {
			t.Fatalf("final replay %+v calls %v ledger %v: %v", r, calls, tx.ledger, err)
		}
		if _, err := svc.ReleaseTx(t.Context(), tx, testID, testUser, "different"); !errors.Is(err, ErrReservationState) {
			t.Fatalf("opposite terminal transition allowed: %v", err)
		}
		if _, err := svc.ReserveTx(t.Context(), tx, in); !errors.Is(err, ErrReservationState) {
			t.Fatalf("finalized reservation re-reserved: %v", err)
		}
	}
}

func TestReservationValidationAndInsufficient(t *testing.T) {
	svc := ReservationService{}
	tx := &fakeReservationTx{available: "0.000000", reserved: "0.000000"}
	for _, points := range []string{"-0.000001", "0.0000001", "1e2"} {
		if _, err := svc.ReserveTx(t.Context(), tx, ReserveInput{ID: testID, UserID: testUser, Points: points}); !errors.Is(err, ErrInput) {
			t.Fatalf("accepted %s: %v", points, err)
		}
	}
	if _, err := svc.ReserveTx(t.Context(), tx, ReserveInput{ID: testID, UserID: testUser, OfferingID: testModel, Points: "0.000001"}); !errors.Is(err, ErrInsufficientPoints) {
		t.Fatalf("insufficient balance: %v", err)
	}
	if _, err := svc.ReserveTx(t.Context(), tx, ReserveInput{ID: testID, UserID: testUser, OfferingID: testModel, Points: "0"}); !errors.Is(err, ErrInsufficientPoints) {
		t.Fatalf("nonpositive balance admitted a new zero-cost reservation: %v", err)
	}
	if err := HoldPostpayTx(t.Context(), tx, testUser, testID, Amount{}); !errors.Is(err, ErrInsufficientPoints) {
		t.Fatalf("nonpositive balance admitted a new zero-cost hold: %v", err)
	}
	if _, err := svc.SettleTx(t.Context(), tx, SettleInput{ID: testID, UserID: testUser, SettlementKey: "x", TrustedCalculatedPoints: "-0.000001"}); !errors.Is(err, ErrInput) {
		t.Fatalf("negative charge: %v", err)
	}
}

func TestSettlementExactChargeAndConflictingReplay(t *testing.T) {
	tx := &fakeReservationTx{available: "4.000000", reserved: "0.000000"}
	svc := ReservationService{}
	_, err := svc.ReserveTx(t.Context(), tx, ReserveInput{ID: testID, UserID: testUser, OfferingID: testModel, Points: "1.999999"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.SettleTx(t.Context(), tx, SettleInput{ID: testID, UserID: testUser, SettlementKey: "trusted-usage", TrustedCalculatedPoints: "1.123456999"})
	if err != nil || got.Charged != "1.123456" || got.AvailableAfter != "2.876544" || got.ReservedAfter != "0.000000" || tx.ledger[1] != "generation_charge:0.876543:-1.999999" {
		t.Fatalf("settlement %+v, ledger %v: %v", got, tx.ledger, err)
	}
	if _, err := svc.SettleTx(t.Context(), tx, SettleInput{ID: testID, UserID: testUser, SettlementKey: "trusted-usage", TrustedCalculatedPoints: "1.123457"}); !errors.Is(err, ErrReservationState) {
		t.Fatalf("different charge replay: %v", err)
	}
}

func TestStrictHeldPostpayNeverCreatesMoreDebt(t *testing.T) {
	for _, tc := range []struct {
		name, balance, charge, wantBalance string
		wantErr                            error
	}{
		{"exact hold with existing debt", "-1.000000", "2.000000", "-1.000000", nil},
		{"covered shortfall", "0.000001", "2.000001", "0.000000", nil},
		{"uncovered shortfall", "0.000000", "2.000001", "0.000000", ErrInsufficientPoints},
		{"unused hold returned", "-1.000000", "1.500000", "-0.500000", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hold, _ := ParseAmount("2.000000")
			charge, _ := ParseAmount(tc.charge)
			tx := &fakeReservationTx{available: tc.balance, reserved: hold.String()}
			var keyCalls int
			err := SettleHeldPostpayStrictTx(t.Context(), tx, testUser, testID, hold, charge, func() error {
				keyCalls++
				return nil
			})
			if !errors.Is(err, tc.wantErr) || tx.available != tc.wantBalance {
				t.Fatalf("available=%s err=%v", tx.available, err)
			}
			if tc.wantErr == nil && (tx.reserved != "0.000000" || len(tx.ledger) != 1 || keyCalls != 1) ||
				tc.wantErr != nil && (tx.reserved != hold.String() || len(tx.ledger) != 0 || keyCalls != 0) {
				t.Fatalf("reserved=%s ledger=%v key charges=%d", tx.reserved, tx.ledger, keyCalls)
			}
		})
	}
}

func TestSettlementAboveReserveDoesNotPost(t *testing.T) {
	tx := &fakeReservationTx{available: "1.000000", reserved: "1.000000", amount: "1.000000", status: "reserved"}
	svc := ReservationService{}
	if _, err := svc.SettleTx(t.Context(), tx, SettleInput{ID: testID, UserID: testUser, SettlementKey: "trusted-usage", TrustedCalculatedPoints: "1.000001"}); !errors.Is(err, ErrReservationState) {
		t.Fatalf("above reserve: %v", err)
	}
	if len(tx.ledger) != 0 || tx.status != "reserved" {
		t.Fatal("over-limit charge posted")
	}
}

func TestReservationRejectsNilAndTypedNilTransactions(t *testing.T) {
	var typedNil *fakeReservationTx
	svc := ReservationService{}
	in := ReserveInput{ID: testID, UserID: testUser, OfferingID: testModel, Points: "1"}
	for _, tx := range []pgx.Tx{nil, typedNil} {
		if _, err := svc.ReserveTx(t.Context(), tx, in); !errors.Is(err, ErrInput) {
			t.Fatalf("ReserveTx accepted nil transaction: %v", err)
		}
		if _, err := svc.SettleTx(t.Context(), tx, SettleInput{ID: testID, UserID: testUser, SettlementKey: "x", TrustedCalculatedPoints: "0"}); !errors.Is(err, ErrInput) {
			t.Fatalf("SettleTx accepted nil transaction: %v", err)
		}
		if _, err := svc.ReleaseTx(t.Context(), tx, testID, testUser, "x"); !errors.Is(err, ErrInput) {
			t.Fatalf("ReleaseTx accepted nil transaction: %v", err)
		}
	}
}

func TestReservationTxHelpersNeverOwnTransactionBoundary(t *testing.T) {
	tx := &fakeReservationTx{available: "5", reserved: "0"}
	in := ReserveInput{ID: testID, UserID: testUser, OfferingID: testModel, Points: "1"}
	if _, err := (ReservationService{}).ReserveTx(t.Context(), tx, in); err != nil {
		t.Fatal(err)
	}
	for _, operation := range tx.sequence {
		if operation == "commit" || operation == "rollback" {
			t.Fatalf("reservation helper took transaction ownership: %v", tx.sequence)
		}
	}
}

func TestReservationRepositoryFailurePassThrough(t *testing.T) {
	want := errors.New("database failure")
	t.Run("wallet lock", func(t *testing.T) {
		tx := &fakeReservationTx{failSQL: "FROM public.wallets", failErr: want}
		_, err := (ReservationService{}).ReserveTx(t.Context(), tx, ReserveInput{ID: testID, UserID: testUser, OfferingID: testModel, Points: "1"})
		if err != want {
			t.Fatalf("error %v, want original %v", err, want)
		}
	})
	t.Run("reservation insert", func(t *testing.T) {
		tx := &fakeReservationTx{available: "2", reserved: "0", failSQL: "INSERT INTO public.wallet_reservations", failErr: want}
		_, err := (ReservationService{}).ReserveTx(t.Context(), tx, ReserveInput{ID: testID, UserID: testUser, OfferingID: testModel, Points: "1"})
		if err != want {
			t.Fatalf("error %v, want original %v", err, want)
		}
	})
}
