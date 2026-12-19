CREATE TABLE public.skill_runs (
    job_id uuid PRIMARY KEY REFERENCES public.generation_jobs(id) ON DELETE CASCADE,
    stage text NOT NULL CHECK (stage IN ('outline','entities','script','storyboard','derivatives','asset_prompt','video_prompt')),
    option_ids text[] NOT NULL,
    asset_kind text NOT NULL DEFAULT '',
    combat_hint boolean NOT NULL DEFAULT false,
    manuals jsonb NOT NULL CHECK (jsonb_typeof(manuals) = 'array'),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX skill_runs_recent ON public.skill_runs (created_at DESC, job_id DESC);
CREATE INDEX skill_runs_stage_recent ON public.skill_runs (stage, created_at DESC, job_id DESC);
