-- Move only current templates with a confirmed old model binding to their
-- owning row's UUID. Existing tokens still identify the same configuration;
-- capabilities, pricing, quotes, and historical template rows are unchanged.
UPDATE public.model_current_configurations c
SET specification=jsonb_set(c.specification,'{model_id}',to_jsonb(c.offering_id::text),false)
FROM public.model_offerings o
WHERE o.id=c.offering_id AND c.specification->>'model_id'=o.public_model_id
  AND c.specification->>'model_id'<>c.offering_id::text;
