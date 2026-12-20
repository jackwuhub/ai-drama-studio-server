ALTER TABLE public.generation_jobs
    ADD COLUMN media_request_settings jsonb
    CHECK (media_request_settings IS NULL OR
        (capability IN ('image_generation','image_edit','video_generation') AND jsonb_typeof(media_request_settings) = 'object'));

COMMENT ON COLUMN public.generation_jobs.media_request_settings IS
    'Allowlisted media settings and reference counts at dispatch admission. NULL denotes no snapshot. No request content, source locators, or billing parameters.';
