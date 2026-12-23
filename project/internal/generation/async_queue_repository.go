package generation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/jobs"
	"github.com/jackc/pgx/v5"
)

var (
	ErrAsyncQueueInput    = errors.New("invalid async text queue input")
	ErrAsyncQueueFull     = errors.New("async text queue capacity reached")
	ErrAsyncQueueConflict = errors.New("async text item key already used")
	ErrAsyncClaimLost     = errors.New("async text queue claim no longer valid")
	ErrAsyncResultPending = errors.New("async text result unavailable")
	ErrAsyncResultExpired = errors.New("async text result expired")
	asyncFailureCode      = regexp.MustCompile(`^[A-Z0-9_]{1,80}$`)
	asyncScope            = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
)

// This store only persists protected opaque application envelopes. It never
// sends generation requests and never reserves or charges points.
type AsyncQueueStore struct {
	DB interface {
		Begin(context.Context) (pgx.Tx, error)
	}
	Capacity AsyncQueueCapacity
}

type AsyncQueueCapacity struct{ Global, PerUser int }

type AsyncQueueIntake struct {
	ID, UserID, KeyID, OfferingID, ItemKey, Fingerprint, Protocol, QuotaScope string
	AcceptanceSnapshot                                                        json.RawMessage
	PayloadEnvelope                                                           []byte
	MaxWait, IdempotencyTTL                                                   time.Duration
}

type AsyncQueueReceipt struct {
	ID       string `json:"id"`
	Replayed bool   `json:"replayed,omitempty"`
}

type AsyncQueueClaim struct {
	ID, UserID, KeyID, OfferingID, Protocol, Fingerprint, Token, QuotaScope string
	AcceptanceSnapshot                                                      json.RawMessage
	PayloadEnvelope                                                         []byte
	QueuedAt, ExpiresAt                                                     time.Time
}

type AsyncQueueStatus struct {
	ID             string     `json:"id"`
	Status         string     `json:"status"`
	FailureCode    string     `json:"failure_code,omitempty"`
	QueuedAt       time.Time  `json:"queued_at"`
	QueueExpiresAt time.Time  `json:"queue_expires_at"`
	FailedAt       *time.Time `json:"failed_at,omitempty"`
	DeliveredAt    *time.Time `json:"delivered_at,omitempty"`
	ResultExpiry   *time.Time `json:"result_expires_at,omitempty"`
	ResultState    string     `json:"result_state"`
}

type AsyncTextResult struct {
	Envelope               []byte
	DeliveredAt, ExpiresAt time.Time
}

var insertAsyncQueue = `INSERT INTO public.async_text_queue
	(id,user_id,api_key_id,offering_id,item_key,request_fingerprint,protocol,quota_scope,acceptance_snapshot,payload_envelope,queued_at,queue_expires_at,idempotency_until)
	SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9,$10,t,t+$11*interval '1 microsecond',t+$12*interval '1 microsecond'
	FROM (SELECT clock_timestamp() t) stamp`

func (s AsyncQueueStore) Enqueue(ctx context.Context, in AsyncQueueIntake) (AsyncQueueReceipt, error) {
	var got AsyncQueueReceipt
	var snap map[string]json.RawMessage
	if s.DB == nil || s.Capacity.PerUser < 1 || s.Capacity.Global < s.Capacity.PerUser ||
		!storeUUID.MatchString(in.ID) || !validAsyncOwner(in.UserID, in.KeyID, false) || !storeUUID.MatchString(in.OfferingID) ||
		!validAsyncItemKey(in.ItemKey) || !storeDigest.MatchString(in.Fingerprint) || !validTextProtocol(TextProtocol(in.Protocol)) ||
		!asyncScope.MatchString(in.QuotaScope) || len(in.AcceptanceSnapshot) > 64<<10 || json.Unmarshal(in.AcceptanceSnapshot, &snap) != nil || len(snap) == 0 ||
		len(in.PayloadEnvelope) == 0 || len(in.PayloadEnvelope) > 1<<20 ||
		in.MaxWait < time.Second || in.MaxWait > 24*time.Hour || in.IdempotencyTTL < in.MaxWait || in.IdempotencyTTL > 365*24*time.Hour {
		return got, ErrAsyncQueueInput
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		// Match ordinary admission's user-before-key lock order. Close the
		// authorization gap before making an item durably visible.
		var active bool
		if err := tx.QueryRow(ctx, `SELECT true FROM public.users WHERE id=$1 AND status='active' FOR SHARE`, in.UserID).Scan(&active); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrAdmission
			}
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT true FROM public.api_keys WHERE id=$1 AND user_id=$2 AND status='active'
			AND (expires_at IS NULL OR expires_at>clock_timestamp()) FOR SHARE`, in.KeyID, in.UserID).Scan(&active); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrAdmission
			}
			return err
		}
		// Short global intake lock; the expiry worker only reduces capacity.
		// Looking up the item before counting ensures a replay stays possible
		// when full. No program callback or external request runs under this lock.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(742193,1)`); err != nil {
			return err
		}
		var id, fp, protocol string
		err := tx.QueryRow(ctx, `SELECT id::text,request_fingerprint,protocol FROM public.async_text_queue
			WHERE user_id=$1 AND api_key_id=$2 AND item_key=$3`, in.UserID, in.KeyID, in.ItemKey).Scan(&id, &fp, &protocol)
		if err == nil {
			// Rebinding a public model name between FindReplay and this
			// transaction must not turn an identical inbound retry into a conflict.
			// Never change the original task's pinned offering on replay.
			if fp != in.Fingerprint || protocol != in.Protocol {
				return ErrAsyncQueueConflict
			}
			got = AsyncQueueReceipt{ID: id, Replayed: true}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		var modelAllowed bool
		if err := tx.QueryRow(ctx, `SELECT `+apikey.ModelAccessPredicateSQL("$2")+` FROM public.api_keys k WHERE k.id=$1`,
			in.KeyID, in.OfferingID).Scan(&modelAllowed); err != nil {
			return err
		}
		if !modelAllowed {
			return ErrAdmission
		}
		var global, user int
		if err := tx.QueryRow(ctx, `SELECT count(*),count(*) FILTER (WHERE user_id=$1)
			FROM public.async_text_queue WHERE status IN ('pending','claimed')`, in.UserID).Scan(&global, &user); err != nil {
			return err
		}
		if global >= s.Capacity.Global || user >= s.Capacity.PerUser {
			return ErrAsyncQueueFull
		}
		if _, err := tx.Exec(ctx, insertAsyncQueue, in.ID, in.UserID, in.KeyID, in.OfferingID, in.ItemKey, in.Fingerprint, in.Protocol, in.QuotaScope,
			in.AcceptanceSnapshot, in.PayloadEnvelope, in.MaxWait.Microseconds(), in.IdempotencyTTL.Microseconds()); err != nil {
			return err
		}
		got = AsyncQueueReceipt{ID: strings.ToLower(in.ID)}
		return nil
	})
	if err != nil {
		return AsyncQueueReceipt{}, err
	}
	return got, nil
}

func validAsyncItemKey(key string) bool {
	return len(key) > 0 && len(key) <= 128 && utf8.ValidString(key) && strings.TrimSpace(key) == key && !strings.ContainsAny(key, "\x00\r\n")
}

func validAsyncOwner(userID, keyID string, optionalKey bool) bool {
	return storeUUID.MatchString(userID) && (optionalKey && keyID == "" || storeUUID.MatchString(keyID))
}

// FindReplay is checked before resolving the current model. A retry should
// return the original task even if the model was subsequently unpublished.
// The caller binds the fingerprint to the original inbound request identity.
func (s AsyncQueueStore) FindReplay(ctx context.Context, userID, keyID, itemKey, fingerprint string) (AsyncQueueReceipt, error) {
	var out AsyncQueueReceipt
	if s.DB == nil || !validAsyncOwner(userID, keyID, false) || !validAsyncItemKey(itemKey) || !storeDigest.MatchString(fingerprint) {
		return out, ErrAsyncQueueInput
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var original string
		if err := tx.QueryRow(ctx, `SELECT q.id::text,q.request_fingerprint FROM public.async_text_queue q WHERE `+asyncQueueOwnerSQL+` AND q.item_key=$3`,
			userID, keyID, itemKey).Scan(&out.ID, &original); err != nil {
			return err
		}
		if original != fingerprint {
			return ErrAsyncQueueConflict
		}
		out.Replayed = true
		return nil
	})
	if err != nil {
		return AsyncQueueReceipt{}, err
	}
	return out, nil
}

// Claims rotate owners by their last claimed turn then use FIFO within that
// owner. Serialize only candidate selection, not actual dispatch. SKIP LOCKED
// lets expiry and admission transactions win an already locked row.
func (s AsyncQueueStore) Claim(ctx context.Context, lease time.Duration) (AsyncQueueClaim, error) {
	var claim AsyncQueueClaim
	if s.DB == nil || lease < time.Second || lease > 5*time.Minute {
		return claim, ErrAsyncQueueInput
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(742193,2)`); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `WITH candidate AS (
			SELECT q.id FROM public.async_text_queue q LEFT JOIN public.async_text_queue_fairness f USING(user_id)
			WHERE q.queue_expires_at>statement_timestamp()
			  AND (q.status='pending' OR (q.status='claimed' AND q.claim_until<=statement_timestamp()))
			  AND NOT EXISTS (SELECT 1 FROM public.text_dispatch_quota quota
			    WHERE quota.quota_scope=q.quota_scope AND quota.blocked_until>statement_timestamp())
			ORDER BY COALESCE(f.last_turn,0),q.queued_at,q.id LIMIT 1 FOR UPDATE OF q SKIP LOCKED
		) UPDATE public.async_text_queue q SET status='claimed',claim_token=gen_random_uuid(),
			claim_until=LEAST(q.queue_expires_at,statement_timestamp()+$1*interval '1 microsecond')
		FROM candidate WHERE q.id=candidate.id RETURNING q.id::text,q.user_id::text,q.api_key_id::text,q.offering_id::text,
			q.protocol,q.request_fingerprint,q.claim_token::text,q.quota_scope,q.acceptance_snapshot,q.payload_envelope,q.queued_at,q.queue_expires_at`, lease.Microseconds()).Scan(
			&claim.ID, &claim.UserID, &claim.KeyID, &claim.OfferingID, &claim.Protocol, &claim.Fingerprint,
			&claim.Token, &claim.QuotaScope, &claim.AcceptanceSnapshot, &claim.PayloadEnvelope, &claim.QueuedAt, &claim.ExpiresAt); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO public.async_text_queue_fairness(user_id,last_turn)
			VALUES($1,nextval('public.async_text_queue_user_turn')) ON CONFLICT(user_id) DO UPDATE SET last_turn=EXCLUDED.last_turn`, claim.UserID)
		return err
	})
	if err != nil {
		return AsyncQueueClaim{}, err
	}
	return claim, nil
}

// LockAsyncClaimTx is used once the admission transaction owns the user row.
// The caller rolls back all admission if any subsequent fencing step fails.
func LockAsyncClaimTx(ctx context.Context, tx pgx.Tx, claim AsyncQueueClaim) error {
	if tx == nil || !validAsyncClaim(claim) {
		return ErrAsyncQueueInput
	}
	var locked bool
	err := tx.QueryRow(ctx, `SELECT true FROM public.async_text_queue WHERE id=$1 AND user_id=$2 AND api_key_id=$3
		AND offering_id=$4 AND status='claimed' AND claim_token=$5 AND claim_until>clock_timestamp() AND queue_expires_at>clock_timestamp() FOR UPDATE`,
		claim.ID, claim.UserID, claim.KeyID, claim.OfferingID, claim.Token).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrAsyncClaimLost
	}
	return err
}

// The same-ID ordinary generation job and its only dispatch intent must already
// exist in this uncommitted transaction. Never send following an unknown commit.
func HandoffAsyncClaimTx(ctx context.Context, tx pgx.Tx, claim AsyncQueueClaim) error {
	if tx == nil || !validAsyncClaim(claim) {
		return ErrAsyncQueueInput
	}
	tag, err := tx.Exec(ctx, `UPDATE public.async_text_queue q SET status='handed_off',handoff_job_id=q.id,
		payload_envelope=NULL,claim_token=NULL,claim_until=NULL WHERE q.id=$1 AND q.user_id=$2 AND q.api_key_id=$3 AND q.offering_id=$4
		AND q.status='claimed' AND q.claim_token=$5 AND q.claim_until>clock_timestamp() AND q.queue_expires_at>clock_timestamp()
		AND EXISTS(SELECT 1 FROM public.generation_jobs j JOIN public.upstream_calls c ON c.job_id=j.id AND c.sequence_no=1
		WHERE j.id=q.id AND j.user_id=q.user_id AND j.api_key_id=q.api_key_id AND j.offering_id=q.offering_id AND j.capability='text' AND j.status='submitting')`,
		claim.ID, claim.UserID, claim.KeyID, claim.OfferingID, claim.Token)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrAsyncClaimLost
	}
	return err
}

func validAsyncClaim(c AsyncQueueClaim) bool {
	return storeUUID.MatchString(c.ID) && validAsyncOwner(c.UserID, c.KeyID, false) && storeUUID.MatchString(c.OfferingID) && storeUUID.MatchString(c.Token)
}

func (s AsyncQueueStore) FailClaim(ctx context.Context, claim AsyncQueueClaim, code string) error {
	if s.DB == nil || !validAsyncClaim(claim) || !asyncFailureCode.MatchString(code) {
		return ErrAsyncQueueInput
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE public.async_text_queue SET status='failed',failure_code=$6,failed_at=clock_timestamp(),payload_envelope=NULL,claim_token=NULL,claim_until=NULL
			WHERE id=$1 AND user_id=$2 AND api_key_id=$3 AND offering_id=$4 AND status='claimed' AND claim_token=$5
			AND claim_until>clock_timestamp() AND queue_expires_at>clock_timestamp()`, claim.ID, claim.UserID, claim.KeyID, claim.OfferingID, claim.Token, code)
		if err == nil && tag.RowsAffected() != 1 {
			return ErrAsyncClaimLost
		}
		return err
	})
}

// ReleaseClaim leaves the protected item queued and permits another worker to
// claim it. Call only before ordinary admission and first-send handoff.
func (s AsyncQueueStore) ReleaseClaim(ctx context.Context, claim AsyncQueueClaim) error {
	if s.DB == nil || !validAsyncClaim(claim) {
		return ErrAsyncQueueInput
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE public.async_text_queue SET status='pending',claim_token=NULL,claim_until=NULL
			WHERE id=$1 AND user_id=$2 AND api_key_id=$3 AND offering_id=$4 AND status='claimed' AND claim_token=$5
			AND claim_until>clock_timestamp() AND queue_expires_at>clock_timestamp()`, claim.ID, claim.UserID, claim.KeyID, claim.OfferingID, claim.Token)
		if err == nil && tag.RowsAffected() != 1 {
			return ErrAsyncClaimLost
		}
		return err
	})
}

func (s AsyncQueueStore) Expire(ctx context.Context, limit int) (int64, error) {
	if s.DB == nil || limit < 1 || limit > 1000 {
		return 0, ErrAsyncQueueInput
	}
	var affected int64
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `WITH due AS (SELECT id FROM public.async_text_queue WHERE status IN ('pending','claimed')
			AND queue_expires_at<=statement_timestamp() ORDER BY queue_expires_at,id LIMIT $1 FOR UPDATE SKIP LOCKED)
			UPDATE public.async_text_queue q SET status='failed',failure_code='ASYNC_QUEUE_TIMEOUT',failed_at=clock_timestamp(),payload_envelope=NULL,claim_token=NULL,claim_until=NULL
			FROM due WHERE due.id=q.id`, limit)
		affected = tag.RowsAffected()
		return err
	})
	if err != nil {
		return 0, err
	}
	return affected, nil
}

const asyncQueueOwnerSQL = `q.user_id=$1 AND ($2::text='' OR (q.api_key_id=NULLIF($2,'')::uuid AND EXISTS (
	SELECT 1 FROM public.api_keys k WHERE k.id=q.api_key_id AND k.user_id=q.user_id AND k.status='active'
	AND (k.expires_at IS NULL OR k.expires_at>statement_timestamp()))))`

// Missing and out-of-scope identifiers are both omitted. Only authorized, active
// Key reads see rows; session callers pass an already authenticated owner.
func (s AsyncQueueStore) BatchStatus(ctx context.Context, userID, keyID string, ids []string) ([]AsyncQueueStatus, error) {
	if s.DB == nil || !validAsyncOwner(userID, keyID, true) || len(ids) == 0 || len(ids) > 500 {
		return nil, ErrAsyncQueueInput
	}
	for _, id := range ids {
		if !storeUUID.MatchString(id) {
			return nil, ErrAsyncQueueInput
		}
	}
	var statuses []AsyncQueueStatus
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT q.id::text,CASE WHEN q.status IN ('pending','claimed') THEN 'platform_queued'
			WHEN q.status='handed_off' THEN j.status ELSE 'failed' END,COALESCE(q.failure_code,j.error_code,''),q.queued_at,q.queue_expires_at,q.failed_at,
			r.delivered_at,r.expires_at,CASE WHEN q.status IN ('pending','claimed') THEN 'pending'
			WHEN q.status='failed' THEN 'unavailable' ELSE `+jobs.AsyncTextResultStateSQL("j.status", "r.delivered_at", "r.expires_at", "r.body_envelope IS NOT NULL")+` END
		FROM public.async_text_queue q LEFT JOIN public.generation_jobs j ON j.id=q.handoff_job_id
		LEFT JOIN public.async_text_results r ON r.job_id=j.id
		WHERE `+asyncQueueOwnerSQL+` AND q.id=ANY($3::uuid[]) ORDER BY array_position($3::uuid[],q.id)`, userID, keyID, ids)
		if err != nil {
			return err
		}
		statuses, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (AsyncQueueStatus, error) {
			var st AsyncQueueStatus
			err := row.Scan(&st.ID, &st.Status, &st.FailureCode, &st.QueuedAt, &st.QueueExpiresAt, &st.FailedAt, &st.DeliveredAt, &st.ResultExpiry, &st.ResultState)
			return st, err
		})
		return err
	})
	return statuses, err
}

func (s AsyncQueueStore) ReadResult(ctx context.Context, userID, keyID, id string) (AsyncTextResult, error) {
	var out AsyncTextResult
	if s.DB == nil || !validAsyncOwner(userID, keyID, true) || !storeUUID.MatchString(id) {
		return out, ErrAsyncQueueInput
	}
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var delivered, expires *time.Time
		var expired bool
		if err := tx.QueryRow(ctx, `SELECT CASE WHEN r.expires_at>statement_timestamp() THEN r.body_envelope END,
			r.delivered_at,r.expires_at,COALESCE(r.expires_at<=statement_timestamp() OR r.body_envelope IS NULL,false)
		 FROM public.async_text_queue q LEFT JOIN public.async_text_results r ON r.job_id=q.handoff_job_id
		 WHERE `+asyncQueueOwnerSQL+` AND q.id=$3`, userID, keyID, id).Scan(&out.Envelope, &delivered, &expires, &expired); err != nil {
			return err
		}
		if delivered == nil || expires == nil {
			return ErrAsyncResultPending
		}
		if expired {
			return ErrAsyncResultExpired
		}
		out.DeliveredAt, out.ExpiresAt = *delivered, *expires
		return nil
	})
	if err != nil {
		return AsyncTextResult{}, err
	}
	return out, nil
}

func SaveAsyncTextResultTx(ctx context.Context, tx pgx.Tx, id string, body []byte, ttl time.Duration) error {
	if tx == nil || !storeUUID.MatchString(id) || len(body) == 0 || len(body) > 8<<20 || ttl < time.Second || ttl > 90*24*time.Hour {
		return ErrAsyncQueueInput
	}
	// First committed complete delivery wins, including when commit
	// acknowledgement was lost or the already delivered bytes later expire.
	_, err := tx.Exec(ctx, `INSERT INTO public.async_text_results(job_id,body_envelope,delivered_at,expires_at)
		SELECT $1,$2,t,t+$3*interval '1 microsecond' FROM (SELECT clock_timestamp() t) stamp
		ON CONFLICT(job_id) DO NOTHING`, id, body, ttl.Microseconds())
	return err
}

func (s AsyncQueueStore) ExpireResults(ctx context.Context, limit int) (int64, error) {
	if s.DB == nil || limit < 1 || limit > 1000 {
		return 0, ErrAsyncQueueInput
	}
	var affected int64
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `WITH due AS (SELECT job_id FROM public.async_text_results WHERE body_envelope IS NOT NULL
		 AND expires_at<=statement_timestamp() ORDER BY expires_at,job_id LIMIT $1 FOR UPDATE SKIP LOCKED)
		 UPDATE public.async_text_results r SET body_envelope=NULL FROM due WHERE r.job_id=due.job_id`, limit)
		if err != nil {
			return fmt.Errorf("expire async result envelopes: %w", err)
		}
		affected = tag.RowsAffected()
		return nil
	})
	if err != nil {
		return 0, err
	}
	return affected, nil
}
