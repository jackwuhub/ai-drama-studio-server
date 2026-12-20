-- Keep the single row actually used by the historical adapter, rather than
-- requiring the complete imported catalog to execute a reviewed model.
ALTER TABLE public.model_publication_reviews ADD COLUMN execution_spec jsonb
    CHECK (execution_spec IS NULL OR jsonb_typeof(execution_spec)='object');

CREATE FUNCTION public.legacy_review_execution_spec(source_id uuid, scope text, model_id text) RETURNS jsonb
LANGUAGE sql STABLE AS $$
    SELECT (jsonb_agg(entry.model)->0)
    FROM public.upstream_catalog_snapshots s
    CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(s.payload #> '{data,models}')='array'
        THEN s.payload #> '{data,models}' ELSE '[]'::jsonb END) entry(model)
    WHERE s.id=$1 AND s.fetch_status='succeeded' AND s.source_scope=$2
      AND jsonb_typeof(entry.model)='object' AND entry.model->>'model_name'=$3
    HAVING count(*)=1;
$$;

ALTER TABLE public.model_publication_reviews DISABLE TRIGGER model_publication_reviews_immutable;
UPDATE public.model_publication_reviews r
SET execution_spec=public.legacy_review_execution_spec(r.source_snapshot_id,r.credential_scope,r.upstream_model_id)
WHERE r.decision='approved';
ALTER TABLE public.model_publication_reviews ENABLE TRIGGER model_publication_reviews_immutable;

CREATE FUNCTION public.freeze_model_review_execution_spec() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.execution_spec := NULL;
    IF NEW.decision='approved' THEN
        NEW.execution_spec := public.legacy_review_execution_spec(NEW.source_snapshot_id,NEW.credential_scope,NEW.upstream_model_id);
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER model_publication_review_freeze_spec BEFORE INSERT ON public.model_publication_reviews
    FOR EACH ROW EXECUTE FUNCTION public.freeze_model_review_execution_spec();
