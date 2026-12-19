-- NULL preserves the category-wide behavior of previously uploaded Skills.
ALTER TABLE public.workbench_skill_uploads
    ADD COLUMN stages text[],
    ADD CONSTRAINT workbench_skill_uploads_stages_check CHECK (
        stages IS NULL OR (
            cardinality(stages) BETWEEN 1 AND 4
            AND array_position(stages, NULL) IS NULL
            AND stages <@ CASE kind
                WHEN 'story' THEN ARRAY['outline','script','storyboard','video_prompt']
                WHEN 'cinema' THEN ARRAY['storyboard','video_prompt']
                WHEN 'video_profile' THEN ARRAY['video_prompt']
                ELSE ARRAY['asset_prompt']
            END
        )
    );
