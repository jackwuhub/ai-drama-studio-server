package storage

import (
	"context"
	"errors"

	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

const refundCols = `f.id::text,f.order_id::text,f.operator_id::text,COALESCE(f.provider_refund_id,''),COALESCE(o.transaction_id,''),o.price_fen,
f.amount_fen,f.points::text,f.status,f.created_at,f.updated_at`
const refundFrom = ` FROM public.payment_refunds f JOIN public.payment_orders o ON o.id=f.order_id`

func scanRefund(row interface{ Scan(...any) error }) (Refund, error) {
	var f Refund
	err := row.Scan(&f.ID, &f.OrderID, &f.OperatorID, &f.ProviderRefundID, &f.TransactionID, &f.TotalFen,
		&f.AmountFen, &f.Points, &f.Status, &f.CreatedAt, &f.UpdatedAt)
	if err != nil {
		return Refund{}, dbError(err)
	}
	f.MerchantOrderNo, f.MerchantRefundNo = merchantNo(f.OrderID), merchantNo(f.ID)
	return f, nil
}

func getRefund(ctx context.Context, q querier, where string, args ...any) (Refund, error) {
	return scanRefund(q.QueryRow(ctx, `SELECT `+refundCols+refundFrom+` WHERE `+where, args...))
}

func queryRefunds(ctx context.Context, q querier, sql string, args ...any) ([]Refund, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Refund, 0)
	for rows.Next() {
		f, err := scanRefund(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (r *Repository) GetRefund(ctx context.Context, orderID, id string) (Refund, error) {
	if !uuid(orderID) || !uuid(id) {
		return Refund{}, ErrInvalid
	}
	return getRefund(ctx, r.pool, `f.order_id=$1 AND f.id=$2`, orderID, id)
}

func (r *Repository) GetRefundByMerchantNo(ctx context.Context, no string) (Refund, error) {
	id := merchantID(no)
	if id == "" {
		return Refund{}, ErrInvalid
	}
	return getRefund(ctx, r.pool, `f.id=$1`, id)
}

func (r *Repository) CreateRefund(ctx context.Context, orderID, operatorID, key string, amountFen int64) (Refund, error) {
	if !uuid(orderID) || !uuid(operatorID) || !keyOK(key) || amountFen <= 0 || amountFen > maxFen {
		return Refund{}, ErrInvalid
	}
	return inTx(ctx, r, func(tx pgx.Tx) (Refund, error) {
		// Serialize all refund decisions for this sale before locking the wallet.
		o, err := getOrder(ctx, tx, `o.id=$1 FOR UPDATE OF o`, orderID)
		if err != nil {
			return Refund{}, err
		}
		existing := func() (Refund, error) {
			f, err := getRefund(ctx, tx, `f.operator_id=$1 AND f.idempotency_key=$2`, operatorID, key)
			if err != nil {
				return Refund{}, err
			}
			if f.OrderID != orderID || f.AmountFen != amountFen {
				return Refund{}, ErrConflict
			}
			return f, nil
		}
		if f, err := existing(); !errors.Is(err, ErrNotFound) {
			return f, err
		}
		if o.Status != "paid" && o.Status != "refunding" && o.Status != "partially_refunded" {
			return Refund{}, ErrConflict
		}
		var active bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM public.operators WHERE id=$1 AND status='active')`, operatorID).Scan(&active); err != nil {
			return Refund{}, err
		}
		if !active {
			return Refund{}, ErrNotFound
		}
		available, reserved, err := lockWallet(ctx, tx, o.UserID, false)
		if err != nil {
			return Refund{}, err
		}
		prev, covered, err := refundLiability(ctx, tx, orderID)
		if err != nil {
			return Refund{}, err
		}
		if amountFen > o.PriceFen-prev {
			return Refund{}, ErrConflict
		}
		points, err := refundPoints(o.Points, o.PriceFen, prev+amountFen, covered)
		if err != nil {
			return Refund{}, err
		}
		if points.Sign() <= 0 {
			return Refund{}, ErrConflict
		}
		if points.Cmp(available) > 0 {
			return Refund{}, ErrInsufficientPoints
		}
		var id string
		err = tx.QueryRow(ctx, `INSERT INTO public.payment_refunds(order_id,operator_id,idempotency_key,amount_fen,points)
		VALUES($1,$2,$3,$4,$5::text::numeric) ON CONFLICT(operator_id,idempotency_key) DO NOTHING RETURNING id::text`, orderID, operatorID, key, amountFen, points.String()).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return existing()
		}
		if err != nil {
			return Refund{}, err
		}
		if err := postWallet(ctx, tx, o.UserID, id, "payment_refund_reserve", available, reserved, points.Neg(), points); err != nil {
			return Refund{}, err
		}
		if o.Status != "refunding" {
			if _, err := tx.Exec(ctx, `UPDATE public.payment_orders SET status='refunding' WHERE id=$1`, orderID); err != nil {
				return Refund{}, err
			}
		}
		f, err := getRefund(ctx, tx, `f.id=$1`, id)
		f.Created = err == nil
		return f, err
	})
}

func refundLiability(ctx context.Context, q querier, orderID string) (int64, wallet.Amount, error) {
	var prev int64
	var covered string
	err := q.QueryRow(ctx, `SELECT COALESCE(SUM(amount_fen),0)::bigint,COALESCE(SUM(points),0)::text
	FROM public.payment_refunds WHERE order_id=$1 AND status IN ('pending','succeeded')`, orderID).Scan(&prev, &covered)
	if err != nil {
		return 0, wallet.Amount{}, err
	}
	points, err := wallet.ParseAmount(covered)
	return prev, points, err
}

func (r *Repository) ApplyRefund(ctx context.Context, in VerifiedRefund) (Refund, error) {
	orderID, id := merchantID(in.MerchantOrderNo), merchantID(in.MerchantRefundNo)
	if orderID == "" || id == "" || !providerPattern.MatchString(in.ProviderRefundID) || !providerPattern.MatchString(in.TransactionID) ||
		in.Currency != "CNY" || in.AmountFen <= 0 || in.TotalFen < in.AmountFen || (in.Status != "pending" && in.Status != "succeeded" && in.Status != "failed") {
		return Refund{}, ErrInvalid
	}
	return inTx(ctx, r, func(tx pgx.Tx) (Refund, error) {
		o, err := getOrder(ctx, tx, `o.id=$1 FOR UPDATE OF o`, orderID)
		if err != nil {
			return Refund{}, err
		}
		f, err := getRefund(ctx, tx, `f.order_id=$1 AND f.id=$2 FOR UPDATE OF f`, orderID, id)
		if err != nil {
			return Refund{}, err
		}
		if o.TransactionID != in.TransactionID || o.PriceFen != in.TotalFen || f.AmountFen != in.AmountFen ||
			(f.ProviderRefundID != "" && f.ProviderRefundID != in.ProviderRefundID) {
			return Refund{}, ErrConflict
		}
		if f.Status != "pending" {
			// A delayed processing observation cannot regress an already final refund.
			if f.Status != in.Status && in.Status != "pending" {
				return Refund{}, ErrConflict
			}
			return f, nil
		}
		if in.Status == "pending" && f.ProviderRefundID != "" {
			return f, nil
		}
		if o.Status != "refunding" {
			return Refund{}, ErrConflict
		}
		if in.Status != "pending" {
			available, reserved, err := lockWallet(ctx, tx, o.UserID, false)
			if err != nil {
				return Refund{}, err
			}
			points, err := wallet.ParseAmount(f.Points)
			if err != nil {
				return Refund{}, err
			}
			entry, deltaAvailable := "payment_refund_capture", wallet.Amount{}
			if in.Status == "failed" {
				entry, deltaAvailable = "payment_refund_release", points
			}
			if err := postWallet(ctx, tx, o.UserID, f.ID, entry, available, reserved, deltaAvailable, points.Neg()); err != nil {
				return Refund{}, err
			}
		}
		err = tx.QueryRow(ctx, `UPDATE public.payment_refunds SET provider_refund_id=$2,status=$3,updated_at=clock_timestamp()
		WHERE id=$1 RETURNING updated_at`, id, in.ProviderRefundID, in.Status).Scan(&f.UpdatedAt)
		if err != nil {
			return Refund{}, err
		}
		f.ProviderRefundID, f.Status = in.ProviderRefundID, in.Status
		if in.Status != "pending" {
			if err := updateOrderRefundStatus(ctx, tx, o); err != nil {
				return Refund{}, err
			}
		}
		return f, nil
	})
}

func updateOrderRefundStatus(ctx context.Context, tx pgx.Tx, o Order) error {
	_, err := tx.Exec(ctx, `UPDATE public.payment_orders SET status=(SELECT CASE
	WHEN bool_or(status='pending') THEN 'refunding'
	WHEN COALESCE(SUM(amount_fen) FILTER (WHERE status='succeeded'),0)=$2 THEN 'refunded'
	WHEN bool_or(status='succeeded') THEN 'partially_refunded'
	ELSE 'paid' END FROM public.payment_refunds WHERE order_id=$1) WHERE id=$1`, o.ID, o.PriceFen)
	return err
}

func hydrateOne(ctx context.Context, q querier, o Order) (Order, error) {
	orders := []Order{o}
	if err := hydrateOrders(ctx, q, orders); err != nil {
		return Order{}, err
	}
	return orders[0], nil
}

func hydrateOrders(ctx context.Context, q querier, orders []Order) error {
	if len(orders) == 0 {
		return nil
	}
	orderIDs := make([]string, len(orders))
	owners := make([]string, 0, len(orders))
	byID := make(map[string]*Order, len(orders))
	covered := make(map[string]wallet.Amount, len(orders))
	for i := range orders {
		o := &orders[i]
		orderIDs[i] = o.ID
		if o.Status == "paid" || o.Status == "refunding" || o.Status == "partially_refunded" {
			owners = append(owners, o.UserID)
		}
		byID[o.ID] = o
		o.Refunds = []Refund{}
	}
	refunds, err := queryRefunds(ctx, q, `SELECT `+refundCols+refundFrom+`
	WHERE f.order_id=ANY($1::text[]::uuid[]) ORDER BY f.created_at DESC,f.id DESC`, orderIDs)
	if err != nil {
		return err
	}
	for _, f := range refunds {
		o := byID[f.OrderID]
		o.Refunds = append(o.Refunds, f)
		switch f.Status {
		case "pending":
			o.PendingRefundFen += f.AmountFen
		case "succeeded":
			o.RefundedFen += f.AmountFen
		default:
			continue
		}
		points, err := wallet.ParseAmount(f.Points)
		if err != nil {
			return err
		}
		covered[f.OrderID], err = covered[f.OrderID].Add(points)
		if err != nil {
			return err
		}
	}
	if len(owners) == 0 {
		return nil
	}
	balances, err := availableWallets(ctx, q, owners)
	if err != nil {
		return err
	}
	for i := range orders {
		o := &orders[i]
		if o.Status != "paid" && o.Status != "refunding" && o.Status != "partially_refunded" {
			continue
		}
		coveredFen := o.RefundedFen + o.PendingRefundFen
		o.RefundableFen = max(0, o.PriceFen-coveredFen)
		if o.RefundableFen == 0 {
			continue
		}
		// A sale permits a refund iff its smallest positive point hold fits the
		// available balance. The final selection is rechecked under row locks.
		_, smallest, err := minimumRefundHold(*o, coveredFen, covered[o.ID])
		if err != nil {
			return err
		}
		o.CanRefund = smallest.Sign() > 0 && balances[o.UserID].Cmp(smallest) >= 0
	}
	return nil
}

func minimumRefundHold(o Order, coveredFen int64, covered wallet.Amount) (int64, wallet.Amount, error) {
	lo, hi := coveredFen+1, o.PriceFen
	for lo < hi {
		mid := lo + (hi-lo)/2
		hold, err := refundPoints(o.Points, o.PriceFen, mid, covered)
		if err != nil {
			return 0, wallet.Amount{}, err
		}
		if hold.Sign() > 0 {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	hold, err := refundPoints(o.Points, o.PriceFen, lo, covered)
	return lo - coveredFen, hold, err
}

func availableWallets(ctx context.Context, q querier, owners []string) (map[string]wallet.Amount, error) {
	rows, err := q.Query(ctx, `SELECT user_id::text,available_points::text FROM public.wallets WHERE user_id=ANY($1::text[]::uuid[])`, owners)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]wallet.Amount, len(owners))
	for rows.Next() {
		var user, amount string
		if err := rows.Scan(&user, &amount); err != nil {
			return nil, err
		}
		out[user], err = wallet.ParseAmount(amount)
		if err != nil {
			return nil, err
		}
	}
	return out, rows.Err()
}
