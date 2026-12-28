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
	JobID               string              `json:"job_id"`
	OfferingID          string              `json:"-"`
	Model               string              `json:"model"`
	Icon                string              `json:"icon,omitempty"`
	Type                string              `json:"type"`
	Status              string              `json:"status"`
	DeliveryStatus      string              `json:"delivery_status"`
	SettlementStatus    string              `json:"settlement_status"`
	CalledAt            time.Time           `json:"called_at"`
	ChargedPoints       string              `json:"charged_points"`
	RefundedPoints      string              `json:"refunded_points"`
	ActualChargedPoints *string             `json:"actual_charged_points"`
	NetChargedPoints    *string             `json:"net_charged_points"`
	ReservedPoints      string              `json:"reserved_points"`
	DuePoints           *string             `json:"due_points"`
	BillingUnit         string              `json:"billing_unit"`
	PrepaidPoints       string              `json:"prepaid_points"`
	KeyAlias            string              `json:"key_alias"`
	Stream              *bool               `json:"stream"`
	InputTokens         *uint64             `json:"input_tokens"`
	OutputTokens        *uint64             `json:"output_tokens"`
	CacheRead           *uint64             `json:"cache_read"`
	TaskSeconds         *float64            `json:"task_seconds"`
	RequestMode         string              `json:"request_mode,omitempty"`
	MediaUsage          *MediaUsage         `json:"media_usage,omitempty"`
	MediaParameters     *MediaParameters    `json:"media_parameters,omitempty"`
	BillingEvidence     *BillingEvidence    `json:"-"`
	BillingDetails      *ConsumptionBilling `json:"billing_details,omitempty"`
}

// MediaParameters contains only saved generation settings safe for the user.
type MediaParameters struct {
	Size        string `json:"size,omitempty"`
	Resolution  string `json:"resolution,omitempty"`
	AspectRatio string `json:"aspect_ratio,omitempty"`
	Seconds     uint64 `json:"seconds,omitempty"`
}

// MediaUsage contains only recorded output quantities, never input URLs.
type MediaUsage struct {
	Images          *uint64  `json:"images,omitempty"`
	BillableSeconds *uint64  `json:"billable_seconds,omitempty"`
	VideoSeconds    *float64 `json:"video_seconds,omitempty"`
	Resolution      string   `json:"resolution,omitempty"`
}

type ConsumptionPage struct {
	AvailablePoints      string                   `json:"available_points"`
	ReservedPoints       string                   `json:"reserved_points"`
	TotalRechargedPoints string                   `json:"total_recharged_points"`
	TotalConsumedPoints  string                   `json:"total_consumed_points"`
	Items                []Consumption            `json:"items"`
	NextCursor           string                   `json:"next_cursor,omitempty"`
	UsageByType          ConsumptionByType        `json:"usage_by_type"`
	UsageByModel         []ModelConsumption       `json:"usage_by_model"`
	ModelFilters         []ConsumptionModelFilter `json:"model_filters"`
}

type ConsumptionModelFilter struct {
	OfferingID string `json:"offering_id"`
	Model      string `json:"model"`
}

type ModelConsumption struct {
	OfferingID string `json:"-"`
	Type       string `json:"type"`
	Model      string `json:"model"`
	Points     string `json:"points"`
}

type ConsumptionByType struct {
	Text  string `json:"text"`
	Image string `json:"image"`
	Video string `json:"video"`
}

type consumptionDB interface {
	readQuerier
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
}

// ConsumptionFilter narrows only the task list, not totals, usage bars, or model options.
type ConsumptionFilter struct {
	Category, APIKeyID, OfferingID string
	From, To                       *time.Time
}

func consumptionHistory(ctx context.Context, db consumptionDB, userID string, filter ConsumptionFilter, cursor string, limit int) (ConsumptionPage, error) {
	var result ConsumptionPage
	if db == nil || !validUUID(userID) || (cursor != "" && !validUUID(cursor)) || limit < 1 || limit > 100 ||
		(filter.Category != "" && filter.Category != "text" && filter.Category != "image" && filter.Category != "video") ||
		(filter.APIKeyID != "" && !validUUID(filter.APIKeyID)) || (filter.OfferingID != "" && !validUUID(filter.OfferingID)) ||
		(filter.From != nil && filter.To != nil && !filter.From.Before(*filter.To)) {
		return result, ErrInput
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
	result.ModelFilters, err = repo.modelFilters(ctx, userID)
	if err != nil {
		return result, err
	}
	var before *time.Time
	if cursor != "" {
		at, cursorErr := repo.cursorCreatedAt(ctx, userID, filter, cursor)
		if errors.Is(cursorErr, pgx.ErrNoRows) {
			return ConsumptionPage{}, ErrInput
		}
		if cursorErr != nil {
			return ConsumptionPage{}, cursorErr
		}
		before = &at
	}
	result.Items, err = repo.jobs(ctx, userID, filter, before, cursor, limit+1)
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

// ConsumptionHistory reads one authenticated user's totals and paginated tasks.
// A cursor is a task UUID and can only anchor a page if it matches that user's
// task filters.
func (s Service) ConsumptionHistory(ctx context.Context, userID string, filter ConsumptionFilter, cursor string, limit int) (ConsumptionPage, error) {
	if s.pool == nil {
		return ConsumptionPage{}, ErrInput
	}
	return consumptionHistory(ctx, s.pool, userID, filter, cursor, limit)
}

// Available allows route composition to omit wallet endpoints when storage was
// not configured, without exposing pool details to HTTP controllers.
func (s Service) Available() bool { return s.pool != nil }
