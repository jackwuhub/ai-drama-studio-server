package apikey

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func normalizeModelSelection(input []string) ([]string, error) {
	if len(input) > 100 {
		return nil, ErrInvalid
	}
	ids := make([]string, 0, len(input))
	seen := map[string]bool{}
	for _, id := range input {
		id = strings.ToLower(id)
		if !validUUID(id) || seen[id] {
			return nil, ErrInvalid
		}
		seen[id] = true
		ids = append(ids, id)
	}
	return ids, nil
}

type ModelConfiguration struct {
	ModelAccessMode    string   `json:"model_access_mode"`
	AllowedOfferingIDs []string `json:"allowed_offering_ids"`
}

func (s *Service) AllowedModels(ctx context.Context, owner, key string) (ModelConfiguration, error) {
	if s == nil || s.db == nil || !validUUID(owner) || !validUUID(key) {
		return ModelConfiguration{}, ErrInvalid
	}
	v, err := (readRepository{q: s.db}).modelConfiguration(ctx, owner, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return ModelConfiguration{}, ErrNotFound
	}
	if v.AllowedOfferingIDs == nil {
		v.AllowedOfferingIDs = []string{}
	}
	return v, err
}

var ErrLimitBelowUsage = errors.New("API key limit below consumed and reserved points")

// A nil input leaves the model configuration unchanged; an explicit empty
// slice switches the key to all currently eligible models.
func (s *Service) UpdateConfiguration(ctx context.Context, owner, key string, input []string, pointsLimit *string) error {
	if s == nil || s.db == nil || !validUUID(owner) || !validUUID(key) || (input == nil && pointsLimit == nil) {
		return ErrInvalid
	}
	ids, err := normalizeModelSelection(input)
	if err != nil {
		return err
	}
	var normalized *string
	if pointsLimit != nil && *pointsLimit != "" {
		amount, err := wallet.ParseAmount(*pointsLimit)
		if err != nil || amount.Sign() <= 0 {
			return ErrInvalid
		}
		value := amount.String()
		normalized = &value
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		repo := writeRepository{q: tx}
		userStatus, err := repo.lockUser(ctx, owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if userStatus != "active" {
			return ErrInactive
		}
		status, err := repo.lockKeyForModels(ctx, owner, key)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if status == "revoked" {
			return ErrInactive
		}
		add := []string{}
		if len(ids) > 0 {
			current, err := (readRepository{q: tx}).modelConfiguration(ctx, owner, key)
			if err != nil {
				return err
			}
			for _, id := range ids {
				if current.ModelAccessMode != ModelAccessAllowlist || !slices.Contains(current.AllowedOfferingIDs, id) {
					add = append(add, id)
				}
			}
			if len(add) > 0 {
				eligible, err := models.EligibleIDs(ctx, tx, add, time.Now().UTC())
				if err != nil {
					return err
				}
				if len(eligible) != len(add) {
					return ErrModel
				}
			}
		}
		if pointsLimit != nil {
			ok, err := repo.updatePointsLimit(ctx, owner, key, normalized)
			var pgErr *pgconn.PgError
			if normalized == nil && errors.As(err, &pgErr) && pgErr.Code == "23502" && pgErr.ColumnName == "points_limit" {
				return ErrOptionalLimitUnavailable
			}
			if err != nil {
				return err
			}
			if !ok {
				return ErrLimitBelowUsage
			}
		}
		if input == nil {
			return nil
		}
		if err := repo.removeUnselectedModels(ctx, key, ids); err != nil {
			return err
		}
		if err := repo.updateModelAccessMode(ctx, owner, key, modelAccessMode(ids)); err != nil {
			return err
		}
		for _, id := range add {
			if err := repo.insertAllowedModel(ctx, key, id); err != nil {
				return err
			}
		}
		return nil
	})
}
