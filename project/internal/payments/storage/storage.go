// Package storage persists payment orders and owns atomic wallet postings.
// ApplyPayment, ApplyRefund and CloseOrder accept only trusted provider evidence;
// callers must authenticate and validate the provider response before invoking them.
package storage

import (
	"context"
	"errors"
	"math/big"
	"regexp"
	"strings"
	"time"

	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrInvalid            = errors.New("invalid payment input")
	ErrNotFound           = errors.New("payment resource not found")
	ErrConflict           = errors.New("payment conflict")
	ErrInsufficientPoints = errors.New("insufficient available points for refund")
)

const (
	maxFen    = 2147483647
	maxPoints = 99999999999999
)

type Package struct {
	ID string `json:"id"`
	PackageInput
	PriceFen int64 `json:"priceFen"`
}

type PackageInput struct {
	Name         string `json:"name"`
	Points       int64  `json:"points"`
	BasePriceFen int64  `json:"basePriceFen"`
	MarkupBps    int64  `json:"markupBps"`
	Enabled      bool   `json:"enabled"`
	Sort         int    `json:"sort"`
}

type Order struct {
	PaidNow          bool       `json:"-"`
	Created          bool       `json:"-"`
	ID               string     `json:"id"`
	UserID           string     `json:"-"`
	Username         string     `json:"username"`
	PackageID        string     `json:"packageId"`
	PackageName      string     `json:"packageName"`
	MerchantOrderNo  string     `json:"-"`
	Points           int64      `json:"points"`
	BasePriceFen     int64      `json:"basePriceFen"`
	PriceFen         int64      `json:"priceFen"`
	ServiceFeeFen    int64      `json:"serviceFeeFen"`
	Status           string     `json:"status"`
	CreatedAt        time.Time  `json:"createdAt"`
	ExpiresAt        time.Time  `json:"expiresAt"`
	PaidAt           *time.Time `json:"paidAt,omitempty"`
	TransactionID    string     `json:"transactionId,omitempty"`
	CodeURL          string     `json:"codeUrl,omitempty"`
	RefundedFen      int64      `json:"refundedFen"`
	PendingRefundFen int64      `json:"pendingRefundFen"`
	RefundableFen    int64      `json:"refundableFen"`
	CanRefund        bool       `json:"canRefund"`
	Refunds          []Refund   `json:"refunds"`
}

type Refund struct {
	Created          bool      `json:"-"`
	ID               string    `json:"id"`
	OrderID          string    `json:"orderId"`
	OperatorID       string    `json:"-"`
	MerchantOrderNo  string    `json:"-"`
	MerchantRefundNo string    `json:"-"`
	ProviderRefundID string    `json:"-"`
	TransactionID    string    `json:"-"`
	TotalFen         int64     `json:"-"`
	AmountFen        int64     `json:"amountFen"`
	Points           string    `json:"points"`
	Status           string    `json:"status"`
	CreatedAt        time.Time `json:"createdAt"`
	UpdatedAt        time.Time `json:"updatedAt"`
}

type VerifiedPayment struct {
	MerchantOrderNo, TransactionID, Currency string
	AmountFen                                int64
	PaidAt                                   time.Time
}

type VerifiedRefund struct {
	MerchantOrderNo, MerchantRefundNo, ProviderRefundID, TransactionID, Currency, Status string
	AmountFen, TotalFen                                                                  int64
}

type AdminOrderFilter struct {
	Username, OrderNo, Status                  string
	From, To                                   *time.Time
	AmountMin, AmountMax, PointsMin, PointsMax *int64
}

type Repository struct{ pool *pgxpool.Pool }

func New(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

type querier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}

func inTx[T any](ctx context.Context, r *Repository, fn func(pgx.Tx) (T, error)) (out T, err error) {
	err = pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		out, err = fn(tx)
		return err
	})
	if err != nil {
		var zero T
		return zero, dbError(err)
	}
	return out, nil
}

func dbError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var e *pgconn.PgError
	if errors.As(err, &e) && e.Code == "23505" {
		return ErrConflict
	}
	return err
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
var merchantPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
var providerPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func uuid(s string) bool          { return uuidPattern.MatchString(s) }
func merchantNo(id string) string { return strings.ReplaceAll(id, "-", "") }
func merchantID(no string) string {
	if !merchantPattern.MatchString(no) {
		return ""
	}
	return no[:8] + "-" + no[8:12] + "-" + no[12:16] + "-" + no[16:20] + "-" + no[20:]
}

func keyOK(key string) bool {
	if len(key) == 0 || len(key) > 128 {
		return false
	}
	for _, c := range key {
		if c < 33 || c > 126 {
			return false
		}
	}
	return true
}

func priceFen(base, bps int64) int64 { return (base*(10000+bps) + 5000) / 10000 }

// Calculate the rounded-up cumulative liability using the immutable sale terms.
// Subtract actual held/captured points, not a recomputed historical total: when
// an earlier refund fails, the other refund reservations must stay immutable.
func refundPoints(points, total, cumulative int64, covered wallet.Amount) (wallet.Amount, error) {
	n := new(big.Int).Mul(big.NewInt(points), big.NewInt(cumulative))
	n.Mul(n, big.NewInt(1000000))
	n.Add(n, big.NewInt(total-1)).Quo(n, big.NewInt(total))
	whole, fraction := new(big.Int), new(big.Int)
	whole.QuoRem(n, big.NewInt(1000000), fraction)
	f := fraction.String()
	target, err := wallet.ParseAmount(whole.String() + "." + strings.Repeat("0", 6-len(f)) + f)
	if err != nil {
		return wallet.Amount{}, err
	}
	return target.Add(covered.Neg())
}
