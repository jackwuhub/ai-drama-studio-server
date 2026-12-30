-- Bound lock acquisition and constraint validation during deployment.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '15s';
CREATE TABLE public.point_redemption_codes (
    id uuid PRIMARY KEY,
    code_hash bytea NOT NULL UNIQUE,
    code_ciphertext bytea NOT NULL,
    points numeric(20,6) NOT NULL CHECK (points > 0 AND points < 'NaN'::numeric),
    duration_option text NOT NULL CHECK (duration_option IN ('1d','7d','1mo','1y')),
    created_by uuid NOT NULL REFERENCES public.operators(id),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    redeemed_user_id uuid REFERENCES public.users(id),
    redeemed_at timestamptz,
    CHECK ((redeemed_user_id IS NULL) = (redeemed_at IS NULL)),
    CHECK (expires_at > created_at)
);
CREATE INDEX point_redemption_codes_created_idx ON public.point_redemption_codes(created_at DESC,id DESC);
ALTER TABLE public.recharges
    ALTER COLUMN operator_id DROP NOT NULL,
    DROP CONSTRAINT recharges_source_check,
    ADD COLUMN point_code_id uuid UNIQUE REFERENCES public.point_redemption_codes(id),
    ADD CONSTRAINT recharges_source_check CHECK (
      (source='manual_recharge' AND operator_id IS NOT NULL AND point_code_id IS NULL) OR
      (source='point_code_recharge' AND operator_id IS NULL AND point_code_id IS NOT NULL)
    );
ALTER TABLE public.wallet_ledger DROP CONSTRAINT wallet_ledger_entry_type_check;
ALTER TABLE public.wallet_ledger ADD CONSTRAINT wallet_ledger_entry_type_check CHECK (entry_type IN (
    'manual_recharge','recharge_reversal','generation_reserve','generation_charge','generation_release',
    'generation_refund','payment_recharge','payment_refund_reserve','payment_refund_capture','payment_refund_release',
    'generation_ledger_adjustment','generation_provisional_hold','generation_statement_adjustment','generation_aicost_adjustment',
    'point_code_recharge'
));
