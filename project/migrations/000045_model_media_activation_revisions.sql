DROP INDEX public.model_activation_legacy_price_idx;
CREATE UNIQUE INDEX model_activation_legacy_price_idx ON public.model_activation_contracts(price_version_id)
    WHERE NOT (constraints_json ? 'platform_text_config_version' OR constraints_json ? 'platform_media_config_version');
CREATE UNIQUE INDEX model_activation_media_revision_idx ON public.model_activation_contracts
    (price_version_id, (constraints_json->>'platform_media_config_version'))
    WHERE constraints_json ? 'platform_media_config_version';
