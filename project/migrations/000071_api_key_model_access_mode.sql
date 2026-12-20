-- Historical keys, including empty allowlists, retain their original access.
ALTER TABLE public.api_keys
    ADD COLUMN model_access_mode text NOT NULL DEFAULT 'allowlist'
        CHECK (model_access_mode IN ('all', 'allowlist'));

COMMENT ON COLUMN public.api_keys.model_access_mode IS
    'all: all currently eligible public models; allowlist: only eligible models explicitly assigned to the key.';
COMMENT ON TABLE public.api_keys IS
    'User platform API keys with independent model access, points limits, and expiry.';
COMMENT ON TABLE public.api_key_allowed_models IS
    'Explicit model assignments for API keys in allowlist mode.';
