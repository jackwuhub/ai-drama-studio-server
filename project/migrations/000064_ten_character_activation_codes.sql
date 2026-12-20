-- Retain existing 6-character codes while permitting new 10-character codes.
ALTER TABLE public.activation_codes
    DROP CONSTRAINT activation_codes_ciphertext_size,
    ADD CONSTRAINT activation_codes_ciphertext_size
        CHECK (code_ciphertext IS NULL OR octet_length(code_ciphertext) IN (34, 38));
