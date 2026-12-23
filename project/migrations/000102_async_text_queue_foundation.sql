-- Additive only. Legacy generation, wallet, reconciliation and readers remain
-- unchanged until an enabled writer explicitly hands a queued item to admission.
CREATE TABLE public.async_text_queue (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES public.users(id) ON DELETE RESTRICT,
    api_key_id uuid NOT NULL,
    offering_id uuid NOT NULL REFERENCES public.model_offerings(id) ON DELETE RESTRICT,
    item_key varchar(128) NOT NULL CHECK (btrim(item_key) <> ''),
    request_fingerprint char(64) NOT NULL CHECK (request_fingerprint ~ '^[0-9a-f]{64}$'),
    protocol varchar(32) NOT NULL CHECK (btrim(protocol) <> ''),
    quota_scope varchar(128) NOT NULL CHECK (btrim(quota_scope) <> ''),
    -- Server-owned immutable admission expectations; never caller-supplied IDs
    -- or a substitute for checking the current offering and key at dispatch.
    acceptance_snapshot jsonb NOT NULL CHECK (jsonb_typeof(acceptance_snapshot) = 'object' AND acceptance_snapshot <> '{}'::jsonb),
    -- Opaque payload protected by the application; omit after handoff/failure.
    payload_envelope bytea,
    queued_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    queue_expires_at timestamptz NOT NULL,
    idempotency_until timestamptz NOT NULL,
    status varchar(16) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','claimed','handed_off','failed')),
    claim_token uuid,
    claim_until timestamptz,
    handoff_job_id uuid UNIQUE REFERENCES public.generation_jobs(id) ON DELETE RESTRICT,
    failure_code varchar(80),
    failed_at timestamptz,
    FOREIGN KEY (api_key_id, user_id) REFERENCES public.api_keys(id, user_id) ON DELETE RESTRICT,
    UNIQUE (user_id, api_key_id, item_key),
    CHECK (queue_expires_at > queued_at AND idempotency_until >= queue_expires_at),
    CHECK ((status = 'claimed') = (claim_token IS NOT NULL) AND (claim_token IS NULL) = (claim_until IS NULL)),
    CHECK (claim_until IS NULL OR (claim_until > queued_at AND claim_until <= queue_expires_at)),
    CHECK ((status = 'handed_off') = (handoff_job_id IS NOT NULL)),
    CHECK (handoff_job_id IS NULL OR handoff_job_id = id),
    CHECK ((status = 'failed') = (failure_code IS NOT NULL) AND (failure_code IS NULL OR failure_code ~ '^[A-Z0-9_]+$')),
    CHECK ((status = 'failed') = (failed_at IS NOT NULL) AND (failed_at IS NULL OR failed_at >= queued_at)),
    CHECK ((status IN ('pending', 'claimed')) = (payload_envelope IS NOT NULL)),
    CHECK (payload_envelope IS NULL OR octet_length(payload_envelope) BETWEEN 1 AND 1048576)
);

CREATE INDEX async_text_queue_schedulable_idx ON public.async_text_queue (user_id, queued_at, id)
    WHERE status IN ('pending','claimed');
CREATE INDEX async_text_queue_expiry_idx ON public.async_text_queue (queue_expires_at, id)
    WHERE status IN ('pending','claimed');
CREATE INDEX async_text_queue_claim_expiry_idx ON public.async_text_queue (claim_until, id)
    WHERE status = 'claimed';
CREATE INDEX async_text_queue_quota_scope_idx ON public.async_text_queue (quota_scope, queue_expires_at)
    WHERE status IN ('pending','claimed');
CREATE INDEX async_text_queue_history_idx ON public.async_text_queue (user_id, queued_at DESC, id DESC);
CREATE INDEX async_text_queue_failures_idx ON public.async_text_queue (failed_at DESC, id) WHERE status = 'failed';
CREATE INDEX async_text_queue_idempotency_expiry_idx ON public.async_text_queue (idempotency_until, id)
    WHERE status = 'failed';

CREATE SEQUENCE public.async_text_queue_user_turn;
CREATE TABLE public.async_text_queue_fairness (
    user_id uuid PRIMARY KEY REFERENCES public.users(id) ON DELETE CASCADE,
    last_turn bigint NOT NULL CHECK (last_turn > 0)
);

-- Published delivery means this row was committed with a complete validated
-- body. A null envelope after retention cleanup does not erase delivery facts.
-- Wallet and ledger workers never write this table.
CREATE TABLE public.async_text_results (
    job_id uuid PRIMARY KEY REFERENCES public.async_text_queue(handoff_job_id) ON DELETE RESTRICT,
    body_envelope bytea,
    delivered_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz NOT NULL,
    CHECK (expires_at > delivered_at),
    CHECK (body_envelope IS NULL OR octet_length(body_envelope) BETWEEN 1 AND 8388608)
);
CREATE INDEX async_text_results_expiry_idx ON public.async_text_results (expires_at, job_id)
    WHERE body_envelope IS NOT NULL;

-- Only the insertion of a complete body establishes delivery. Expiration can
-- remove bytes, but not rewrite established delivery evidence or restore it.
CREATE FUNCTION public.guard_async_text_result() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.body_envelope IS NULL THEN
            RAISE EXCEPTION 'async text delivery requires a complete result envelope' USING ERRCODE='23514';
        END IF;
    ELSIF NEW.job_id IS DISTINCT FROM OLD.job_id
       OR NEW.delivered_at IS DISTINCT FROM OLD.delivered_at
       OR NEW.expires_at IS DISTINCT FROM OLD.expires_at
       OR (NEW.body_envelope IS DISTINCT FROM OLD.body_envelope AND
           (NEW.body_envelope IS NOT NULL OR OLD.expires_at > statement_timestamp())) THEN
        RAISE EXCEPTION 'async text delivery evidence is immutable' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER async_text_results_guard BEFORE INSERT OR UPDATE ON public.async_text_results
    FOR EACH ROW EXECUTE FUNCTION public.guard_async_text_result();

-- This is state, not an additional provider limit. quota_scope is a trusted
-- configured opaque identifier for a shared real quota, never a credential.
-- Writers serialize on one row and reserve no burst credit after idle/restart.
CREATE TABLE public.text_dispatch_quota (
    quota_scope varchar(128) PRIMARY KEY CHECK (btrim(quota_scope) <> ''),
    next_start_at timestamptz NOT NULL DEFAULT '-infinity',
    blocked_until timestamptz NOT NULL DEFAULT '-infinity',
    realtime_waiter_at timestamptz NOT NULL DEFAULT '-infinity',
    async_waiter_at timestamptz NOT NULL DEFAULT '-infinity',
    realtime_streak integer NOT NULL DEFAULT 0 CHECK (realtime_streak BETWEEN 0 AND 3),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

COMMENT ON TABLE public.async_text_queue IS 'Durable async text intake, not a generation admission or a billable call. Never reinterpret legacy queued jobs.';
COMMENT ON COLUMN public.async_text_queue.handoff_job_id IS 'Same UUID as intake; coupled transactionally with ordinary generation admission and the first send intent.';
COMMENT ON TABLE public.async_text_results IS 'Independent delivery evidence and expiring protected result; ledger settlement cannot replace it.';
COMMENT ON TABLE public.text_dispatch_quota IS 'Shared generation POST pacing and provider cooldown across instances and restarts; not the usage-log GET limiter.';
