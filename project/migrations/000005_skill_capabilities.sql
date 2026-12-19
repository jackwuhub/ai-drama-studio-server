-- Additive Skill configuration only. Apply through the reviewed migration
-- process on an isolated database first; do not alter migration 1 checksums.
ALTER TABLE public.skills
    ADD COLUMN applicable_capabilities jsonb NOT NULL DEFAULT '[]'::jsonb,
    ADD CONSTRAINT skills_applicable_capabilities_check CHECK (
        jsonb_typeof(applicable_capabilities) = 'array'
        AND applicable_capabilities <@ '["text","image_generation","image_edit","video_generation"]'::jsonb
    );

COMMENT ON COLUMN public.skills.applicable_capabilities IS
    'Skill 能力白名单；空数组表示通用，非空仅限 text/image_generation/image_edit/video_generation；任务仍须通过独立模型审核与计费门禁。';
