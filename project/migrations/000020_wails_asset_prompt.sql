ALTER TABLE skill_manual_documents
    DROP CONSTRAINT skill_manual_documents_stages_check,
    ADD CONSTRAINT skill_manual_documents_stages_check CHECK (
        stages <@ ARRAY['outline', 'entities', 'derivatives', 'script', 'storyboard', 'video_prompt', 'asset_prompt']::text[]
        AND array_position(stages, NULL) IS NULL
    );
