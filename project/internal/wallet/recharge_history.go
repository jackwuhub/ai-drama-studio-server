package wallet

import (
	"context"
	"strings"
	"time"
)

type RechargeHistoryItem struct {
	ID              string     `json:"id"`
	Source          string     `json:"source"`
	Points          string     `json:"points"`
	CreatedAt       time.Time  `json:"created_at"`
	RecoveredPoints *string    `json:"recovered_points,omitempty"`
	PackageName     *string    `json:"package_name,omitempty"`
	PaidFen         *int64     `json:"paid_fen,omitempty"`
	Status          string     `json:"status"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
}

type RechargeHistoryPage struct {
	Items      []RechargeHistoryItem `json:"items"`
	NextCursor string                `json:"next_cursor,omitempty"`
}

func (s Service) RechargeHistory(ctx context.Context, userID, cursor string, limit int) (RechargeHistoryPage, error) {
	source, id, ok := strings.Cut(cursor, ":")
	if !s.Available() || !validUUID(userID) || (cursor != "" && (!ok || !validUUID(id) || (source != "manual" && source != "wechat" && source != "point_code"))) || limit < 1 || limit > 100 {
		return RechargeHistoryPage{}, ErrInput
	}
	return (readRepository{q: s.pool}).rechargeHistory(ctx, userID, source, id, limit)
}
