ALTER TABLE public.generation_jobs
    ALTER COLUMN reservation_id DROP NOT NULL,
    ADD COLUMN due_points numeric(20,6) CHECK (due_points >= 0),
    DROP CONSTRAINT generation_jobs_status_check,
    ADD CONSTRAINT generation_jobs_status_check CHECK (status IN (
        'reserved','submitting','queued','running','succeeded','failed',
        'submit_unknown','expired','settlement_pending'
    ));

COMMENT ON COLUMN public.generation_jobs.reservation_id IS '旧任务的预占记录；后付费任务为空。';
COMMENT ON COLUMN public.generation_jobs.due_points IS '后付费任务经核验的应收积分；未取得可核验用量时为空。';
