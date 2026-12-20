-- Generation templates may declare optional or required media inputs. Keep the
-- saved capability ID on every receipt; the endpoint describes the actual call.
-- Do not rewrite any saved templates, attempts, or frozen activations.
CREATE OR REPLACE FUNCTION public.model_execution_probe_adapter(endpoint text, wire text, mode text)
RETURNS text LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE
      WHEN endpoint='chat' AND mode='text_chat' AND wire='openai_chat' THEN 'openai_chat'
      WHEN endpoint='chat' AND mode='text_claude' AND wire='anthropic_messages' THEN 'claude_messages'
      WHEN endpoint='chat' AND mode='text_responses' AND wire='openai_responses' THEN 'openai_responses'
      WHEN endpoint='chat' AND mode='text_gemini' AND wire='gemini_generate_content' THEN 'gemini_text'
      WHEN (endpoint=mode OR endpoint='image_edit' AND mode='image_generation')
           AND endpoint IN ('image_generation','image_edit') AND wire='openai_images' THEN 'openai_image'
      WHEN (endpoint=mode OR endpoint='image_edit' AND mode='image_generation')
           AND endpoint IN ('image_generation','image_edit') AND wire='gemini_generate_content' THEN 'gemini_image'
      WHEN endpoint='video_generation' AND wire='openai_videos' AND mode IN
        ('video_generation','video_image_to_video','video_to_video','video_upscale') THEN 'aicost_video'
    END;
$$;

-- The endpoint distinguishes a one-image edit from a prompt-only generation;
-- the app and the trigger must agree that the saved unified template allows it.
-- Legacy image_edit receipts have their own capability ID and stay compatible.
CREATE FUNCTION public.model_execution_probe_target(endpoint text, wire text, mode_spec jsonb, mapping jsonb)
RETURNS boolean LANGUAGE sql IMMUTABLE AS $$
    SELECT COALESCE(mode_spec->>'id'=mapping->>'mode' AND mode_spec->>'adapter'=
        public.model_execution_probe_adapter(endpoint,wire,mapping->>'mode'),false)
        AND CASE WHEN mapping->>'mode'='image_generation' AND endpoint='image_edit' THEN
            mapping->>'media_input_transport' IS NOT DISTINCT FROM COALESCE(mode_spec->>'media_input_transport','multipart')
            AND EXISTS (SELECT 1 FROM jsonb_array_elements(COALESCE(NULLIF(mode_spec->'inputs','null'),'[]')) i
                WHERE i->>'name'='images' AND CASE WHEN jsonb_typeof(i->'max_count')='number'
                    THEN (i->>'max_count')::numeric>=1 ELSE false END)
        WHEN mapping->>'mode'='image_generation' AND endpoint='image_generation' THEN
            NOT EXISTS (SELECT 1 FROM jsonb_array_elements(COALESCE(NULLIF(mode_spec->'inputs','null'),'[]')) i
                WHERE i->>'name'='images' AND i->'required'='true'::jsonb)
        ELSE true END;
$$;

CREATE OR REPLACE FUNCTION public.enforce_model_execution_probe() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        PERFORM public.lock_model_execution_configuration(NEW.model_id);
        IF NEW.status <> 'pending' OR NEW.finished_at IS NOT NULL
           OR NOT public.model_execution_probe_safe(NEW.endpoint_type, NEW.wire_protocol, NEW.mapping_json, NEW.parameters_json)
           OR NOT EXISTS (
                SELECT 1 FROM (SELECT version, specification FROM public.model_capability_template_versions
                    WHERE model_id=NEW.model_id ORDER BY version DESC LIMIT 1) v
                CROSS JOIN LATERAL jsonb_array_elements(COALESCE(NULLIF(v.specification->'capabilities','null'),'[]')) c
                WHERE v.version=NEW.template_version
                  AND public.model_execution_probe_target(NEW.endpoint_type,NEW.wire_protocol,c,NEW.mapping_json)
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

CREATE OR REPLACE FUNCTION public.model_execution_probe_matches(endpoint text, wire text, mode_spec jsonb,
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
    IF NOT public.model_execution_probe_target(endpoint,wire,mode_spec,mapping)
       OR (endpoint='video_generation' AND (mode='video_upscale') IS DISTINCT FROM (production ? 'video_upscale')) THEN RETURN false; END IF;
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
        IF (mode='video_image_to_video' AND NOT inputs ?| ARRAY['images','start_frame','end_frame'])
           OR (mode IN ('video_to_video','video_upscale') AND NOT inputs ? 'videos') THEN RETURN false; END IF;
        FOR input IN SELECT value FROM jsonb_array_elements(COALESCE(NULLIF(mode_spec->'inputs','null'),'[]')) LOOP
            actual_count := COALESCE((counts->>(input->>'name'))::int,0);
            IF actual_count=0 AND input->'required'='true'::jsonb THEN RETURN false; END IF;
            -- A unified probe exercises only the files actually sent. Do not
            -- require production wire mappings for untested optional roles.
            IF mode='video_generation' AND actual_count=0 THEN CONTINUE; END IF;
            field := public.model_execution_video_role(production,input->>'name');
            IF field IS NULL THEN RETURN false; END IF;
            IF actual_count>0 AND (inputs->>(input->>'name') IS DISTINCT FROM field
               OR actual_count > COALESCE((input->>'max_count')::int,0)
               OR actual_count > COALESCE((production#>>ARRAY['raw_video_sources',field])::int,1)) THEN RETURN false;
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
