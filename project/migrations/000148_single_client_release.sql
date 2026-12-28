CREATE TABLE public.client_release_retired_blobs (
    sha256 text PRIMARY KEY CHECK (sha256 ~ '^[0-9a-f]{64}$')
);

-- Keep the most recently published package for each architecture.
WITH ranked AS (
    SELECT id, status, row_number() OVER (
        PARTITION BY platform, architecture
        ORDER BY (status='published') DESC, published_at DESC NULLS LAST, created_at DESC, id DESC
    ) AS position
    FROM public.client_releases
), retired AS (
    DELETE FROM public.client_releases r USING ranked
    WHERE r.id=ranked.id AND (ranked.position > 1 OR ranked.status <> 'published')
    RETURNING r.sha256
)
INSERT INTO public.client_release_retired_blobs (sha256)
SELECT DISTINCT sha256 FROM retired ON CONFLICT DO NOTHING;

ALTER TABLE public.client_releases
    DROP CONSTRAINT client_releases_version_platform_architecture_key,
    ADD CONSTRAINT client_releases_platform_architecture_key UNIQUE (platform, architecture);
