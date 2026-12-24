-- Fixed is the implicit default. Only an explicit operator save creates a
-- policy; it is deleted if the editable configuration is archived.
CREATE TABLE public.xiaoxiao_offering_price_policies (
    offering_id uuid PRIMARY KEY REFERENCES public.model_current_configurations(offering_id) ON DELETE CASCADE,
    mode text NOT NULL CHECK (mode IN ('fixed', 'follow')),
    markup_percent numeric(11,6) CHECK (markup_percent BETWEEN 0 AND 10000),
    authorized_by uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    status text NOT NULL CHECK (status IN ('fixed','waiting','held','applied','unchanged')),
    reason text CHECK (length(reason) <= 80),
    CHECK ((mode = 'follow') = (markup_percent IS NOT NULL)),
    CHECK ((mode = 'fixed') = (status = 'fixed')),
    CHECK ((status IN ('waiting','held')) = (reason IS NOT NULL))
);

-- The catalog body intentionally omits pricing and can be discarded. A single
-- bounded observation records sanitized reference evidence for the directory.
-- Fresh fetches advance the sequence even when their catalog receipt is reused.
CREATE TABLE public.xiaoxiao_catalog_price_observation (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    sequence_no bigint NOT NULL CHECK (sequence_no > 0),
    snapshot_id uuid NOT NULL REFERENCES public.model_source_receipts(id) ON DELETE RESTRICT,
    observed_at timestamptz NOT NULL,
    evidence jsonb NOT NULL CHECK (jsonb_typeof(evidence) = 'object'
        AND octet_length(evidence::text) <= 16777216)
);
