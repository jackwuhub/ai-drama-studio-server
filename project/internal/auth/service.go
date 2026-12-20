package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"ai-drama-studio-server/internal/invitation"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Domain string

const (
	User              Domain = "user"
	Operator          Domain = "operator"
	RefreshIdleWindow        = 30 * 24 * time.Hour
)

var (
	ErrUnauthorized   = errors.New("invalid credentials or session")
	ErrConflict       = errors.New("account already exists")
	ErrInvalidInvite  = errors.New("invalid invitation code")
	ErrSessionChanged = errors.New("browser session changed")
)

type Identity struct {
	ID        string    `json:"id"`
	Account   string    `json:"account"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}
type Tokens struct {
	AccessToken    string    `json:"access_token"`
	ExpiresIn      int       `json:"expires_in"`
	RefreshToken   string    `json:"refresh_token"`
	User           *Identity `json:"user,omitempty"`
	Operator       *Identity `json:"operator,omitempty"`
	BrowserSession string    `json:"-"`
}
type Principal struct {
	ID        string
	SessionID string
	Domain    Domain
}
type Service struct {
	db          *pgxpool.Pool
	secret      []byte
	readQueryer readQueryer
	invitations *invitation.Service
}

func (s *Service) Available() bool { return s != nil && s.db != nil }

func New(db *pgxpool.Pool, secret string) (*Service, error) {
	if db == nil || len(secret) < 32 {
		return nil, errors.New("authentication requires database and APP_AUTH_SECRET of at least 32 bytes")
	}
	key := []byte(secret)
	return &Service{db: db, secret: key, invitations: invitation.NewService(db, key)}, nil
}

// Invitations shares the same code lookup policy as account registration.
func (s *Service) Invitations() *invitation.Service { return s.invitations }

func (s *Service) reader() readRepository {
	if s.readQueryer != nil {
		return readRepository{q: s.readQueryer}
	}
	return readRepository{q: s.db}
}

func (s *Service) Register(ctx context.Context, account, password, invite string) (Identity, error) {
	if !ValidAccount(account) || !ValidPassword(password) {
		return Identity{}, ErrInvalidInput
	}
	hash, err := HashPassword(password)
	if err != nil {
		return Identity{}, err
	}
	id, err := newUUID()
	if err != nil {
		return Identity{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Identity{}, err
	}
	defer tx.Rollback(ctx)
	w := writeRepository{q: tx}
	identity, err := w.register(ctx, id, account, hash)
	if isUnique(err) {
		return Identity{}, ErrConflict
	}
	if err != nil {
		return Identity{}, err
	}
	if invite != "" {
		if err = s.invitations.BindRegistration(ctx, tx, id, invite); err != nil {
			if errors.Is(err, invitation.ErrInvalidCode) || errors.Is(err, invitation.ErrAlreadyBound) {
				return Identity{}, ErrInvalidInvite
			}
			return Identity{}, err
		}
	}
	if err = w.wallet(ctx, id); err != nil {
		return Identity{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Identity{}, err
	}
	return identity, nil
}

func (s *Service) Login(ctx context.Context, domain Domain, account, password string) (Tokens, error) {
	return s.login(ctx, domain, account, password, false)
}

func (s *Service) LoginWeb(ctx context.Context, domain Domain, account, password string) (Tokens, error) {
	return s.login(ctx, domain, account, password, true)
}

func (s *Service) login(ctx context.Context, domain Domain, account, password string, web bool) (Tokens, error) {
	if (domain != User && domain != Operator) || !ValidExistingAccount(account) || !ValidPassword(password) {
		return Tokens{}, ErrUnauthorized
	}
	identity, hash, err := s.reader().login(ctx, domain, account)
	if errors.Is(err, pgx.ErrNoRows) { // Run the same expensive KDF for nonexistent accounts.
		VerifyPassword(dummyHash, password)
		return Tokens{}, ErrUnauthorized
	}
	if err != nil {
		return Tokens{}, err
	}
	if !VerifyPassword(hash, password) || identity.Status != "active" {
		return Tokens{}, ErrUnauthorized
	}
	return s.issue(ctx, domain, identity, hash, web)
}

// Argon2id dummy value is a valid hash of an unrelated fixed value; never a credential.
var dummyHash = "argon2id$v=19$m=65536,t=2,p=1$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func (s *Service) issue(ctx context.Context, domain Domain, identity Identity, expectedHash string, web bool) (Tokens, error) {
	sessionID, err := newUUID()
	if err != nil {
		return Tokens{}, err
	}
	family, err := newUUID()
	if err != nil {
		return Tokens{}, err
	}
	refresh, digest, err := randomToken()
	if err != nil {
		return Tokens{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Tokens{}, err
	}
	defer tx.Rollback(ctx)
	w := writeRepository{q: tx}
	// Login observes the credential again under the account lock, so it cannot
	// issue a fresh session using a password concurrently replaced by another request.
	current, err := w.passwordLock(ctx, domain, identity.ID)
	if err != nil || current != expectedHash {
		return Tokens{}, ErrUnauthorized
	}
	if web {
		digest = refreshDigest(refresh, true)
	}
	if err = w.issue(ctx, domain, sessionID, identity.ID, digest[:], family, web); err != nil {
		return Tokens{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Tokens{}, err
	}
	return s.tokens(domain, identity, sessionID, family, refresh, web), nil
}

func (s *Service) tokens(domain Domain, identity Identity, sid, family, refresh string, web bool) Tokens {
	expiry := time.Now().Add(15 * time.Minute)
	access := s.sign(domain, identity.ID, sid, expiry)
	if web {
		// Rotating the shared browser cookie must not invalidate another tab's
		// still-unexpired access token. Revoking the family still invalidates both.
		access = s.sign(Domain("web-"+domain), identity.ID, family, expiry)
	}
	t := Tokens{AccessToken: access, ExpiresIn: 900, RefreshToken: prefix(domain) + refresh}
	if web {
		t.BrowserSession = family
	}
	if domain == User {
		t.User = &identity
	} else {
		t.Operator = &identity
	}
	return t
}

func prefix(domain Domain) string {
	if domain == Operator {
		return "opr_r_"
	}
	return "usr_r_"
}
func (s *Service) sign(domain Domain, id, sid string, expiry time.Time) string {
	payload := fmt.Sprintf("%s:%s:%s:%d", domain, id, sid, expiry.Unix())
	encoded := base64.RawURLEncoding.EncodeToString([]byte(payload))
	return "ses_" + encoded + "." + base64.RawURLEncoding.EncodeToString(mac(s.secret, encoded))
}

func (s *Service) Authenticate(ctx context.Context, domain Domain, token string) (Principal, error) {
	if len(token) > 512 || !strings.HasPrefix(token, "ses_") {
		return Principal{}, ErrUnauthorized
	}
	parts := strings.Split(strings.TrimPrefix(token, "ses_"), ".")
	if len(parts) != 2 {
		return Principal{}, ErrUnauthorized
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || subtle.ConstantTimeCompare(mac(s.secret, parts[0]), sig) != 1 {
		return Principal{}, ErrUnauthorized
	}
	var tokenDomain Domain
	var id, sid string
	var expiry int64
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || len(payload) > 160 {
		return Principal{}, ErrUnauthorized
	}
	fields := strings.Split(string(payload), ":")
	if len(fields) != 4 {
		return Principal{}, ErrUnauthorized
	}
	tokenDomain = Domain(fields[0])
	id = fields[1]
	sid = fields[2]
	web := tokenDomain == Domain("web-"+domain)
	if (domain != User && domain != Operator) || (!web && tokenDomain != domain) || !validUUID(id) || !validUUID(sid) || !parseExpiry(fields[3], &expiry) || time.Now().Unix() >= expiry {
		return Principal{}, ErrUnauthorized
	}
	principal := Principal{ID: id, SessionID: sid, Domain: domain}
	var valid bool
	if web {
		valid, err = s.reader().activeFamily(ctx, domain, sid, id)
	} else {
		valid, err = s.reader().activeSession(ctx, domain, sid, id)
	}
	if err != nil || !valid {
		return Principal{}, ErrUnauthorized
	}
	return principal, nil
}

func (s *Service) Refresh(ctx context.Context, domain Domain, token string) (Tokens, error) {
	return s.refresh(ctx, domain, token, false, "")
}

func (s *Service) RefreshWeb(ctx context.Context, domain Domain, token, expectedFamily string) (Tokens, error) {
	return s.refresh(ctx, domain, token, true, expectedFamily)
}

func refreshDigest(value string, web bool) [32]byte {
	if web {
		value = "web:" + value
	}
	return sha256.Sum256([]byte(value))
}

func (s *Service) refresh(ctx context.Context, domain Domain, token string, web bool, expectedFamily string) (Tokens, error) {
	if (domain != User && domain != Operator) || !strings.HasPrefix(token, prefix(domain)) || len(token) > 128 {
		return Tokens{}, ErrUnauthorized
	}
	value := strings.TrimPrefix(token, prefix(domain))
	if len(value) != 43 {
		return Tokens{}, ErrUnauthorized
	}
	digest := refreshDigest(value, web)
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Tokens{}, err
	}
	defer tx.Rollback(ctx)
	w := writeRepository{q: tx}
	// Account first, then sessions: matches password change, disable and logout.
	if err := w.refreshOwner(ctx, domain, digest[:]); err != nil {
		return Tokens{}, err
	}
	session, err := w.refreshLock(ctx, domain, digest[:])
	if err != nil {
		return Tokens{}, sessionLookupError(err)
	}
	if expectedFamily != "" && session.family != expectedFamily {
		return Tokens{}, ErrSessionChanged
	}
	if session.revoked != nil {
		if err := w.revokeFamily(ctx, domain, session.family); err != nil {
			return Tokens{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return Tokens{}, err
		}
		return Tokens{}, ErrUnauthorized
	}
	now := time.Now()
	if session.status != "active" || !refreshWindowOpen(domain, web, session.expiry, now) {
		return Tokens{}, ErrUnauthorized
	}
	newSID, err := newUUID()
	if err != nil {
		return Tokens{}, err
	}
	next, hash, err := randomToken()
	if err != nil {
		return Tokens{}, err
	}
	if err = w.revokeOld(ctx, domain, session.sid); err != nil {
		return Tokens{}, err
	}
	expiry := nextRefreshExpiry(domain, web, session.expiry, now)
	if web {
		hash = refreshDigest(next, true)
	}
	if err = w.rotate(ctx, domain, newSID, session.id, hash[:], session.family, expiry); err != nil {
		return Tokens{}, err
	}
	identity, err := w.refreshIdentity(ctx, domain, session.id)
	if err != nil {
		return Tokens{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Tokens{}, err
	}
	return s.tokens(domain, identity, newSID, session.family, next, web), nil
}

// Native user login has no time limit, but each access token still has its
// original short lifetime. Only a native user credential can use infinity.
func refreshWindowOpen(domain Domain, web bool, expiry pgtype.Timestamptz, now time.Time) bool {
	if !expiry.Valid {
		return false
	}
	switch expiry.InfinityModifier {
	case pgtype.Infinity:
		return domain == User && !web
	case pgtype.Finite:
		return now.Before(expiry.Time)
	default:
		return false
	}
}

func nextRefreshExpiry(domain Domain, web bool, previous pgtype.Timestamptz, now time.Time) pgtype.Timestamptz {
	if web {
		return pgtype.Timestamptz{Time: now.Add(RefreshIdleWindow), Valid: true}
	}
	if domain == User {
		// A still-valid legacy session upgrades on its next successful refresh.
		return pgtype.Timestamptz{InfinityModifier: pgtype.Infinity, Valid: true}
	}
	return previous
}

func sessionLookupError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrUnauthorized
	}
	return err
}

// LogoutWeb works even when the short-lived access token has expired.
func (s *Service) LogoutWeb(ctx context.Context, domain Domain, refresh, expectedFamily string) (Principal, error) {
	value, ok := strings.CutPrefix(refresh, prefix(domain))
	if (domain != User && domain != Operator) || !ok || len(value) != 43 {
		return Principal{}, ErrUnauthorized
	}
	digest := refreshDigest(value, true)
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Principal{}, err
	}
	defer tx.Rollback(ctx)
	w := writeRepository{q: tx}
	if err := w.refreshOwner(ctx, domain, digest[:]); err != nil {
		return Principal{}, err
	}
	session, err := w.refreshLock(ctx, domain, digest[:])
	if err != nil {
		return Principal{}, sessionLookupError(err)
	}
	if expectedFamily != "" && session.family != expectedFamily {
		return Principal{}, ErrSessionChanged
	}
	if err := w.revokeFamily(ctx, domain, session.family); err != nil {
		return Principal{}, err
	}
	return Principal{ID: session.id, Domain: domain}, tx.Commit(ctx)
}

func (s *Service) Logout(ctx context.Context, p Principal, refresh string) error {
	if (p.Domain != User && p.Domain != Operator) || !strings.HasPrefix(refresh, prefix(p.Domain)) {
		return ErrUnauthorized
	}
	hash := sha256.Sum256([]byte(strings.TrimPrefix(refresh, prefix(p.Domain))))
	result, err := (writeRepository{q: s.db}).logout(ctx, p.Domain, p.SessionID, hash[:])
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		return ErrUnauthorized
	}
	return nil
}

func (s *Service) Me(ctx context.Context, p Principal) (Identity, error) {
	return s.reader().identity(ctx, p.Domain, p.ID)
}

func (s *Service) ChangePassword(ctx context.Context, p Principal, current, next string) error {
	if !ValidPassword(next) {
		return ErrInvalidInput
	}
	if p.Domain != User && p.Domain != Operator {
		return ErrUnauthorized
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	w := writeRepository{q: tx}
	old, err := w.passwordLock(ctx, p.Domain, p.ID)
	if err != nil {
		return ErrUnauthorized
	}
	if !VerifyPassword(old, current) {
		return ErrUnauthorized
	}
	hash, err := HashPassword(next)
	if err != nil {
		return err
	}
	if err = w.passwordUpdate(ctx, p.Domain, p.ID, hash); err != nil {
		return err
	}
	if err = w.passwordRevoke(ctx, p.Domain, p.ID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Service) Rename(ctx context.Context, p Principal, account string) error {
	if p.Domain != Operator || !ValidAccount(account) {
		return ErrInvalidInput
	}
	err := (writeRepository{q: s.db}).rename(ctx, p.ID, account)
	if isUnique(err) {
		return ErrConflict
	}
	return err
}

func (s *Service) CreateOperator(ctx context.Context, creator Principal, account, password string) (Identity, error) {
	if creator.Domain != Operator || !ValidAccount(account) || !ValidPassword(password) {
		return Identity{}, ErrInvalidInput
	}
	hash, err := HashPassword(password)
	if err != nil {
		return Identity{}, err
	}
	id, err := newUUID()
	if err != nil {
		return Identity{}, err
	}
	i, err := (writeRepository{q: s.db}).createOperator(ctx, id, account, hash, creator.ID)
	if isUnique(err) {
		return Identity{}, ErrConflict
	}
	return i, err
}

func (s *Service) Operators(ctx context.Context) ([]Identity, error) {
	return s.reader().operators(ctx)
}

// BootstrapOperator runs only from a trusted operator console, never an HTTP route.
// A transaction-level advisory lock serializes competing bootstrap attempts.
func (s *Service) BootstrapOperator(ctx context.Context, account, password string) (Identity, error) {
	if !ValidAccount(account) || !ValidPassword(password) {
		return Identity{}, ErrInvalidInput
	}
	hash, err := HashPassword(password)
	if err != nil {
		return Identity{}, err
	}
	id, err := newUUID()
	if err != nil {
		return Identity{}, err
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Identity{}, err
	}
	defer tx.Rollback(ctx)
	w := writeRepository{q: tx}
	if err = w.bootstrapLock(ctx); err != nil {
		return Identity{}, err
	}
	exists, err := w.bootstrapExists(ctx)
	if err != nil {
		return Identity{}, err
	}
	if exists {
		return Identity{}, ErrConflict
	}
	i, err := w.bootstrapOperator(ctx, id, account, hash)
	if err != nil {
		return Identity{}, err
	}
	return i, tx.Commit(ctx)
}

func isUnique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func validUUID(id string) bool { return uuidPattern.MatchString(id) }
func parseExpiry(text string, expiry *int64) bool {
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return false
	}
	*expiry = value
	return true
}
