package auth

import (
	"context"
	"strconv"
	"strings"
	"time"
)

type Operation struct {
	ID           string    `json:"id"`
	ActorType    Domain    `json:"actor_type"`
	ActorID      string    `json:"actor_id,omitempty"`
	ActorAccount string    `json:"actor_account,omitempty"`
	Action       string    `json:"action"`
	ResourceType string    `json:"resource_type"`
	ResourceID   string    `json:"resource_id,omitempty"`
	Outcome      string    `json:"outcome"`
	OccurredAt   time.Time `json:"occurred_at"`
}

type OperationPage struct {
	Items      []Operation `json:"items"`
	NextCursor string      `json:"next_cursor,omitempty"`
}

func (s *Service) OperatorOperations(ctx context.Context, p Principal, cursor string, limit int, account string) (OperationPage, error) {
	if p.Domain != Operator || !validUUID(p.ID) {
		return OperationPage{}, ErrUnauthorized
	}
	if limit < 1 || limit > 100 {
		return OperationPage{}, ErrInvalidInput
	}
	account = strings.TrimSpace(account)
	if account != "" && !ValidExistingAccount(account) {
		return OperationPage{}, ErrInvalidInput
	}
	var at *time.Time
	var id string
	if cursor != "" {
		stamp, rowID, ok := strings.Cut(cursor, ".")
		if !ok || len(stamp) > 18 || !validUUID(rowID) {
			return OperationPage{}, ErrInvalidInput
		}
		micros, err := strconv.ParseInt(stamp, 10, 64)
		if err != nil || micros < 0 {
			return OperationPage{}, ErrInvalidInput
		}
		value := time.UnixMicro(micros).UTC()
		at, id = &value, rowID
	}
	items, err := s.reader().operatorOperations(ctx, at, id, limit+1, account)
	if err != nil {
		return OperationPage{}, err
	}
	page := OperationPage{Items: items}
	if len(items) > limit {
		page.Items = items[:limit]
		last := page.Items[limit-1]
		page.NextCursor = strconv.FormatInt(last.OccurredAt.UnixMicro(), 10) + "." + last.ID
	}
	return page, nil
}

// RecordOperation records a successful request using only server-selected action
// and resource types and verified UUIDs.
func (s *Service) RecordOperation(ctx context.Context, p Principal, action, resourceType, resourceID string) error {
	if !validUUID(p.ID) || (p.Domain != User && p.Domain != Operator) {
		return ErrUnauthorized
	}
	if !validUUID(resourceID) {
		resourceID = ""
	}
	return recordOperation(ctx, s.db, p, action, resourceType, resourceID)
}
