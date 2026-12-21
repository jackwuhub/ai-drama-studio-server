-- Keep historical reviewed model strings intact. New reviews may record the
-- offering UUID instead. Both formats still require the same offering, source,
-- capability, test evidence and price. A mismatched historical ID stays invalid.
DO $$
DECLARE original text; revised text;
BEGIN
    original := pg_get_functiondef('public.enforce_model_publication_review()'::regprocedure);
    revised := replace(original,
        'OR NEW.public_model_id IS DISTINCT FROM r.reviewed_public_model_id',
        'OR (r.reviewed_public_model_id IS DISTINCT FROM NEW.id::text
             AND r.reviewed_public_model_id IS DISTINCT FROM NEW.public_model_id)');
    IF revised=original THEN RAISE EXCEPTION 'publication review identity guard not found'; END IF;
    EXECUTE revised;
END $$;

COMMENT ON COLUMN public.model_publication_reviews.reviewed_public_model_id IS
    '不可变审核身份证据。新审核使用所属 offering UUID；旧标识留作历史核验，不用于路由。';
