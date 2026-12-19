CREATE TABLE public.workbench_builtin_skill_metadata (
    option_id text PRIMARY KEY CHECK (length(option_id) BETWEEN 1 AND 160),
    label text NOT NULL CHECK (octet_length(label) BETWEEN 1 AND 160),
    suggestion text NOT NULL CHECK (octet_length(suggestion) BETWEEN 1 AND 1024),
    stages text[] NOT NULL CHECK (
        cardinality(stages) BETWEEN 1 AND 4
        AND array_position(stages, NULL) IS NULL
        AND stages <@ CASE split_part(option_id, '.', 1)
            WHEN 'story' THEN ARRAY['outline','script','storyboard','video_prompt']
            WHEN 'cinema' THEN ARRAY['storyboard','video_prompt']
            WHEN 'video_profile' THEN ARRAY['video_prompt']
            WHEN 'art' THEN ARRAY['asset_prompt']
            WHEN 'era' THEN ARRAY['asset_prompt']
            ELSE ARRAY[]::text[]
        END
    ),
    updated_at timestamptz NOT NULL DEFAULT now()
);
