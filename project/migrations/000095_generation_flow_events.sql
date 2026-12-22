-- Record transitions rather than subtracting queue snapshots: a short task
-- can enter and leave several nodes between two reads of the dashboard.
CREATE TABLE public.generation_flow_events (
    occurred_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    job_id uuid NOT NULL,
    node text NOT NULL CHECK (node IN ('start','submitting','running','submit_unknown','evidence','delivered','failed','billing_worker','settling','settled'))
);
CREATE INDEX generation_flow_events_time_idx ON public.generation_flow_events (occurred_at);

CREATE FUNCTION public.record_generation_job_flow() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
DECLARE
    previous_status text;
    previous_delivery timestamptz;
    previous_due numeric;
    previous_reserved numeric;
    stage text;
BEGIN
    IF TG_OP = 'INSERT' THEN
        INSERT INTO public.generation_flow_events (job_id,node) VALUES (NEW.id,'start');
    ELSE
        previous_status := OLD.status;
        previous_delivery := OLD.task_completed_at;
        previous_due := OLD.due_points;
        previous_reserved := OLD.reserved_points;
    END IF;

    IF NEW.status IS DISTINCT FROM previous_status THEN
        stage := CASE NEW.status
            WHEN 'reserved' THEN 'submitting' WHEN 'submitting' THEN 'submitting'
            WHEN 'queued' THEN 'running' WHEN 'running' THEN 'running'
            WHEN 'submit_unknown' THEN 'submit_unknown'
            WHEN 'failed' THEN 'failed' WHEN 'expired' THEN 'failed' END;
        IF stage IS NOT NULL AND NOT (
            COALESCE(previous_status IN ('reserved','submitting') AND stage='submitting',false)
            OR COALESCE(previous_status IN ('queued','running') AND stage='running',false)
            OR COALESCE(previous_status IN ('failed','expired') AND stage='failed',false)
        ) THEN
            INSERT INTO public.generation_flow_events (job_id,node) VALUES (NEW.id,stage);
        END IF;
    END IF;

    IF previous_delivery IS NULL AND NEW.status NOT IN ('failed','expired') AND (
        NEW.task_completed_at IS NOT NULL OR (NEW.status='succeeded' AND NEW.status IS DISTINCT FROM previous_status AND NOT EXISTS (
            SELECT 1 FROM public.upstream_calls c WHERE c.job_id=NEW.id AND c.sequence_no=1 AND c.observed_result->>'operator_confirmed'='true'
        ))
    ) THEN
        INSERT INTO public.generation_flow_events (job_id,node) VALUES (NEW.id,'delivered');
    END IF;

    IF (NEW.status='settlement_pending' AND NEW.status IS DISTINCT FROM previous_status)
        OR (previous_due IS NULL AND NEW.due_points IS NOT NULL AND NEW.status<>'succeeded') THEN
        INSERT INTO public.generation_flow_events (job_id,node) VALUES (NEW.id,'settling');
    END IF;

    IF (NEW.status='succeeded' AND NEW.status IS DISTINCT FROM previous_status AND NEW.charged_points=0)
        OR (NEW.status IN ('failed','expired') AND NEW.due_points IS NULL AND NEW.reserved_points=0 AND NEW.charged_points=0
            AND COALESCE(NEW.error_code,'') <> 'DELIVERY_DEADLINE_EXCEEDED' AND (
                NOT COALESCE(previous_status IN ('failed','expired'),false) OR previous_reserved>0
            )) THEN
        INSERT INTO public.generation_flow_events (job_id,node) VALUES (NEW.id,'settled');
    END IF;
    RETURN NULL;
END;
$$;

CREATE TRIGGER generation_job_flow AFTER INSERT OR UPDATE OF status, task_completed_at, due_points, reserved_points
ON public.generation_jobs FOR EACH ROW EXECUTE FUNCTION public.record_generation_job_flow();

CREATE FUNCTION public.record_generation_evidence_flow() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
    IF NEW.sequence_no <> 1 OR jsonb_typeof(NEW.observed_result) IS DISTINCT FROM 'object'
        OR NEW.observed_result->>'operator_confirmed' = 'true' THEN
        RETURN NULL;
    END IF;
    IF TG_OP = 'UPDATE' AND jsonb_typeof(OLD.observed_result) = 'object'
        AND OLD.observed_result->>'operator_confirmed' IS DISTINCT FROM 'true' THEN
        RETURN NULL;
    END IF;
    INSERT INTO public.generation_flow_events (job_id,node) VALUES (NEW.job_id,'evidence'),(NEW.job_id,'billing_worker');
    -- Upstream-ledger billing and incomplete response usage wait for evidence.
    INSERT INTO public.generation_flow_events (job_id,node)
    SELECT j.id,'settling' FROM public.generation_jobs j
    LEFT JOIN public.price_versions p ON p.id=j.price_version_id AND p.offering_id=j.offering_id
    WHERE j.id=NEW.job_id AND (
        COALESCE(to_jsonb(p)->'upstream_reference',to_jsonb(j)->'model_billing_snapshot'->'upstream_reference')->>'billing_mode'
            IS DISTINCT FROM 'response_usage'
        OR (COALESCE(to_jsonb(p)->>'billing_unit',to_jsonb(j)->'model_billing_snapshot'->>'billing_unit')='token' AND (
            NEW.observed_result->>'usage_unavailable'='true' OR NEW.observed_result->>'input_tokens' IS NULL OR NEW.observed_result->>'output_tokens' IS NULL
        ))
    );
    RETURN NULL;
END;
$$;

CREATE TRIGGER generation_evidence_flow AFTER INSERT OR UPDATE OF observed_result
ON public.upstream_calls FOR EACH ROW EXECUTE FUNCTION public.record_generation_evidence_flow();

CREATE FUNCTION public.record_generation_charge_flow() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
    INSERT INTO public.generation_flow_events (job_id,node)
    SELECT j.id,'settled' FROM public.generation_jobs j
    WHERE j.user_id=NEW.user_id AND (j.reservation_id=NEW.source_id OR (j.reservation_id IS NULL AND j.id=NEW.source_id));
    RETURN NULL;
END;
$$;

CREATE TRIGGER generation_charge_flow AFTER INSERT ON public.wallet_ledger
FOR EACH ROW WHEN (NEW.entry_type='generation_charge') EXECUTE FUNCTION public.record_generation_charge_flow();
