// Package creatorinsights provides owner-scoped dashboard drill-down and alerts.
package creatorinsights

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrInvalid     = errors.New("invalid dashboard drill-down query")
	ErrKeyNotFound = errors.New("dashboard API key not found")
	uuidPattern    = regexp.MustCompile(`^[[:xdigit:]]{8}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{4}-[[:xdigit:]]{12}$`)
	filterPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

const (
	queryTimeout = 4 * time.Second
	alertLimit   = 10 // Per category, so one noisy category cannot hide the others.
)

type Service struct{ q querier }

func New(pool *pgxpool.Pool) *Service {
	if pool == nil {
		return nil
	}
	return &Service{q: pool}
}

type DetailQuery struct {
	Kind                           string
	Start, End                     time.Time
	OfferingID, ModelFilter, KeyID string
	Limit                          int
	Cursor                         string
}

// Detail is one API task submission or one wallet ledger posting, not an
// upstream request nor a billing projection from the mutable task state.
type Detail struct {
	Kind       string    `json:"kind"`
	JobID      string    `json:"job_id,omitempty"`
	OccurredAt time.Time `json:"occurred_at"`
	ModelID    string    `json:"model_id,omitempty"`
	Model      string    `json:"model,omitempty"`
	OfferingID string    `json:"-"`
	KeyAlias   string    `json:"key_alias,omitempty"`
	Type       string    `json:"type,omitempty"`
	Status     string    `json:"status,omitempty"`
	EntryType  string    `json:"entry_type,omitempty"`
	Points     string    `json:"points,omitempty"` // positive charge, negative refund
}

type DetailPage struct {
	Items      []Detail `json:"items"`
	NextCursor string   `json:"next_cursor,omitempty"`
}

type Alert struct {
	Kind            string     `json:"kind"`
	Destination     string     `json:"destination"`
	JobID           *string    `json:"job_id,omitempty"`
	KeyID           *string    `json:"key_id,omitempty"` // owned management resource ID, not credential data
	KeyAlias        *string    `json:"key_alias,omitempty"`
	ExpiresAt       *time.Time `json:"expires_at,omitempty"`
	RemainingPoints *string    `json:"remaining_points,omitempty"`
	PointsLimit     *string    `json:"points_limit,omitempty"`
}

type AlertList struct {
	Items     []Alert `json:"items"`
	Truncated bool    `json:"truncated"`
}

func (s *Service) Details(ctx context.Context, owner string, q DetailQuery) (DetailPage, error) {
	if s == nil || s.q == nil || !uuidPattern.MatchString(owner) || !validDetailQuery(q) {
		return DetailPage{}, ErrInvalid
	}
	if q.Limit == 0 {
		q.Limit = 20
	}
	q.Start, q.End, q.KeyID = q.Start.UTC(), q.End.UTC(), strings.ToLower(q.KeyID)
	q.OfferingID = strings.ToLower(q.OfferingID)
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	repo := repository{s.q}
	if q.ModelFilter != "" {
		var err error
		q.OfferingID, err = repo.resolveModelFilter(ctx, owner, q.ModelFilter)
		if err != nil {
			return DetailPage{}, err
		}
	}
	scope := cursorScope(strings.ToLower(owner), q)
	anchor, err := decodeCursor(q.Cursor, scope, q.Start, q.End)
	if err != nil {
		return DetailPage{}, err
	}
	if q.KeyID != "" {
		owned, err := repo.keyOwned(ctx, owner, q.KeyID)
		if err != nil {
			return DetailPage{}, err
		}
		if !owned {
			return DetailPage{}, ErrKeyNotFound
		}
	}
	if q.ModelFilter != "" && q.OfferingID == "" {
		return DetailPage{Items: []Detail{}}, nil
	}
	items, err := repo.details(ctx, owner, q, anchor)
	if err != nil {
		return DetailPage{}, err
	}
	result := DetailPage{Items: make([]Detail, 0, min(q.Limit, len(items)))}
	if len(items) > q.Limit {
		last := items[q.Limit-1]
		result.NextCursor = encodeCursor(last.OccurredAt, last.rowID, scope)
		items = items[:q.Limit]
	}
	for _, item := range items {
		result.Items = append(result.Items, item.Detail)
	}
	return result, nil
}

func (s *Service) Alerts(ctx context.Context, owner string) (AlertList, error) {
	if s == nil || s.q == nil || !uuidPattern.MatchString(owner) {
		return AlertList{}, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return (repository{s.q}).alerts(ctx, owner)
}

func validDetailQuery(q DetailQuery) bool {
	return (q.Kind == "calls" || q.Kind == "points") && q.Limit >= 0 && q.Limit <= 100 &&
		(q.KeyID == "" || uuidPattern.MatchString(q.KeyID)) &&
		(q.OfferingID == "" || uuidPattern.MatchString(q.OfferingID)) &&
		(q.ModelFilter == "" || (q.OfferingID == "" && filterPattern.MatchString(q.ModelFilter))) &&
		!q.Start.IsZero() && q.Start.Before(q.End) && q.End.Sub(q.Start) <= 24*time.Hour
}

func (q DetailQuery) Valid() bool { return validDetailQuery(q) }

// ValidCallNameFilter checks the legacy public filter before catalog lookup.
func ValidCallNameFilter(name string) bool {
	return utf8.ValidString(name) && utf8.RuneCountInString(name) <= 160 &&
		strings.TrimSpace(name) == name && strings.IndexFunc(name, unicode.IsControl) == -1
}

type cursorAnchor struct {
	at *time.Time
	id *string
}

func cursorScope(owner string, q DetailQuery) string {
	v := sha256.Sum256([]byte(strings.Join([]string{owner, q.Kind, q.Start.Format(time.RFC3339Nano),
		q.End.Format(time.RFC3339Nano), q.OfferingID, q.ModelFilter, q.KeyID}, "\n")))
	return hex.EncodeToString(v[:16])
}

func encodeCursor(at time.Time, id, scope string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(at.UTC().Format(time.RFC3339Nano) + "|" + id + "|" + scope))
}

func decodeCursor(raw, scope string, start, end time.Time) (cursorAnchor, error) {
	if raw == "" {
		return cursorAnchor{}, nil
	}
	if len(raw) > 160 {
		return cursorAnchor{}, ErrInvalid
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return cursorAnchor{}, ErrInvalid
	}
	parts := strings.Split(string(decoded), "|")
	if len(parts) != 3 || parts[2] != scope || !uuidPattern.MatchString(parts[1]) {
		return cursorAnchor{}, ErrInvalid
	}
	at, err := time.Parse(time.RFC3339Nano, parts[0])
	if err != nil || at.Before(start) || !at.Before(end) {
		return cursorAnchor{}, ErrInvalid
	}
	return cursorAnchor{at: &at, id: &parts[1]}, nil
}
