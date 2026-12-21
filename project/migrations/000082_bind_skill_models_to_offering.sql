-- Only an exact historical platform model ID proves the binding. Call names
-- and upstream names can be reused by other offerings and are not evidence.
-- Rewrite unproven entries with an inert prefix, even if they look like UUIDs.
-- Keep their original values visible for operator remediation. Only an already
-- empty array stays unrestricted; malformed historical values fail closed.
UPDATE public.skills s
SET applicable_models = CASE
    WHEN jsonb_typeof(s.applicable_models) = 'array' THEN (
        SELECT COALESCE(jsonb_agg(CASE
            WHEN o.id IS NOT NULL THEN to_jsonb(o.id::text)
            WHEN jsonb_typeof(item.value) = 'string' THEN to_jsonb('legacy-unresolved:' || (item.value #>> '{}'))
            ELSE to_jsonb('legacy-unresolved-json:' || item.value::text)
        END ORDER BY item.ordinality), '[]'::jsonb)
        FROM jsonb_array_elements(s.applicable_models) WITH ORDINALITY AS item(value, ordinality)
        LEFT JOIN public.model_offerings o ON jsonb_typeof(item.value) = 'string'
            AND o.public_model_id = (item.value #>> '{}')
    )
    ELSE jsonb_build_array('legacy-unresolved-json:' || s.applicable_models::text)
END
WHERE s.applicable_models <> '[]'::jsonb;

ALTER TABLE public.skills ADD CONSTRAINT skills_applicable_offerings_check CHECK (
    jsonb_typeof(applicable_models) = 'array'
    AND NOT jsonb_path_exists(applicable_models, '$[*] ? (@.type() != "string" || !(@ like_regex "^([0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$|legacy-unresolved(-json)?:)"))')
);

COMMENT ON COLUMN public.skills.applicable_models IS
    'Offering UUID allow-list. Only [] is unrestricted; legacy-unresolved entries are inert.';
