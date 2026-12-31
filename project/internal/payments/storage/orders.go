package storage

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
)

const orderCols = `o.id::text,o.user_id::text,u.account,o.package_id::text,o.package_name,o.points,o.base_price_fen,o.price_fen,
o.status,o.created_at,o.expires_at,o.paid_at,COALESCE(o.transaction_id,''),COALESCE(o.code_url,'')`

const orderFrom = ` FROM public.payment_orders o JOIN public.users u ON u.id=o.user_id`

func scanOrder(row interface{ Scan(...any) error }) (Order, error) {
	var o Order
	err := row.Scan(&o.ID, &o.UserID, &o.Username, &o.PackageID, &o.PackageName, &o.Points, &o.BasePriceFen, &o.PriceFen, &o.Status,
		&o.CreatedAt, &o.ExpiresAt, &o.PaidAt, &o.TransactionID, &o.CodeURL)
	if err != nil {
		return Order{}, dbError(err)
	}
	o.MerchantOrderNo, o.ServiceFeeFen = merchantNo(o.ID), o.PriceFen-o.BasePriceFen
	if o.Status != "pending" || !o.ExpiresAt.After(time.Now()) {
		o.CodeURL = ""
	}
	return o, nil
}

func getOrder(ctx context.Context, q querier, where string, args ...any) (Order, error) {
	return scanOrder(q.QueryRow(ctx, `SELECT `+orderCols+orderFrom+` WHERE `+where, args...))
}

func (r *Repository) CreateOrder(ctx context.Context, userID, packageID, key string) (Order, error) {
	if !uuid(userID) || !uuid(packageID) || !keyOK(key) {
		return Order{}, ErrInvalid
	}
	return inTx(ctx, r, func(tx pgx.Tx) (Order, error) {
		// Claim the durable owner+key binding, then serialize attempts for the
		// same package even if they have different keys. One partial unique index
		// additionally protects the single-pending invariant in the database.
		fingerprint := fmt.Sprintf("%x", sha256.Sum256([]byte(packageID)))
		replay, err := claimOrderKey(ctx, tx, userID, key, fingerprint)
		if err != nil {
			return Order{}, err
		}
		if replay != "" {
			o, err := getOrder(ctx, tx, `o.user_id=$1 AND o.id=$2 FOR SHARE OF o`, userID, replay)
			if err != nil {
				return Order{}, err
			}
			return hydrateOne(ctx, tx, o)
		}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('payment.pending:' || $1 || ':' || $2,0))`, userID, packageID); err != nil {
			return Order{}, err
		}
		o, err := getOrder(ctx, tx, `o.user_id=$1 AND o.package_id=$2 AND o.status='pending' FOR SHARE OF o`, userID, packageID)
		if errors.Is(err, ErrNotFound) {
			// Serialize new order snapshots with package updates and deletion.
			var id string
			err = tx.QueryRow(ctx, `WITH instant AS MATERIALIZED (SELECT date_trunc('second',clock_timestamp()) AS ts)
			INSERT INTO public.payment_orders(user_id,package_id,package_name,points,base_price_fen,price_fen,created_at,expires_at)
			SELECT u.id,p.id,p.name,p.points,p.base_price_fen,(p.base_price_fen*(10000+p.markup_bps)+5000)/10000,instant.ts,instant.ts+interval '15 minutes'
			FROM public.payment_packages p CROSS JOIN instant JOIN public.users u ON u.id=$1 AND u.status='active'
			WHERE p.id=$2 AND p.enabled AND p.deleted_at IS NULL FOR SHARE OF p RETURNING id::text`, userID, packageID).Scan(&id)
			if err != nil {
				return Order{}, err
			}
			o, err = getOrder(ctx, tx, `o.id=$1`, id)
			o.Created = true
		}
		if err != nil {
			return Order{}, err
		}
		if _, err := tx.Exec(ctx, `UPDATE public.idempotency_requests SET status='succeeded',resource_type='payment_order',
		resource_id=$3,completed_at=clock_timestamp() WHERE actor_type='user' AND actor_id=$1
		AND operation='payment.order.create' AND idempotency_key=$2`, userID, key, o.ID); err != nil {
			return Order{}, err
		}
		o.Refunds = []Refund{}
		return o, nil
	})
}

func claimOrderKey(ctx context.Context, tx pgx.Tx, userID, key, fingerprint string) (string, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO public.idempotency_requests(id,actor_type,actor_id,operation,idempotency_key,request_fingerprint,status,expires_at)
	VALUES(gen_random_uuid(),'user',$1,'payment.order.create',$2,$3,'processing','infinity')
	ON CONFLICT(actor_type,actor_id,operation,idempotency_key) DO NOTHING`, userID, key, fingerprint)
	if err != nil || tag.RowsAffected() == 1 {
		return "", err
	}
	var stored, id, status string
	err = tx.QueryRow(ctx, `SELECT request_fingerprint,COALESCE(resource_id::text,''),status FROM public.idempotency_requests
	WHERE actor_type='user' AND actor_id=$1 AND operation='payment.order.create' AND idempotency_key=$2`, userID, key).Scan(&stored, &id, &status)
	if err != nil {
		return "", err
	}
	if stored != fingerprint || id == "" || status != "succeeded" {
		return "", ErrConflict
	}
	return id, nil
}

func (r *Repository) GetOrder(ctx context.Context, userID, id string) (Order, error) {
	if !uuid(userID) || !uuid(id) {
		return Order{}, ErrInvalid
	}
	return r.loadOrder(ctx, `o.user_id=$1 AND o.id=$2`, userID, id)
}

func (r *Repository) GetAdminOrder(ctx context.Context, id string) (Order, error) {
	if !uuid(id) {
		return Order{}, ErrInvalid
	}
	return r.loadOrder(ctx, `o.id=$1`, id)
}

func (r *Repository) GetOrderByMerchantNo(ctx context.Context, no string) (Order, error) {
	id := merchantID(no)
	if id == "" {
		return Order{}, ErrInvalid
	}
	return r.loadOrder(ctx, `o.id=$1`, id)
}

func (r *Repository) loadOrder(ctx context.Context, where string, args ...any) (Order, error) {
	return inTx(ctx, r, func(tx pgx.Tx) (Order, error) {
		o, err := getOrder(ctx, tx, where+` FOR SHARE OF o`, args...)
		if err != nil {
			return Order{}, err
		}
		return hydrateOne(ctx, tx, o)
	})
}

func (r *Repository) ListOrders(ctx context.Context, userID string, limit, offset int) ([]Order, error) {
	if userID != "" && !uuid(userID) {
		return nil, ErrInvalid
	}
	return r.listOrders(ctx, userID, AdminOrderFilter{}, limit, offset)
}

func (r *Repository) ListAdminOrders(ctx context.Context, f AdminOrderFilter, limit, offset int) ([]Order, error) {
	return r.listOrders(ctx, "", f, limit, offset)
}

func (r *Repository) listOrders(ctx context.Context, userID string, f AdminOrderFilter, limit, offset int) ([]Order, error) {
	if limit < 1 || limit > 200 || offset < 0 {
		return nil, ErrInvalid
	}
	if f.Status != "" {
		switch f.Status {
		case "pending", "paid", "refunding", "partially_refunded", "refunded", "closed":
		default:
			return nil, ErrInvalid
		}
	}
	f.Username, f.OrderNo = strings.TrimSpace(f.Username), strings.TrimSpace(f.OrderNo)
	if len(f.Username) > 32 || len(f.OrderNo) > 64 || strings.ContainsRune(f.Username+f.OrderNo, 0) ||
		(f.From != nil && f.To != nil && f.From.After(*f.To)) ||
		!validRange(f.AmountMin, f.AmountMax) || !validRange(f.PointsMin, f.PointsMax) {
		return nil, ErrInvalid
	}
	return inTx(ctx, r, func(tx pgx.Tx) ([]Order, error) {
		// Make the page and its refunds one consistent snapshot without locking the page.
		if _, err := tx.Exec(ctx, `SET TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY`); err != nil {
			return nil, err
		}
		localID := f.OrderNo
		if !uuid(localID) {
			localID = merchantID(localID)
		}
		orders, err := queryOrders(ctx, tx, `SELECT `+orderCols+orderFrom+`
		WHERE (NULLIF($1,'')::uuid IS NULL OR o.user_id=NULLIF($1,'')::uuid)
		AND ($2='' OR strpos(u.account_normalized,lower($2))>0)
		AND ($3='' OR o.transaction_id=$3 OR o.id=NULLIF($4,'')::uuid)
		AND ($5='' OR o.status=$5)
		AND ($6::timestamptz IS NULL OR o.created_at >= $6) AND ($7::timestamptz IS NULL OR o.created_at < $7)
		AND ($8::bigint IS NULL OR o.price_fen >= $8) AND ($9::bigint IS NULL OR o.price_fen <= $9)
		AND ($10::bigint IS NULL OR o.points >= $10) AND ($11::bigint IS NULL OR o.points <= $11)
		ORDER BY o.created_at DESC,o.id DESC LIMIT $12 OFFSET $13`, userID, f.Username, f.OrderNo, localID, f.Status, f.From, f.To,
			f.AmountMin, f.AmountMax, f.PointsMin, f.PointsMax, limit, offset)
		if err != nil {
			return nil, err
		}
		return orders, hydrateOrders(ctx, tx, orders)
	})
}

func validRange(min, max *int64) bool {
	return (min == nil || *min >= 0) && (max == nil || *max >= 0) && (min == nil || max == nil || *min <= *max)
}

func queryOrders(ctx context.Context, q querier, sql string, args ...any) ([]Order, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Order, 0)
	for rows.Next() {
		o, err := scanOrder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (r *Repository) AttachCodeURL(ctx context.Context, userID, id, codeURL string) (Order, error) {
	parsed, err := url.Parse(codeURL)
	if !uuid(userID) || !uuid(id) || len(codeURL) > 1024 || err != nil || parsed.Scheme != "weixin" || parsed.Host != "wxpay" ||
		parsed.User != nil || parsed.Opaque != "" || parsed.Fragment != "" ||
		(parsed.Path != "/bizpayurl" && parsed.Path != "/bizpayurl/up") || parsed.Query().Get("pr") == "" {
		return Order{}, ErrInvalid
	}
	return inTx(ctx, r, func(tx pgx.Tx) (Order, error) {
		o, err := getOrder(ctx, tx, `o.user_id=$1 AND o.id=$2 FOR UPDATE OF o`, userID, id)
		if err != nil {
			return Order{}, err
		}
		if o.Status != "pending" || o.CodeURL != "" || !o.ExpiresAt.After(time.Now()) {
			return hydrateOne(ctx, tx, o)
		}
		if _, err := tx.Exec(ctx, `UPDATE public.payment_orders SET code_url=$2 WHERE id=$1`, id, codeURL); err != nil {
			return Order{}, err
		}
		o.CodeURL = codeURL
		return hydrateOne(ctx, tx, o)
	})
}

func (r *Repository) ApplyPayment(ctx context.Context, in VerifiedPayment) (Order, error) {
	id := merchantID(in.MerchantOrderNo)
	if id == "" || !providerPattern.MatchString(in.TransactionID) || in.Currency != "CNY" || in.AmountFen <= 0 || in.PaidAt.IsZero() {
		return Order{}, ErrInvalid
	}
	return inTx(ctx, r, func(tx pgx.Tx) (Order, error) {
		o, err := getOrder(ctx, tx, `o.id=$1 FOR UPDATE OF o`, id)
		if err != nil {
			return Order{}, err
		}
		if in.AmountFen != o.PriceFen || in.PaidAt.Before(o.CreatedAt) || in.PaidAt.After(o.ExpiresAt) || in.PaidAt.After(time.Now().Add(5*time.Minute)) {
			return Order{}, ErrConflict
		}
		if o.TransactionID != "" {
			if o.TransactionID != in.TransactionID || !o.PaidAt.Equal(in.PaidAt.Truncate(time.Microsecond)) {
				return Order{}, ErrConflict
			}
			return hydrateOne(ctx, tx, o)
		}
		if o.Status != "pending" {
			return Order{}, ErrConflict
		}
		if err := setPaidOrder(ctx, tx, id, in.TransactionID, in.PaidAt); err != nil {
			return Order{}, err
		}
		available, reserved, err := lockWallet(ctx, tx, o.UserID, true)
		if err != nil {
			return Order{}, err
		}
		points, err := wholePoints(o.Points)
		if err != nil {
			return Order{}, err
		}
		if err := postWallet(ctx, tx, o.UserID, id, "payment_recharge", available, reserved, points, wallet.Amount{}); err != nil {
			return Order{}, err
		}
		paidAt := in.PaidAt.Truncate(time.Microsecond)
		o.Status, o.TransactionID, o.PaidAt, o.CodeURL = "paid", in.TransactionID, &paidAt, ""
		hydrated, err := hydrateOne(ctx, tx, o)
		hydrated.PaidNow = err == nil
		return hydrated, err
	})
}

func setPaidOrder(ctx context.Context, tx pgx.Tx, id, transactionID string, paidAt time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE public.payment_orders SET status='paid',transaction_id=$2,paid_at=$3,code_url=NULL WHERE id=$1`, id, transactionID, paidAt)
	return err
}

// CloseOrder must only be called after the provider confirms permanent closure.
func (r *Repository) CloseOrder(ctx context.Context, merchant string) (Order, error) {
	id := merchantID(merchant)
	if id == "" {
		return Order{}, ErrInvalid
	}
	return inTx(ctx, r, func(tx pgx.Tx) (Order, error) {
		o, err := getOrder(ctx, tx, `o.id=$1 FOR UPDATE OF o`, id)
		if err != nil {
			return Order{}, err
		}
		if o.Status == "closed" {
			return hydrateOne(ctx, tx, o)
		}
		if o.Status != "pending" {
			return Order{}, ErrConflict
		}
		if _, err := tx.Exec(ctx, `UPDATE public.payment_orders SET status='closed',code_url=NULL WHERE id=$1`, id); err != nil {
			return Order{}, err
		}
		o.Status, o.CodeURL = "closed", ""
		return hydrateOne(ctx, tx, o)
	})
}
