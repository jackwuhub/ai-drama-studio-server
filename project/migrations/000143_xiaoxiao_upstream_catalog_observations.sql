-- Discovery snapshots are independent of operator model configuration and prices.
CREATE TABLE public.xiaoxiao_upstream_catalog_observations (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    models jsonb NOT NULL CHECK (jsonb_typeof(models) = 'object'),
    observed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE public.xiaoxiao_upstream_change_notices (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    model_id text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('added', 'changed', 'removed')),
    fields jsonb NOT NULL CHECK (jsonb_typeof(fields) = 'array'),
    observed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    acknowledged_at timestamptz,
    acknowledged_by uuid REFERENCES public.operators(id) ON DELETE RESTRICT,
    CHECK ((acknowledged_at IS NULL) = (acknowledged_by IS NULL))
);
CREATE INDEX xiaoxiao_upstream_change_notices_unread
    ON public.xiaoxiao_upstream_change_notices (observed_at DESC, id)
    WHERE acknowledged_at IS NULL;
