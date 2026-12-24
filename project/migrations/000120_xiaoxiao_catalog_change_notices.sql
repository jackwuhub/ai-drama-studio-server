-- Operator-only notices for changes between accepted Xiaoxiao observations.
-- Price evidence can change while the price-free catalog receipt is reused.
CREATE TABLE public.xiaoxiao_catalog_change_notices (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    sequence_no bigint NOT NULL CHECK (sequence_no > 0),
    snapshot_id uuid NOT NULL REFERENCES public.model_source_receipts(id) ON DELETE RESTRICT,
    model_id text NOT NULL CHECK (length(model_id) BETWEEN 1 AND 200),
    kind text NOT NULL CHECK (kind IN ('added', 'changed')),
    fields jsonb NOT NULL CHECK (jsonb_typeof(fields) = 'array'),
    observed_at timestamptz NOT NULL,
    acknowledged_at timestamptz,
    acknowledged_by uuid REFERENCES public.operators(id) ON DELETE RESTRICT,
    UNIQUE (sequence_no, model_id),
    CHECK ((acknowledged_at IS NULL) = (acknowledged_by IS NULL))
);
CREATE INDEX xiaoxiao_catalog_change_notices_pending_idx
    ON public.xiaoxiao_catalog_change_notices (observed_at DESC, id) WHERE acknowledged_at IS NULL;
