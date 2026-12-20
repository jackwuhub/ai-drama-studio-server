-- Independent of offerings, catalog snapshots, prices and settlement. Legacy
-- priced receipts are deliberately not copied into this evidence stream.
CREATE SEQUENCE public.model_execution_probe_attempt_no_seq AS bigint;
CREATE TABLE public.model_execution_probe_attempts (
    attempt_no bigint PRIMARY KEY,
    receipt_id varchar(160) NOT NULL UNIQUE CHECK (nullif(btrim(receipt_id), '') IS NOT NULL),
    model_id text NOT NULL,
    template_version bigint NOT NULL CHECK (template_version > 0),
    endpoint_type varchar(80) NOT NULL,
    wire_protocol varchar(80) NOT NULL,
    credential_scope varchar(120) NOT NULL CHECK (nullif(btrim(credential_scope), '') IS NOT NULL),
    mapping_json jsonb NOT NULL CHECK (jsonb_typeof(mapping_json) = 'object' AND octet_length(mapping_json::text) <= 1024),
    parameters_json jsonb NOT NULL CHECK (jsonb_typeof(parameters_json) = 'object' AND octet_length(parameters_json::text) <= 1024),
    operator_id uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    status varchar(8) NOT NULL CHECK (status IN ('pending', 'passed', 'failed')),
    started_at timestamptz NOT NULL,
    finished_at timestamptz,
    FOREIGN KEY (model_id, template_version) REFERENCES public.model_capability_template_versions(model_id, version),
    CHECK ((status = 'pending') = (finished_at IS NULL))
);
ALTER SEQUENCE public.model_execution_probe_attempt_no_seq OWNED BY public.model_execution_probe_attempts.attempt_no;
CREATE INDEX model_execution_probe_attempts_latest_idx
    ON public.model_execution_probe_attempts(model_id, endpoint_type, wire_protocol, attempt_no DESC);
COMMENT ON TABLE public.model_execution_probe_attempts IS '已保存能力模板的运营执行探测；不含提示词、素材引用、价格绑定或结算证据。';

-- The same model lock as modeltemplate.Save, also enforced for direct SQL
-- writers. At higher isolation an older transaction snapshot could survive
-- the lock wait; do not allow writes using that snapshot.
CREATE FUNCTION public.lock_model_execution_configuration(model text) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    IF current_setting('transaction_isolation') NOT IN ('read committed', 'read uncommitted') THEN
        RAISE EXCEPTION 'model execution changes require read committed isolation';
    END IF;
    PERFORM pg_advisory_xact_lock(hashtextextended('model-capability-template:' || model, 0));
END $$;

CREATE FUNCTION public.enforce_model_capability_template_append() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        PERFORM public.lock_model_execution_configuration(NEW.model_id);
        IF NEW.version = (SELECT COALESCE(max(version),0)+1 FROM public.model_capability_template_versions WHERE model_id=NEW.model_id) THEN
            RETURN NEW;
        END IF;
    END IF;
    RAISE EXCEPTION 'model capability template versions must be appended in order';
END $$;
CREATE TRIGGER model_capability_templates_append
BEFORE INSERT OR UPDATE OR DELETE ON public.model_capability_template_versions
FOR EACH ROW EXECUTE FUNCTION public.enforce_model_capability_template_append();
CREATE TRIGGER model_capability_templates_no_truncate
BEFORE TRUNCATE ON public.model_capability_template_versions
FOR EACH STATEMENT EXECUTE FUNCTION public.enforce_model_capability_template_append();

CREATE FUNCTION public.model_execution_probe_adapter(endpoint text, wire text, mode text)
RETURNS text LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE
      WHEN endpoint='chat' AND mode='text_chat' AND wire='openai_chat' THEN 'openai_chat'
      WHEN endpoint='chat' AND mode='text_claude' AND wire='anthropic_messages' THEN 'claude_messages'
      WHEN endpoint='chat' AND mode='text_responses' AND wire='openai_responses' THEN 'openai_responses'
      WHEN endpoint='chat' AND mode='text_gemini' AND wire='gemini_generate_content' THEN 'gemini_text'
      WHEN endpoint IN ('image_generation','image_edit') AND mode=endpoint AND wire='openai_images' THEN 'openai_image'
      WHEN endpoint IN ('image_generation','image_edit') AND mode=endpoint AND wire='gemini_generate_content' THEN 'gemini_image'
      WHEN endpoint='video_generation' AND wire='openai_videos' AND mode IN
        ('video_generation','video_image_to_video','video_to_video','video_upscale') THEN 'aicost_video'
    END;
$$;

-- Retain only normalized scalar execution settings, and role names/counts.
-- No free-form request documents, prompts, credential material or URLs.
CREATE FUNCTION public.model_execution_probe_safe(endpoint text, wire text, mapping jsonb, params jsonb)
RETURNS boolean LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
    item record;
    num numeric;
BEGIN
    IF jsonb_typeof(mapping) IS DISTINCT FROM 'object' OR jsonb_typeof(params) IS DISTINCT FROM 'object'
       OR public.model_execution_probe_adapter(endpoint, wire, mapping->>'mode') IS NULL
       OR mapping - ARRAY['mode','media_input_transport','video_duration_as','video_upscale','video_inputs','video_input_counts'] <> '{}'::jsonb
       OR (mapping ? 'media_input_transport' AND NOT COALESCE(mapping->>'media_input_transport' IN ('url','multipart'),false))
       OR (endpoint NOT IN ('image_edit','video_generation') AND mapping ? 'media_input_transport') THEN
        RETURN false;
    END IF;
    IF endpoint = 'video_generation' THEN
        IF (mapping ? 'video_duration_as' AND NOT COALESCE(mapping->>'video_duration_as' IN ('duration','seconds'),false))
           OR (mapping ? 'video_upscale' AND NOT COALESCE(mapping->>'video_upscale' IN ('720p','1080p'),false))
           OR jsonb_typeof(COALESCE(mapping->'video_inputs','{}')) IS DISTINCT FROM 'object'
           OR jsonb_typeof(COALESCE(mapping->'video_input_counts','{}')) IS DISTINCT FROM 'object' THEN RETURN false; END IF;
        FOR item IN SELECT * FROM jsonb_each(COALESCE(mapping->'video_inputs','{}')) LOOP
            IF item.key NOT IN ('images','videos','audios','start_frame','end_frame') OR jsonb_typeof(item.value) <> 'string'
               OR item.value#>>'{}' NOT IN ('image','images','reference_images','videos','audios','audio_reference','start_frame','end_frame')
               OR NOT COALESCE((mapping->'video_input_counts') ? item.key,false) THEN RETURN false; END IF;
        END LOOP;
        FOR item IN SELECT * FROM jsonb_each(COALESCE(mapping->'video_input_counts','{}')) LOOP
            IF NOT COALESCE((mapping->'video_inputs') ? item.key,false) OR jsonb_typeof(item.value) <> 'number'
               OR item.value#>>'{}' !~ '^([1-9][0-9]?|100)$' THEN RETURN false; END IF;
        END LOOP;
    ELSIF mapping ?| ARRAY['video_duration_as','video_upscale','video_inputs','video_input_counts'] THEN RETURN false;
    END IF;
    FOR item IN SELECT * FROM jsonb_each(params) LOOP
        IF NOT (CASE endpoint
            WHEN 'chat' THEN item.key IN ('max_output_tokens','temperature')
            WHEN 'video_generation' THEN item.key IN ('count','resolution','aspect_ratio','size','fps')
            ELSE item.key IN ('n','size','quality','output_format','moderation','background','output_compression','resolution','aspect_ratio')
           END) THEN RETURN false; END IF;
        IF item.key IN ('max_output_tokens','temperature','count','fps','n','output_compression') THEN
            IF jsonb_typeof(item.value) <> 'number' THEN RETURN false; END IF;
            num := (item.value#>>'{}')::numeric;
            IF abs(num) > 1000000000 OR (item.key <> 'temperature' AND num <> trunc(num)) THEN RETURN false; END IF;
        ELSE
            -- Only structured ratios or short option tokens, never arbitrary
            -- strings. Production compatibility is validated separately.
            IF jsonb_typeof(item.value) <> 'string' OR item.value#>>'{}' ~* '^(sk-|bearer|https?://)' OR NOT
               (item.value#>>'{}' ~ '^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$'
                OR (item.key='aspect_ratio' AND item.value#>>'{}' ~ '^[0-9]{1,3}:[0-9]{1,3}$')) THEN RETURN false; END IF;
        END IF;
    END LOOP;
    RETURN true;
END $$;

CREATE FUNCTION public.enforce_model_execution_probe() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        PERFORM public.lock_model_execution_configuration(NEW.model_id);
        IF NEW.status <> 'pending' OR NEW.finished_at IS NOT NULL
           OR NOT public.model_execution_probe_safe(NEW.endpoint_type, NEW.wire_protocol, NEW.mapping_json, NEW.parameters_json)
           OR NOT EXISTS (
                SELECT 1 FROM (SELECT version, specification FROM public.model_capability_template_versions
                    WHERE model_id=NEW.model_id ORDER BY version DESC LIMIT 1) v
                CROSS JOIN LATERAL jsonb_array_elements(COALESCE(NULLIF(v.specification->'capabilities','null'),'[]')) c
                WHERE v.version=NEW.template_version AND c->>'id'=NEW.mapping_json->>'mode'
                  AND c->>'adapter'=public.model_execution_probe_adapter(NEW.endpoint_type,NEW.wire_protocol,NEW.mapping_json->>'mode')
           ) THEN
            RAISE EXCEPTION 'model execution probe requires a valid current template target and pending status';
        END IF;
        -- Allocate after the model lock so order is the serialized start order.
        NEW.attempt_no := nextval('public.model_execution_probe_attempt_no_seq');
        NEW.started_at := clock_timestamp();
        RETURN NEW;
    END IF;
    IF TG_OP = 'UPDATE' THEN
        PERFORM public.lock_model_execution_configuration(OLD.model_id);
        IF OLD.status = 'pending' AND NEW.status IN ('passed','failed')
           AND (to_jsonb(NEW) - 'status' - 'finished_at') = (to_jsonb(OLD) - 'status' - 'finished_at') THEN
            NEW.finished_at := clock_timestamp();
            RETURN NEW;
        END IF;
    END IF;
    RAISE EXCEPTION 'model execution probe is immutable apart from its pending-to-terminal transition';
END $$;
CREATE TRIGGER model_execution_probe_lifecycle
BEFORE INSERT OR UPDATE OR DELETE ON public.model_execution_probe_attempts
FOR EACH ROW EXECUTE FUNCTION public.enforce_model_execution_probe();
CREATE TRIGGER model_execution_probe_no_truncate
BEFORE TRUNCATE ON public.model_execution_probe_attempts
FOR EACH STATEMENT EXECUTE FUNCTION public.enforce_model_execution_probe();

CREATE FUNCTION public.model_execution_video_role(production jsonb, role text) RETURNS text LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE
        WHEN COALESCE((production#>>ARRAY['raw_video_sources',role])::int,0) > 0 THEN role
        WHEN role='images' AND COALESCE((production#>>'{raw_video_sources,reference_images}')::int,0)>0 THEN 'reference_images'
        WHEN role='images' AND production->'video_reference_image'='true'::jsonb THEN COALESCE(production->>'video_image_field','image')
    END;
$$;

-- Compare only production execution settings, never a price version, rate,
-- group multiplier or catalog snapshot. Unknown or unsupported settings fail closed.
CREATE FUNCTION public.model_execution_probe_matches(endpoint text, wire text, mode_spec jsonb,
    mapping jsonb, params jsonb, production jsonb) RETURNS boolean LANGUAGE plpgsql IMMUTABLE AS $$
DECLARE
    mode text := mapping->>'mode';
    production_transport text := COALESCE(production->>'media_input_transport','multipart');
    mapped_transport text := mapping->>'media_input_transport';
    inputs jsonb := COALESCE(mapping->'video_inputs','{}');
    counts jsonb := COALESCE(mapping->'video_input_counts','{}');
    input jsonb;
    field text;
    actual_count integer;
    item record;
    expected jsonb := COALESCE(production#>'{quote_contract,parameters}','{}');
    val jsonb;
    num numeric;
BEGIN
    IF mode_spec IS NULL OR (endpoint='video_generation' AND (mode='video_upscale') IS DISTINCT FROM (production ? 'video_upscale')) THEN RETURN false; END IF;
    IF endpoint='chat' THEN
        IF jsonb_typeof(params->'max_output_tokens') IS DISTINCT FROM 'number' THEN RETURN false; END IF;
        num := (params->>'max_output_tokens')::numeric;
        RETURN num=trunc(num) AND num BETWEEN 1 AND COALESCE((production->>'activation_max_output_tokens')::int,0)
            AND (NOT params ? 'temperature' OR (wire <> 'openai_responses'
                AND (params->>'temperature')::numeric BETWEEN 0 AND (CASE WHEN wire='anthropic_messages' THEN 1 ELSE 2 END)));
    END IF;
    IF endpoint='image_edit' THEN
        IF mapped_transport IS DISTINCT FROM production_transport OR mapped_transport IS DISTINCT FROM
            COALESCE(mode_spec->>'media_input_transport','multipart') THEN RETURN false; END IF;
    END IF;
    IF endpoint='video_generation' THEN
        IF mode='video_upscale' THEN
            IF mapping->>'video_upscale' IS DISTINCT FROM production->>'video_upscale' OR mapped_transport IS DISTINCT FROM 'url'
               OR production_transport <> 'url' OR params->>'resolution' IS DISTINCT FROM production->>'video_upscale'
               OR NOT COALESCE(params->'fps' IN ('30'::jsonb,'60'::jsonb,'120'::jsonb,'240'::jsonb),false)
               OR params - ARRAY['resolution','fps'] <> '{}' THEN RETURN false; END IF;
        ELSE
            IF mapping ? 'video_upscale' OR mapping->>'video_duration_as' IS DISTINCT FROM COALESCE(production->>'video_duration_as','seconds') THEN RETURN false; END IF;
        END IF;
        IF inputs <> '{}' AND (mapped_transport IS DISTINCT FROM production_transport OR (mode <> 'video_upscale' AND
            mapped_transport IS DISTINCT FROM COALESCE(mode_spec->>'media_input_transport','multipart'))) THEN RETURN false; END IF;
        IF (mode='video_generation' AND inputs <> '{}') OR (mode='video_image_to_video' AND NOT inputs ?| ARRAY['images','start_frame','end_frame'])
           OR (mode IN ('video_to_video','video_upscale') AND NOT inputs ? 'videos') THEN RETURN false; END IF;
        FOR input IN SELECT value FROM jsonb_array_elements(COALESCE(NULLIF(mode_spec->'inputs','null'),'[]')) LOOP
            field := public.model_execution_video_role(production,input->>'name');
            IF field IS NULL THEN RETURN false; END IF;
            actual_count := COALESCE((counts->>(input->>'name'))::int,0);
            IF actual_count=0 THEN
                IF input->'required'='true'::jsonb THEN RETURN false; END IF;
            ELSIF inputs->>(input->>'name') IS DISTINCT FROM field OR actual_count > COALESCE((input->>'max_count')::int,0)
                OR actual_count > COALESCE((production#>>ARRAY['raw_video_sources',field])::int,1) THEN RETURN false;
            END IF;
        END LOOP;
        IF EXISTS (SELECT 1 FROM jsonb_object_keys(inputs) AS roles(role) WHERE NOT EXISTS
            (SELECT 1 FROM jsonb_array_elements(COALESCE(NULLIF(mode_spec->'inputs','null'),'[]')) i WHERE i->>'name'=role)) THEN RETURN false; END IF;
        IF mode='video_upscale' THEN RETURN true; END IF;
    END IF;

    FOR item IN SELECT * FROM jsonb_each(expected) LOOP
        val := params->item.key;
        -- Some fixed request video offers freeze a *billing* count of one;
        -- this is not a one-second wire request and must not be compared to it.
        IF endpoint='video_generation' AND item.key='count' AND item.value->'maximum'='1'::jsonb THEN CONTINUE; END IF;
        IF endpoint IN ('image_generation','image_edit') AND item.key='n' AND item.value->'maximum'='1'::jsonb
           AND val IS NULL THEN val := '1'::jsonb; END IF;
        IF val IS NULL THEN RETURN false; END IF;
        IF item.value ? 'values' THEN
            IF NOT (item.value->'values' @> jsonb_build_array(val)) THEN RETURN false; END IF;
        ELSE
            IF jsonb_typeof(val) IS DISTINCT FROM 'number' THEN RETURN false; END IF;
            num := (val#>>'{}')::numeric;
            IF num<>trunc(num) OR NOT COALESCE(num BETWEEN GREATEST(1,(item.value->>'minimum')::numeric) AND (item.value->>'maximum')::numeric,false) THEN RETURN false; END IF;
        END IF;
    END LOOP;
    FOR item IN SELECT * FROM jsonb_each(params) LOOP
        IF expected ? item.key THEN
            IF endpoint='video_generation' AND item.key='count' AND NOT (item.value#>>'{}')::numeric BETWEEN 5 AND 15 THEN RETURN false; END IF;
            CONTINUE;
        END IF;
        IF endpoint='video_generation' THEN
            IF NOT (CASE item.key
                WHEN 'count' THEN (item.value#>>'{}')::numeric BETWEEN 5 AND 15 AND item.value#>>'{}' ~ '^[0-9]+$'
                WHEN 'resolution' THEN item.value#>>'{}' IN ('480p','720p','1080p','1440P','1k','2k')
                WHEN 'aspect_ratio' THEN item.value#>>'{}' IN ('16:9','9:16','1:1','4:3','3:4','21:9','2:3','3:2')
                ELSE false END) THEN RETURN false; END IF;
        ELSIF wire='gemini_generate_content' THEN
            IF NOT (CASE item.key
                WHEN 'size' THEN item.value#>>'{}' IN ('1K','1024x1024')
                WHEN 'resolution' THEN item.value#>>'{}' IN ('1K','1024x1024')
                WHEN 'aspect_ratio' THEN item.value#>>'{}'='1:1'
                ELSE false END) THEN RETURN false; END IF;
        ELSE RETURN false;
        END IF;
    END LOOP;
    RETURN true;
END $$;

-- Copy edits and changes to a different capability don't change this request.
-- Everything other than labels (parameters, sources, limits and rules) stays
-- in the comparison, even when the tested sample would happen to still pass.
CREATE FUNCTION public.model_execution_capability_contract(capability jsonb)
RETURNS jsonb LANGUAGE sql IMMUTABLE STRICT AS $$
    SELECT (capability - ARRAY['label','parameters','inputs','rules','media_input_transport']) || jsonb_build_object(
        'parameters', COALESCE((SELECT jsonb_agg(p - 'label' ORDER BY p->>'name')
            FROM jsonb_array_elements(COALESCE(NULLIF(capability->'parameters','null'),'[]')) p),'[]'),
        'inputs', COALESCE((SELECT jsonb_agg(i - 'label' ORDER BY i->>'name')
            FROM jsonb_array_elements(COALESCE(NULLIF(capability->'inputs','null'),'[]')) i),'[]'),
        'rules', COALESCE(NULLIF(capability->'rules','null'),'[]'),
        'media_input_transport', COALESCE(NULLIF(capability->>'media_input_transport',''),
            CASE WHEN capability->>'id'='video_upscale' THEN 'url' ELSE 'multipart' END));
$$;

-- Both Go readiness and the DB publication trigger use this predicate.
-- A NULL production config is informational only (no price to publish).
CREATE FUNCTION public.model_execution_connectivity_status(model text, endpoint text, wire text, scope text,
    production jsonb, as_of timestamptz) RETURNS text LANGUAGE plpgsql STABLE AS $$
DECLARE
    attempt public.model_execution_probe_attempts%ROWTYPE;
    saved public.model_capability_template_versions%ROWTYPE;
    mode_spec jsonb;
    mode_contract jsonb;
BEGIN
    IF production IS NOT NULL AND wire IS NULL THEN RETURN 'stale'; END IF;
    SELECT * INTO attempt FROM public.model_execution_probe_attempts
    WHERE model_id=model AND endpoint_type=endpoint AND (wire IS NULL OR wire_protocol=wire)
    ORDER BY attempt_no DESC LIMIT 1;
    IF NOT FOUND THEN RETURN 'untested'; END IF;
    SELECT * INTO saved FROM public.model_capability_template_versions WHERE model_id=model ORDER BY version DESC LIMIT 1;
    IF NOT FOUND OR attempt.credential_scope IS DISTINCT FROM scope
       OR attempt.started_at>as_of OR attempt.finished_at>as_of THEN RETURN 'stale'; END IF;
    SELECT c INTO mode_spec FROM jsonb_array_elements(COALESCE(NULLIF(saved.specification->'capabilities','null'),'[]')) c
    WHERE c->>'id'=attempt.mapping_json->>'mode'
       AND c->>'adapter'=public.model_execution_probe_adapter(endpoint,attempt.wire_protocol,attempt.mapping_json->>'mode');
    IF mode_spec IS NULL THEN RETURN 'stale'; END IF;
    IF attempt.template_version<>saved.version THEN
        mode_contract := public.model_execution_capability_contract(mode_spec);
        IF EXISTS (
            SELECT 1 FROM public.model_capability_template_versions v
            LEFT JOIN LATERAL (
                SELECT c FROM jsonb_array_elements(COALESCE(NULLIF(v.specification->'capabilities','null'),'[]')) c
                WHERE c->>'id'=mode_spec->>'id'
            ) AS historical ON true
            WHERE v.model_id=model AND v.version>=attempt.template_version AND v.version<saved.version
              AND public.model_execution_capability_contract(historical.c) IS DISTINCT FROM mode_contract
        ) THEN RETURN 'stale'; END IF;
    END IF;
    IF attempt.status <> 'passed' THEN RETURN attempt.status; END IF;
    IF production IS NOT NULL AND NOT public.model_execution_probe_matches(endpoint,wire,mode_spec,attempt.mapping_json,
        attempt.parameters_json,production) THEN RETURN 'stale'; END IF;
    RETURN 'passed';
END $$;

CREATE OR REPLACE FUNCTION public.gate_model_connectivity_publication() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    activation public.model_activation_contracts%ROWTYPE;
BEGIN
    IF NEW.status <> 'published' THEN RETURN NEW; END IF;
    IF TG_OP = 'UPDATE' THEN
        -- Existing publications keep their frozen activation; require the new
        -- evidence on republication, not on unrelated historical-row updates.
        IF OLD.status = 'published' AND NEW.published_at IS NOT DISTINCT FROM OLD.published_at
           AND NEW.upstream_snapshot_id IS NOT DISTINCT FROM OLD.upstream_snapshot_id
           AND NEW.upstream_model_id IS NOT DISTINCT FROM OLD.upstream_model_id
           AND NEW.capability IS NOT DISTINCT FROM OLD.capability THEN RETURN NEW; END IF;
    END IF;
    PERFORM public.lock_model_execution_configuration(NEW.upstream_model_id);
    SELECT * INTO activation FROM public.model_activation_contracts
    WHERE id=public.current_model_activation_id(NEW.id, NEW.upstream_snapshot_id,
        NEW.upstream_model_id, NEW.published_at, clock_timestamp());
    IF NOT FOUND OR activation.endpoint_type IS DISTINCT FROM (CASE WHEN NEW.capability='text' THEN 'chat' ELSE NEW.capability END)
       OR public.model_execution_connectivity_status(activation.upstream_model_id,activation.endpoint_type,
           public.model_connectivity_wire(activation.endpoint_type,activation.constraints_json),activation.credential_scope,
           activation.constraints_json,NEW.published_at) IS DISTINCT FROM 'passed' THEN
        RAISE EXCEPTION 'model publication requires current connectivity evidence';
    END IF;
    RETURN NEW;
END $$;
