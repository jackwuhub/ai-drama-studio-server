COMMENT ON COLUMN public.generation_jobs.result_expires_at IS
    '平台媒体结果读取截止时间（结果首次观测后三天）；不是上游存储期限保证。';

COMMENT ON COLUMN public.upstream_calls.inline_result IS
    '已废弃兼容列；新媒体结果只保存受限元数据，不持久化图像/视频字节。';
