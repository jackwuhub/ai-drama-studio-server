-- The directory observation is independent of platform settings and prices.
CREATE TABLE public.xiaoxiao_directory_observations (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    snapshot_id uuid NOT NULL REFERENCES public.upstream_catalog_snapshots(id),
    reference_fields jsonb NOT NULL,
    observed_at timestamptz NOT NULL
);
