-- Keep the legacy template FK for every legacy receipt. Current probes keep
-- the exact historical token and revision as evidence, never as a FK to the
-- mutable current row (which may change while a paid probe is in flight).
ALTER TABLE public.model_execution_probe_attempts
    ADD COLUMN current_config_token uuid,
    ADD COLUMN legacy_model_id text GENERATED ALWAYS AS
        (CASE WHEN current_config_token IS NULL THEN model_id END) STORED,
    ADD COLUMN legacy_template_version bigint GENERATED ALWAYS AS
        (CASE WHEN current_config_token IS NULL THEN template_version END) STORED,
    DROP CONSTRAINT model_execution_probe_attempts_model_id_template_version_fkey,
    ADD CONSTRAINT model_execution_probe_attempts_model_id_template_version_fkey
      FOREIGN KEY (legacy_model_id,legacy_template_version)
      REFERENCES public.model_capability_template_versions(model_id,version);

CREATE INDEX model_execution_probe_current_idx ON public.model_execution_probe_attempts
    (model_id,endpoint_type,wire_protocol,attempt_no DESC) WHERE current_config_token IS NOT NULL;

CREATE OR REPLACE FUNCTION public.enforce_model_execution_probe() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    selected_revision bigint;
    selected_spec jsonb;
    selected_token uuid;
    selected_scope text;
BEGIN
    IF TG_OP = 'INSERT' THEN
        PERFORM public.lock_model_execution_configuration(NEW.model_id);
        SELECT c.revision,c.specification,c.config_token,o.channel_scope
          INTO selected_revision,selected_spec,selected_token,selected_scope
          FROM public.model_current_configurations c JOIN public.model_offerings o ON o.id=c.offering_id
          WHERE o.public_model_id=NEW.model_id AND o.status<>'retired';
        IF NEW.current_config_token IS NULL AND selected_token IS NULL THEN
            SELECT version,specification INTO selected_revision,selected_spec
            FROM public.model_capability_template_versions WHERE model_id=NEW.model_id ORDER BY version DESC LIMIT 1;
        END IF;
        IF NEW.status <> 'pending' OR NEW.finished_at IS NOT NULL
            OR NEW.current_config_token IS DISTINCT FROM selected_token
            OR (selected_token IS NOT NULL AND NEW.credential_scope IS DISTINCT FROM selected_scope)
            OR selected_revision IS DISTINCT FROM NEW.template_version
            OR NOT public.model_execution_probe_safe(NEW.endpoint_type,NEW.wire_protocol,NEW.mapping_json,NEW.parameters_json)
            OR NOT EXISTS (
                SELECT 1 FROM jsonb_array_elements(COALESCE(NULLIF(selected_spec->'capabilities','null'),'[]')) c
                WHERE public.model_execution_probe_target(NEW.endpoint_type,NEW.wire_protocol,c,NEW.mapping_json)
            ) THEN
            RAISE EXCEPTION 'model execution probe requires a valid current template target and pending status';
        END IF;
        NEW.attempt_no := nextval('public.model_execution_probe_attempt_no_seq');
        NEW.started_at := clock_timestamp();
        RETURN NEW;
    END IF;
    IF TG_OP = 'UPDATE' THEN
        PERFORM public.lock_model_execution_configuration(OLD.model_id);
        -- Generated columns are not populated until after a BEFORE trigger.
        IF OLD.status='pending' AND NEW.status IN ('passed','failed') AND
          (to_jsonb(NEW) - ARRAY['status','finished_at','legacy_model_id','legacy_template_version'])=
          (to_jsonb(OLD) - ARRAY['status','finished_at','legacy_model_id','legacy_template_version']) THEN
            NEW.finished_at := clock_timestamp();
            RETURN NEW;
        END IF;
    END IF;
    RAISE EXCEPTION 'model execution probe is immutable apart from its pending-to-terminal transition';
END $$;

ALTER FUNCTION public.model_execution_connectivity_status(text,text,text,text,jsonb,timestamptz)
    RENAME TO legacy_model_execution_connectivity_status;

CREATE FUNCTION public.model_execution_connectivity_status(model text, endpoint text, wire text, scope text,
    production jsonb, as_of timestamptz) RETURNS text LANGUAGE plpgsql STABLE AS $$
DECLARE
    selected public.model_current_configurations%ROWTYPE;
    attempt public.model_execution_probe_attempts%ROWTYPE;
    mode_spec jsonb;
BEGIN
    SELECT c.* INTO selected FROM public.model_current_configurations c
      JOIN public.model_offerings o ON o.id=c.offering_id
      WHERE o.public_model_id=model AND o.status<>'retired';
    IF NOT FOUND THEN
        RETURN public.legacy_model_execution_connectivity_status(model,endpoint,wire,scope,production,as_of);
    END IF;
    IF production IS NOT NULL AND wire IS NULL THEN RETURN 'stale'; END IF;
    SELECT a.* INTO attempt FROM public.model_execution_probe_attempts a
      WHERE a.model_id=model AND a.endpoint_type=endpoint AND (wire IS NULL OR a.wire_protocol=wire)
        AND a.current_config_token IS NOT NULL ORDER BY a.attempt_no DESC LIMIT 1;
    IF NOT FOUND THEN RETURN 'untested'; END IF;
    IF attempt.current_config_token IS DISTINCT FROM selected.config_token
       OR attempt.template_version IS DISTINCT FROM selected.revision
       OR attempt.credential_scope IS DISTINCT FROM scope
       OR attempt.started_at>as_of OR attempt.finished_at>as_of THEN RETURN 'stale'; END IF;
    IF attempt.status <> 'passed' THEN RETURN attempt.status; END IF;
    IF production IS NOT NULL THEN
        SELECT c INTO mode_spec FROM jsonb_array_elements(COALESCE(NULLIF(selected.specification->'capabilities','null'),'[]')) c
          WHERE c->>'id'=attempt.mapping_json->>'mode';
        IF mode_spec IS NULL OR NOT public.model_execution_probe_matches(endpoint,attempt.wire_protocol,
            mode_spec,attempt.mapping_json,attempt.parameters_json,production) THEN RETURN 'stale'; END IF;
    END IF;
    RETURN 'passed';
END $$;
