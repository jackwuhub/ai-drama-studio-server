// Package adminview contains operator-only, read-only projections. It never
// treats manual credit grants as evidence that money was actually paid.
package adminview

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrInvalid  = errors.New("invalid operator view filter")
	ErrNotFound = errors.New("operator view user not found")
)

type Service struct {
	pool *pgxpool.Pool
	repo readRepository
}

func New(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

func (s *Service) Available() bool { return s != nil && (s.pool != nil || s.repo != nil) }

type Page[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor"`
}

type User struct {
	ID                      string    `json:"id"`
	Username                string    `json:"username"`
	Status                  string    `json:"status"`
	AvailablePoints         string    `json:"available_points"`
	ReservedPoints          string    `json:"reserved_points"`
	TotalRechargedPoints    string    `json:"total_recharged_points,omitempty"`
	EffectiveKeys           int       `json:"effective_keys"`
	RemainingEffectiveKeys  int       `json:"remaining_effective_keys"`
	RedeemedActivationCodes int       `json:"redeemed_activation_codes"`
	CreatedAt               time.Time `json:"created_at"`
}

type Recharge struct {
	ID                       string    `json:"id"`
	UserID                   string    `json:"user_id"`
	Username                 string    `json:"username"`
	Points                   string    `json:"points"`
	ReferenceAmount          string    `json:"reference_amount"`
	ReferenceAmountIsPayment bool      `json:"reference_amount_is_payment"`
	Source                   string    `json:"source"`
	Reason                   string    `json:"reason"`
	ExternalReference        *string   `json:"external_reference"`
	CreatedAt                time.Time `json:"created_at"`
	Reversal                 *Reversal `json:"reversal"`
}
type Reversal struct {
	RecoveredPoints   string    `json:"recovered_points"`
	UnrecoveredPoints string    `json:"unrecovered_points"`
	CreatedAt         time.Time `json:"created_at"`
}

type RechargeFilter struct {
	Username, Source, AmountMin, AmountMax string
	OrderNo, Status                        string
	From, To                               *time.Time
}

func (s *Service) repository() readRepository {
	if s.repo != nil {
		return s.repo
	}
	return poolReadRepository{pool: s.pool}
}

func validID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'F' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func validPage(cursor string, limit int) (int, error) {
	if limit < 1 || limit > 100 {
		return 0, ErrInvalid
	}
	if cursor == "" {
		return 0, nil
	}
	if len(cursor) > 6 || strings.Trim(cursor, "0123456789") != "" {
		return 0, ErrInvalid
	}
	offset, err := strconv.Atoi(cursor)
	if err != nil || offset > 100000 {
		return 0, ErrInvalid
	}
	return offset, nil
}

func (s *Service) User(ctx context.Context, id string) (User, error) {
	if !validID(id) || s == nil || (s.pool == nil && s.repo == nil) {
		return User{}, ErrInvalid
	}
	v, err := s.repository().user(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return v, err
}

func (s *Service) Users(ctx context.Context, search, cursor string, limit int) (Page[User], error) {
	offset, err := validPage(cursor, limit)
	if err != nil || !validSearch(search) || s == nil || (s.pool == nil && s.repo == nil) {
		return Page[User]{}, ErrInvalid
	}
	// position searches literal characters including underscore and percent.
	rows, err := s.repository().users(ctx, search, limit+1, offset)
	if err != nil {
		return Page[User]{}, err
	}
	defer rows.Close()
	p := Page[User]{Items: []User{}}
	for rows.Next() {
		v, e := scanUser(rows, false)
		if e != nil {
			return Page[User]{}, e
		}
		p.Items = append(p.Items, v)
	}
	if err = rows.Err(); err != nil {
		return Page[User]{}, err
	}
	if len(p.Items) > limit {
		p.Items = p.Items[:limit]
		p.NextCursor = strconv.Itoa(offset + limit)
	}
	return p, nil
}

func validSearch(v string) bool {
	if len(v) > 32 {
		return false
	}
	for _, c := range v {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

func validateRechargeFilter(f RechargeFilter) error {
	if len(f.OrderNo) > 64 || strings.ContainsRune(f.OrderNo, 0) || f.Status != "" && f.Status != "credited" && f.Status != "reversed" {
		return ErrInvalid
	}
	if f.Username != "" && !auth.ValidExistingAccount(f.Username) {
		return ErrInvalid
	}
	if f.Source != "" && f.Source != "manual" && f.Source != "self" && f.Source != "point_code" {
		return ErrInvalid
	}
	if f.From != nil && f.To != nil && !f.From.Before(*f.To) {
		return ErrInvalid
	}
	for _, amount := range []string{f.AmountMin, f.AmountMax} {
		if amount != "" {
			a, err := wallet.ParseAmount(amount)
			if err != nil || a.Sign() < 0 {
				return ErrInvalid
			}
		}
	}
	if f.AmountMin != "" && f.AmountMax != "" {
		lo, _ := wallet.ParseAmount(f.AmountMin)
		hi, _ := wallet.ParseAmount(f.AmountMax)
		if lo.Cmp(hi) > 0 {
			return ErrInvalid
		}
	}
	return nil
}

func (s *Service) Recharges(ctx context.Context, f RechargeFilter, cursor string, limit int) (Page[Recharge], error) {
	offset, err := validPage(cursor, limit)
	if err != nil || validateRechargeFilter(f) != nil || s == nil || (s.pool == nil && s.repo == nil) {
		return Page[Recharge]{}, ErrInvalid
	}
	p := Page[Recharge]{Items: []Recharge{}}
	// This is the legacy manual list; real payments have a separate order API.
	// Never represent a manual adjustment as a paid order.
	if f.Source == "self" {
		return p, nil
	}
	rows, err := s.repository().recharges(ctx, f, limit+1, offset)
	if err != nil {
		return Page[Recharge]{}, err
	}
	defer rows.Close()
	for rows.Next() {
		v, scanErr := scanRecharge(rows)
		if scanErr != nil {
			return Page[Recharge]{}, scanErr
		}
		p.Items = append(p.Items, v)
	}
	if err = rows.Err(); err != nil {
		return Page[Recharge]{}, err
	}
	if len(p.Items) > limit {
		p.Items = p.Items[:limit]
		p.NextCursor = strconv.Itoa(offset + limit)
	}
	return p, nil
}

func nullAmount(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

// ConfirmUser only resolves an exact active account and verifies that the
// selected detail page belongs to that account before a wallet transaction.
func (s *Service) ConfirmUser(ctx context.Context, id, username string) error {
	if !validID(id) || !auth.ValidExistingAccount(username) || s == nil || (s.pool == nil && s.repo == nil) {
		return ErrInvalid
	}
	var found bool
	err := s.repository().confirmUser(ctx, id, username).Scan(&found)
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	return nil
}
