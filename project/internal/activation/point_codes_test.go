package activation

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"ai-drama-studio-server/internal/adminview"
	"ai-drama-studio-server/internal/testdb"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Requires a disposable migrated database. Ledger entries are immutable, so the
// test deliberately leaves its uniquely identified records in that database.
func TestPostgresPointCodes(t *testing.T) {
	url := os.Getenv("ACTIVATION_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("ACTIVATION_TEST_DATABASE_URL not configured")
	}
	if err := testdb.Validate(url); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err = testdb.VerifyConnected(ctx, pool); err != nil {
		t.Fatal(err)
	}
	op, _ := newID()
	user, _ := newID()
	if _, err = pool.Exec(ctx, `INSERT INTO public.operators(id,account,account_normalized,password_hash) VALUES($1,$2,$2,'test-only')`, op, "pointop_"+op[:8]); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO public.users(id,account,account_normalized,password_hash) VALUES($1,$2,$2,'test-only')`, user, "pointuser_"+user[:8]); err != nil {
		t.Fatal(err)
	}
	s, err := NewWithSecret(pool, base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32)))
	if err != nil {
		t.Fatal(err)
	}
	codes, err := s.CreatePointCodes(ctx, op, "12.345678", SevenDays, 3, "point-batch")
	if err != nil || len(codes) != 3 {
		t.Fatalf("create: %v", err)
	}
	if _, err = s.CreatePointCodes(ctx, op, "12.345678", SevenDays, 3, "point-batch"); !errors.Is(err, ErrAlreadyCommitted) {
		t.Fatalf("retry: %v", err)
	}
	if _, err = s.CreatePointCodes(ctx, op, "12.345678", SevenDays, 4, "point-batch"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("conflict: %v", err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, e := s.RedeemPoints(ctx, user, codes[0].Code); results <- e }()
	}
	wg.Wait()
	close(results)
	successes := 0
	for e := range results {
		if e == nil {
			successes++
		} else if !errors.Is(e, ErrUnavailable) {
			t.Fatal(e)
		}
	}
	if successes != 1 {
		t.Fatalf("successful redemptions: %d", successes)
	}
	if full, e := s.OperatorPointCode(ctx, op, codes[0].ID); e != nil || full != codes[0].Code {
		t.Fatalf("source code lookup: %v", e)
	}
	if _, err = s.RedeemPoints(ctx, user, codes[1].Code); err != nil {
		t.Fatal(err)
	}
	var balance string
	if err = pool.QueryRow(ctx, `SELECT available_points::text FROM public.wallets WHERE user_id=$1`, user).Scan(&balance); err != nil || balance != "24.691356" {
		t.Fatalf("balance %s: %v", balance, err)
	}
	var count int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM public.recharges WHERE user_id=$1 AND source='point_code_recharge'`, user).Scan(&count); err != nil || count != 2 {
		t.Fatalf("recharges %d: %v", count, err)
	}
	history, err := wallet.NewService(pool).RechargeHistory(ctx, user, "", 20)
	if err != nil || len(history.Items) != 2 || history.Items[0].Source != "point_code" {
		t.Fatalf("history: %+v %v", history, err)
	}
	views := adminview.New(pool)
	page, err := views.Recharges(ctx, adminview.RechargeFilter{Source: "point_code"}, "", 20)
	if err != nil || len(page.Items) < 2 {
		t.Fatalf("admin recharge: %+v %v", page, err)
	}
	summary, err := views.RechargeSummary(ctx, adminview.RechargeSummaryFilter{Source: "point_code"})
	if err != nil || summary.PaidAmount != "0.00" {
		t.Fatalf("summary: %+v %v", summary, err)
	}
	if _, err = pool.Exec(ctx, `UPDATE public.point_redemption_codes SET created_at=clock_timestamp()-interval '2 days',expires_at=clock_timestamp()-interval '1 day' WHERE id=$1`, codes[2].ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.RedeemPoints(ctx, user, codes[2].Code); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expired: %v", err)
	}
	for _, status := range []string{"all", "unused", "redeemed"} {
		data, e := s.ExportPointCodes(ctx, op, status)
		if e != nil || len(data) == 0 {
			t.Fatalf("export %s: %v", status, e)
		}
	}
	batch, err := s.CreateBatch(ctx, op, OneDay, 2, "activation-batch")
	if err != nil || len(batch) != 2 {
		t.Fatalf("activation batch: %v", err)
	}
	if _, err = s.Redeem(ctx, user, batch[0].Plaintext); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"all", "unused", "redeemed"} {
		data, e := s.ExportOperatorCodesFiltered(ctx, op, status)
		if e != nil || len(data) == 0 {
			t.Fatalf("activation export %s: %v", status, e)
		}
	}
}
