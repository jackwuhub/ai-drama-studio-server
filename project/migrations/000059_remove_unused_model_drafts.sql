-- A never-published, unreferenced draft can be discarded. Preserve all
-- publication, execution, pricing and diagnostic history once referenced.
CREATE FUNCTION public.model_draft_removal_allowed(target uuid) RETURNS boolean
LANGUAGE sql STABLE AS $$
    SELECT EXISTS (
        SELECT 1 FROM public.model_offerings o
        WHERE o.id=target AND o.status='draft' AND o.published_at IS NULL AND o.listed_at IS NULL
          AND NOT EXISTS (SELECT 1 FROM public.model_activation_contracts WHERE offering_id=o.id)
          AND NOT EXISTS (SELECT 1 FROM public.model_publication_reviews WHERE offering_id=o.id)
          AND NOT EXISTS (SELECT 1 FROM public.generation_jobs WHERE offering_id=o.id)
          AND NOT EXISTS (SELECT 1 FROM public.quotes WHERE offering_id=o.id)
          AND NOT EXISTS (SELECT 1 FROM public.api_key_allowed_models WHERE offering_id=o.id)
          AND NOT EXISTS (SELECT 1 FROM public.model_tests WHERE offering_id=o.id)
          AND NOT EXISTS (SELECT 1 FROM public.model_capabilities WHERE offering_id=o.id)
          AND NOT EXISTS (SELECT 1 FROM public.model_connectivity_attempts WHERE offering_id=o.id)
          AND NOT EXISTS (SELECT 1 FROM public.draft_image_probe_attempts WHERE offering_id=o.id)
          AND NOT EXISTS (SELECT 1 FROM public.model_execution_probe_attempts WHERE model_id=o.public_model_id)
          AND NOT EXISTS (SELECT 1 FROM public.model_capability_template_versions
              WHERE model_id=o.public_model_id AND offering_id IS DISTINCT FROM o.id)
    );
$$;

CREATE OR REPLACE FUNCTION public.enforce_model_capability_template_append() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        PERFORM public.lock_model_execution_configuration(NEW.model_id);
        IF NEW.version = (SELECT COALESCE(max(version),0)+1 FROM public.model_capability_template_versions WHERE model_id=NEW.model_id) THEN
            RETURN NEW;
        END IF;
    ELSIF TG_OP = 'DELETE' THEN
        IF OLD.offering_id::text = current_setting('app.discard_model_draft',true)
            AND public.model_draft_removal_allowed(OLD.offering_id) THEN RETURN OLD; END IF;
    END IF;
    RAISE EXCEPTION 'model capability template versions must be appended in order';
END $$;

CREATE OR REPLACE FUNCTION public.prevent_price_version_removal() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF OLD.offering_id::text = current_setting('app.discard_model_draft',true)
            AND public.model_draft_removal_allowed(OLD.offering_id) THEN RETURN OLD; END IF;
    END IF;
    RAISE EXCEPTION 'price versions cannot be deleted or truncated';
END $$;
