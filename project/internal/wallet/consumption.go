package wallet

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Consumption is a user-facing task summary. It intentionally excludes
// private prompts, upstream costs and per-ledger balance snapshots.
type Consumption struct {
	JobID               string    `json:"job_id"`
	Model               string    `json:"model"`
	Icon                string    `json:"icon,omitempty"`
	Type                string    `json:"type"`
	Status              string    `json:"status"`
	CalledAt            time.Time `json:"called_at"`
	ChargedPoints       string    `json:"charged_points"`
	RefundedPoints      string    `json:"refunded_points"`
	ActualChargedPoints *string   `json:"actual_charged_points"`
	ReservedPoints      string    `json:"reserved_points"`
	DuePoints           *string   `json:"due_points"`
	BillingUnit         string    `json:"billing_unit"`
	PrepaidPoints       string    `json:"prepaid_points"`
}

type ConsumptionPage struct {
	AvailablePoints      string             `json:"available_points"`
	ReservedPoints       string             `json:"reserved_points"`
	TotalRechargedPoints string             `json:"total_recharged_points"`
	TotalConsumedPoints  string             `json:"total_consumed_points"`
	Items                []Consumption      `json:"items"`
	NextCursor           string             `json:"next_cursor,omitempty"`
	UsageByType          ConsumptionByType  `json:"usage_by_type"`
	UsageByModel         []ModelConsumption `json:"usage_by_model"`
}

type ModelConsumption struct {
	Type   string `json:"type"`
	Model  string `json:"model"`
	Points string `json:"points"`
}

type ConsumptionByType struct {
	Text  string `json:"text"`
	Image string `json:"image"`
	Video string `json:"video"`
}

// ConsumptionHistory requires the authenticated user's ID. Totals are derived
// from committed manual recharge/reversal and job rows; no payment is implied.
// The cursor is a job UUID and the query resolves its created_at only when it
// belongs to the same user, preventing cross-user cursor oracle behavior.
type consumptionDB interface {
	readQuerier
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
}

type ConsumptionDates struct {
	From, To *time.Time
}

func consumptionHistory(ctx context.Context, db consumptionDB, userID, category, cursor string, limit int, dates ...ConsumptionDates) (ConsumptionPage, error) {
	var result ConsumptionPage
	if db == nil || !validUUID(userID) || (cursor != "" && !validUUID(cursor)) || limit < 1 || limit > 100 ||
		(category != "" && category != "text" && category != "image" && category != "video") {
		return result, ErrInput
	}
	var dateRange ConsumptionDates
	if len(dates) != 0 {
		dateRange = dates[0]
		if len(dates) != 1 || (dateRange.From != nil && dateRange.To != nil && !dateRange.From.Before(*dateRange.To)) {
			return result, ErrInput
		}
	}
	// A single repeatable-read snapshot keeps aggregates and page internally
	// consistent even when another request settles a task during pagination.
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return result, err
	}
	defer tx.Rollback(ctx)
	repo := readRepository{q: tx}
	exists, err := repo.userExists(ctx, userID)
	if err != nil {
		return result, err
	}
	if !exists {
		return result, ErrNotFound
	}
	balance, err := repo.balance(ctx, userID)
	if err != nil {
		return result, err
	}
	result.ReservedPoints = balance.Reserved
	result.AvailablePoints, result.TotalRechargedPoints, result.TotalConsumedPoints, err = repo.totals(ctx, userID)
	if err != nil {
		return result, err
	}
	result.UsageByType, err = repo.usageByType(ctx, userID)
	if err != nil {
		return result, err
	}
	result.UsageByModel, err = repo.usageByModel(ctx, userID)
	if err != nil {
		return result, err
	}
	var before *time.Time
	if cursor != "" {
		at, cursorErr := repo.cursorCreatedAt(ctx, cursor, userID)
		if errors.Is(cursorErr, pgx.ErrNoRows) {
			return ConsumptionPage{}, ErrInput
		}
		if cursorErr != nil {
			return ConsumptionPage{}, cursorErr
		}
		before = &at
	}
	result.Items, err = repo.jobs(ctx, userID, before, cursor, category, limit+1, dateRange)
	if err != nil {
		return ConsumptionPage{}, err
	}
	if len(result.Items) > limit {
		result.Items = result.Items[:limit]
		result.NextCursor = result.Items[limit-1].JobID
	}
	if err = tx.Commit(ctx); err != nil {
		return ConsumptionPage{}, err
	}
	return result, nil
}

// ConsumptionHistory exposes the wallet read use case without requiring the
// HTTP transport to know about pgx pools. The snapshot and query implementation
// stay in the wallet package.
func (s Service) ConsumptionHistory(ctx context.Context, userID, category, cursor string, limit int, dates ...ConsumptionDates) (ConsumptionPage, error) {
	if s.pool == nil {
		return ConsumptionPage{}, ErrInput
	}
	return consumptionHistory(ctx, s.pool, userID, category, cursor, limit, dates...)
}

// Available allows route composition to omit wallet endpoints when storage was
// not configured, without exposing pool details to HTTP controllers.
func (s Service) Available() bool { return s.pool != nil }

func nullableCursor(cursor string) any {
	if cursor == "" {
		return nil
	}
	return cursor
}
