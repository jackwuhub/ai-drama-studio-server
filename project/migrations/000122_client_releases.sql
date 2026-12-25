CREATE TABLE public.client_releases (
    id uuid PRIMARY KEY,
    version text NOT NULL,
    platform text NOT NULL CHECK (platform = 'windows'),
    architecture text NOT NULL CHECK (architecture IN ('amd64', 'arm64')),
    filename text NOT NULL,
    sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    size_bytes bigint NOT NULL CHECK (size_bytes > 0),
    notes text NOT NULL DEFAULT '',
    status text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'published', 'withdrawn')),
    created_at timestamptz NOT NULL DEFAULT now(),
    published_at timestamptz,
    UNIQUE (version, platform, architecture)
);
CREATE INDEX client_releases_published_idx ON public.client_releases
    (platform, architecture, published_at DESC) WHERE status = 'published';
