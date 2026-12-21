-- Current configuration rows have a single owning UUID. Validate future
-- writes without touching immutable template history or reissuing tokens.
ALTER TABLE public.model_current_configurations
    ADD CONSTRAINT model_current_template_offering_identity CHECK (
        specification IS NULL OR (specification->>'model_id') IS NOT DISTINCT FROM offering_id::text
    ) NOT VALID;
