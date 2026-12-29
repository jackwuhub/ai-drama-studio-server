-- Support per-job accounting evidence lookups without scanning adjustments.
-- The migration runner uses a transaction, so concurrent index creation is
-- unavailable here. Fail promptly if the table lock cannot be acquired.
SET LOCAL lock_timeout = '2s';
CREATE INDEX xiaoxiao_billing_adjustments_job_idx
    ON public.xiaoxiao_billing_adjustments(job_id);
