ALTER TABLE public.api_keys ADD COLUMN secret_ciphertext bytea
    CHECK (secret_ciphertext IS NULL OR octet_length(secret_ciphertext) BETWEEN 60 AND 100);

CREATE FUNCTION public.erase_revoked_api_key_secret() RETURNS trigger
LANGUAGE plpgsql SET search_path=pg_catalog AS $$
BEGIN
    IF NEW.status='revoked' THEN NEW.secret_ciphertext := NULL; END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER api_keys_erase_revoked_secret BEFORE INSERT OR UPDATE OF status,secret_ciphertext
    ON public.api_keys FOR EACH ROW EXECUTE FUNCTION public.erase_revoked_api_key_secret();

-- Stop erasing newly issued activation codes when redeemed or revoked. Old
-- hashes and already erased ciphertext cannot be recovered by a migration.
DROP TRIGGER activation_codes_clear_inactive_ciphertext ON public.activation_codes;
DROP FUNCTION public.clear_inactive_activation_code_ciphertext();
