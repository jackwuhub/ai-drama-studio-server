-- Operator discovery only. Store classified candidates, not supplier payloads,
-- and never use this table to configure or publish platform models.
CREATE TABLE public.aicost_candidate_snapshots (
    credential_ref text PRIMARY KEY CHECK (credential_ref ~ '^[0-9a-f]{64}$'),
    observed_at timestamptz NOT NULL,
    candidates jsonb NOT NULL CHECK (jsonb_typeof(candidates) = 'array')
);
