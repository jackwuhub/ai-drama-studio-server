CREATE TABLE public.workbench_skill_uploads (
    id uuid PRIMARY KEY,
    kind text NOT NULL CHECK (kind IN ('art','era','cinema','story','video_profile')),
    label text NOT NULL CHECK (octet_length(label) BETWEEN 1 AND 160),
    suggestion text NOT NULL CHECK (octet_length(suggestion) BETWEEN 1 AND 1024),
    markdown text NOT NULL CHECK (octet_length(markdown) BETWEEN 1 AND 262144),
    preview bytea,
    preview_mime text,
    created_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz,
    CHECK ((preview IS NULL AND preview_mime IS NULL) OR
           (preview IS NOT NULL AND octet_length(preview) BETWEEN 1 AND 8388608 AND
            preview_mime IS NOT NULL AND preview_mime IN ('image/png','image/jpeg')))
);

CREATE UNIQUE INDEX workbench_skill_uploads_active_label
    ON public.workbench_skill_uploads (kind, lower(label)) WHERE deleted_at IS NULL;
