ALTER TABLE public.model_offerings
    ADD COLUMN operator_public_description text
        CHECK (char_length(operator_public_description) <= 1000);

COMMENT ON COLUMN public.model_offerings.operator_public_description IS
    '运营维护的用户端公开说明；NULL 沿用原展示逻辑，空字符串不展示说明。';
