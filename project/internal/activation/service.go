// Package activation implements one-use membership codes and their queued entitlements.
// API handlers must authenticate the caller before passing its trusted identity here.
package activation

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	ErrInvalid     = errors.New("invalid activation request")
	ErrUnavailable = errors.New("activation code unavailable")
	ErrInactive    = errors.New("account unavailable")
	ErrNotEntitled = errors.New("membership inactive")
	// A committed request does not replay plaintext. Query inventory (for an
	// unused stock code) or redemption history instead of generating anew.
	ErrAlreadyCommitted    = errors.New("already committed, query history")
	ErrIdempotencyConflict = errors.New("idempotency key reused with different parameters or invalid state")
	// On a transport failure during COMMIT the server cannot tell whether the
	// transaction committed. Retry with the same key, never a different key.
	ErrCommitUnknown = errors.New("activation commit outcome unknown; retry with same key or query history")
)

type Duration string

const (
	OneDay    Duration = "1d"
	SevenDays Duration = "7d"
	OneMonth  Duration = "1mo"
	OneYear   Duration = "1y"
)

// Never persist or log Plaintext. Inventory recovery uses authenticated encryption.
type Code struct {
	ID        string
	Plaintext string
	Prefix    string
	Duration  Duration
}

type Redemption struct {
	ID            string
	CodeID        string
	CodePrefix    string
	Duration      Duration
	UserID        string
	QueuePosition int
	RedeemedAt    time.Time
	EffectiveAt   time.Time
	ExpiresAt     time.Time
}

type Status struct {
	Active        bool
	ExpiresAt     *time.Time
	RedeemedCount int64
}

type CodeRecord struct {
	ID             string
	Prefix         string
	Code           string `json:"Code,omitempty"`
	Duration       Duration
	Status         string
	IntendedUserID *string
	RedeemedUserID *string
	RedeemedAt     *time.Time
	CreatedAt      time.Time
}

// CursorPage contains one bounded keyset page and an opaque continuation token.
type CursorPage[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor"`
}

type Service struct {
	db   activationDB
	keys *codeKeys
}

type activationDB interface {
	Queryer
	QueryRow(context.Context, string, ...any) pgx.Row
	BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error)
}

// New is for readers and legacy redemption. NewWithSecret is required to issue codes.
func New(pool activationDB) *Service { return &Service{db: pool} }

func (s *Service) Available() bool { return s != nil && s.db != nil }

func validDuration(d Duration) bool {
	return d == OneDay || d == SevenDays || d == OneMonth || d == OneYear
}

// End applies UTC calendar arithmetic. For months/years the day is clamped to
// the destination month's last day (not Go AddDate's overflow normalization).
func End(start time.Time, d Duration) (time.Time, error) {
	start = start.UTC()
	switch d {
	case OneDay:
		return start.AddDate(0, 0, 1), nil
	case SevenDays:
		return start.AddDate(0, 0, 7), nil
	case OneMonth:
		return addClamped(start, 0, 1), nil
	case OneYear:
		return addClamped(start, 1, 0), nil
	default:
		return time.Time{}, ErrInvalid
	}
}

func addClamped(start time.Time, years, months int) time.Time {
	y, m, day := start.Date()
	target := time.Date(y+years, m+time.Month(months), 1, start.Hour(), start.Minute(), start.Second(), start.Nanosecond(), time.UTC)
	last := time.Date(target.Year(), target.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
	if day > last {
		day = last
	}
	return time.Date(target.Year(), target.Month(), day, start.Hour(), start.Minute(), start.Second(), start.Nanosecond(), time.UTC)
}

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}

func validateLegacyCode(plain string) bool {
	if len(plain) != 68 || plain[:4] != "ADS-" {
		return false
	}
	_, err := hex.DecodeString(plain[4:])
	return err == nil
}

// Create generates an unbound code.
func (s *Service) Create(ctx context.Context, operatorID string, d Duration) (Code, error) {
	if !validDuration(d) || operatorID == "" {
		return Code{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Code{}, err
	}
	defer tx.Rollback(ctx)
	if err := requireOperator(ctx, tx, operatorID); err != nil {
		return Code{}, err
	}
	code, err := s.insertCode(ctx, tx, operatorID, "", d)
	if err != nil {
		return Code{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Code{}, err
	}
	return code, nil
}

// CreateForUser atomically issues a fresh code and redeems it for that user.
func (s *Service) CreateForUser(ctx context.Context, operatorID, userID string, d Duration) (Code, Redemption, error) {
	if !validDuration(d) || operatorID == "" || userID == "" {
		return Code{}, Redemption{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Code{}, Redemption{}, err
	}
	defer tx.Rollback(ctx)
	if err := requireOperator(ctx, tx, operatorID); err != nil {
		return Code{}, Redemption{}, err
	}
	// Same lock order as Redeem: user, then code. It serializes queue positions.
	if err := lockUser(ctx, tx, userID); err != nil {
		return Code{}, Redemption{}, err
	}
	code, err := s.insertCode(ctx, tx, operatorID, userID, d)
	if err != nil {
		return Code{}, Redemption{}, err
	}
	record, err := s.redeemLocked(ctx, tx, userID, code.Plaintext)
	if err != nil {
		return Code{}, Redemption{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Code{}, Redemption{}, err
	}
	return code, record, nil
}

const (
	createOperation        = "activation.code.create"
	createForUserOperation = "activation.code.create_for_user"
)

func validIdempotencyKey(key string) bool {
	if key == "" || len(key) > 128 || strings.TrimSpace(key) != key {
		return false
	}
	for _, c := range key {
		if c < 32 || c == 127 {
			return false
		}
	}
	return true
}

func requestFingerprint(userID string, d Duration) string {
	// A structured encoding prevents ambiguous concatenation of request fields.
	b, _ := json.Marshal([]string{userID, string(d)})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// registerCreation must run before locking the user or code. The unique index
// serializes concurrent requests sharing the operator, operation and key.
// A committed "processing" row must never be treated as a fresh request.
func registerCreation(ctx context.Context, tx pgx.Tx, operatorID, operation, key, fingerprint string) error {
	id, err := newID()
	if err != nil {
		return err
	}
	repo := writeRepository{tx: tx}
	if err := repo.insertCreation(ctx, id, operatorID, operation, key, fingerprint); err != nil {
		return err
	}
	currentID, currentFingerprint, status, err := repo.lockCreation(ctx, operatorID, operation, key)
	if err != nil {
		return err
	}
	if currentFingerprint != fingerprint {
		return ErrIdempotencyConflict
	}
	if status == "succeeded" {
		return ErrAlreadyCommitted
	}
	if currentID != id || status != "processing" {
		return ErrIdempotencyConflict
	}
	return nil
}

func finishCreation(ctx context.Context, tx pgx.Tx, operatorID, operation, key, codeID string) error {
	tag, err := (writeRepository{tx: tx}).finishCreation(ctx, operatorID, operation, key, codeID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrIdempotencyConflict
	}
	return nil
}

// CreateWithKey creates an inventory code once per operator/key. The complete
// plaintext is never stored in or replayed from the idempotency record. Keep
// the record for the lifetime of retry safety.
func (s *Service) CreateWithKey(ctx context.Context, operatorID string, d Duration, key string) (Code, error) {
	if !validDuration(d) || operatorID == "" || !validIdempotencyKey(key) || s == nil || s.db == nil {
		return Code{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Code{}, err
	}
	defer tx.Rollback(ctx)
	if err := requireOperator(ctx, tx, operatorID); err != nil {
		return Code{}, err
	}
	if err := registerCreation(ctx, tx, operatorID, createOperation, key, requestFingerprint("", d)); err != nil {
		return Code{}, err
	}
	code, err := s.insertCode(ctx, tx, operatorID, "", d)
	if err != nil {
		return Code{}, err
	}
	if err := finishCreation(ctx, tx, operatorID, createOperation, key, code.ID); err != nil {
		return Code{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Code{}, fmt.Errorf("%w: %v", ErrCommitUnknown, err)
	}
	return code, nil
}

// CreateForUserWithKey issues and redeems once per operator/key. Acquire the
// idempotency row before the user row; Redeem only locks user then code, so
// there is no inverse idempotency/user lock path in this service.
func (s *Service) CreateForUserWithKey(ctx context.Context, operatorID, userID string, d Duration, key string) (Code, Redemption, error) {
	if !validDuration(d) || operatorID == "" || userID == "" || !validIdempotencyKey(key) || s == nil || s.db == nil {
		return Code{}, Redemption{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Code{}, Redemption{}, err
	}
	defer tx.Rollback(ctx)
	if err := requireOperator(ctx, tx, operatorID); err != nil {
		return Code{}, Redemption{}, err
	}
	if err := registerCreation(ctx, tx, operatorID, createForUserOperation, key, requestFingerprint(userID, d)); err != nil {
		return Code{}, Redemption{}, err
	}
	if err := lockUser(ctx, tx, userID); err != nil {
		return Code{}, Redemption{}, err
	}
	code, err := s.insertCode(ctx, tx, operatorID, userID, d)
	if err != nil {
		return Code{}, Redemption{}, err
	}
	record, err := s.redeemLocked(ctx, tx, userID, code.Plaintext)
	if err != nil {
		return Code{}, Redemption{}, err
	}
	if err := finishCreation(ctx, tx, operatorID, createForUserOperation, key, code.ID); err != nil {
		return Code{}, Redemption{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Code{}, Redemption{}, fmt.Errorf("%w: %v", ErrCommitUnknown, err)
	}
	return code, record, nil
}

func requireOperator(ctx context.Context, tx pgx.Tx, id string) error {
	active, err := (writeRepository{tx: tx}).operatorActive(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInactive
		}
		return err
	}
	if !active {
		return ErrInactive
	}
	return nil
}

func lockUser(ctx context.Context, tx pgx.Tx, id string) error {
	active, err := (writeRepository{tx: tx}).lockUser(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInactive
		}
		return err
	}
	if !active {
		return ErrInactive
	}
	return nil
}

func (s *Service) insertCode(ctx context.Context, tx pgx.Tx, operatorID, userID string, d Duration) (Code, error) {
	if s.keys == nil {
		return Code{}, errors.New("activation code keys are not configured")
	}
	id, err := newID()
	if err != nil {
		return Code{}, err
	}
	for attempts := 0; attempts < 8; attempts++ {
		plain, err := generateShortCode()
		if err != nil {
			return Code{}, err
		}
		hash := keyedDigest(s.keys.lookup[:], plain)
		// A bound code is consumed in this transaction and never needs recovery.
		var ciphertext []byte
		if userID == "" {
			ciphertext, err = s.keys.seal(id, plain)
			if err != nil {
				return Code{}, err
			}
		}
		prefix := plain[:2] + "********"
		inserted, err := (writeRepository{tx: tx}).insertCode(ctx, id, hash, prefix, d, operatorID, userID, ciphertext)
		if err != nil {
			return Code{}, err
		}
		if inserted {
			return Code{ID: id, Plaintext: plain, Prefix: prefix, Duration: d}, nil
		}
	}
	return Code{}, errors.New("activation code allocation exhausted retries")
}

// Redeem serializes all redemptions for the same user and uses the database clock
// after obtaining the lock, so waiting requests cannot backdate their start.
func (s *Service) Redeem(ctx context.Context, userID, plain string) (Redemption, error) {
	digest, err := s.codeDigest(plain)
	if userID == "" || err != nil {
		return Redemption{}, ErrUnavailable
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return Redemption{}, err
	}
	defer tx.Rollback(ctx)
	if err := lockUser(ctx, tx, userID); err != nil {
		return Redemption{}, err
	}
	r, err := redeemDigestLocked(ctx, tx, userID, digest)
	if err != nil {
		return Redemption{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Redemption{}, err
	}
	return r, nil
}

func (s *Service) redeemLocked(ctx context.Context, tx pgx.Tx, userID, plain string) (Redemption, error) {
	hash, err := s.codeDigest(plain)
	if err != nil {
		return Redemption{}, err
	}
	return redeemDigestLocked(ctx, tx, userID, hash)
}

func redeemDigestLocked(ctx context.Context, tx pgx.Tx, userID string, hash [32]byte) (Redemption, error) {
	repo := writeRepository{tx: tx}
	code, err := repo.lockCode(ctx, hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return Redemption{}, ErrUnavailable
	}
	if err != nil {
		return Redemption{}, err
	}
	if code.status != "unused" || (code.intended != nil && *code.intended != userID) {
		return Redemption{}, ErrUnavailable
	}
	now, err := repo.clock(ctx)
	if err != nil {
		return Redemption{}, err
	}
	lastPosition, lastExpiry, err := repo.lastQueue(ctx, userID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Redemption{}, err
	}
	if lastPosition >= 1<<31-1 {
		return Redemption{}, ErrInvalid
	}
	start, end, err := queuePeriod(now, lastExpiry, Duration(code.duration))
	if err != nil {
		return Redemption{}, err
	}
	id, err := newID()
	if err != nil {
		return Redemption{}, err
	}
	err = repo.insertRedemption(ctx, id, code.id, userID, lastPosition+1, now, start, end)
	if err != nil {
		return Redemption{}, err
	}
	updated, err := repo.markCodeRedeemed(ctx, code.id)
	if err != nil {
		return Redemption{}, err
	}
	if updated.RowsAffected() != 1 {
		return Redemption{}, ErrUnavailable
	}
	err = repo.upsertEntitlement(ctx, userID, end, id)
	if err != nil {
		return Redemption{}, err
	}
	return Redemption{ID: id, CodeID: code.id, CodePrefix: code.prefix, Duration: Duration(code.duration), UserID: userID,
		QueuePosition: int(lastPosition + 1), RedeemedAt: now.UTC(), EffectiveAt: start, ExpiresAt: end}, nil
}

func queuePeriod(now time.Time, lastExpiry *time.Time, d Duration) (time.Time, time.Time, error) {
	start := now.UTC()
	if lastExpiry != nil && lastExpiry.After(start) {
		start = lastExpiry.UTC()
	}
	end, err := End(start, d)
	return start, end, err
}

// Membership uses the database clock, never client time. It is safe to check
// immediately before creating a model call or reserving points.
func (s *Service) Membership(ctx context.Context, userID string) (Status, error) {
	if userID == "" {
		return Status{}, ErrInvalid
	}
	active, expiry, entitled, count, err := (readRepository{q: s.db}).membership(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Status{}, ErrInactive
	}
	if err != nil {
		return Status{}, err
	}
	if !active {
		return Status{}, ErrInactive
	}
	return Status{Active: entitled, ExpiresAt: expiry, RedeemedCount: count}, nil
}

func (s *Service) RequireMembership(ctx context.Context, userID string) error {
	status, err := s.Membership(ctx, userID)
	if err != nil {
		return err
	}
	if !status.Active {
		return ErrNotEntitled
	}
	return nil
}

// UserHistory always filters on the authenticated user's ID, including in SQL.
func (s *Service) UserHistory(ctx context.Context, userID string, limit, offset int) ([]Redemption, error) {
	if userID == "" || limit < 1 || limit > 100 || offset < 0 {
		return nil, ErrInvalid
	}
	return readRepository{q: s.db}.history(ctx, userID, limit, offset)
}

// OperatorUserHistory is the explicit, operator-checked cross-user query.
func (s *Service) OperatorUserHistory(ctx context.Context, operatorID, userID string, limit, offset int) ([]Redemption, error) {
	if operatorID == "" || userID == "" || limit < 1 || limit > 100 || offset < 0 {
		return nil, ErrInvalid
	}
	if err := s.activeOperator(ctx, operatorID); err != nil {
		return nil, err
	}
	return readRepository{q: s.db}.history(ctx, userID, limit, offset)
}

func (s *Service) OperatorCodes(ctx context.Context, operatorID string, limit, offset int) ([]CodeRecord, error) {
	if operatorID == "" || limit < 1 || limit > 100 || offset < 0 {
		return nil, ErrInvalid
	}
	if err := s.activeOperator(ctx, operatorID); err != nil {
		return nil, err
	}
	return readRepository{q: s.db, keys: s.keys}.operatorCodes(ctx, limit, offset)
}

const (
	historyCursorKind         = "user_history"
	operatorHistoryCursorKind = "operator_user_history"
	codesCursorKind           = "operator_codes"
)

type pageCursor struct {
	Version  int    `json:"v"`
	Kind     string `json:"k"`
	Scope    string `json:"s"`
	Position int    `json:"p,omitempty"`
	Time     string `json:"t,omitempty"`
	ID       string `json:"id"`
}

// UUIDs in tokens must have the database's unambiguous, lowercase text form.
func canonicalUUID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i := 0; i < len(id); i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if id[i] != '-' {
				return false
			}
		} else if !((id[i] >= '0' && id[i] <= '9') || (id[i] >= 'a' && id[i] <= 'f')) {
			return false
		}
	}
	return true
}

func cursorScope(kind, principal, target string) string {
	b, _ := json.Marshal([]string{kind, principal, target})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:16])
}

func encodeCursor(c pageCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(token, kind, principal, target string) (pageCursor, error) {
	if token == "" {
		return pageCursor{}, nil
	}
	if len(token) > 256 {
		return pageCursor{}, ErrInvalid
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || base64.RawURLEncoding.EncodeToString(b) != token {
		return pageCursor{}, ErrInvalid
	}
	var c pageCursor
	if json.Unmarshal(b, &c) != nil {
		return pageCursor{}, ErrInvalid
	}
	canonical, err := json.Marshal(c)
	if err != nil || !bytes.Equal(b, canonical) || c.Version != 1 || c.Kind != kind || c.Scope != cursorScope(kind, principal, target) || !canonicalUUID(c.ID) {
		return pageCursor{}, ErrInvalid
	}
	if kind == codesCursorKind {
		if c.Position != 0 || c.Time == "" {
			return pageCursor{}, ErrInvalid
		}
		t, err := time.Parse(time.RFC3339Nano, c.Time)
		if err != nil || t.IsZero() || t.Location() != time.UTC || t.UTC().Format(time.RFC3339Nano) != c.Time {
			return pageCursor{}, ErrInvalid
		}
	} else if c.Time != "" || c.Position < 1 || c.Position > 1<<31-1 {
		return pageCursor{}, ErrInvalid
	}
	return c, nil
}

func validCursorRequest(s *Service, ids []string, limit int) bool {
	if s == nil || s.db == nil || limit < 1 || limit > 100 {
		return false
	}
	for _, id := range ids {
		if !canonicalUUID(id) {
			return false
		}
	}
	return true
}

func (s *Service) UserHistoryCursor(ctx context.Context, userID, cursor string, limit int) (CursorPage[Redemption], error) {
	if !validCursorRequest(s, []string{userID}, limit) {
		return CursorPage[Redemption]{}, ErrInvalid
	}
	c, err := decodeCursor(cursor, historyCursorKind, userID, "")
	if err != nil {
		return CursorPage[Redemption]{}, err
	}
	return historyCursor(ctx, readRepository{q: s.db}, userID, c, historyCursorKind, userID, "", limit)
}

func (s *Service) OperatorUserHistoryCursor(ctx context.Context, operatorID, targetID, cursor string, limit int) (CursorPage[Redemption], error) {
	if !validCursorRequest(s, []string{operatorID, targetID}, limit) {
		return CursorPage[Redemption]{}, ErrInvalid
	}
	c, err := decodeCursor(cursor, operatorHistoryCursorKind, operatorID, targetID)
	if err != nil {
		return CursorPage[Redemption]{}, err
	}
	if err := s.activeOperator(ctx, operatorID); err != nil {
		return CursorPage[Redemption]{}, err
	}
	return historyCursor(ctx, readRepository{q: s.db}, targetID, c, operatorHistoryCursorKind, operatorID, targetID, limit)
}

func (s *Service) activeOperator(ctx context.Context, operatorID string) error {
	active, err := (readRepository{q: s.db}).activeOperator(ctx, operatorID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !active {
		return ErrInactive
	}
	return err
}

func historyCursor(ctx context.Context, repo readRepository, userID string, c pageCursor, kind, principal, target string, limit int) (CursorPage[Redemption], error) {
	items, err := repo.historyAfter(ctx, userID, c.Position, c.ID, limit)
	if err != nil {
		return CursorPage[Redemption]{}, err
	}
	page := CursorPage[Redemption]{Items: items}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		last := page.Items[len(page.Items)-1]
		page.NextCursor = encodeCursor(pageCursor{Version: 1, Kind: kind, Scope: cursorScope(kind, principal, target), Position: last.QueuePosition, ID: last.ID})
	}
	return page, nil
}

// OperatorCodesCursor retains the existing global inventory semantics; only
// active operators can view recoverable unused codes.
func (s *Service) OperatorCodesCursor(ctx context.Context, operatorID, cursor string, limit int) (CursorPage[CodeRecord], error) {
	return s.operatorCodesCursor(ctx, operatorID, cursor, limit, false)
}

func (s *Service) OperatorCodesMaskedCursor(ctx context.Context, operatorID, cursor string, limit int) (CursorPage[CodeRecord], error) {
	return s.operatorCodesCursor(ctx, operatorID, cursor, limit, true)
}

func (s *Service) operatorCodesCursor(ctx context.Context, operatorID, cursor string, limit int, masked bool) (CursorPage[CodeRecord], error) {
	if !validCursorRequest(s, []string{operatorID}, limit) {
		return CursorPage[CodeRecord]{}, ErrInvalid
	}
	c, err := decodeCursor(cursor, codesCursorKind, operatorID, "")
	if err != nil {
		return CursorPage[CodeRecord]{}, err
	}
	if err := s.activeOperator(ctx, operatorID); err != nil {
		return CursorPage[CodeRecord]{}, err
	}
	var created time.Time
	if c.ID != "" {
		created, _ = time.Parse(time.RFC3339Nano, c.Time)
	}
	items, err := (readRepository{q: s.db, keys: s.keys, masked: masked}).codesAfter(ctx, created, c.ID, limit)
	if err != nil {
		return CursorPage[CodeRecord]{}, err
	}
	page := CursorPage[CodeRecord]{Items: items}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		last := page.Items[len(page.Items)-1]
		page.NextCursor = encodeCursor(pageCursor{Version: 1, Kind: codesCursorKind, Scope: cursorScope(codesCursorKind, operatorID, ""), Time: last.CreatedAt.UTC().Format(time.RFC3339Nano), ID: last.ID})
	}
	return page, nil
}
