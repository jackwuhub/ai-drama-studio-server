package generation

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type TextQuotaLane uint8

const (
	TextQuotaRealtime TextQuotaLane = iota + 1
	TextQuotaAsync
)

// TryTextQuota gates exactly one possible POST start. A positive delay means
// refused; callers must try again after waiting outside the transaction. When
// both lanes have demand at least every fourth start is available to async,
// then a realtime waiter gets priority (idle realtime priority expires).
func (s AsyncQueueStore) TryTextQuota(ctx context.Context, scope string, spacing time.Duration, lane TextQuotaLane) (time.Duration, error) {
	if s.DB == nil {
		return 0, ErrAsyncQueueInput
	}
	var delay time.Duration
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		var err error
		delay, err = TryTextQuotaTx(ctx, tx, scope, spacing, lane)
		return err
	})
	if err != nil {
		return 0, err
	}
	return delay, nil
}

// TryTextQuotaTx allows the first-send intent and its quota permit to commit
// together. Positive delay does not consume a permit. If the caller rolls back,
// that also rolls back demand, so announce async worker demand separately.
func TryTextQuotaTx(ctx context.Context, tx pgx.Tx, scope string, spacing time.Duration, lane TextQuotaLane) (time.Duration, error) {
	if tx == nil || !asyncScope.MatchString(scope) || spacing < time.Millisecond || spacing > time.Minute || !validTextQuotaLane(lane) {
		return 0, ErrAsyncQueueInput
	}
	if err := lockTextQuota(ctx, tx, scope); err != nil {
		return 0, err
	}
	if err := recordTextQuotaDemand(ctx, tx, scope, lane); err != nil {
		return 0, err
	}
	// Read the database clock only after waiting for the quota row lock.
	// Do not allow many blocked callers to pre-reserve future time slots.
	var delay int64
	err := tx.QueryRow(ctx, `WITH stamp AS (SELECT clock_timestamp() AS t), eligible AS (
			SELECT stamp.t, GREATEST(q.next_start_at,q.blocked_until,stamp.t) AS ready_at,
			CASE WHEN $2::boolean THEN q.realtime_streak<3 OR q.async_waiter_at+interval '750 milliseconds'<=stamp.t OR NOT EXISTS(
				SELECT 1 FROM public.async_text_queue aq WHERE aq.quota_scope=$1 AND aq.status IN ('pending','claimed')
				AND aq.queue_expires_at>stamp.t)
			ELSE q.realtime_streak>0 OR q.realtime_waiter_at+interval '750 milliseconds'<=stamp.t END AS lane_ready
			FROM public.text_dispatch_quota q CROSS JOIN stamp WHERE q.quota_scope=$1
		), admitted AS (
			UPDATE public.text_dispatch_quota q SET next_start_at=e.t+$3*interval '1 microsecond',
			realtime_streak=CASE WHEN $2 THEN LEAST(3,q.realtime_streak+1) ELSE 0 END,
			updated_at=e.t FROM eligible e WHERE quota_scope=$1 AND e.lane_ready AND e.ready_at<=e.t RETURNING 1
		) SELECT CASE WHEN EXISTS(SELECT 1 FROM admitted) THEN 0
			ELSE GREATEST(1000,CEIL(EXTRACT(epoch FROM (ready_at-t))*1000000)::bigint,CASE WHEN lane_ready THEN 0 ELSE $3 END)
			END FROM eligible`, scope, lane == TextQuotaRealtime, quotaSpacingMicros(spacing)).Scan(&delay)
	if err != nil {
		return 0, err
	}
	return time.Duration(delay) * time.Microsecond, nil
}

// PostgreSQL intervals use microsecond precision. Round up so a configured
// requests-per-minute or per-second limit never becomes faster when crossing that boundary.
func quotaSpacingMicros(spacing time.Duration) int64 {
	return (spacing + time.Microsecond - 1).Microseconds()
}

func validTextQuotaLane(lane TextQuotaLane) bool {
	return lane == TextQuotaRealtime || lane == TextQuotaAsync
}

func recordTextQuotaDemand(ctx context.Context, tx pgx.Tx, scope string, lane TextQuotaLane) error {
	_, err := tx.Exec(ctx, `UPDATE public.text_dispatch_quota SET
		realtime_waiter_at=CASE WHEN $2 THEN clock_timestamp() ELSE realtime_waiter_at END,
		async_waiter_at=CASE WHEN NOT $2 THEN clock_timestamp() ELSE async_waiter_at END WHERE quota_scope=$1`, scope, lane == TextQuotaRealtime)
	return err
}

// MarkTextQuotaDemand is the independently committed worker demand signal; it
// reserves no quota. Call outside admission transactions, before attempting
// a handoff, so rolled-back denials still participate in lane fairness.
func (s AsyncQueueStore) MarkTextQuotaDemand(ctx context.Context, scope string, lane TextQuotaLane) error {
	if s.DB == nil || !asyncScope.MatchString(scope) || !validTextQuotaLane(lane) {
		return ErrAsyncQueueInput
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := lockTextQuota(ctx, tx, scope); err != nil {
			return err
		}
		return recordTextQuotaDemand(ctx, tx, scope, lane)
	})
}

func lockTextQuota(ctx context.Context, tx pgx.Tx, scope string) error {
	if _, err := tx.Exec(ctx, `INSERT INTO public.text_dispatch_quota(quota_scope) VALUES($1) ON CONFLICT DO NOTHING`, scope); err != nil {
		return err
	}
	var found bool
	return tx.QueryRow(ctx, `SELECT true FROM public.text_dispatch_quota WHERE quota_scope=$1 FOR UPDATE`, scope).Scan(&found)
}

// DeferTextQuota applies provider cooldown across all callers and instances.
// A shorter later Retry-After cannot overwrite a longer existing cooldown.
func (s AsyncQueueStore) DeferTextQuota(ctx context.Context, scope string, delay time.Duration) error {
	if s.DB == nil || !asyncScope.MatchString(scope) || delay < time.Millisecond || delay > 30*24*time.Hour {
		return ErrAsyncQueueInput
	}
	return pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if err := lockTextQuota(ctx, tx, scope); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE public.text_dispatch_quota SET
			blocked_until=GREATEST(blocked_until,clock_timestamp()+$2*interval '1 microsecond'),updated_at=clock_timestamp()
			WHERE quota_scope=$1`, scope, delay.Microseconds())
		return err
	})
}
