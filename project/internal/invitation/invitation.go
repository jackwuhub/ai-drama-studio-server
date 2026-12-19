// Package invitation manages referrals bound only at registration. It never handles
// commission, payment totals, or wallet entries.
package invitation

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrInvalidCode   = errors.New("invalid invitation code")
	ErrAlreadyBound  = errors.New("referral already bound")
	ErrInvalidInput  = errors.New("invalid invitation input")
	ErrInvalidCursor = errors.New("invalid invitation cursor")
)

// Service uses the pool for standalone operations. BindRegistration uses its
// supplied transaction so the referral and new identity commit together.
type Service struct {
	db  *pgxpool.Pool
	key []byte
}

func NewService(db *pgxpool.Pool, authSecret []byte) *Service {
	s := &Service{db: db}
	if len(authSecret) >= 32 {
		// Independent from session signing and from activation-code lookup.
		key := keyedDigest(authSecret, "referral-code/lookup-key/v1")
		s.key = key[:]
	}
	return s
}

func (s *Service) Available() bool { return s != nil && s.db != nil }

type Code struct {
	ID           string    `json:"id"`
	Prefix       string    `json:"prefix"`
	Note         *string   `json:"note,omitempty"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"created_at"`
	InvitedCount int64     `json:"invited_count"`
}

type CreatedCode struct {
	Code
	Secret string `json:"secret"` // one-time return; never persisted or logged
}

type Referral struct {
	UserID  string    `json:"user_id"`
	Account string    `json:"account"`
	BoundAt time.Time `json:"bound_at"`
}

type AdminReferral struct {
	UpstreamUserID    string    `json:"upstream_user_id"`
	UpstreamAccount   string    `json:"upstream_account"`
	DownstreamUserID  string    `json:"downstream_user_id"`
	DownstreamAccount string    `json:"downstream_account"`
	BoundAt           time.Time `json:"bound_at"`
}

type Page[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// BindRegistration must be invoked only after INSERT users, before committing
// that same registration transaction. Never expose it as a post-registration
// endpoint. An absent code does not create a relationship.
func (s *Service) BindRegistration(ctx context.Context, tx pgx.Tx, invitedUserID, code string) error {
	if code == "" {
		return nil
	}
	hash, ok := s.codeDigest(code)
	if !ok || !validUUID(invitedUserID) {
		return ErrInvalidCode
	}
	var codeID, ownerID string
	// Hold a share row lock through the registration commit. Otherwise an
	// operator may disable a code between checking status and binding it.
	err := (writeRepository{q: tx}).lookupActiveCode(ctx, hash[:], &codeID, &ownerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrInvalidCode
	}
	if err != nil {
		return fmt.Errorf("lookup invitation code: %w", err)
	}
	if ownerID == invitedUserID {
		return ErrInvalidCode
	}
	err = (writeRepository{q: tx}).insertBinding(ctx, invitedUserID, ownerID, codeID)
	if constraint(err, "referral_bindings_pkey") {
		return ErrAlreadyBound
	}
	if err != nil {
		return fmt.Errorf("bind registration invitation: %w", err)
	}
	return nil
}

// CreateCode returns the full random secret exactly once. Short codes have a
// keyed digest and fixed mask; storing any of their characters would make
// online guessing easier for anyone with access to list metadata.
func (s *Service) CreateCode(ctx context.Context, ownerID, note string) (CreatedCode, error) {
	if !validUUID(ownerID) || utf8.RuneCountInString(note) > 120 || strings.IndexByte(note, 0) >= 0 {
		return CreatedCode{}, ErrInvalidInput
	}
	if !s.Available() || len(s.key) == 0 {
		return CreatedCode{}, ErrInvalidInput
	}
	return createCode(ctx, writeRepository{q: s.db}, s.key, ownerID, note, generateShortCode)
}

const shortCodeMask = "******"

func createCode(ctx context.Context, repo writeRepository, key []byte, ownerID, note string, generate func() (string, error)) (CreatedCode, error) {
	id, err := randomUUID()
	if err != nil {
		return CreatedCode{}, err
	}
	var n *string
	if note != "" {
		n = &note
	}
	for range 8 {
		secret, err := generate()
		if err != nil {
			return CreatedCode{}, err
		}
		hash := keyedDigest(key, secret)
		item := CreatedCode{Code: Code{ID: id, Prefix: shortCodeMask, Note: n, Status: "active"}, Secret: secret}
		err = repo.insertCode(ctx, id, ownerID, hash[:], item.Prefix, n, &item.CreatedAt)
		if constraint(err, "invite_codes_code_hash_key") {
			continue
		}
		if err != nil {
			return CreatedCode{}, fmt.Errorf("create invitation code: %w", err)
		}
		return item, nil
	}
	return CreatedCode{}, errors.New("invitation code collision retry budget exhausted")
}

// ListCodes is strictly owner-scoped; it never returns code hashes or secrets.
func (s *Service) ListCodes(ctx context.Context, ownerID, cursor string, limit int) (Page[Code], error) {
	var result Page[Code]
	if s == nil || s.db == nil || !validUUID(ownerID) {
		return result, ErrInvalidInput
	}
	c, err := parseCursor(cursor)
	if err != nil {
		return result, err
	}
	limit = pageLimit(limit)
	result.Items, err = (readRepository{q: s.db}).listCodes(ctx, ownerID, c, limit+1)
	if err != nil {
		return result, err
	}
	if len(result.Items) > limit {
		result.Items = result.Items[:limit]
		last := result.Items[limit-1]
		result.NextCursor = makeCursor(last.CreatedAt, last.ID)
	}
	return result, nil
}

// ListReferrals returns only the caller's direct downstream accounts.
func (s *Service) ListReferrals(ctx context.Context, ownerID, cursor string, limit int) (Page[Referral], error) {
	var result Page[Referral]
	if s == nil || s.db == nil || !validUUID(ownerID) {
		return result, ErrInvalidInput
	}
	scope := referralScope(ownerID)
	c, err := parseScopedCursor(cursor, scope)
	if err != nil {
		return result, err
	}
	limit = pageLimit(limit)
	result.Items, err = (readRepository{q: s.db}).listReferrals(ctx, ownerID, c, limit+1)
	if err != nil {
		return result, err
	}
	if len(result.Items) > limit {
		result.Items = result.Items[:limit]
		last := result.Items[limit-1]
		result.NextCursor = makeScopedCursor(last.BoundAt, last.UserID, scope)
	}
	return result, nil
}

// ListAdminReferrals is read-only and flat (one upstream and its immediate
// downstream per row). Authentication/authorization belongs to the HTTP layer.
func (s *Service) ListAdminReferrals(ctx context.Context, upstreamAccount, cursor string, limit int, from, to *time.Time) (Page[AdminReferral], error) {
	var result Page[AdminReferral]
	if s == nil || s.db == nil || (from != nil && to != nil && from.After(*to)) {
		return result, ErrInvalidInput
	}
	scope := adminReferralScope(upstreamAccount, from, to)
	c, err := parseScopedCursor(cursor, scope)
	if err != nil {
		return result, err
	}
	limit = pageLimit(limit)
	result.Items, err = (readRepository{q: s.db}).listAdminReferrals(ctx, upstreamAccount, from, to, c, limit+1)
	if err != nil {
		return result, err
	}
	if len(result.Items) > limit {
		result.Items = result.Items[:limit]
		last := result.Items[limit-1]
		result.NextCursor = makeScopedCursor(last.BoundAt, last.DownstreamUserID, scope)
	}
	return result, nil
}

type pageCursor struct {
	At time.Time `json:"at"`
	ID string    `json:"id"`
}

type scopedCursor struct {
	Version int       `json:"v"`
	At      time.Time `json:"at"`
	ID      string    `json:"id"`
	Scope   string    `json:"scope"`
}

func firstCursor() pageCursor {
	return pageCursor{At: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), ID: "ffffffff-ffff-ffff-ffff-ffffffffffff"}
}

// decodeCursor insists on the exact JSON and unpadded base64url representation
// emitted by the encoder. This excludes unknown/duplicate fields and aliases.
func decodeCursor(text string, value any) error {
	if len(text) > 256 {
		return ErrInvalidCursor
	}
	b, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil || base64.RawURLEncoding.EncodeToString(b) != text {
		return ErrInvalidCursor
	}
	if err = json.Unmarshal(b, value); err != nil {
		return ErrInvalidCursor
	}
	canonical, err := json.Marshal(value)
	if err != nil || string(canonical) != string(b) {
		return ErrInvalidCursor
	}
	return nil
}

func parseCursor(text string) (pageCursor, error) {
	if text == "" {
		return firstCursor(), nil
	}
	var c pageCursor
	if decodeCursor(text, &c) != nil || c.At.IsZero() || !validUUID(c.ID) {
		return pageCursor{}, ErrInvalidCursor
	}
	return c, nil
}
func makeCursor(at time.Time, id string) string {
	b, _ := json.Marshal(pageCursor{at, id})
	return base64.RawURLEncoding.EncodeToString(b)
}

func parseScopedCursor(text, scope string) (pageCursor, error) {
	if text == "" {
		return firstCursor(), nil
	}
	var c scopedCursor
	if decodeCursor(text, &c) != nil || c.Version != 2 || c.Scope != scope || c.At.IsZero() || !validUUID(c.ID) {
		return pageCursor{}, ErrInvalidCursor
	}
	return pageCursor{At: c.At, ID: c.ID}, nil
}

func makeScopedCursor(at time.Time, id, scope string) string {
	b, _ := json.Marshal(scopedCursor{Version: 2, At: at.UTC(), ID: id, Scope: scope})
	return base64.RawURLEncoding.EncodeToString(b)
}

// Scope values are short, fixed-size digests of the effective query identity,
// with distinct domains for direct and admin pages.
func cursorScope(parts ...string) string {
	hash := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return base64.RawURLEncoding.EncodeToString(hash[:16])
}

func referralScope(ownerID string) string {
	return cursorScope("direct", strings.ToLower(ownerID))
}

func adminReferralScope(account string, from, to *time.Time) string {
	bound := func(t *time.Time) string {
		if t == nil {
			return ""
		}
		return t.UTC().Format(time.RFC3339Nano)
	}
	return cursorScope("admin", strings.ToLower(account), bound(from), bound(to))
}
func pageLimit(n int) int {
	if n <= 0 {
		return 20
	}
	if n > 100 {
		return 100
	}
	return n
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
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}
func validLegacyCode(s string) bool {
	if len(s) != 36 || !strings.HasPrefix(s, "inv_") {
		return false
	}
	b, e := base64.RawURLEncoding.DecodeString(s[4:])
	return e == nil && len(b) == 24 && base64.RawURLEncoding.EncodeToString(b) == s[4:]
}

const shortCodeAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"

func generateShortCode() (string, error) {
	var code [6]byte
	var entropy [16]byte
	for i := 0; i < len(code); {
		if _, err := rand.Read(entropy[:]); err != nil {
			return "", err
		}
		for _, b := range entropy {
			if int(b) >= 256/len(shortCodeAlphabet)*len(shortCodeAlphabet) {
				continue // rejection sampling avoids modulo bias
			}
			code[i] = shortCodeAlphabet[int(b)%len(shortCodeAlphabet)]
			i++
			if i == len(code) {
				break
			}
		}
	}
	return string(code[:]), nil
}

func canonicalShortCode(s string) (string, bool) {
	var code [6]byte
	if len(s) != len(code) {
		return "", false
	}
	for i := range code {
		b := s[i]
		if b >= 'a' && b <= 'z' {
			b -= 'a' - 'A'
		}
		if !(b >= 'A' && b <= 'Z' || b >= '0' && b <= '9') {
			return "", false
		}
		code[i] = b
	}
	return string(code[:]), true
}

func keyedDigest(key []byte, value string) (out [32]byte) {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(value))
	mac.Sum(out[:0])
	return
}

func (s *Service) codeDigest(code string) ([32]byte, bool) {
	if short, ok := canonicalShortCode(code); ok && s != nil && len(s.key) > 0 {
		return keyedDigest(s.key, short), true
	}
	if validLegacyCode(code) {
		return sha256.Sum256([]byte(code)), true
	}
	return [32]byte{}, false
}

func randomUUID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]), nil
}
func constraint(err error, name string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == name
}
