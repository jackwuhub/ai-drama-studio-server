-- Order in the operator form is display metadata, not an execution setting.
CREATE OR REPLACE FUNCTION public.model_execution_capability_contract(capability jsonb)
RETURNS jsonb LANGUAGE sql IMMUTABLE STRICT AS $$
    SELECT (capability - ARRAY['label','parameters','inputs','rules','media_input_transport','field_order']) || jsonb_build_object(
        'parameters', COALESCE((SELECT jsonb_agg(p - 'label' ORDER BY p->>'name')
            FROM jsonb_array_elements(COALESCE(NULLIF(capability->'parameters','null'),'[]')) p),'[]'),
        'inputs', COALESCE((SELECT jsonb_agg(i - 'label' ORDER BY i->>'name')
            FROM jsonb_array_elements(COALESCE(NULLIF(capability->'inputs','null'),'[]')) i),'[]'),
        'rules', COALESCE(NULLIF(capability->'rules','null'),'[]'),
        'media_input_transport', COALESCE(NULLIF(capability->>'media_input_transport',''),
            CASE WHEN capability->>'id'='video_upscale' THEN 'url' ELSE 'multipart' END));
$$;
