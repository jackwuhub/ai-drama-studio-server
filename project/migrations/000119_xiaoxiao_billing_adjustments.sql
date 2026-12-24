-- Append-only corrections to a previously posted Xiaoxiao generation charge.
-- Existing charges and historical balances are not changed.
ALTER TABLE public.xiaoxiao_statement_confirmations ADD COLUMN refund_quota bigint NOT NULL DEFAULT 0 CHECK (refund_quota>=0);
ALTER TABLE public.wallet_ledger DROP CONSTRAINT wallet_ledger_entry_type_check;
ALTER TABLE public.wallet_ledger ADD CONSTRAINT wallet_ledger_entry_type_check CHECK (entry_type IN (
    'manual_recharge','recharge_reversal','generation_reserve','generation_charge','generation_release',
    'generation_refund','payment_recharge','payment_refund_reserve','payment_refund_capture','payment_refund_release',
    'generation_ledger_adjustment','generation_provisional_hold','generation_statement_adjustment'
));
CREATE TABLE public.xiaoxiao_billing_adjustments (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    job_id uuid NOT NULL REFERENCES public.generation_jobs(id) ON DELETE RESTRICT,
    call_id uuid NOT NULL REFERENCES public.upstream_calls(id) ON DELETE RESTRICT,
    request_id text NOT NULL CHECK (request_id<>''),
    net_quota bigint NOT NULL CHECK (net_quota>=0),
    refund_quota bigint NOT NULL CHECK (refund_quota>=0),
    effective_points numeric(20,6) NOT NULL CHECK (effective_points>=0),
    delta_points numeric(20,6) NOT NULL CHECK (delta_points<>'NaN'::numeric),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(call_id,net_quota,refund_quota)
);
CREATE FUNCTION public.protect_xiaoxiao_billing_adjustment() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'Xiaoxiao billing adjustments are immutable' USING ERRCODE='23514';
END;
$$;
CREATE TRIGGER xiaoxiao_billing_adjustments_immutable BEFORE UPDATE OR DELETE OR TRUNCATE
    ON public.xiaoxiao_billing_adjustments FOR EACH STATEMENT
    EXECUTE FUNCTION public.protect_xiaoxiao_billing_adjustment();
