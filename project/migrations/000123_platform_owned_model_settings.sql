-- Adopt the already saved settings of published models. Do not derive options
-- or prices from a supplier catalog. Existing prices, status, and execution
-- snapshots remain unchanged.
UPDATE public.model_current_configurations c
SET specification = c.specification || jsonb_build_object('platform_owned',true,
    'channel_mapping',COALESCE(c.specification->'channel_mapping','{"version":1}'::jsonb))
FROM public.model_offerings o
WHERE o.id=c.offering_id AND o.status='published'
  AND jsonb_typeof(c.specification)='object'
  AND c.specification->>'schema_version'='1'
  AND jsonb_typeof(c.specification->'capabilities')='array'
  AND NOT COALESCE((c.specification->>'platform_owned')::boolean,false);
