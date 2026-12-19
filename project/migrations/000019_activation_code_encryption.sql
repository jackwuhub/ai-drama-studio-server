ALTER TABLE public.activation_codes
    ADD COLUMN code_ciphertext bytea,
    ADD CONSTRAINT activation_codes_ciphertext_size CHECK (code_ciphertext IS NULL OR octet_length(code_ciphertext) = 34);

COMMENT ON COLUMN public.activation_codes.code_ciphertext IS '未使用短码的认证密文；仅授权运营库存查询/导出时解密。历史长码没有可恢复的明文。';

CREATE FUNCTION public.clear_inactive_activation_code_ciphertext() RETURNS trigger
LANGUAGE plpgsql SET search_path = pg_catalog AS $$
BEGIN
    IF NEW.status <> 'unused' THEN
        NEW.code_ciphertext := NULL;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER activation_codes_clear_inactive_ciphertext
    BEFORE INSERT OR UPDATE ON public.activation_codes
    FOR EACH ROW EXECUTE FUNCTION public.clear_inactive_activation_code_ciphertext();
