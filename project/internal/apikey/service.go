// Package apikey manages user-owned platform credentials. Never log or persist plaintext secrets.
package apikey

import (
	"context"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"ai-drama-studio-server/internal/models"
	"ai-drama-studio-server/internal/wallet"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrInvalid                  = errors.New("invalid API key request")
	ErrLimit                    = errors.New("API key count or point limit exceeded")
	ErrNotFound                 = errors.New("API key not found")
	ErrInactive                 = errors.New("API key inactive or expired")
	ErrModel                    = errors.New("model not allowed for API key")
	ErrOptionalLimitUnavailable = errors.New("API key optional points limit migration required")
)

// CreateInputError contains a fixed, safe message for the creation form.
type CreateInputError string

func (e CreateInputError) Error() string { return string(e) }
func (e CreateInputError) Unwrap() error { return ErrInvalid }

// Service requires a migrated PostgreSQL database. Callers must supply an
// authenticated session user ID for management, never a user ID from the body.
type Service struct {
	db            *pgxpool.Pool
	jobQueryer    Queryer
	jobQueryerSet bool
	recovery      cipher.AEAD
}

func New(pool *pgxpool.Pool) *Service { return &Service{db: pool} }

// Queryer is the read-only pgx surface used by the read repository.
// A pgx.Tx can be injected to read JobSummaries inside the caller's transaction.
type Queryer interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

// NewWithJobQueryer scopes JobSummaries reads to queryer. Supplying a nil
// queryer fails closed instead of falling back to the pool.
func NewWithJobQueryer(pool *pgxpool.Pool, queryer Queryer) *Service {
	return &Service{db: pool, jobQueryer: queryer, jobQueryerSet: true}
}

func (s *Service) jobReader() Queryer {
	if s == nil || s.db == nil {
		return nil
	}
	if !s.jobQueryerSet {
		return s.db
	}
	if s.jobQueryer == nil {
		return nil
	}
	v := reflect.ValueOf(s.jobQueryer)
	if (v.Kind() == reflect.Chan || v.Kind() == reflect.Func || v.Kind() == reflect.Interface || v.Kind() == reflect.Map || v.Kind() == reflect.Pointer || v.Kind() == reflect.Slice) && v.IsNil() {
		return nil
	}
	return s.jobQueryer
}

type CreateInput struct {
	Alias              string
	AllowedOfferingIDs []string
	PointsLimit        string     // empty means unlimited; otherwise a positive decimal with at most six fractional places
	ExpiresAt          *time.Time // nil means permanent
}

const (
	ModelAccessAll       = "all"
	ModelAccessAllowlist = "allowlist"
)

func modelAccessMode(ids []string) string {
	if len(ids) == 0 {
		return ModelAccessAll
	}
	return ModelAccessAllowlist
}

type Key struct {
	ID                 string     `json:"key_id"`
	UserID             string     `json:"-"`
	Alias              string     `json:"alias"`
	Prefix             string     `json:"prefix"`
	PointsLimit        *string    `json:"points_limit"`
	ConsumedPoints     string     `json:"consumed_points"`
	ReservedPoints     string     `json:"reserved_points"`
	Status             string     `json:"status"`
	ExpiresAt          *time.Time `json:"expires_at"`
	CreatedAt          time.Time  `json:"created_at"`
	ModelAccessMode    string     `json:"model_access_mode"`
	AllowedModelsCount int        `json:"allowed_models_count"`
}

type Created struct {
	Key
	Secret string `json:"secret"` // only in this return value; never cache it in idempotency_requests
}

func validateCreate(in CreateInput, now time.Time) (*string, error) {
	if in.Alias != strings.TrimSpace(in.Alias) || len(in.Alias) == 0 || len(in.Alias) > 80 || strings.ContainsAny(in.Alias, "\x00\r\n") {
		return nil, CreateInputError("请输入有效的 API Key 别名（最多 80 字节）")
	}
	if len(in.AllowedOfferingIDs) > 100 {
		return nil, CreateInputError("最多选择 100 个可用模型；不选表示全部可用模型")
	}
	if in.ExpiresAt != nil && !in.ExpiresAt.After(now) {
		return nil, CreateInputError("到期时间必须晚于当前时间")
	}
	var limit *string
	if in.PointsLimit != "" {
		amount, err := wallet.ParseAmount(in.PointsLimit)
		if err != nil || amount.Sign() <= 0 {
			return nil, CreateInputError("积分上限须为正数，最多六位小数；留空表示不限额")
		}
		normalized := amount.String()
		limit = &normalized
	}
	if _, err := normalizeModelSelection(in.AllowedOfferingIDs); err != nil {
		return nil, CreateInputError("模型选择无效或重复，请刷新模型目录后重新选择")
	}
	return limit, nil
}

func validUUID(s string) bool {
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
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

func newSecret() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "sk-" + base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func hash(secret string) [32]byte { return sha256.Sum256([]byte(secret)) }

// Create locks the user row, serializing simultaneous creation for a user.
// Paused keys count toward 10; expired and revoked keys do not.
func (s *Service) Create(ctx context.Context, userID string, in CreateInput) (Created, error) {
	var out Created
	if s == nil || s.db == nil || !validUUID(userID) {
		return out, ErrInvalid
	}
	limit, err := validateCreate(in, time.Now().UTC())
	if err != nil {
		return out, err
	}
	ids, err := normalizeModelSelection(in.AllowedOfferingIDs)
	if err != nil {
		return out, err
	}
	secret, err := newSecret()
	if err != nil {
		return out, err
	}
	id, err := newUUID()
	if err != nil {
		return out, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	repo := writeRepository{q: tx}
	status, err := repo.lockUser(ctx, userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return out, ErrNotFound
		}
		return out, err
	}
	if status != "active" {
		return out, ErrInactive
	}
	count, err := repo.countKeys(ctx, userID)
	if err != nil {
		return out, err
	}
	if count >= 10 {
		return out, ErrLimit
	}
	if len(ids) > 0 {
		eligible, err := models.EligibleIDs(ctx, tx, ids, time.Now().UTC())
		if err != nil || len(eligible) != len(ids) {
			return out, ErrModel
		}
	}
	digest := hash(secret)
	out.Key = Key{ID: id, UserID: userID, Alias: in.Alias, Prefix: secret[:15], PointsLimit: limit, ConsumedPoints: "0.000000", ReservedPoints: "0.000000", Status: "active", ExpiresAt: in.ExpiresAt, ModelAccessMode: modelAccessMode(ids), AllowedModelsCount: len(ids)}
	if out.CreatedAt, err = repo.insertKey(ctx, out.Key, digest); err != nil {
		var dbError *pgconn.PgError
		if limit == nil && errors.As(err, &dbError) && dbError.Code == "23502" && dbError.TableName == "api_keys" && dbError.ColumnName == "points_limit" {
			return Created{}, ErrOptionalLimitUnavailable
		}
		return Created{}, err
	}
	if s.recovery != nil {
		ready, err := repo.recoveryAvailable(ctx)
		if err != nil {
			return Created{}, err
		}
		if ready {
			sealed, err := s.sealSecret(userID, id, secret)
			if err != nil {
				return Created{}, err
			}
			if err := repo.saveSecret(ctx, userID, id, sealed); err != nil {
				return Created{}, err
			}
		}
	}
	for _, offering := range ids {
		if err = repo.insertAllowedModel(ctx, id, offering); err != nil {
			return Created{}, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return Created{}, err
	}
	out.Secret = secret
	return out, nil
}

// Authenticate resolves ownership and status using only the full secret digest.
// It deliberately does not check membership: model-call middleware must check
// activation and wallet separately. Historical owned-job reads may outlive Key expiry.
func (s *Service) Authenticate(ctx context.Context, secret string) (Key, error) {
	var k Key
	if !validSecret(secret) {
		return k, ErrNotFound
	}
	if s == nil || s.db == nil {
		return k, ErrInvalid
	}
	digest := hash(secret)
	k, err := (writeRepository{q: s.db}).authenticate(ctx, digest)
	if errors.Is(err, pgx.ErrNoRows) {
		return Key{}, ErrNotFound
	}
	if err != nil {
		return Key{}, err
	}
	if k.Status != "active" || (k.ExpiresAt != nil && !k.ExpiresAt.After(time.Now().UTC())) {
		return Key{}, ErrInactive
	}
	err = (writeRepository{q: s.db}).updateLastUsed(ctx, k.ID)
	return k, err
}

// ValidSecret checks the shape of both issued formats without authenticating the key.
func ValidSecret(s string) bool { return validSecret(s) }

func validSecret(s string) bool {
	for _, prefix := range []string{"sk-", "ads_sk_"} {
		if len(s) == len(prefix)+43 && strings.HasPrefix(s, prefix) {
			b, err := base64.RawURLEncoding.Strict().DecodeString(s[len(prefix):])
			return err == nil && len(b) == 32
		}
	}
	return false
}

// AuthorizeModel must be called for every new quote/submission; previously
// authenticated Key state can change. Current reviewed publication is required.
func (s *Service) AuthorizeModel(ctx context.Context, keyID, userID, offeringID string) error {
	if s == nil || s.db == nil || !validUUID(keyID) || !validUUID(userID) || !validUUID(offeringID) {
		return ErrInvalid
	}
	eligible, err := models.EligibleIDs(ctx, s.db, []string{offeringID}, time.Now().UTC())
	if err != nil || !eligible[offeringID] {
		return ErrModel
	}
	allowed, err := (writeRepository{q: s.db}).authorizeModel(ctx, time.Now().UTC(), keyID, userID, offeringID)
	if err != nil {
		return ErrModel
	}
	if !allowed {
		return ErrModel
	}
	return nil
}

// AllowedOfferings returns identifiers only, for intersection with the public
// published/priced/tested catalog assembled by the model module.
func (s *Service) AllowedOfferings(ctx context.Context, userID, keyID string) ([]string, error) {
	if !validUUID(userID) || !validUUID(keyID) {
		return nil, ErrInvalid
	}
	// Neither mode may advertise a model withdrawn from the public
	// catalog since the Key was created.
	eligible, err := models.EligibleIDs(ctx, s.db, nil, time.Now().UTC())
	if err != nil {
		return nil, ErrModel
	}
	ids, err := (readRepository{q: s.db}).allowedOfferings(ctx, userID, keyID)
	if err != nil {
		return nil, ErrModel
	}
	filtered := []string{}
	for _, id := range ids {
		if eligible[id] {
			filtered = append(filtered, id)
		}
	}
	return filtered, nil
}

// SetStatus pauses or resumes a Key owned by the session user.
func (s *Service) SetStatus(ctx context.Context, userID, keyID, action string) error {
	if s == nil || s.db == nil || !validUUID(userID) || !validUUID(keyID) {
		return ErrInvalid
	}
	from, to := "active", "paused"
	if action == "resume" {
		from, to = "paused", "active"
	} else if action != "pause" {
		return ErrInvalid
	}
	rows, tagErr := (writeRepository{q: s.db}).setStatus(ctx, userID, keyID, from, to)
	if tagErr != nil {
		return tagErr
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

// Delete permanently disables new authentication without deleting the row.
// Keep the legacy status and timestamp so job, settlement and stats links survive.
func (s *Service) Delete(ctx context.Context, userID, keyID string) error {
	if s == nil || s.db == nil || !validUUID(userID) || !validUUID(keyID) {
		return ErrInvalid
	}
	rows, err := (writeRepository{q: s.db}).softDelete(ctx, userID, keyID)
	if err == nil && rows == 0 {
		return ErrNotFound
	}
	return err
}

// ReserveTx belongs in the SAME wallet transaction. Lock order: wallet row
// first, then API Key row; reserve wallet and Key before any upstream request.
// A conditional UPDATE is atomic even when many workers reserve concurrently.
func ReserveTx(ctx context.Context, tx pgx.Tx, userID, keyID, offeringID string, amount wallet.Amount) error {
	if nilWriteQueryer(tx) || !validUUID(userID) || !validUUID(keyID) || !validUUID(offeringID) || amount.Sign() < 0 {
		return ErrInvalid
	}
	eligible, err := models.EligibleIDs(ctx, tx, []string{offeringID}, time.Now().UTC())
	if err != nil || !eligible[offeringID] {
		return ErrModel
	}
	rows, err := (writeRepository{q: tx}).reserve(ctx, time.Now().UTC(), keyID, userID, offeringID, amount.String())
	if err != nil {
		return ErrModel
	}
	if rows != 1 {
		return ErrLimit
	}
	return nil
}

// ChargePostpayTx charges verified usage for a previously admitted job. The
// caller holds its job and wallet locks. Current Key status affects admission;
// existing jobs still settle against the Key's remaining points limit.
func ChargePostpayTx(ctx context.Context, tx pgx.Tx, userID, keyID string, charge wallet.Amount) error {
	if nilWriteQueryer(tx) || !validUUID(userID) || !validUUID(keyID) || charge.Sign() < 0 {
		return ErrInvalid
	}
	rows, err := (writeRepository{q: tx}).chargePostpay(ctx, keyID, userID, charge.String())
	if err != nil {
		return err
	}
	if rows != 1 {
		return ErrLimit
	}
	return nil
}

// ChargeAcceptedXiaoxiaoTx records a response charge or verified statement
// debit for an already accepted Xiaoxiao job. The caller owns idempotency and
// holds the job and wallet locks. This neither changes the configured limit nor
// authorizes new requests: admission still checks the actual unadjusted limit.
func ChargeAcceptedXiaoxiaoTx(ctx context.Context, tx pgx.Tx, userID, keyID string, charge wallet.Amount) error {
	return chargeAcceptedLiability(ctx, tx, userID, keyID, charge)
}

// ChargeAcceptedAICostTx applies the same accepted-liability policy to an
// AICost job; no new admissions or changes to the configured limit are allowed.
func ChargeAcceptedAICostTx(ctx context.Context, tx pgx.Tx, userID, keyID string, charge wallet.Amount) error {
	return chargeAcceptedLiability(ctx, tx, userID, keyID, charge)
}

func chargeAcceptedLiability(ctx context.Context, tx pgx.Tx, userID, keyID string, charge wallet.Amount) error {
	if nilWriteQueryer(tx) || !validUUID(userID) || !validUUID(keyID) || charge.Sign() < 0 {
		return ErrInvalid
	}
	rows, err := (writeRepository{q: tx}).chargeAcceptedXiaoxiao(ctx, keyID, userID, charge.String())
	if err != nil {
		return err
	}
	if rows != 1 {
		return ErrNotFound
	}
	return nil
}

// SettleTx transfers the original reservation to consumption exactly once in
// the caller's wallet reservation state transition. Caller locks the unique
// wallet_reservations row and verifies status=reserved before calling this.
func SettleTx(ctx context.Context, tx pgx.Tx, userID, keyID string, reserved, charged wallet.Amount) error {
	if nilWriteQueryer(tx) || !validUUID(userID) || !validUUID(keyID) || reserved.Sign() < 0 || charged.Sign() < 0 || charged.Cmp(reserved) > 0 {
		return ErrInvalid
	}
	rows, err := (writeRepository{q: tx}).settle(ctx, keyID, userID, reserved.String(), charged.String())
	if err != nil {
		return err
	}
	if rows != 1 {
		return ErrNotFound
	}
	return nil
}

// ReleaseTx reverses a reservation on unequivocal failure, never adding usage.
func ReleaseTx(ctx context.Context, tx pgx.Tx, userID, keyID string, reserved wallet.Amount) error {
	if nilWriteQueryer(tx) || !validUUID(userID) || !validUUID(keyID) || reserved.Sign() < 0 {
		return ErrInvalid
	}
	rows, err := (writeRepository{q: tx}).release(ctx, keyID, userID, reserved.String())
	if err != nil {
		return err
	}
	if rows != 1 {
		return ErrNotFound
	}
	return nil
}

// List returns only the session owner's metadata and settled consumption.
// Month boundaries are supplied by the HTTP layer in its configured platform
// time zone; totals come from settled jobs, not guessed usage dimensions.
type Summary struct {
	Key
	ConsumedThisMonth string `json:"consumed_this_month"`
}

func (s *Service) List(ctx context.Context, userID string, monthStart, nextMonth time.Time) ([]Summary, error) {
	if !validUUID(userID) || !monthStart.Before(nextMonth) {
		return nil, ErrInvalid
	}
	return (readRepository{q: s.db}).list(ctx, userID, monthStart, nextMonth)
}

// ModelUsage is deliberately limited to public dimensions and settled jobs;
// it does not return upstream cost, private prompts or raw input.
type ModelUsage struct {
	OfferingID     string `json:"offering_id"`
	PublicModelID  string `json:"public_model_id"`
	Jobs           int64  `json:"jobs"`
	ChargedPoints  string `json:"charged_points"`
	RefundedPoints string `json:"refunded_points"`
}

func (s *Service) Usage(ctx context.Context, userID, keyID string) ([]ModelUsage, error) {
	if !validUUID(userID) || !validUUID(keyID) {
		return nil, ErrInvalid
	}
	repo := readRepository{q: s.db}
	exists, err := repo.usageOwner(ctx, userID, keyID)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	return repo.usage(ctx, userID, keyID)
}

// JobSummary contains only public job metadata and point totals. In particular,
// public_input_summary is not safe to expose because it may describe user input.
type JobSummary struct {
	ID             string    `json:"id"`
	OfferingID     string    `json:"-"`
	PublicModelID  string    `json:"public_model_id"`
	Type           string    `json:"type"`
	Status         string    `json:"status"`
	CreatedAt      time.Time `json:"created_at"`
	ChargedPoints  string    `json:"charged_points"`
	RefundedPoints string    `json:"refunded_points"`
}

type JobSummaryPage struct {
	Items      []JobSummary `json:"items"`
	NextCursor string       `json:"next_cursor"`
}

// The v2 cursor binds a keyset anchor to this exact (owner,key) pair. The
// length-prefixed SHA-256 scope avoids disclosing identifiers in the cursor.
func jobSummaryScope(userID, keyID string) string {
	h := sha256.New()
	for _, part := range []string{"api-key-job-summaries-v2", strings.ToLower(userID), strings.ToLower(keyID)} {
		var size [4]byte
		binary.BigEndian.PutUint32(size[:], uint32(len(part)))
		_, _ = h.Write(size[:])
		_, _ = h.Write([]byte(part))
	}
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil)[:16])
}

func encodeJobSummaryCursor(userID, keyID string, createdAt time.Time, id string) string {
	data := "v2|" + jobSummaryScope(userID, keyID) + "|" + createdAt.UTC().Format(time.RFC3339Nano) + "|" + id
	return base64.RawURLEncoding.EncodeToString([]byte(data))
}

func decodeJobSummaryCursor(cursor, userID, keyID string) (*time.Time, *string, error) {
	if cursor == "" {
		return nil, nil, nil
	}
	if len(cursor) > 192 {
		return nil, nil, ErrInvalid
	}
	decoded, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || base64.RawURLEncoding.EncodeToString(decoded) != cursor {
		return nil, nil, ErrInvalid
	}
	parts := strings.Split(string(decoded), "|")
	if len(parts) != 4 || parts[0] != "v2" || parts[1] != jobSummaryScope(userID, keyID) || !validUUID(parts[3]) || strings.ToLower(parts[3]) != parts[3] {
		return nil, nil, ErrInvalid
	}
	createdAt, err := time.Parse(time.RFC3339Nano, parts[2])
	if err != nil || createdAt.UTC().Format(time.RFC3339Nano) != parts[2] {
		return nil, nil, ErrInvalid
	}
	id := parts[3]
	return &createdAt, &id, nil
}

// JobSummaries reads only jobs created with the specified owned API key.
// Keyset paging is stable against new jobs (but not deletion of existing jobs).
// The cursor is opaque, versioned, and invalid for any other owner or key.
func (s *Service) JobSummaries(ctx context.Context, userID, keyID, cursor string, limit int) (JobSummaryPage, error) {
	page := JobSummaryPage{Items: []JobSummary{}}
	if s == nil || s.db == nil || !validUUID(userID) || !validUUID(keyID) || limit < 1 || limit > 100 {
		return page, ErrInvalid
	}
	reader := s.jobReader()
	if reader == nil {
		return page, ErrInvalid
	}
	repo := readRepository{q: reader}
	exists, err := repo.checkJobSummaryOwner(ctx, userID, keyID)
	if err != nil {
		return page, err
	}
	if !exists {
		return page, ErrNotFound
	}
	createdAt, id, err := decodeJobSummaryCursor(cursor, userID, keyID)
	if err != nil {
		return page, err
	}
	items, err := repo.jobSummaries(ctx, userID, keyID, createdAt, id, limit+1)
	if err != nil {
		return JobSummaryPage{}, err
	}
	page.Items = items
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		last := page.Items[limit-1]
		page.NextCursor = encodeJobSummaryCursor(userID, keyID, last.CreatedAt, last.ID)
	}
	return page, nil
}
