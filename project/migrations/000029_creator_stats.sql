-- Creator dashboard has a single reporting timezone (Asia/Shanghai). A
-- midnight row with no user is the commit marker for that whole local day,
-- including days with no activity. Other rows are owner/model/key rollups;
-- null offering denotes an unattributed ledger posting.
CREATE TABLE public.creator_stats_hourly (
    bucket_start timestamptz NOT NULL,
    user_id uuid,
    offering_id uuid,
    api_key_id uuid,
    calls bigint NOT NULL CHECK (calls >= 0),
    charged_points numeric NOT NULL CHECK (charged_points >= 0),
    refunded_points numeric NOT NULL CHECK (refunded_points >= 0),
    generated_at timestamptz,
    CHECK (
        (user_id IS NULL AND offering_id IS NULL AND api_key_id IS NULL AND generated_at IS NOT NULL
            AND calls=0 AND charged_points=0 AND refunded_points=0)
        OR (user_id IS NOT NULL AND generated_at IS NULL
            AND (offering_id IS NOT NULL OR (api_key_id IS NULL AND calls=0)))
    )
);

CREATE UNIQUE INDEX creator_stats_hourly_day_marker_idx
    ON public.creator_stats_hourly(bucket_start) WHERE user_id IS NULL;
CREATE INDEX creator_stats_hourly_owner_idx ON public.creator_stats_hourly(user_id,bucket_start);
CREATE INDEX creator_stats_hourly_time_idx ON public.creator_stats_hourly(bucket_start);

-- Existing generation_jobs time, primary-key and reservation unique indexes
-- cover the other joins. The ledger's owner/time index serves live reads.
CREATE INDEX wallet_ledger_creator_generation_time_idx ON public.wallet_ledger(occurred_at)
    WHERE entry_type IN ('generation_charge','generation_refund');

CREATE INDEX generation_jobs_creator_pending_idx ON public.generation_jobs(user_id,updated_at,id)
    WHERE status='settlement_pending';
CREATE INDEX generation_jobs_creator_result_expiry_idx ON public.generation_jobs(user_id,result_expires_at,id)
    WHERE capability IN ('image_generation','image_edit','video_generation')
      AND status IN ('succeeded','settlement_pending') AND result_expires_at IS NOT NULL;
