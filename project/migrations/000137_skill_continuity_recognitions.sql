-- Store only the classification result, never project text or model output.
CREATE TABLE public.skill_continuity_recognitions (
    request_key text PRIMARY KEY CHECK (length(request_key) = 64),
    request_fingerprint text NOT NULL CHECK (length(request_fingerprint) = 64),
    child_job_id uuid UNIQUE REFERENCES public.generation_jobs(id),
    matched boolean,
    created_at timestamptz NOT NULL DEFAULT now(),
    completed_at timestamptz,
    CHECK ((matched IS NULL) = (completed_at IS NULL))
);
