// Package jobs exposes user and operator task projections. Only operators can
// see upstream accounting amounts.
package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrInvalid  = errors.New("invalid job filter")
	ErrNotFound = errors.New("job not found")
)

// Queryer is the read-only subset shared by pgx.Tx and pgxpool.Pool. A
// transaction can supply it without duplicating the production projections.
type Queryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

type Service struct {
	pool         *pgxpool.Pool
	queryer      Queryer
	mediaResults TaskMediaResultResolver
}

func New(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

func (s *Service) Available() bool { return s != nil && s.pool != nil }

// NewWithQueryer runs production reads through queryer (for example, pgx.Tx).
// Pool remains the mandatory availability guard used by the HTTP handlers.
func NewWithQueryer(pool *pgxpool.Pool, queryer Queryer) *Service {
	if queryer == nil || nilQueryer(queryer) {
		return &Service{}
	}
	return &Service{pool: pool, queryer: queryer}
}

func nilQueryer(queryer Queryer) bool {
	v := reflect.ValueOf(queryer)
	switch v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return v.IsNil()
	}
	return false
}

func (s *Service) reader() Queryer {
	if s == nil || s.pool == nil {
		return nil
	}
	if s.queryer != nil {
		return s.queryer
	}
	return s.pool
}

type Page[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor"`
	// StatusCounts runs over the non-status filters, independent of pagination.
	StatusCounts map[string]int64   `json:"status_counts"`
	Summary      *GenerationSummary `json:"summary,omitempty"`
}

type GenerationSummary struct {
	All               int64 `json:"all"`
	InProgress        int64 `json:"in_progress"`
	DownloadAvailable int64 `json:"download_available"`
	Unfinished        int64 `json:"unfinished"`
}

// DownloadAvailable remains false until a vetted, owner-scoped result retrieval
// implementation verifies the upstream reference and platform retrieval deadline. Never proxy
// result_reference as an arbitrary URL.
type Generation struct {
	ID                  string                `json:"id"`
	OfferingID          string                `json:"-"`
	Type                string                `json:"type"`
	Model               string                `json:"model"`
	ModelID             string                `json:"model_id,omitempty"`
	Icon                string                `json:"icon,omitempty"`
	Status              string                `json:"status"`
	StatusReason        string                `json:"status_reason,omitempty"`
	DeliveryStatus      string                `json:"delivery_status"`
	SettlementStatus    string                `json:"settlement_status"`
	ChargedPoints       string                `json:"charged_points"`
	ActualChargedPoints *string               `json:"actual_charged_points"`
	RefundedPoints      string                `json:"refunded_points"`
	ReservedPoints      string                `json:"reserved_points"`
	DuePoints           *string               `json:"due_points"`
	CreatedAt           time.Time             `json:"created_at"`
	UpdatedAt           time.Time             `json:"updated_at"`
	DownloadAvailable   bool                  `json:"download_available"`
	ResultState         string                `json:"result_state,omitempty"`
	ResultExpiresAt     *time.Time            `json:"result_expires_at,omitempty"`
	Progress            *GenerationProgress   `json:"progress,omitempty"`
	Result              *TaskMediaResult      `json:"result,omitempty"`
	Error               *TaskError            `json:"error,omitempty"`
	Details             *GenerationDetails    `json:"details,omitempty"`
	MediaSummary        *MediaRequestSettings `json:"media_summary,omitempty"`
}

type AdminJob struct {
	ID                  string     `json:"id"`
	Username            string     `json:"username"`
	Type                string     `json:"type"`
	Model               string     `json:"model"`
	ModelID             string     `json:"model_id,omitempty"`
	Icon                string     `json:"icon,omitempty"`
	Status              string     `json:"status"`
	StatusReason        string     `json:"status_reason,omitempty"`
	DeliveryStatus      string     `json:"delivery_status"`
	ReviewReason        string     `json:"review_reason,omitempty"`
	SettlementStatus    string     `json:"settlement_status"`
	BillingStage        string     `json:"billing_stage"`
	ChargedPoints       string     `json:"charged_points"`
	ActualChargedPoints *string    `json:"actual_charged_points"`
	RefundedPoints      string     `json:"refunded_points"`
	Refundable          bool       `json:"refundable"`
	ReservedPoints      string     `json:"reserved_points"`
	DuePoints           *string    `json:"due_points"`
	UpstreamConsumeRaw  *string    `json:"upstream_consume_raw"`
	UpstreamRefundRaw   *string    `json:"upstream_refund_raw"`
	UpstreamNetUSD      *string    `json:"upstream_net_usd"`
	CreatedAt           time.Time  `json:"created_at"`
	ResultState         string     `json:"result_state,omitempty"`
	ResultExpiresAt     *time.Time `json:"result_expires_at,omitempty"`
}

// AdminMediaDetail supplements the operator list without adding any result
// retrieval information, user content, or extra billing data.
type AdminMediaDetail struct {
	ID                string               `json:"id"`
	Type              string               `json:"type"`
	Details           *GenerationDetails   `json:"details,omitempty"`
	UpstreamRequestID string               `json:"upstream_request_id,omitempty"`
	CanManuallySettle bool                 `json:"can_manually_settle,omitempty"`
	CanClose          bool                 `json:"can_close,omitempty"`
	Status            string               `json:"status,omitempty"`
	DeliveryStatus    string               `json:"delivery_status,omitempty"`
	BillingStage      string               `json:"billing_stage,omitempty"`
	SettlementStatus  string               `json:"settlement_status,omitempty"`
	StatusReason      string               `json:"status_reason,omitempty"`
	ReviewReason      string               `json:"review_reason,omitempty"`
	BillingDetails    *AdminBillingDetails `json:"billing_details,omitempty"`
	SettlementReason  string               `json:"settlement_reason,omitempty"`
	ResultState       string               `json:"result_state,omitempty"`
	ResultExpiresAt   *time.Time           `json:"result_expires_at,omitempty"`
}

type UserFilter struct {
	Type, Status      string
	DownloadAvailable bool
	APIKeyID          string
	IncludeSummary    bool
}

type AdminFilter struct {
	TaskID                 string
	Username, Type, Status string
	ModelID, OfferingID    string
	From, To               *time.Time
	SettlementStatus       string
	NeedsReview            bool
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
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// A cursor anchors the last visible row, rather than the lookahead row. The
// versioned wire format is unpadded base64url("v2|" + domain + "|" +
// filter digest + "|" + UTC RFC3339Nano + "|" + UUID). The digest binds a
// cursor to the exact effective filter without exposing owner IDs or filters.
// Reject noncanonical encodings so malformed and legacy offset cursors cannot
// accidentally acquire a different interpretation later.
type pageAnchor struct {
	createdAt time.Time
	id        string
}

const maxCursorLength = 192

type cursorScope struct {
	domain, digest string
}

func makeCursorScope(domain string, filters ...string) cursorScope {
	h := sha256.New()
	// Length-prefix every field, including the domain, so distinct filter
	// tuples cannot acquire the same byte representation.
	for _, field := range append([]string{domain}, filters...) {
		var size [4]byte
		binary.BigEndian.PutUint32(size[:], uint32(len(field)))
		_, _ = h.Write(size[:])
		_, _ = h.Write([]byte(field))
	}
	return cursorScope{domain: domain, digest: base64.RawURLEncoding.EncodeToString(h.Sum(nil)[:16])}
}

func userCursorScope(owner string, f UserFilter) cursorScope {
	owner = strings.ToLower(owner)
	if f.APIKeyID != "" {
		return makeCursorScope("user", owner, f.Type, f.Status, strconv.FormatBool(f.DownloadAvailable), strings.ToLower(f.APIKeyID))
	}
	if f.DownloadAvailable {
		return makeCursorScope("user", owner, f.Type, f.Status, "download_available")
	}
	if f.Status != "" {
		return makeCursorScope("user", owner, f.Type, f.Status)
	}
	// Keep unfiltered cursors valid across the addition of the new filters.
	return makeCursorScope("user", owner, f.Type)
}

func adminCursorScope(f AdminFilter) cursorScope {
	format := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.UTC().Format(time.RFC3339Nano)
	}
	parts := []string{strings.ToLower(f.Username), f.Type, f.Status, format(f.From), format(f.To),
		f.ModelID, strings.ToLower(f.OfferingID), f.SettlementStatus, strconv.FormatBool(f.NeedsReview)}
	if f.TaskID != "" {
		parts = append(parts, strings.ToLower(f.TaskID))
	}
	return makeCursorScope("admin", parts...)
}

func encodeCursor(t time.Time, id string, scope cursorScope) string {
	return base64.RawURLEncoding.EncodeToString([]byte("v2|" + scope.domain + "|" + scope.digest + "|" + t.UTC().Format(time.RFC3339Nano) + "|" + id))
}

func page(cursor string, limit int, scope cursorScope) (*pageAnchor, error) {
	if limit < 1 || limit > 100 || len(cursor) > maxCursorLength {
		return nil, ErrInvalid
	}
	if cursor == "" {
		return nil, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || base64.RawURLEncoding.EncodeToString(decoded) != cursor {
		return nil, ErrInvalid
	}
	parts := strings.Split(string(decoded), "|")
	if len(parts) != 5 || parts[0] != "v2" || parts[1] != scope.domain || parts[2] != scope.digest || !validID(parts[4]) || strings.ToLower(parts[4]) != parts[4] {
		return nil, ErrInvalid
	}
	t, err := time.Parse(time.RFC3339Nano, parts[3])
	if err != nil || t.Year() < 1 || t.Year() > 9999 || t.UTC().Format(time.RFC3339Nano) != parts[3] {
		return nil, ErrInvalid
	}
	return &pageAnchor{createdAt: t, id: parts[4]}, nil
}

func anchorArgs(anchor *pageAnchor) (*time.Time, *string) {
	if anchor == nil {
		return nil, nil
	}
	return &anchor.createdAt, &anchor.id
}

func safeUsername(s string) bool {
	if len(s) > 32 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

func validType(kind string) bool {
	return kind == "" || kind == "text" || kind == "image" || kind == "video"
}

func validStatus(status string) bool {
	switch status {
	case "", "reserved", "submitting", "queued", "running", "succeeded", "failed", "submit_unknown", "settlement_pending", "expired":
		return true
	default:
		return false
	}
}

func validAdminFilter(f AdminFilter) bool {
	switch f.SettlementStatus {
	case "", "not_applicable", "processing", "awaiting_evidence", "awaiting_bill", "pending", "settled", "failed", "awaiting_calculation", "awaiting_accounting":
	default:
		return false
	}
	return (f.TaskID == "" || validID(f.TaskID)) && safeUsername(f.Username) && safeModelIDFilter(f.ModelID) && validType(f.Type) && validStatus(f.Status) &&
		(f.OfferingID == "" || f.ModelID == "" && validID(f.OfferingID)) &&
		(f.From == nil || f.To == nil || f.From.Before(*f.To))
}

// Match catalog public identifiers while allowing an empty (unfiltered) value.
func safeModelIDFilter(s string) bool {
	if len(s) > 160 || !utf8.ValidString(s) || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if r < 0x21 || r == 0x7f {
			return false
		}
	}
	return true
}

func publicType(capability string) string {
	switch capability {
	case "image_generation", "image_edit":
		return "image"
	case "video_generation":
		return "video"
	default:
		return capability
	}
}

func (s *Service) UserList(ctx context.Context, owner string, f UserFilter, cursor string, limit int) (Page[Generation], error) {
	scope := userCursorScope(owner, f)
	anchor, err := page(cursor, limit, scope)
	if err != nil || !validID(owner) || (!validType(f.Type) && f.Type != "media") || (!validStatus(f.Status) && f.Status != "in_progress" && f.Status != "unfinished" && f.Status != "completed" && f.Status != "unknown") || (f.APIKeyID != "" && f.APIKeyID != "none" && !validID(f.APIKeyID)) || !s.Available() {
		return Page[Generation]{}, ErrInvalid
	}
	r := readRepository{q: s.reader()}
	var counts map[string]int64
	countSQL, keyCountSQL := userStatusCountsSQL, userKeyStatusCountsSQL
	if f.APIKeyID == "" {
		counts, err = r.statusCounts(ctx, countSQL, owner, f.Type, f.DownloadAvailable)
	} else {
		counts, err = r.statusCounts(ctx, keyCountSQL, owner, f.Type, f.DownloadAvailable, f.APIKeyID)
	}
	if err != nil {
		return Page[Generation]{}, err
	}
	items, err := r.userList(ctx, owner, f, anchor, limit+1)
	if err != nil {
		return Page[Generation]{}, err
	}
	p := Page[Generation]{Items: items, StatusCounts: counts}
	if f.IncludeSummary {
		summary, err := r.generationSummary(ctx, owner, f)
		if err != nil {
			return Page[Generation]{}, err
		}
		p.Summary = &summary
	}
	for i := range p.Items {
		p.Items[i].Type = publicType(p.Items[i].Type)
	}
	if len(p.Items) > limit {
		p.Items = p.Items[:limit]
		last := p.Items[len(p.Items)-1]
		p.NextCursor = encodeCursor(last.CreatedAt, last.ID, scope)
	}
	if err := s.projectMedia(ctx, owner, "", p.Items); err != nil {
		return Page[Generation]{}, err
	}
	return p, nil
}

func (s *Service) UserDetail(ctx context.Context, owner, id string) (Generation, error) {
	if !validID(owner) || !validID(id) || s == nil || s.pool == nil {
		return Generation{}, ErrInvalid
	}
	r := readRepository{q: s.reader()}
	j, err := r.userDetail(ctx, owner, id)
	return s.mediaDetail(ctx, owner, "", j, err)
}

func (s *Service) KeyDetail(ctx context.Context, owner, key, id string) (Generation, error) {
	if !validID(owner) || !validID(key) || !validID(id) || !s.Available() {
		return Generation{}, ErrInvalid
	}
	r := readRepository{q: s.reader()}
	j, err := r.keyDetail(ctx, owner, key, id)
	return s.mediaDetail(ctx, owner, key, j, err)
}

func publicDetail(j Generation, err error) (Generation, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return Generation{}, ErrNotFound
	}
	if err == nil {
		j.Type = publicType(j.Type)
	}
	return j, err
}

func (s *Service) AdminMediaDetail(ctx context.Context, id string) (AdminMediaDetail, error) {
	if !validID(id) || !s.Available() {
		return AdminMediaDetail{}, ErrInvalid
	}
	j, err := (readRepository{q: s.reader()}).adminMediaDetail(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return AdminMediaDetail{}, ErrNotFound
	}
	j.Type = publicType(j.Type)
	return j, err
}

func (s *Service) AdminGenerationDetail(ctx context.Context, id string) (AdminMediaDetail, error) {
	if !validID(id) || !s.Available() {
		return AdminMediaDetail{}, ErrInvalid
	}
	r := readRepository{q: s.reader()}
	j, err := r.adminUpstreamDetail(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return AdminMediaDetail{}, ErrNotFound
	}
	if err != nil {
		return AdminMediaDetail{}, err
	}
	j.Type = publicType(j.Type)
	if j.Type != "text" {
		media, err := s.AdminMediaDetail(ctx, id)
		if err != nil {
			return AdminMediaDetail{}, err
		}
		j.Details = media.Details
	}
	return j, nil
}

func (s *Service) AdminList(ctx context.Context, f AdminFilter, cursor string, limit int) (Page[AdminJob], error) {
	scope := adminCursorScope(f)
	anchor, err := page(cursor, limit, scope)
	if err != nil || !validAdminFilter(f) || s == nil || s.pool == nil {
		return Page[AdminJob]{}, ErrInvalid
	}
	r := readRepository{q: s.reader()}
	countSQL := adminStatusCountsSQL
	if f.SettlementStatus != "" {
		countSQL = adminBillingStatusCountsSQL
	}
	counts, err := r.statusCounts(ctx, countSQL, f.Username, f.Type, f.From, f.To, f.ModelID, f.OfferingID, f.SettlementStatus, f.NeedsReview, f.TaskID)
	if err != nil {
		return Page[AdminJob]{}, err
	}
	items, err := r.adminList(ctx, f, anchor, limit+1)
	if err != nil {
		return Page[AdminJob]{}, err
	}
	p := Page[AdminJob]{Items: items, StatusCounts: counts}
	for i := range p.Items {
		p.Items[i].Type = publicType(p.Items[i].Type)
	}
	if len(p.Items) > limit {
		p.Items = p.Items[:limit]
		last := p.Items[len(p.Items)-1]
		p.NextCursor = encodeCursor(last.CreatedAt, last.ID, scope)
	}
	return p, nil
}
