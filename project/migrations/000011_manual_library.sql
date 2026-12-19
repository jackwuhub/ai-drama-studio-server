CREATE TABLE skill_manual_categories (
    id text PRIMARY KEY,
    name text NOT NULL CHECK (octet_length(name) BETWEEN 1 AND 160),
    kind text NOT NULL CHECK (kind IN ('text', 'video', 'image'))
);
CREATE UNIQUE INDEX skill_manual_categories_kind_name_idx ON skill_manual_categories (kind, lower(name));

INSERT INTO skill_manual_categories (id, name, kind) VALUES
    ('text', '文本手册', 'text'), ('video', '视频手册', 'video'), ('image', '图片手册', 'image');

CREATE TABLE skill_manual_documents (
    path text PRIMARY KEY CHECK (length(path) BETWEEN 1 AND 160),
    category_id text NOT NULL REFERENCES skill_manual_categories (id),
    title text NOT NULL CHECK (octet_length(title) BETWEEN 1 AND 160),
    stages text[] NOT NULL DEFAULT '{}' CHECK (
        stages <@ ARRAY['outline', 'entities', 'derivatives', 'script', 'storyboard', 'video_prompt']::text[]
        AND array_position(stages, NULL) IS NULL
    )
);
CREATE INDEX skill_manual_documents_stages_idx ON skill_manual_documents USING gin (stages);

-- Seed each imported file with the same media kind as the previous operator tree.
CREATE FUNCTION skill_manual_default_category(manual_path text) RETURNS text
LANGUAGE sql IMMUTABLE STRICT AS $$
    SELECT CASE
        WHEN lower(manual_path) ~ '^core/50_asset_prompt_adapter(\.md)?$'
            OR lower(manual_path) LIKE 'library/art/%' THEN 'image'
        WHEN lower(manual_path) ~ '^core/(40_storyboard_director|47_camera_essentials|60_video_prompt_adapter|70_audio_director)(\.md)?$'
            OR lower(manual_path) ~ '^library/(cinema|combat|directing)(/|$)'
            OR lower(manual_path) LIKE 'vprompt/%'
            OR manual_path IN ('stage/storyboard', 'stage/video_prompt') THEN 'video'
        WHEN package_name IN ('h3-prompt-expert', 'h3-prompt-writing', 'h3-visual-design') THEN 'video'
        WHEN package_name = 'ecommerce-visual-creator'
            OR package_name ~ '(^|-)(image|relight|photoshop|illustration|comfyui|character-(gen|reference|sheet)|visual-system|visual-design|scene-reference|poster(?!-motion))(-|$)' THEN 'image'
        WHEN package_name ~ '(^|-)(video|animation|motion|film|cinematic|storyboard|dubbing|subtitle|tts|mv|voice|seedance|multimodal)(-|$)' THEN 'video'
        ELSE 'text'
    END
    FROM (SELECT CASE split_part(lower(manual_path), '/', 1)
        WHEN 'h3' THEN split_part(lower(manual_path), '/', 2)
        WHEN 'modelscope' THEN split_part(lower(manual_path), '/', 3)
    END AS package_name) AS source;
$$;

CREATE FUNCTION skill_manual_default_title(manual_path text) RETURNS text
LANGUAGE sql IMMUTABLE STRICT AS $$
    SELECT regexp_replace(manual_path, '^.*/', '');
$$;

INSERT INTO skill_manual_documents (path, category_id, title)
SELECT DISTINCT path, skill_manual_default_category(path), skill_manual_default_title(path)
FROM skill_manuals;

-- Existing import and override APIs can still introduce paths. Reimport preserves
-- any operator-assigned category, title and stages for a known path.
CREATE FUNCTION sync_skill_manual_document() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO skill_manual_documents (path, category_id, title)
    VALUES (NEW.path, skill_manual_default_category(NEW.path), skill_manual_default_title(NEW.path))
    ON CONFLICT (path) DO NOTHING;
    RETURN NULL;
END;
$$;

CREATE TRIGGER skill_manual_documents_sync
AFTER INSERT ON skill_manuals
FOR EACH ROW EXECUTE FUNCTION sync_skill_manual_document();
