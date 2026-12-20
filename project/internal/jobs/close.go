package jobs

import (
	"context"
	"errors"
	"sort"
	"strings"
	"unicode/utf8"

	"ai-drama-studio-server/internal/auth"
	"github.com/jackc/pgx/v5"
)

var ErrNotClosable = errors.New("generation cannot be closed safely in its current state")

type CloseResult struct {
	ID           string `json:"id"`
	Status       string `json:"status"`
	StatusReason string `json:"status_reason"`
	Replayed     bool   `json:"replayed"`
}

func validCloseReason(reason string) bool {
	return reason != "" && utf8.ValidString(reason) && utf8.RuneCountInString(reason) <= 256 && !strings.ContainsRune(reason, 0)
}

func (s *Service) Close(ctx context.Context, actor auth.Principal, id, reason string) (CloseResult, error) {
	if actor.Domain != auth.Operator || !validID(actor.ID) {
		return CloseResult{}, auth.ErrUnauthorized
	}
	reason = strings.TrimSpace(reason)
	if !s.Available() || !validID(id) || !validCloseReason(reason) {
		return CloseResult{}, ErrInvalid
	}
	var result CloseResult
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		var err error
		result, err = closeGeneration(ctx, tx, strings.ToLower(id), reason, "operator", actor.ID)
		return err
	})
	if err != nil {
		return CloseResult{}, err
	}
	return result, nil
}

// CloseReviewedBatch is for explicit maintenance only, not exposed over HTTP.
// The whole reviewed ID set is atomic; a changed row aborts the batch.
func (s *Service) CloseReviewedBatch(ctx context.Context, ids []string, reason string) ([]CloseResult, error) {
	reason = strings.TrimSpace(reason)
	if !s.Available() || len(ids) == 0 || len(ids) > 50 || !validCloseReason(reason) {
		return nil, ErrInvalid
	}
	ordered := make([]string, len(ids))
	seen := make(map[string]bool, len(ids))
	for i, id := range ids {
		id = strings.ToLower(id)
		if !validID(id) || seen[id] {
			return nil, ErrInvalid
		}
		ordered[i], seen[id] = id, true
	}
	sort.Strings(ordered)
	var results []CloseResult
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		r := closeRepository{tx: tx}
		// Lock all owners in a stable order before taking any task locks.
		if err := r.lockReviewedBatchOwners(ctx, ordered); err != nil {
			return err
		}
		for _, id := range ordered {
			reviewed, err := r.isReviewedForClose(ctx, id)
			if err != nil {
				return err
			}
			if !reviewed {
				return ErrNotClosable
			}
			result, err := closeGeneration(ctx, tx, id, reason, "system", "")
			if err != nil {
				return err
			}
			results = append(results, result)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

func closeGeneration(ctx context.Context, tx pgx.Tx, id, reason, actorType, actorID string) (CloseResult, error) {
	// Follow the settlement order: owner, job, then calls. Hold all locks
	// through the eligibility recheck, transition and audit insert.
	r := closeRepository{tx: tx}
	owner, err := r.lockOwner(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return CloseResult{}, ErrNotFound
	}
	if err != nil {
		return CloseResult{}, err
	}
	status, code, err := r.lockJob(ctx, id, owner)
	if err != nil {
		return CloseResult{}, err
	}
	result := CloseResult{ID: id, Status: "expired", StatusReason: "operator_closed"}
	if status == "expired" && code == "OPERATOR_CLOSED" {
		result.Replayed = true
		return result, nil
	}
	if status != "submit_unknown" {
		return CloseResult{}, ErrNotClosable
	}
	if err := r.lockCalls(ctx, id); err != nil {
		return CloseResult{}, err
	}
	if err := r.expireEligibleJob(ctx, id); errors.Is(err, pgx.ErrNoRows) {
		return CloseResult{}, ErrNotClosable
	} else if err != nil {
		return CloseResult{}, err
	}
	if err := r.insertAudit(ctx, id, reason, actorType, actorID, code); err != nil {
		return CloseResult{}, err
	}
	return result, nil
}
