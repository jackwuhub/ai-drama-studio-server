-- Only newly admitted configured AICost jobs get a frozen credential reference.
ALTER TABLE public.upstream_calls ADD COLUMN aicost_credential_ref text,
    ADD COLUMN aicost_billing_checked_at timestamptz,
    ADD CONSTRAINT upstream_calls_aicost_credential_scope CHECK (
        aicost_credential_ref IS NULL OR (aicost_credential_ref ~ '^[0-9a-f]{64}$' AND
        provider='aicost' AND credential_scope='channel:aicost' AND sequence_no=1));

CREATE FUNCTION public.protect_aicost_credential_ref() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.aicost_credential_ref IS DISTINCT FROM OLD.aicost_credential_ref THEN
        RAISE EXCEPTION 'AICost credential reference is immutable' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER upstream_calls_aicost_credential_ref_immutable BEFORE UPDATE OF aicost_credential_ref
    ON public.upstream_calls FOR EACH ROW EXECUTE FUNCTION public.protect_aicost_credential_ref();

CREATE TABLE public.aicost_original_bills (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    call_id uuid NOT NULL UNIQUE REFERENCES public.upstream_calls(id) ON DELETE RESTRICT,
    job_id uuid NOT NULL UNIQUE REFERENCES public.generation_jobs(id) ON DELETE RESTRICT,
    request_id text NOT NULL CHECK (length(request_id) BETWEEN 1 AND 240),
    provider_model text NOT NULL CHECK (provider_model<>''),
    -- Exact rational evidence; numeric projections are for reporting only.
    consume_quota numeric NOT NULL CHECK (consume_quota>=0 AND consume_quota=trunc(consume_quota) AND consume_quota<'NaN'::numeric),
    refund_quota numeric NOT NULL CHECK (refund_quota>=0 AND refund_quota=trunc(refund_quota) AND refund_quota<=consume_quota),
    quota_per_unit numeric NOT NULL CHECK (quota_per_unit>0 AND quota_per_unit=trunc(quota_per_unit) AND quota_per_unit<'NaN'::numeric),
    log_count integer NOT NULL CHECK (log_count>0),
    markup_percent numeric(12,6) NOT NULL CHECK (markup_percent BETWEEN 0 AND 10000),
    final_points numeric(20,6) NOT NULL CHECK (final_points>=0 AND final_points<'NaN'::numeric),
    delta_points numeric(20,6) NOT NULL CHECK (delta_points<'NaN'::numeric),
    confirmed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TRIGGER aicost_original_bills_immutable BEFORE UPDATE OR DELETE OR TRUNCATE
    ON public.aicost_original_bills FOR EACH STATEMENT EXECUTE FUNCTION public.protect_aicost_settlement_adjustment();

-- Link statement deltas from either provider without conflating historical
-- group-priced AICost rechecks with the new same-token original bill.
ALTER TABLE public.wallet_ledger DROP CONSTRAINT wallet_ledger_entry_type_check;
ALTER TABLE public.wallet_ledger ADD CONSTRAINT wallet_ledger_entry_type_check CHECK (entry_type IN (
    'manual_recharge','recharge_reversal','generation_reserve','generation_charge','generation_release',
    'generation_refund','payment_recharge','payment_refund_reserve','payment_refund_capture','payment_refund_release',
    'generation_ledger_adjustment','generation_provisional_hold','generation_statement_adjustment','generation_aicost_adjustment'
));

CREATE FUNCTION public.link_aicost_original_adjustment() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    SELECT a.job_id INTO STRICT NEW.settled_ledger_job_id
    FROM public.aicost_original_bills a JOIN public.generation_jobs j ON j.id=a.job_id AND j.user_id=NEW.user_id
    WHERE a.id=NEW.source_id AND a.delta_points<>0 AND a.delta_points=-NEW.delta_available AND NEW.delta_reserved=0;
    RETURN NEW;
END;
$$;
CREATE TRIGGER wallet_ledger_link_aicost_original BEFORE INSERT ON public.wallet_ledger
    FOR EACH ROW WHEN (NEW.entry_type='generation_aicost_adjustment') EXECUTE FUNCTION public.link_aicost_original_adjustment();

CREATE INDEX upstream_calls_aicost_original_pending_idx ON public.upstream_calls(job_id)
    WHERE aicost_credential_ref IS NOT NULL AND reconciliation_status IN ('pending','mismatch');
