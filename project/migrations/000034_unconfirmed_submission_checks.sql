CREATE TABLE public.unconfirmed_submission_checks (
    call_id uuid PRIMARY KEY REFERENCES public.upstream_calls(id) ON DELETE CASCADE,
    checked_at timestamptz NOT NULL,
    matched_at timestamptz,
    consume_amount numeric,
    refund_amount numeric,
    CHECK ((matched_at IS NULL AND consume_amount IS NULL AND refund_amount IS NULL) OR
           (matched_at IS NOT NULL AND consume_amount IS NOT NULL AND refund_amount IS NOT NULL AND consume_amount >= refund_amount AND refund_amount >= 0))
);
COMMENT ON TABLE public.unconfirmed_submission_checks IS
    'Provider ledger evidence only; does not establish result delivery or post a user wallet charge.';
