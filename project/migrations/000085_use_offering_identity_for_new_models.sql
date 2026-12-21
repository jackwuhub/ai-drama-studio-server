-- Historical strings still validate old request fingerprints and review
-- evidence. New offerings must not require another generated identity: the
-- compatibility column may contain its own row's UUID, but never another UUID.
ALTER TABLE public.model_offerings DROP CONSTRAINT platform_model_id_format,
    ADD CONSTRAINT platform_model_id_format CHECK (
        public_model_id ~ '^mdl-[0-9a-f]{32}$' OR public_model_id=id::text
    ) NOT VALID;
