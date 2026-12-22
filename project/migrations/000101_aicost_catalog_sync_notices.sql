-- Directory responses currently have no completeness proof. Keep sync
-- episodes separate from per-model diffs and from operational model state.
CREATE TABLE public.aicost_catalog_sync_state (
    source_scope varchar(120) PRIMARY KEY,
    observed_at timestamptz NOT NULL,
    outcome text NOT NULL CHECK (outcome IN ('accepted', 'sync_failed', 'coverage_unverified'))
);

CREATE TABLE public.aicost_catalog_sync_notices (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    source_scope varchar(120) NOT NULL REFERENCES public.aicost_catalog_sync_state(source_scope) ON DELETE RESTRICT,
    observed_at timestamptz NOT NULL,
    kind text NOT NULL CHECK (kind IN ('sync_failed', 'coverage_unverified', 'sync_recovered')),
    acknowledged_at timestamptz,
    acknowledged_by uuid REFERENCES public.operators(id) ON DELETE RESTRICT,
    CHECK ((acknowledged_at IS NULL) = (acknowledged_by IS NULL)),
    UNIQUE (source_scope, observed_at)
);

CREATE INDEX aicost_catalog_sync_notices_pending_idx
    ON public.aicost_catalog_sync_notices (observed_at DESC, id) WHERE acknowledged_at IS NULL;
