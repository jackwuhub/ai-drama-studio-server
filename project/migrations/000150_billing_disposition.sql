-- Exceptional response billing decisions. NULL keeps existing settlement flows.
-- The migration runner uses transactions, so index construction is bounded.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';
ALTER TABLE public.upstream_calls
  ADD COLUMN billing_response_unusable boolean NOT NULL DEFAULT false,
  ADD COLUMN billing_disposition varchar(32),
  ADD COLUMN billing_disposition_reason varchar(32),
  ADD CONSTRAINT upstream_calls_billing_disposition_check
    CHECK (billing_disposition IN ('awaiting_verification','failed'));

-- Keep the exceptional decision scan bounded to unresolved response failures.
CREATE INDEX IF NOT EXISTS upstream_calls_billing_decision_idx ON public.upstream_calls(job_id)
 WHERE billing_disposition IS NULL AND
 (billing_response_unusable OR (status='failed' AND
 (NULLIF(upstream_request_id,'') IS NOT NULL OR NULLIF(upstream_task_id,'') IS NOT NULL)));
