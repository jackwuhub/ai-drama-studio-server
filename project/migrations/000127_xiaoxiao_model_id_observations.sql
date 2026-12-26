CREATE TABLE public.xiaoxiao_model_id_observations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    model_ids jsonb NOT NULL CHECK (jsonb_typeof(model_ids) = 'array'),
    added_ids jsonb NOT NULL CHECK (jsonb_typeof(added_ids) = 'array'),
    removed_ids jsonb NOT NULL CHECK (jsonb_typeof(removed_ids) = 'array'),
    observed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX xiaoxiao_model_id_observations_latest
    ON public.xiaoxiao_model_id_observations (observed_at DESC, id DESC);
