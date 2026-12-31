package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"testing"
	"time"

	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRefundPointsRoundsCumulativeMicropointsUp(t *testing.T) {
	first, err := refundPoints(1, 3, 1, wallet.Amount{})
	if err != nil || first.String() != "0.333334" {
		t.Fatalf("first hold = %s, %v", first.String(), err)
	}
	second, err := refundPoints(1, 3, 2, first)
	if err != nil || second.String() != "0.333333" {
		t.Fatalf("second hold = %s, %v", second.String(), err)
	}
	// First refund failed. Keep the second reservation unchanged; the next
	// hold makes the cumulative cash/points liability match again.
	replacement, err := refundPoints(1, 3, 2, second)
	if err != nil || replacement.String() != "0.333334" {
		t.Fatalf("replacement = %s, %v", replacement.String(), err)
	}
	large, err := refundPoints(maxPoints, maxFen, maxFen, wallet.Amount{})
	if err != nil || large.String() != "99999999999999.000000" {
		t.Fatalf("large hold = %s, %v", large.String(), err)
	}
}

func TestStoragePostgres(t *testing.T) {
	dsn := os.Getenv("PAYMENTS_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set PAYMENTS_TEST_DATABASE_URL to a private, migrated Unix-socket PostgreSQL database")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	// The opt-in integration suite must never target the network or an ordinary
	// database. It accepts only a disposable, user-owned temporary Unix socket.
	socketPattern := regexp.MustCompile(`^drama-paystore\.[A-Za-z0-9]+$`)
	if !socketPattern.MatchString(filepath.Base(cfg.ConnConfig.Host)) ||
		(filepath.Dir(cfg.ConnConfig.Host) != "/tmp" && filepath.Dir(cfg.ConnConfig.Host) != os.TempDir()) ||
		cfg.ConnConfig.Database != "payment_storage" || len(cfg.ConnConfig.Fallbacks) != 0 {
		t.Fatal("payments integration test requires a private drama-paystore.* Unix socket and payment_storage database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	expect := func(err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Fatalf("error = %v, want %v", err, want)
		}
	}
	var owner, other, op string
	must(pool.QueryRow(ctx, `WITH ids AS (SELECT gen_random_uuid() AS id FROM generate_series(1,2)),
	users AS (INSERT INTO public.users(id,account,account_normalized,password_hash) SELECT id,replace(id::text,'-',''),replace(id::text,'-',''),'test' FROM ids RETURNING id),
	operator_id AS (SELECT gen_random_uuid() AS id),
	operator AS (INSERT INTO public.operators(id,account,account_normalized,password_hash) SELECT id,replace(id::text,'-',''),replace(id::text,'-',''),'test' FROM operator_id RETURNING id)
	SELECT min(users.id::text),max(users.id::text),(SELECT id::text FROM operator) FROM users`).Scan(&owner, &other, &op))
	r := New(pool)
	in := PackageInput{Name: "  package A  ", Points: 1, BasePriceFen: 2, MarkupBps: 2500, Enabled: true}
	p, err := r.SavePackage(ctx, "", in)
	must(err)
	if p.PriceFen != 3 || p.Name != "package A" {
		t.Fatalf("package = %+v", p)
	}
	q, err := r.SavePackage(ctx, "", PackageInput{Name: "package B", Points: 1, BasePriceFen: 3, Enabled: true})
	must(err)
	type result struct {
		order Order
		err   error
	}
	results := make(chan result, 6)
	var wg sync.WaitGroup
	for _, key := range []string{"try-1", "try-2", "try-3", "try-4", "try-5", "try-6"} {
		wg.Go(func() { o, err := r.CreateOrder(ctx, owner, p.ID, key); results <- result{o, err} })
	}
	wg.Wait()
	close(results)
	var o Order
	var created int
	for result := range results {
		must(result.err)
		if result.order.Created {
			created++
		}
		if o.ID != "" && o.ID != result.order.ID {
			t.Fatalf("multiple pending order IDs: %s, %s", o.ID, result.order.ID)
		}
		o = result.order
	}
	if created != 1 || o.ExpiresAt.Sub(o.CreatedAt) != 15*time.Minute {
		t.Fatalf("created=%d order=%+v", created, o)
	}
	_, err = r.CreateOrder(ctx, owner, q.ID, "try-2")
	expect(err, ErrConflict)
	_, err = r.GetOrder(ctx, other, o.ID)
	expect(err, ErrNotFound)
	_, err = r.AttachCodeURL(ctx, other, o.ID, "weixin://wxpay/bizpayurl?pr=other")
	expect(err, ErrNotFound)
	attached, err := r.AttachCodeURL(ctx, owner, o.ID, "weixin://wxpay/bizpayurl?pr=one")
	must(err)
	if attached.CodeURL == "" {
		t.Fatal("missing native code URL")
	}
	_, err = pool.Exec(ctx, `UPDATE public.payment_orders SET next_check_at=clock_timestamp() WHERE id=$1`, o.ID)
	must(err)
	claimedOrders, err := r.ClaimOrders(ctx, 20)
	must(err)
	if len(claimedOrders) != 1 || claimedOrders[0].ID != o.ID {
		t.Fatalf("claimed orders = %+v", claimedOrders)
	}
	claimedOrders, err = r.ClaimOrders(ctx, 20)
	must(err)
	if len(claimedOrders) != 0 {
		t.Fatalf("lease not advanced: %+v", claimedOrders)
	}

	in.Name, in.Points = "changed", 2
	_, err = r.SavePackage(ctx, p.ID, in)
	must(err)
	pay := VerifiedPayment{MerchantOrderNo: o.MerchantOrderNo, TransactionID: "transaction-" + o.MerchantOrderNo, Currency: "CNY", AmountFen: 3, PaidAt: o.CreatedAt}
	badPayment := pay
	badPayment.AmountFen = 2
	_, err = r.ApplyPayment(ctx, badPayment)
	expect(err, ErrConflict)
	badPayment = pay
	badPayment.PaidAt = o.ExpiresAt.Add(time.Second)
	_, err = r.ApplyPayment(ctx, badPayment)
	expect(err, ErrConflict)
	paid, err := r.ApplyPayment(ctx, pay)
	must(err)
	if !paid.PaidNow || paid.Status != "paid" || paid.Points != 1 || paid.PackageName != "package A" || paid.CodeURL != "" || !paid.CanRefund {
		t.Fatalf("paid order = %+v", paid)
	}
	replayed, err := r.ApplyPayment(ctx, pay)
	must(err)
	if replayed.PaidNow {
		t.Fatal("replayed payment marked as newly paid")
	}
	badPayment = pay
	badPayment.TransactionID = "different"
	_, err = r.ApplyPayment(ctx, badPayment)
	expect(err, ErrConflict)
	getBalance := func(a, b string) {
		t.Helper()
		var gotA, gotB string
		must(pool.QueryRow(ctx, `SELECT available_points::text,reserved_points::text FROM public.wallets WHERE user_id=$1`, owner).Scan(&gotA, &gotB))
		if gotA != a || gotB != b {
			t.Fatalf("wallet %s/%s, want %s/%s", gotA, gotB, a, b)
		}
	}
	getBalance("1.000000", "0.000000")
	_, err = pool.Exec(ctx, `UPDATE public.wallets SET available_points=0 WHERE user_id=$1`, owner)
	must(err)
	_, err = r.CreateRefund(ctx, o.ID, op, "insufficient", 1)
	expect(err, ErrInsufficientPoints)
	_, err = pool.Exec(ctx, `UPDATE public.wallets SET available_points=1 WHERE user_id=$1`, owner)
	must(err)
	f1, err := r.CreateRefund(ctx, o.ID, op, "refund-first", 1)
	must(err)
	f2, err := r.CreateRefund(ctx, o.ID, op, "refund-second", 1)
	must(err)
	if !f1.Created || !f2.Created || f1.Points != "0.333334" || f2.Points != "0.333333" {
		t.Fatalf("refunds = %+v %+v", f1, f2)
	}
	replay, err := r.CreateRefund(ctx, o.ID, op, "refund-first", 1)
	must(err)
	if replay.Created || replay.ID != f1.ID {
		t.Fatalf("refund replay = %+v", replay)
	}
	_, err = r.CreateRefund(ctx, o.ID, op, "refund-first", 2)
	expect(err, ErrConflict)
	_, err = r.CreateRefund(ctx, o.ID, op, "too-much", 2)
	expect(err, ErrConflict)
	getBalance("0.333333", "0.666667")
	update := func(f Refund, status string) VerifiedRefund {
		return VerifiedRefund{MerchantOrderNo: o.MerchantOrderNo, MerchantRefundNo: f.MerchantRefundNo,
			ProviderRefundID: "wx-" + f.MerchantRefundNo, TransactionID: pay.TransactionID, Currency: "CNY", Status: status, AmountFen: f.AmountFen, TotalFen: o.PriceFen}
	}
	_, err = pool.Exec(ctx, `UPDATE public.payment_refunds SET next_check_at=clock_timestamp() WHERE order_id=$1`, o.ID)
	must(err)
	claimedRefunds, err := r.ClaimRefunds(ctx, 20)
	must(err)
	if len(claimedRefunds) != 2 {
		t.Fatalf("claimed refunds = %+v", claimedRefunds)
	}
	claimedRefunds, err = r.ClaimRefunds(ctx, 20)
	must(err)
	if len(claimedRefunds) != 0 {
		t.Fatalf("refund lease not advanced: %+v", claimedRefunds)
	}
	badRefund := update(f2, "succeeded")
	badRefund.TotalFen = 4
	_, err = r.ApplyRefund(ctx, badRefund)
	expect(err, ErrConflict)
	_, err = r.ApplyRefund(ctx, update(f2, "pending"))
	must(err)
	_, err = r.ApplyRefund(ctx, update(f2, "succeeded"))
	must(err)
	_, err = r.ApplyRefund(ctx, update(f2, "pending"))
	must(err)
	_, err = r.ApplyRefund(ctx, update(f1, "failed"))
	must(err)
	_, err = r.ApplyRefund(ctx, update(f1, "failed"))
	must(err)
	getBalance("0.666667", "0.000000")
	part, err := r.GetAdminOrder(ctx, o.ID)
	must(err)
	if part.Status != "partially_refunded" || part.RefundedFen != 1 || part.RefundableFen != 2 || part.PendingRefundFen != 0 {
		t.Fatalf("partially refunded order = %+v", part)
	}
	f3, err := r.CreateRefund(ctx, o.ID, op, "refund-rest", 2)
	must(err)
	if f3.Points != "0.666667" {
		t.Fatalf("final hold = %+v", f3)
	}
	_, err = r.ApplyRefund(ctx, update(f3, "succeeded"))
	must(err)
	getBalance("0.000000", "0.000000")
	var entries int
	must(pool.QueryRow(ctx, `SELECT COUNT(*) FROM public.wallet_ledger WHERE user_id=$1`, owner).Scan(&entries))
	if entries != 7 {
		t.Fatalf("ledger entries=%d, want 7", entries)
	}
	lower := int64(1)
	orders, err := r.ListAdminOrders(ctx, AdminOrderFilter{OrderNo: pay.TransactionID, Status: "refunded", PointsMin: &lower}, 10, 0)
	must(err)
	if len(orders) != 1 || orders[0].ID != o.ID || orders[0].CanRefund || orders[0].RefundedFen != 3 || len(orders[0].Refunds) != 3 {
		t.Fatalf("filtered orders = %+v", orders)
	}
	userOrders, err := r.ListOrders(ctx, other, 10, 0)
	must(err)
	if len(userOrders) != 0 {
		t.Fatalf("foreign orders returned: %+v", userOrders)
	}
	closed, err := r.CreateOrder(ctx, owner, q.ID, "close-1")
	must(err)
	alias, err := r.CreateOrder(ctx, owner, q.ID, "close-2")
	must(err)
	if alias.ID != closed.ID {
		t.Fatalf("alias order = %+v", alias)
	}
	_, err = r.CloseOrder(ctx, closed.MerchantOrderNo)
	must(err)
	alias, err = r.CreateOrder(ctx, owner, q.ID, "close-2")
	must(err)
	if alias.ID != closed.ID || alias.Status != "closed" || alias.Created {
		t.Fatalf("closed alias = %+v", alias)
	}
	next, err := r.CreateOrder(ctx, owner, q.ID, "close-3")
	must(err)
	if !next.Created || next.ID == closed.ID {
		t.Fatalf("new order not created after close: %+v", next)
	}
	duplicateTxn := pay
	duplicateTxn.MerchantOrderNo, duplicateTxn.PaidAt = next.MerchantOrderNo, next.CreatedAt
	_, err = r.ApplyPayment(ctx, duplicateTxn)
	expect(err, ErrConflict)
	getBalance("0.000000", "0.000000")
	_, err = r.CloseOrder(ctx, next.MerchantOrderNo)
	must(err)
	must(r.DeletePackage(ctx, q.ID))
	must(r.DeletePackage(ctx, q.ID))
	in.Enabled = false
	_, err = r.SavePackage(ctx, p.ID, in)
	must(err)
	for _, enabledOnly := range []bool{false, true} {
		packages, err := r.ListPackages(ctx, enabledOnly)
		must(err)
		foundDisabled := false
		for _, pkg := range packages {
			if pkg.ID == q.ID {
				t.Fatalf("deleted package is visible, enabledOnly=%t", enabledOnly)
			}
			foundDisabled = foundDisabled || pkg.ID == p.ID
		}
		if foundDisabled == enabledOnly {
			t.Fatalf("unexpected visibility for disabled package, enabledOnly=%t", enabledOnly)
		}
	}
	_, err = r.GetPackage(ctx, q.ID)
	expect(err, ErrNotFound)
	in.Enabled = true
	_, err = r.SavePackage(ctx, q.ID, in)
	expect(err, ErrNotFound)
	_, err = r.CreateOrder(ctx, owner, q.ID, "closed-package")
	expect(err, ErrNotFound)
	historical, err := r.GetOrder(ctx, owner, closed.ID)
	must(err)
	if historical.PackageID != q.ID || historical.PackageName != q.Name || historical.PriceFen != q.PriceFen || historical.Status != "closed" {
		t.Fatalf("historical order changed after package deletion: %+v", historical)
	}
	replayAfterDeletion, err := r.CreateOrder(ctx, owner, q.ID, "close-2")
	must(err)
	if replayAfterDeletion.ID != closed.ID || replayAfterDeletion.Created {
		t.Fatalf("historical replay changed after package deletion: %+v", replayAfterDeletion)
	}
}
