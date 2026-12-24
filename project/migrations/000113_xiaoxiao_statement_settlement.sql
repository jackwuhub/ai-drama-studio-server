-- New opt-in Xiaoxiao calls only: do not relabel, recalculate, or backfill history.
ALTER TABLE public.upstream_calls
    ADD COLUMN xiaoxiao_statement_checked_at timestamptz,
    ADD COLUMN xiaoxiao_statement_quota_per_cny bigint CHECK (xiaoxiao_statement_quota_per_cny>0 AND provider='xiaoxiao' AND credential_scope='channel:xiaoxiao' OR xiaoxiao_statement_quota_per_cny IS NULL);

CREATE FUNCTION public.protect_xiaoxiao_statement_terms() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.xiaoxiao_statement_quota_per_cny IS DISTINCT FROM OLD.xiaoxiao_statement_quota_per_cny THEN
        RAISE EXCEPTION 'Xiaoxiao statement quota factor is immutable' USING ERRCODE='23514';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER upstream_calls_xiaoxiao_statement_terms BEFORE UPDATE OF xiaoxiao_statement_quota_per_cny
    ON public.upstream_calls FOR EACH ROW EXECUTE FUNCTION public.protect_xiaoxiao_statement_terms();

CREATE TABLE public.xiaoxiao_statement_confirmations (
    call_id uuid PRIMARY KEY REFERENCES public.upstream_calls(id) ON DELETE RESTRICT,
    request_id text NOT NULL UNIQUE CHECK (request_id<>''),
    provider_model text NOT NULL CHECK (provider_model<>''),
    log_id bigint NOT NULL UNIQUE CHECK (log_id>0),
    matched_tier text CHECK (matched_tier ~ '^[a-zA-Z0-9_-]{1,128}$'),
    quota bigint NOT NULL CHECK (quota>=0),
    quota_per_cny bigint NOT NULL CHECK (quota_per_cny>0),
    markup_percent numeric NOT NULL CHECK (markup_percent>=0 AND markup_percent<=10000),
    final_points numeric(20,6) NOT NULL CHECK (final_points>=0 AND final_points<'NaN'::numeric),
    confirmed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE FUNCTION public.protect_xiaoxiao_statement_confirmation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'verified Xiaoxiao statement evidence is immutable' USING ERRCODE='23514';
END;
$$;
CREATE TRIGGER xiaoxiao_statement_confirmation_immutable BEFORE UPDATE OR DELETE OR TRUNCATE
    ON public.xiaoxiao_statement_confirmations FOR EACH STATEMENT
    EXECUTE FUNCTION public.protect_xiaoxiao_statement_confirmation();

ALTER TABLE public.wallet_ledger DROP CONSTRAINT wallet_ledger_entry_type_check;
ALTER TABLE public.wallet_ledger ADD CONSTRAINT wallet_ledger_entry_type_check CHECK (entry_type IN (
    'manual_recharge','recharge_reversal','generation_reserve','generation_charge','generation_release',
    'generation_refund','payment_recharge','payment_refund_reserve','payment_refund_capture','payment_refund_release',
    'generation_ledger_adjustment','generation_provisional_hold'
));
