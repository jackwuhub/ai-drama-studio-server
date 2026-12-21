-- Price-only rows remain non-formal candidates: they have no current
-- configuration and have never been published. The operator listing checks
-- those facts, rather than interpreting a draft state as a configuration.
UPDATE public.model_offerings SET status='unpublished' WHERE status IN ('draft','testing');
ALTER TABLE public.model_offerings DROP CONSTRAINT model_offerings_status_check,
    ALTER COLUMN status SET DEFAULT 'unpublished',
    ADD CONSTRAINT model_offerings_status_check CHECK (status IN ('unpublished','published','retired'));
