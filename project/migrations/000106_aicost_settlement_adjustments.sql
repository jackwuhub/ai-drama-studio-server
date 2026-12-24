-- No backfill and no activation. This migration adds the append-only evidence
-- and a reporting projection without changing any original settlement fields.
ALTER TABLE public.wallet_ledger DROP CONSTRAINT wallet_ledger_entry_type_check;
ALTER TABLE public.wallet_ledger ADD CONSTRAINT wallet_ledger_entry_type_check CHECK (entry_type IN (
    'manual_recharge','recharge_reversal','generation_reserve','generation_charge','generation_release',
    'generation_refund','payment_recharge','payment_refund_reserve','payment_refund_capture','payment_refund_release',
    'generation_ledger_adjustment'
));

-- Corrections are existing liabilities, not new admissions. An explicit
-- overage allowance (default zero) preserves the preexisting database guard;
-- ordinary spending/admission still compares actual totals to points_limit.
ALTER TABLE public.api_keys ADD COLUMN settled_ledger_limit_overage numeric(21,6) NOT NULL DEFAULT 0
    CHECK (settled_ledger_limit_overage >= 0 AND settled_ledger_limit_overage < 'NaN'::numeric);
ALTER TABLE public.api_keys DROP CONSTRAINT api_keys_check;
ALTER TABLE public.api_keys ADD CONSTRAINT api_keys_consumption_limit_check
    CHECK (consumed_points+reserved_points <= points_limit+settled_ledger_limit_overage);

-- Release/refund/limit increases must not leave unused overage available to
-- later writes. Preserve the check's rejection for a spending increase that
-- did not explicitly supply a larger allowance in the correction statement.
CREATE FUNCTION public.shrink_settled_ledger_key_overage() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.settled_ledger_limit_overage := LEAST(NEW.settled_ledger_limit_overage,
      CASE WHEN NEW.points_limit IS NULL THEN 0 ELSE
        GREATEST(0,NEW.consumed_points+NEW.reserved_points-NEW.points_limit) END);
    RETURN NEW;
END;
$$;
CREATE TRIGGER api_keys_shrink_ledger_overage BEFORE UPDATE OF consumed_points,reserved_points,points_limit,settled_ledger_limit_overage
    ON public.api_keys FOR EACH ROW EXECUTE FUNCTION public.shrink_settled_ledger_key_overage();

ALTER TABLE public.generation_jobs
    ADD COLUMN settled_ledger_effective_points numeric(20,6),
    ADD COLUMN settled_ledger_consume_raw numeric(30,12),
    ADD COLUMN settled_ledger_refund_raw numeric(30,12);

CREATE TABLE public.aicost_settlement_adjustments (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    job_id uuid NOT NULL REFERENCES public.generation_jobs(id) ON DELETE RESTRICT,
    call_id uuid NOT NULL REFERENCES public.upstream_calls(id) ON DELETE RESTRICT,
    request_id varchar(240) NOT NULL CHECK (request_id<>''),
    upstream_model_id text NOT NULL CHECK (upstream_model_id<>''),
    credential_scope text NOT NULL CHECK (credential_scope<>''),
    execution_group text NOT NULL CHECK (execution_group<>''),
    original_charge_id uuid NOT NULL REFERENCES public.wallet_ledger(id) ON DELETE RESTRICT,
    quota_per_unit numeric(20,0) NOT NULL CHECK (quota_per_unit>0 AND quota_per_unit<'NaN'::numeric),
    min_log_id bigint NOT NULL CHECK (min_log_id>0),
    max_log_id bigint NOT NULL CHECK (max_log_id>=min_log_id),
    log_count integer NOT NULL CHECK (log_count>0),
    ledger_prefix_digest text NOT NULL CHECK (ledger_prefix_digest ~ '^[0-9a-f]{64}$'),
    consume_raw numeric(30,12) NOT NULL CHECK (consume_raw>=0 AND consume_raw<'NaN'::numeric),
    refund_raw numeric(30,12) NOT NULL CHECK (refund_raw>=0 AND refund_raw<=consume_raw),
    effective_points numeric(20,6) NOT NULL CHECK (effective_points>=0 AND effective_points<'NaN'::numeric),
    delta_points numeric(20,6) NOT NULL CHECK (delta_points<'NaN'::numeric),
    confirmed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (call_id,max_log_id)
);
COMMENT ON TABLE public.aicost_settlement_adjustments IS 'Verified same-request AICost ledger reviews. Zero delta confirms a review without posting wallet or Key movement.';

CREATE FUNCTION public.protect_aicost_settlement_adjustment() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'verified AICost settlement evidence is immutable' USING ERRCODE='23514';
END;
$$;
CREATE TRIGGER aicost_settlement_adjustments_immutable BEFORE UPDATE OR DELETE OR TRUNCATE
    ON public.aicost_settlement_adjustments FOR EACH STATEMENT EXECUTE FUNCTION public.protect_aicost_settlement_adjustment();

CREATE FUNCTION public.project_aicost_settlement_adjustment() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE public.generation_jobs SET settled_ledger_effective_points=NEW.effective_points,
        settled_ledger_consume_raw=NEW.consume_raw,settled_ledger_refund_raw=NEW.refund_raw
    WHERE id=NEW.job_id;
    RETURN NEW;
END;
$$;
CREATE TRIGGER aicost_settlement_adjustments_project AFTER INSERT ON public.aicost_settlement_adjustments
    FOR EACH ROW EXECUTE FUNCTION public.project_aicost_settlement_adjustment();

CREATE FUNCTION public.protect_aicost_settlement_projection() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF pg_trigger_depth() < 2 AND (
        (TG_OP='INSERT' AND (NEW.settled_ledger_effective_points IS NOT NULL OR NEW.settled_ledger_consume_raw IS NOT NULL OR NEW.settled_ledger_refund_raw IS NOT NULL))
        OR (TG_OP='UPDATE' AND (NEW.settled_ledger_effective_points,NEW.settled_ledger_consume_raw,NEW.settled_ledger_refund_raw)
            IS DISTINCT FROM (OLD.settled_ledger_effective_points,OLD.settled_ledger_consume_raw,OLD.settled_ledger_refund_raw))
    ) THEN
        RAISE EXCEPTION 'verified AICost projection is evidence-owned' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER generation_jobs_protect_aicost_settlement_projection
    BEFORE INSERT OR UPDATE OF settled_ledger_effective_points,settled_ledger_consume_raw,settled_ledger_refund_raw
    ON public.generation_jobs FOR EACH ROW EXECUTE FUNCTION public.protect_aicost_settlement_projection();

-- Scheduling claims are mutable and are never used as confirmation evidence.
CREATE TABLE public.aicost_settlement_recheck_claims (
    call_id uuid PRIMARY KEY REFERENCES public.upstream_calls(id) ON DELETE RESTRICT,
    checked_at timestamptz NOT NULL
);
CREATE INDEX aicost_settlement_recent_call_idx ON public.upstream_calls(submitted_at,id)
    WHERE provider='aicost' AND sequence_no=1 AND status='succeeded' AND upstream_request_id IS NOT NULL;

-- Time-series readers classify correction debits and credits at posting time.
-- Freeze the owner-checked link to the original job on the new ledger row.
ALTER TABLE public.wallet_ledger ADD COLUMN settled_ledger_job_id uuid REFERENCES public.generation_jobs(id) ON DELETE RESTRICT;
CREATE FUNCTION public.link_aicost_wallet_adjustment() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    SELECT a.job_id INTO STRICT NEW.settled_ledger_job_id
    FROM public.aicost_settlement_adjustments a JOIN public.generation_jobs j ON j.id=a.job_id AND j.user_id=NEW.user_id
    WHERE a.id=NEW.source_id AND a.delta_points<>0 AND a.delta_points=-NEW.delta_available AND NEW.delta_reserved=0;
    RETURN NEW;
END;
$$;
CREATE TRIGGER wallet_ledger_link_aicost_adjustment BEFORE INSERT ON public.wallet_ledger
    FOR EACH ROW WHEN (NEW.entry_type='generation_ledger_adjustment') EXECUTE FUNCTION public.link_aicost_wallet_adjustment();
CREATE INDEX wallet_ledger_settled_adjustment_time_idx ON public.wallet_ledger(occurred_at)
    WHERE entry_type='generation_ledger_adjustment';
