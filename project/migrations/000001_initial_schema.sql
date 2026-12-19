DROP TABLE IF EXISTS public.admin_api_registry CASCADE;

CREATE TABLE public.schema_migrations (
    version bigint PRIMARY KEY,
    name text NOT NULL,
    checksum text NOT NULL,
    applied_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
COMMENT ON TABLE public.schema_migrations IS '数据库版本记录：每个成功执行的版本化迁移仅登记一次。';
COMMENT ON COLUMN public.schema_migrations.version IS '单调递增的迁移版本号。';
COMMENT ON COLUMN public.schema_migrations.name IS '迁移文件或迁移任务名称。';
COMMENT ON COLUMN public.schema_migrations.checksum IS '迁移内容摘要，用于发现已执行迁移被篡改。';
COMMENT ON COLUMN public.schema_migrations.applied_at IS '迁移成功提交的服务端时间。';

CREATE TABLE public.users (
    id uuid PRIMARY KEY,
    account varchar(32) NOT NULL,
    account_normalized varchar(32) NOT NULL UNIQUE,
    password_hash text NOT NULL,
    status varchar(16) NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
    password_changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (account ~ '^[A-Za-z0-9_]{3,32}$'),
    CHECK (account_normalized = lower(account))
);
COMMENT ON TABLE public.users IS '普通用户账户：用户网页与 Wails 共用同一身份；不存邮箱或明文密码。';
COMMENT ON COLUMN public.users.id IS '应用生成的用户 UUID，所有用户数据的稳定主键。';
COMMENT ON COLUMN public.users.account IS '用户展示账号，保留注册时大小写。';
COMMENT ON COLUMN public.users.account_normalized IS '账号小写规范值，用于大小写不敏感唯一登录。';
COMMENT ON COLUMN public.users.password_hash IS '强密码哈希校验值，不得存储或记录明文密码。';
COMMENT ON COLUMN public.users.status IS '账户状态：active 正常、disabled 停用。';
COMMENT ON COLUMN public.users.password_changed_at IS '最近改密时间，用于使旧会话失效。';
COMMENT ON COLUMN public.users.created_at IS '账户创建时间。';
COMMENT ON COLUMN public.users.updated_at IS '账户资料最后更新时间。';

CREATE TABLE public.operators (
    id uuid PRIMARY KEY,
    account varchar(32) NOT NULL,
    account_normalized varchar(32) NOT NULL UNIQUE,
    password_hash text NOT NULL,
    status varchar(16) NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
    created_by uuid REFERENCES public.operators(id) ON DELETE RESTRICT,
    password_changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (account ~ '^[A-Za-z0-9_]{3,32}$'),
    CHECK (account_normalized = lower(account))
);
COMMENT ON TABLE public.operators IS '运营后台管理员账户：当前统一管理员权限，与普通用户身份域隔离。';
COMMENT ON COLUMN public.operators.id IS '应用生成的运营账号 UUID。';
COMMENT ON COLUMN public.operators.account IS '运营人员展示账号。';
COMMENT ON COLUMN public.operators.account_normalized IS '运营账号小写规范值，用于唯一登录。';
COMMENT ON COLUMN public.operators.password_hash IS '运营密码强哈希校验值。';
COMMENT ON COLUMN public.operators.status IS '运营账号状态：active 正常、disabled 停用。';
COMMENT ON COLUMN public.operators.created_by IS '创建该运营账号的管理员；首位初始化管理员为空。';
COMMENT ON COLUMN public.operators.password_changed_at IS '最近改密时间，用于会话撤销判断。';
COMMENT ON COLUMN public.operators.created_at IS '运营账号创建时间。';
COMMENT ON COLUMN public.operators.updated_at IS '运营账号最后更新时间。';

CREATE TABLE public.user_sessions (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES public.users(id) ON DELETE CASCADE,
    refresh_token_hash bytea NOT NULL UNIQUE,
    token_family_id uuid NOT NULL,
    credential_version bigint NOT NULL DEFAULT 0 CHECK (credential_version >= 0),
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    last_used_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (expires_at > created_at)
);
COMMENT ON TABLE public.user_sessions IS '普通用户刷新会话：仅保存不可逆令牌摘要，可撤销和轮换。';
COMMENT ON COLUMN public.user_sessions.id IS '用户会话 UUID。';
COMMENT ON COLUMN public.user_sessions.user_id IS '会话所属普通用户。';
COMMENT ON COLUMN public.user_sessions.refresh_token_hash IS '刷新令牌的不可逆摘要，完整令牌不落库。';
COMMENT ON COLUMN public.user_sessions.token_family_id IS '刷新令牌轮换家族 UUID，用于识别旧令牌重放并整族撤销。';
COMMENT ON COLUMN public.user_sessions.credential_version IS '签发时的凭据版本；用户改密后旧版本会话失效。';
COMMENT ON COLUMN public.user_sessions.expires_at IS '会话绝对过期时间。';
COMMENT ON COLUMN public.user_sessions.revoked_at IS '主动退出、改密或风控撤销时间；为空表示未撤销。';
COMMENT ON COLUMN public.user_sessions.last_used_at IS '刷新令牌最近成功使用时间。';
COMMENT ON COLUMN public.user_sessions.created_at IS '会话创建时间。';
CREATE INDEX user_sessions_user_active_idx ON public.user_sessions(user_id, expires_at) WHERE revoked_at IS NULL;

CREATE TABLE public.operator_sessions (
    id uuid PRIMARY KEY,
    operator_id uuid NOT NULL REFERENCES public.operators(id) ON DELETE CASCADE,
    refresh_token_hash bytea NOT NULL UNIQUE,
    token_family_id uuid NOT NULL,
    credential_version bigint NOT NULL DEFAULT 0 CHECK (credential_version >= 0),
    expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    last_used_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (expires_at > created_at)
);
COMMENT ON TABLE public.operator_sessions IS '运营后台刷新会话：与用户会话隔离，仅保存令牌摘要。';
COMMENT ON COLUMN public.operator_sessions.id IS '运营会话 UUID。';
COMMENT ON COLUMN public.operator_sessions.operator_id IS '会话所属运营管理员。';
COMMENT ON COLUMN public.operator_sessions.refresh_token_hash IS '运营刷新令牌不可逆摘要。';
COMMENT ON COLUMN public.operator_sessions.token_family_id IS '运营刷新令牌轮换家族 UUID。';
COMMENT ON COLUMN public.operator_sessions.credential_version IS '签发时运营凭据版本，用于改密后撤销旧会话。';
COMMENT ON COLUMN public.operator_sessions.expires_at IS '运营会话绝对过期时间。';
COMMENT ON COLUMN public.operator_sessions.revoked_at IS '运营会话撤销时间。';
COMMENT ON COLUMN public.operator_sessions.last_used_at IS '刷新令牌最近使用时间。';
COMMENT ON COLUMN public.operator_sessions.created_at IS '运营会话创建时间。';
CREATE INDEX operator_sessions_operator_active_idx ON public.operator_sessions(operator_id, expires_at) WHERE revoked_at IS NULL;

CREATE TABLE public.idempotency_requests (
    id uuid PRIMARY KEY,
    actor_type varchar(16) NOT NULL CHECK (actor_type IN ('operator','user','api_key')),
    actor_id uuid NOT NULL,
    operation varchar(100) NOT NULL,
    idempotency_key varchar(128) NOT NULL,
    request_fingerprint char(64) NOT NULL,
    status varchar(16) NOT NULL CHECK (status IN ('processing','succeeded','failed')),
    response_status integer CHECK (response_status BETWEEN 100 AND 599),
    response_body jsonb,
    resource_type varchar(80),
    resource_id uuid,
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    completed_at timestamptz,
    UNIQUE(actor_type, actor_id, operation, idempotency_key),
    CHECK (expires_at > created_at)
);
COMMENT ON TABLE public.idempotency_requests IS '跨模块幂等请求登记：识别同键重试及同键异参冲突，覆盖充值、兑换、创作等写操作。';
COMMENT ON COLUMN public.idempotency_requests.id IS '幂等请求 UUID。';
COMMENT ON COLUMN public.idempotency_requests.actor_type IS '请求主体类型：运营、用户或平台 API Key。';
COMMENT ON COLUMN public.idempotency_requests.actor_id IS '请求主体 UUID；由 actor_type 解释，不设多态外键。';
COMMENT ON COLUMN public.idempotency_requests.operation IS '稳定的接口/业务操作代码。';
COMMENT ON COLUMN public.idempotency_requests.idempotency_key IS '客户端重试必须复用的幂等键。';
COMMENT ON COLUMN public.idempotency_requests.request_fingerprint IS '规范化请求 SHA-256，用于拒绝同键异参。';
COMMENT ON COLUMN public.idempotency_requests.status IS '处理状态：处理中、成功或失败。';
COMMENT ON COLUMN public.idempotency_requests.response_status IS '可重放的脱敏 HTTP 状态码。';
COMMENT ON COLUMN public.idempotency_requests.response_body IS '可安全重放的脱敏响应，不得含完整 Key 或密码。';
COMMENT ON COLUMN public.idempotency_requests.resource_type IS '成功创建的业务资源类型。';
COMMENT ON COLUMN public.idempotency_requests.resource_id IS '成功创建的业务资源 UUID。';
COMMENT ON COLUMN public.idempotency_requests.expires_at IS '幂等记录允许清理的最早时间。';
COMMENT ON COLUMN public.idempotency_requests.created_at IS '首次收到请求时间。';
COMMENT ON COLUMN public.idempotency_requests.completed_at IS '进入终态的时间。';
CREATE INDEX idempotency_requests_expiry_idx ON public.idempotency_requests(expires_at);

CREATE TABLE public.wallets (
    user_id uuid PRIMARY KEY REFERENCES public.users(id) ON DELETE RESTRICT,
    available_points numeric(20,6) NOT NULL DEFAULT 0 CHECK (available_points >= 0),
    reserved_points numeric(20,6) NOT NULL DEFAULT 0 CHECK (reserved_points >= 0),
    version bigint NOT NULL DEFAULT 0 CHECK (version >= 0),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
COMMENT ON TABLE public.wallets IS '用户积分余额快照：与只追加流水共同维护，事务锁防止并发透支。';
COMMENT ON COLUMN public.wallets.user_id IS '钱包所属用户，一名用户仅一个钱包。';
COMMENT ON COLUMN public.wallets.available_points IS '当前可用积分，固定六位小数且不得为负。';
COMMENT ON COLUMN public.wallets.reserved_points IS '创作报价已预占但尚未结算的积分。';
COMMENT ON COLUMN public.wallets.version IS '乐观并发版本号；事务更新成功后递增。';
COMMENT ON COLUMN public.wallets.updated_at IS '钱包余额最后更新时间。';

CREATE TABLE public.invite_codes (
    id uuid PRIMARY KEY,
    owner_user_id uuid NOT NULL REFERENCES public.users(id) ON DELETE RESTRICT,
    code_hash bytea NOT NULL UNIQUE,
    code_prefix varchar(16) NOT NULL,
    note varchar(120),
    status varchar(16) NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
COMMENT ON TABLE public.invite_codes IS '用户分享邀请码：只用于新账号首次注册绑定上游，不承担激活或 API 鉴权。';
COMMENT ON COLUMN public.invite_codes.id IS '邀请码记录 UUID。';
COMMENT ON COLUMN public.invite_codes.owner_user_id IS '邀请码创建者，即潜在上游用户。';
COMMENT ON COLUMN public.invite_codes.code_hash IS '邀请码不可逆摘要，用于校验，避免明文长期存储。';
COMMENT ON COLUMN public.invite_codes.code_prefix IS '脱敏展示和人工识别用前缀。';
COMMENT ON COLUMN public.invite_codes.note IS '邀请码可选展示备注。';
COMMENT ON COLUMN public.invite_codes.status IS '邀请码状态：active 可用、disabled 停用。';
COMMENT ON COLUMN public.invite_codes.created_at IS '邀请码创建时间。';
ALTER TABLE public.invite_codes ADD CONSTRAINT invite_codes_id_owner_unique UNIQUE(id, owner_user_id);

CREATE TABLE public.referral_bindings (
    invited_user_id uuid PRIMARY KEY REFERENCES public.users(id) ON DELETE RESTRICT,
    inviter_user_id uuid NOT NULL REFERENCES public.users(id) ON DELETE RESTRICT,
    invite_code_id uuid NOT NULL REFERENCES public.invite_codes(id) ON DELETE RESTRICT,
    bound_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (invited_user_id <> inviter_user_id),
    FOREIGN KEY(invite_code_id, inviter_user_id) REFERENCES public.invite_codes(id, owner_user_id) ON DELETE RESTRICT
);
COMMENT ON TABLE public.referral_bindings IS '永久邀请关系：下游仅首次注册绑定一个直属上游，不允许补绑或改绑。';
COMMENT ON COLUMN public.referral_bindings.invited_user_id IS '被邀请的下游用户；主键保证每人最多一个上游。';
COMMENT ON COLUMN public.referral_bindings.inviter_user_id IS '直属上游用户。';
COMMENT ON COLUMN public.referral_bindings.invite_code_id IS '注册时实际使用的邀请码。';
COMMENT ON COLUMN public.referral_bindings.bound_at IS '注册绑定完成时间。';
CREATE INDEX referral_bindings_inviter_idx ON public.referral_bindings(inviter_user_id, bound_at);

CREATE TABLE public.upstream_catalog_snapshots (
    id uuid PRIMARY KEY,
    catalog_version text,
    source_scope varchar(120) NOT NULL,
    payload jsonb NOT NULL,
    payload_sha256 char(64) NOT NULL,
    fetch_status varchar(16) NOT NULL CHECK (fetch_status IN ('succeeded','failed')),
    error_code varchar(80),
    fetched_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
COMMENT ON TABLE public.upstream_catalog_snapshots IS 'AICost 模型目录原始快照：仅运营可读，用于同步差异及成本来源追溯。';
COMMENT ON COLUMN public.upstream_catalog_snapshots.id IS '目录快照 UUID。';
COMMENT ON COLUMN public.upstream_catalog_snapshots.catalog_version IS 'AICost 返回的目录摘要版本，不视为时间戳。';
COMMENT ON COLUMN public.upstream_catalog_snapshots.source_scope IS '令牌/分组来源的受控内部引用，不存商业密钥。';
COMMENT ON COLUMN public.upstream_catalog_snapshots.payload IS '上游目录原始 JSON，含未知字段以供审计。';
COMMENT ON COLUMN public.upstream_catalog_snapshots.payload_sha256 IS '原始目录规范化内容 SHA-256 十六进制摘要。';
COMMENT ON COLUMN public.upstream_catalog_snapshots.fetch_status IS '拉取结果：succeeded 成功、failed 失败。';
COMMENT ON COLUMN public.upstream_catalog_snapshots.error_code IS '失败时的脱敏错误类别，不存敏感响应。';
COMMENT ON COLUMN public.upstream_catalog_snapshots.fetched_at IS '本平台实际拉取时间。';

CREATE TABLE public.model_offerings (
    id uuid PRIMARY KEY,
    upstream_snapshot_id uuid REFERENCES public.upstream_catalog_snapshots(id) ON DELETE SET NULL,
    public_model_id varchar(160) NOT NULL UNIQUE,
    upstream_model_id varchar(200) NOT NULL,
    display_name varchar(160) NOT NULL,
    capability varchar(32) NOT NULL CHECK (capability IN ('text','image_generation','image_edit','video_generation')),
    status varchar(20) NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','testing','published','unpublished','retired')),
    public_description text,
    published_at timestamptz,
    created_by uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    updated_by uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
COMMENT ON TABLE public.model_offerings IS '平台模型商品：将上游型号适配成可测试、定价并上架的公开能力。';
COMMENT ON COLUMN public.model_offerings.id IS '模型商品 UUID。';
COMMENT ON COLUMN public.model_offerings.upstream_snapshot_id IS '最近采用的上游目录快照，可为空以支持人工录入待适配型号。';
COMMENT ON COLUMN public.model_offerings.public_model_id IS '客户端公开且稳定的模型 ID。';
COMMENT ON COLUMN public.model_offerings.upstream_model_id IS '服务端调用的 AICost 上游模型 ID，普通用户不可见。';
COMMENT ON COLUMN public.model_offerings.display_name IS '运营和用户目录中的展示名称。';
COMMENT ON COLUMN public.model_offerings.capability IS '公开能力分类：文本、文生图、图片编辑或视频。';
COMMENT ON COLUMN public.model_offerings.status IS '生命周期状态；只有 published 可供新请求及 Key 白名单选择。';
COMMENT ON COLUMN public.model_offerings.public_description IS '可向普通用户展示的能力说明，不含内部成本或提示词。';
COMMENT ON COLUMN public.model_offerings.published_at IS '最近一次正式上架时间。';
COMMENT ON COLUMN public.model_offerings.created_by IS '创建模型配置的运营管理员。';
COMMENT ON COLUMN public.model_offerings.updated_by IS '最后修改模型配置的运营管理员。';
COMMENT ON COLUMN public.model_offerings.created_at IS '模型配置创建时间。';
COMMENT ON COLUMN public.model_offerings.updated_at IS '模型配置最后更新时间。';
CREATE INDEX model_offerings_public_idx ON public.model_offerings(capability, status, public_model_id);

CREATE TABLE public.model_capabilities (
    id uuid PRIMARY KEY,
    offering_id uuid NOT NULL REFERENCES public.model_offerings(id) ON DELETE CASCADE,
    endpoint_type varchar(80) NOT NULL,
    request_schema jsonb NOT NULL,
    response_schema jsonb NOT NULL,
    constraints_json jsonb NOT NULL DEFAULT '{}'::jsonb,
    test_status varchar(20) NOT NULL DEFAULT 'untested' CHECK (test_status IN ('untested','testing','passed','failed')),
    tested_at timestamptz,
    updated_by uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(offering_id, endpoint_type)
);
COMMENT ON TABLE public.model_capabilities IS '逐型号能力注册表：只开放经契约测试确认的端点、参数与返回形态。';
COMMENT ON COLUMN public.model_capabilities.id IS '能力适配 UUID。';
COMMENT ON COLUMN public.model_capabilities.offering_id IS '所属平台模型商品。';
COMMENT ON COLUMN public.model_capabilities.endpoint_type IS '适配后的上游端点/协议类型。';
COMMENT ON COLUMN public.model_capabilities.request_schema IS '允许对外公开和校验的请求 JSON Schema。';
COMMENT ON COLUMN public.model_capabilities.response_schema IS '经测试确认的响应/任务形态 JSON Schema。';
COMMENT ON COLUMN public.model_capabilities.constraints_json IS '素材数量、规格、互斥参数及下载限制。';
COMMENT ON COLUMN public.model_capabilities.test_status IS '能力契约测试状态。';
COMMENT ON COLUMN public.model_capabilities.tested_at IS '最近一次真实或受控契约测试时间。';
COMMENT ON COLUMN public.model_capabilities.updated_by IS '最后修改能力配置的运营管理员。';
COMMENT ON COLUMN public.model_capabilities.updated_at IS '能力配置最后更新时间。';

CREATE TABLE public.price_versions (
    id uuid PRIMARY KEY,
    offering_id uuid NOT NULL REFERENCES public.model_offerings(id) ON DELETE RESTRICT,
    version_no integer NOT NULL CHECK (version_no > 0),
    billing_unit varchar(40) NOT NULL,
    pricing_rule jsonb NOT NULL,
    upstream_reference jsonb NOT NULL DEFAULT '{}'::jsonb,
    currency_or_unit varchar(32) NOT NULL,
    effective_at timestamptz NOT NULL,
    retired_at timestamptz,
    created_by uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(offering_id, version_no),
    CHECK (retired_at IS NULL OR retired_at > effective_at)
);
COMMENT ON TABLE public.price_versions IS '不可变模型价格版本：固定逐型号计费维度、换算及加价规则，旧任务不重算。';
COMMENT ON COLUMN public.price_versions.id IS '价格版本 UUID。';
COMMENT ON COLUMN public.price_versions.offering_id IS '价格所属模型商品。';
COMMENT ON COLUMN public.price_versions.version_no IS '模型内单调递增的价格版本号。';
COMMENT ON COLUMN public.price_versions.billing_unit IS '经验证的计费单位，如 token、request、image、second 或 tiered。';
COMMENT ON COLUMN public.price_versions.pricing_rule IS '平台积分计算规则 JSON；结果入账按六位小数向零截断。';
COMMENT ON COLUMN public.price_versions.upstream_reference IS '上游计价参考和换算来源快照，仅服务端/运营可见。';
COMMENT ON COLUMN public.price_versions.currency_or_unit IS '上游金额或配额的单位标识，避免误标人民币。';
COMMENT ON COLUMN public.price_versions.effective_at IS '新报价开始采用该版本的时间。';
COMMENT ON COLUMN public.price_versions.retired_at IS '该版本停止用于新报价的时间；为空表示仍有效。';
COMMENT ON COLUMN public.price_versions.created_by IS '发布价格版本的运营管理员。';
COMMENT ON COLUMN public.price_versions.created_at IS '价格版本创建时间。';
CREATE UNIQUE INDEX price_versions_active_idx ON public.price_versions(offering_id) WHERE retired_at IS NULL;

CREATE TABLE public.model_tests (
    id uuid PRIMARY KEY,
    offering_id uuid NOT NULL REFERENCES public.model_offerings(id) ON DELETE CASCADE,
    endpoint_type varchar(80) NOT NULL,
    test_status varchar(16) NOT NULL CHECK (test_status IN ('passed','failed','unknown')),
    parameters_summary jsonb NOT NULL DEFAULT '{}'::jsonb,
    upstream_request_id varchar(200),
    evidence jsonb NOT NULL DEFAULT '{}'::jsonb,
    tested_by uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    tested_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
COMMENT ON TABLE public.model_tests IS '模型真实测试证据：记录分组、规格、响应形态和账务核对结果，不存密钥或素材全文。';
COMMENT ON COLUMN public.model_tests.id IS '模型测试 UUID。';
COMMENT ON COLUMN public.model_tests.offering_id IS '被测试的平台模型商品。';
COMMENT ON COLUMN public.model_tests.endpoint_type IS '本次测试的端点/协议类型。';
COMMENT ON COLUMN public.model_tests.test_status IS '测试结果：passed、failed 或 unknown。';
COMMENT ON COLUMN public.model_tests.parameters_summary IS '脱敏后的测试规格和参数摘要。';
COMMENT ON COLUMN public.model_tests.upstream_request_id IS '用于 AICost 消费日志对账的请求 ID。';
COMMENT ON COLUMN public.model_tests.evidence IS '响应类型、用量、下载和净消费等测试证据。';
COMMENT ON COLUMN public.model_tests.tested_by IS '执行测试的运营管理员。';
COMMENT ON COLUMN public.model_tests.tested_at IS '测试执行时间。';

CREATE TABLE public.api_keys (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES public.users(id) ON DELETE RESTRICT,
    alias varchar(80) NOT NULL,
    key_prefix varchar(20) NOT NULL,
    secret_hash bytea NOT NULL UNIQUE,
    points_limit numeric(20,6) NOT NULL CHECK (points_limit >= 0),
    consumed_points numeric(20,6) NOT NULL DEFAULT 0 CHECK (consumed_points >= 0),
    reserved_points numeric(20,6) NOT NULL DEFAULT 0 CHECK (reserved_points >= 0),
    status varchar(16) NOT NULL DEFAULT 'active' CHECK (status IN ('active','paused','revoked')),
    expires_at timestamptz,
    last_used_at timestamptz,
    revoked_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (consumed_points + reserved_points <= points_limit),
    CHECK ((status = 'revoked') = (revoked_at IS NOT NULL))
);
COMMENT ON TABLE public.api_keys IS '用户平台 API Key：共享用户钱包，按 Key 限额、模型白名单和有效期独立授权。';
COMMENT ON COLUMN public.api_keys.id IS '平台 Key UUID。';
COMMENT ON COLUMN public.api_keys.user_id IS '平台 Key 所属普通用户。';
COMMENT ON COLUMN public.api_keys.alias IS '用户设置的 Key 别名。';
COMMENT ON COLUMN public.api_keys.key_prefix IS '脱敏展示和快速定位前缀，不足以鉴权。';
COMMENT ON COLUMN public.api_keys.secret_hash IS '完整平台 Key 的不可逆校验摘要；明文仅创建时返回一次。';
COMMENT ON COLUMN public.api_keys.points_limit IS '该 Key 生命周期累计积分上限，六位小数。';
COMMENT ON COLUMN public.api_keys.consumed_points IS '已成功结算的累计积分。';
COMMENT ON COLUMN public.api_keys.reserved_points IS '并发调用中尚未结算的预占积分。';
COMMENT ON COLUMN public.api_keys.status IS 'Key 状态：active、paused 或 revoked。';
COMMENT ON COLUMN public.api_keys.expires_at IS '指定到期时间；为空表示永久。';
COMMENT ON COLUMN public.api_keys.last_used_at IS '最近一次成功认证时间。';
COMMENT ON COLUMN public.api_keys.revoked_at IS '删除/撤销时间；撤销后不可恢复但保留历史。';
COMMENT ON COLUMN public.api_keys.created_at IS 'Key 创建时间。';
CREATE INDEX api_keys_user_status_idx ON public.api_keys(user_id, status, expires_at);
ALTER TABLE public.api_keys ADD CONSTRAINT api_keys_id_user_unique UNIQUE(id, user_id);

CREATE TABLE public.api_key_allowed_models (
    api_key_id uuid NOT NULL REFERENCES public.api_keys(id) ON DELETE CASCADE,
    offering_id uuid NOT NULL REFERENCES public.model_offerings(id) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(api_key_id, offering_id)
);
COMMENT ON TABLE public.api_key_allowed_models IS '平台 Key 模型白名单：仅允许调用创建/编辑时明确选择的已发布模型。';
COMMENT ON COLUMN public.api_key_allowed_models.api_key_id IS '被授权的平台 Key。';
COMMENT ON COLUMN public.api_key_allowed_models.offering_id IS '允许调用的平台模型商品。';
COMMENT ON COLUMN public.api_key_allowed_models.created_at IS '模型授权建立时间。';

CREATE TABLE public.skills (
    id uuid PRIMARY KEY,
    name varchar(160) NOT NULL,
    category varchar(16) NOT NULL CHECK (category IN ('photography','xianxia','filter')),
    purpose text NOT NULL,
    routing_tags text[] NOT NULL DEFAULT '{}',
    applicable_models jsonb NOT NULL DEFAULT '[]'::jsonb,
    status varchar(16) NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','published','unpublished','deleted')),
    current_revision integer NOT NULL DEFAULT 1 CHECK (current_revision > 0),
    created_by uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    updated_by uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    published_at timestamptz,
    deleted_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
COMMENT ON TABLE public.skills IS '私有 Skill 元数据：用户不可读正文，运营页面管理草稿、发布、下架及软删除。';
COMMENT ON COLUMN public.skills.id IS 'Skill UUID。';
COMMENT ON COLUMN public.skills.name IS '运营展示名称。';
COMMENT ON COLUMN public.skills.category IS '分类：摄影、仙侠或滤镜。';
COMMENT ON COLUMN public.skills.purpose IS '用途和路由说明，服务端自动识别时使用。';
COMMENT ON COLUMN public.skills.routing_tags IS '自动路由标签，不直接暴露给用户。';
COMMENT ON COLUMN public.skills.applicable_models IS '适用模型/能力的受控 JSON 列表。';
COMMENT ON COLUMN public.skills.status IS '生命周期状态：草稿、已发布、已下架或软删除。';
COMMENT ON COLUMN public.skills.current_revision IS '当前正文修订号；运营 UI 不展示版本管理。';
COMMENT ON COLUMN public.skills.created_by IS '创建 Skill 的运营管理员。';
COMMENT ON COLUMN public.skills.updated_by IS '最后编辑 Skill 的运营管理员。';
COMMENT ON COLUMN public.skills.published_at IS '最近一次发布时间。';
COMMENT ON COLUMN public.skills.deleted_at IS '软删除时间；历史修订和任务快照不删除。';
COMMENT ON COLUMN public.skills.created_at IS 'Skill 创建时间。';
COMMENT ON COLUMN public.skills.updated_at IS 'Skill 最后更新时间。';

CREATE TABLE public.skill_revisions (
    skill_id uuid NOT NULL REFERENCES public.skills(id) ON DELETE RESTRICT,
    revision_no integer NOT NULL CHECK (revision_no > 0),
    markdown_content text NOT NULL,
    content_sha256 char(64) NOT NULL,
    dependencies jsonb NOT NULL DEFAULT '[]'::jsonb,
    created_by uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(skill_id, revision_no)
);
COMMENT ON TABLE public.skill_revisions IS '不可变 Skill 正文修订：任务引用具体修订，保证下架/删除后仍可追溯。';
COMMENT ON COLUMN public.skill_revisions.skill_id IS '所属 Skill。';
COMMENT ON COLUMN public.skill_revisions.revision_no IS 'Skill 内单调递增修订号。';
COMMENT ON COLUMN public.skill_revisions.markdown_content IS '私有 Markdown 正文，仅服务端和运营授权流程可访问。';
COMMENT ON COLUMN public.skill_revisions.content_sha256 IS '正文 SHA-256 十六进制摘要。';
COMMENT ON COLUMN public.skill_revisions.dependencies IS '依赖资源、协议或其他 Skill 的受控引用。';
COMMENT ON COLUMN public.skill_revisions.created_by IS '创建该修订的运营管理员。';
COMMENT ON COLUMN public.skill_revisions.created_at IS '修订创建时间。';

CREATE TABLE public.activation_codes (
    id uuid PRIMARY KEY,
    code_hash bytea NOT NULL UNIQUE,
    code_prefix varchar(20) NOT NULL,
    duration_option varchar(8) NOT NULL CHECK (duration_option IN ('1d','7d','1mo','1y')),
    status varchar(16) NOT NULL DEFAULT 'unused' CHECK (status IN ('unused','redeemed','revoked')),
    created_by uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    intended_user_id uuid REFERENCES public.users(id) ON DELETE RESTRICT,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    revoked_at timestamptz
);
COMMENT ON TABLE public.activation_codes IS 'Wails 一次性会员激活码：运营生成，与邀请码和平台 Key 完全隔离。';
COMMENT ON COLUMN public.activation_codes.id IS '激活码 UUID。';
COMMENT ON COLUMN public.activation_codes.code_hash IS '完整激活码不可逆摘要，防止数据库泄漏后直接使用。';
COMMENT ON COLUMN public.activation_codes.code_prefix IS '运营脱敏识别前缀。';
COMMENT ON COLUMN public.activation_codes.duration_option IS '期限选项：1 天、7 天、1 个月或 1 年。';
COMMENT ON COLUMN public.activation_codes.status IS '状态：未使用、已兑换或已撤销。';
COMMENT ON COLUMN public.activation_codes.created_by IS '生成激活码的运营管理员。';
COMMENT ON COLUMN public.activation_codes.intended_user_id IS '用户详情直接生成绑定时的指定用户；普通库存码为空。';
COMMENT ON COLUMN public.activation_codes.created_at IS '激活码生成时间。';
COMMENT ON COLUMN public.activation_codes.revoked_at IS '未兑换激活码撤销时间；本期撤销规则待业务确认后启用。';

CREATE TABLE public.activation_redemptions (
    id uuid PRIMARY KEY,
    activation_code_id uuid NOT NULL UNIQUE REFERENCES public.activation_codes(id) ON DELETE RESTRICT,
    user_id uuid NOT NULL REFERENCES public.users(id) ON DELETE RESTRICT,
    queue_position integer NOT NULL CHECK (queue_position > 0),
    redeemed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    effective_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    CHECK (expires_at > effective_at),
    UNIQUE(user_id, queue_position)
);
COMMENT ON TABLE public.activation_redemptions IS '激活码兑换历史：每码最多兑换一次，记录按顺序排队后的实际生效及截止时间。';
COMMENT ON COLUMN public.activation_redemptions.id IS '兑换记录 UUID。';
COMMENT ON COLUMN public.activation_redemptions.activation_code_id IS '已兑换激活码；唯一约束保证只能使用一次。';
COMMENT ON COLUMN public.activation_redemptions.user_id IS '成功兑换并永久关联的用户。';
COMMENT ON COLUMN public.activation_redemptions.queue_position IS '该用户激活码兑换顺序，用于无重叠顺延。';
COMMENT ON COLUMN public.activation_redemptions.redeemed_at IS '服务端成功兑换时间。';
COMMENT ON COLUMN public.activation_redemptions.effective_at IS '实际开始计时的服务端时间。';
COMMENT ON COLUMN public.activation_redemptions.expires_at IS '该码独立有效期截止时间。';
CREATE INDEX activation_redemptions_user_time_idx ON public.activation_redemptions(user_id, effective_at, expires_at);

CREATE TABLE public.user_activation_entitlements (
    user_id uuid PRIMARY KEY REFERENCES public.users(id) ON DELETE RESTRICT,
    continuous_expires_at timestamptz NOT NULL,
    last_redemption_id uuid NOT NULL UNIQUE REFERENCES public.activation_redemptions(id) ON DELETE RESTRICT,
    version bigint NOT NULL DEFAULT 0 CHECK (version >= 0),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
COMMENT ON TABLE public.user_activation_entitlements IS '用户连续会员有效期快照：模型调用前快速判断资格，来源可追溯到兑换历史。';
COMMENT ON COLUMN public.user_activation_entitlements.user_id IS '会员资格所属用户。';
COMMENT ON COLUMN public.user_activation_entitlements.continuous_expires_at IS '当前所有已兑换/排队码顺延后的最终截止时间。';
COMMENT ON COLUMN public.user_activation_entitlements.last_redemption_id IS '计算该截止时间时最后纳入的兑换记录。';
COMMENT ON COLUMN public.user_activation_entitlements.version IS '并发兑换事务使用的版本号。';
COMMENT ON COLUMN public.user_activation_entitlements.updated_at IS '资格快照最后更新时间。';

CREATE TABLE public.quotes (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES public.users(id) ON DELETE RESTRICT,
    api_key_id uuid REFERENCES public.api_keys(id) ON DELETE RESTRICT,
    offering_id uuid NOT NULL REFERENCES public.model_offerings(id) ON DELETE RESTRICT,
    price_version_id uuid NOT NULL REFERENCES public.price_versions(id) ON DELETE RESTRICT,
    validated_parameters jsonb NOT NULL,
    quoted_points numeric(20,6) NOT NULL CHECK (quoted_points >= 0),
    max_points numeric(20,6) NOT NULL CHECK (max_points >= quoted_points),
    expires_at timestamptz NOT NULL,
    consumed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (expires_at > created_at)
);
COMMENT ON TABLE public.quotes IS '短期创作报价：固定模型、参数及价格版本，防止价格变化影响已提交任务。';
COMMENT ON COLUMN public.quotes.id IS '报价 UUID。';
COMMENT ON COLUMN public.quotes.user_id IS '报价所属用户。';
COMMENT ON COLUMN public.quotes.api_key_id IS '使用平台 Key 报价时的 Key；网页会话为空。';
COMMENT ON COLUMN public.quotes.offering_id IS '报价对应模型商品。';
COMMENT ON COLUMN public.quotes.price_version_id IS '固定采用的价格版本。';
COMMENT ON COLUMN public.quotes.validated_parameters IS '经能力注册表校验后的规范参数。';
COMMENT ON COLUMN public.quotes.quoted_points IS '预计积分，六位小数。';
COMMENT ON COLUMN public.quotes.max_points IS '允许预占的可解释最高积分。';
COMMENT ON COLUMN public.quotes.expires_at IS '报价失效时间。';
COMMENT ON COLUMN public.quotes.consumed_at IS '报价已用于创建任务的时间；为空表示未消费。';
COMMENT ON COLUMN public.quotes.created_at IS '报价创建时间。';
CREATE INDEX quotes_owner_active_idx ON public.quotes(user_id, expires_at) WHERE consumed_at IS NULL;

CREATE TABLE public.wallet_reservations (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES public.users(id) ON DELETE RESTRICT,
    api_key_id uuid REFERENCES public.api_keys(id) ON DELETE RESTRICT,
    quote_id uuid REFERENCES public.quotes(id) ON DELETE RESTRICT,
    amount numeric(20,6) NOT NULL CHECK (amount >= 0),
    status varchar(16) NOT NULL CHECK (status IN ('reserved','settled','released')),
    settlement_key varchar(128) UNIQUE,
    settled_amount numeric(20,6) CHECK (settled_amount >= 0),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    settled_at timestamptz,
    released_at timestamptz,
    CHECK ((status = 'settled') = (settled_at IS NOT NULL)),
    CHECK ((status = 'released') = (released_at IS NOT NULL)),
    CHECK (settled_amount IS NULL OR settled_amount <= amount)
);
COMMENT ON TABLE public.wallet_reservations IS '逐任务积分预占状态机：支持并发额度锁定、精确结算和幂等释放，不只依赖钱包汇总计数。';
COMMENT ON COLUMN public.wallet_reservations.id IS '积分预占 UUID，后续与任务一一关联。';
COMMENT ON COLUMN public.wallet_reservations.user_id IS '预占积分所属用户。';
COMMENT ON COLUMN public.wallet_reservations.api_key_id IS '平台 Key 发起时的归因 Key；网页会话为空。';
COMMENT ON COLUMN public.wallet_reservations.quote_id IS '采用的报价；兼容直接请求流程可为空。';
COMMENT ON COLUMN public.wallet_reservations.amount IS '预占上限积分，固定六位小数。';
COMMENT ON COLUMN public.wallet_reservations.status IS '状态：reserved、settled 或 released。';
COMMENT ON COLUMN public.wallet_reservations.settlement_key IS '结算/释放唯一业务键，防重复处理。';
COMMENT ON COLUMN public.wallet_reservations.settled_amount IS '最终实际结算积分；明确失败释放时为空。';
COMMENT ON COLUMN public.wallet_reservations.created_at IS '预占创建时间。';
COMMENT ON COLUMN public.wallet_reservations.settled_at IS '结算完成时间。';
COMMENT ON COLUMN public.wallet_reservations.released_at IS '全额释放完成时间。';
CREATE INDEX wallet_reservations_user_status_idx ON public.wallet_reservations(user_id, status, created_at);

CREATE TABLE public.generation_jobs (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES public.users(id) ON DELETE RESTRICT,
    api_key_id uuid REFERENCES public.api_keys(id) ON DELETE RESTRICT,
    quote_id uuid UNIQUE REFERENCES public.quotes(id) ON DELETE RESTRICT,
    reservation_id uuid NOT NULL UNIQUE REFERENCES public.wallet_reservations(id) ON DELETE RESTRICT,
    offering_id uuid NOT NULL REFERENCES public.model_offerings(id) ON DELETE RESTRICT,
    price_version_id uuid NOT NULL REFERENCES public.price_versions(id) ON DELETE RESTRICT,
    capability varchar(32) NOT NULL CHECK (capability IN ('text','image_generation','image_edit','video_generation')),
    status varchar(24) NOT NULL CHECK (status IN ('reserved','submitting','queued','running','succeeded','failed','submit_unknown','expired')),
    idempotency_key varchar(128) NOT NULL,
    request_fingerprint char(64) NOT NULL,
    public_input_summary text,
    validated_parameters jsonb NOT NULL,
    quoted_points numeric(20,6) NOT NULL CHECK (quoted_points >= 0),
    reserved_points numeric(20,6) NOT NULL DEFAULT 0 CHECK (reserved_points >= 0),
    charged_points numeric(20,6) NOT NULL DEFAULT 0 CHECK (charged_points >= 0),
    refunded_points numeric(20,6) NOT NULL DEFAULT 0 CHECK (refunded_points >= 0),
    upstream_task_id varchar(240),
    upstream_request_id varchar(240),
    result_reference text,
    result_expires_at timestamptz,
    error_code varchar(80),
    submitted_at timestamptz,
    completed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(user_id, idempotency_key),
    FOREIGN KEY(api_key_id, user_id) REFERENCES public.api_keys(id, user_id) ON DELETE RESTRICT
);
COMMENT ON TABLE public.generation_jobs IS '单次文本/图片/视频创作任务：固定归属、模型、价格、幂等键及上游任务状态。';
COMMENT ON COLUMN public.generation_jobs.id IS '平台任务 UUID。';
COMMENT ON COLUMN public.generation_jobs.user_id IS '任务所属普通用户。';
COMMENT ON COLUMN public.generation_jobs.api_key_id IS '发起任务的平台 Key；登录会话发起时为空。';
COMMENT ON COLUMN public.generation_jobs.quote_id IS '任务消费的报价；兼容接口无独立报价时可为空。';
COMMENT ON COLUMN public.generation_jobs.reservation_id IS '任务唯一积分预占记录，用于幂等结算或释放。';
COMMENT ON COLUMN public.generation_jobs.offering_id IS '任务采用的模型商品。';
COMMENT ON COLUMN public.generation_jobs.price_version_id IS '任务冻结的价格版本。';
COMMENT ON COLUMN public.generation_jobs.capability IS '任务能力类型。';
COMMENT ON COLUMN public.generation_jobs.status IS '任务规范状态，submit_unknown 禁止盲目重发。';
COMMENT ON COLUMN public.generation_jobs.idempotency_key IS '客户端重试复用的幂等键，用户范围内唯一。';
COMMENT ON COLUMN public.generation_jobs.request_fingerprint IS '规范请求 SHA-256 摘要，用于识别同键异参冲突。';
COMMENT ON COLUMN public.generation_jobs.public_input_summary IS '可向本人安全展示的输入摘要，不含内部 Skill 或完整敏感提示词。';
COMMENT ON COLUMN public.generation_jobs.validated_parameters IS '经模型能力表校验并固定的公开参数。';
COMMENT ON COLUMN public.generation_jobs.quoted_points IS '提交时预计积分。';
COMMENT ON COLUMN public.generation_jobs.reserved_points IS '当前任务尚未结算的预占积分。';
COMMENT ON COLUMN public.generation_jobs.charged_points IS '任务最终实际扣除积分。';
COMMENT ON COLUMN public.generation_jobs.refunded_points IS '任务失败/退款后累计退回积分。';
COMMENT ON COLUMN public.generation_jobs.upstream_task_id IS 'AICost 异步任务 ID，仅服务端使用。';
COMMENT ON COLUMN public.generation_jobs.upstream_request_id IS 'AICost 对账请求 ID。';
COMMENT ON COLUMN public.generation_jobs.result_reference IS '受控的近期结果引用，不作为永久作品存储。';
COMMENT ON COLUMN public.generation_jobs.result_expires_at IS '上游结果预计失效时间。';
COMMENT ON COLUMN public.generation_jobs.error_code IS '对外可映射的脱敏失败代码。';
COMMENT ON COLUMN public.generation_jobs.submitted_at IS '成功或未知提交至上游的时间。';
COMMENT ON COLUMN public.generation_jobs.completed_at IS '任务进入终态的时间。';
COMMENT ON COLUMN public.generation_jobs.created_at IS '任务创建时间。';
COMMENT ON COLUMN public.generation_jobs.updated_at IS '任务最后状态更新时间。';
CREATE INDEX generation_jobs_owner_created_idx ON public.generation_jobs(user_id, created_at DESC);
CREATE INDEX generation_jobs_status_idx ON public.generation_jobs(status, updated_at);
CREATE INDEX generation_jobs_api_key_idx ON public.generation_jobs(api_key_id, created_at DESC) WHERE api_key_id IS NOT NULL;

CREATE TABLE public.upstream_calls (
    id uuid PRIMARY KEY,
    job_id uuid NOT NULL REFERENCES public.generation_jobs(id) ON DELETE RESTRICT,
    sequence_no integer NOT NULL CHECK (sequence_no > 0),
    provider varchar(32) NOT NULL DEFAULT 'aicost',
    credential_scope varchar(120) NOT NULL,
    upstream_model_id varchar(200) NOT NULL,
    upstream_request_id varchar(240),
    upstream_task_id varchar(240),
    status varchar(20) NOT NULL CHECK (status IN ('submitting','accepted','running','succeeded','failed','unknown')),
    request_fingerprint char(64) NOT NULL,
    consume_raw numeric(30,12) NOT NULL DEFAULT 0,
    refund_raw numeric(30,12) NOT NULL DEFAULT 0,
    reconciliation_status varchar(20) NOT NULL DEFAULT 'pending' CHECK (reconciliation_status IN ('pending','matched','mismatch','not_required')),
    submitted_at timestamptz,
    completed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(job_id, sequence_no)
);
COMMENT ON TABLE public.upstream_calls IS '组合任务的逐次 AICost 调用：记录请求/任务 ID、原始高精度成本及未知提交状态。';
COMMENT ON COLUMN public.upstream_calls.id IS '上游调用 UUID。';
COMMENT ON COLUMN public.upstream_calls.job_id IS '所属平台创作任务。';
COMMENT ON COLUMN public.upstream_calls.sequence_no IS '任务内调用顺序。';
COMMENT ON COLUMN public.upstream_calls.provider IS '上游服务商标识，本期默认 aicost。';
COMMENT ON COLUMN public.upstream_calls.credential_scope IS '服务端凭据/分组的受控引用，不存实际商业密钥。';
COMMENT ON COLUMN public.upstream_calls.upstream_model_id IS '本次实际调用上游模型 ID。';
COMMENT ON COLUMN public.upstream_calls.upstream_request_id IS '上游响应头请求 ID；唯一性按 provider 与 credential_scope 解释。';
COMMENT ON COLUMN public.upstream_calls.upstream_task_id IS '图片/视频等异步任务 ID。';
COMMENT ON COLUMN public.upstream_calls.status IS '调用状态；unknown 时禁止盲目重发。';
COMMENT ON COLUMN public.upstream_calls.request_fingerprint IS '脱敏规范请求摘要，用于重试判断。';
COMMENT ON COLUMN public.upstream_calls.consume_raw IS '上游原始消费高精度值，最终用户积分另按价格版本截断六位。';
COMMENT ON COLUMN public.upstream_calls.refund_raw IS '上游原始退款高精度值。';
COMMENT ON COLUMN public.upstream_calls.reconciliation_status IS '上游消费日志对账状态。';
COMMENT ON COLUMN public.upstream_calls.submitted_at IS '提交上游时间。';
COMMENT ON COLUMN public.upstream_calls.completed_at IS '上游调用终态时间。';
COMMENT ON COLUMN public.upstream_calls.created_at IS '调用记录创建时间。';
CREATE UNIQUE INDEX upstream_calls_request_idx ON public.upstream_calls(provider, credential_scope, upstream_request_id) WHERE upstream_request_id IS NOT NULL;
CREATE INDEX upstream_calls_task_idx ON public.upstream_calls(provider, credential_scope, upstream_task_id) WHERE upstream_task_id IS NOT NULL;

CREATE TABLE public.job_skill_snapshots (
    job_id uuid NOT NULL REFERENCES public.generation_jobs(id) ON DELETE RESTRICT,
    sequence_no integer NOT NULL CHECK (sequence_no > 0),
    skill_id uuid NOT NULL REFERENCES public.skills(id) ON DELETE RESTRICT,
    revision_no integer NOT NULL,
    content_sha256 char(64) NOT NULL,
    applied_content text NOT NULL,
    routing_reason text,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY(job_id, sequence_no),
    FOREIGN KEY(skill_id, revision_no) REFERENCES public.skill_revisions(skill_id, revision_no) ON DELETE RESTRICT
);
COMMENT ON TABLE public.job_skill_snapshots IS '任务采用的私有 Skill 不可变快照：保证执行中及历史追溯，不向普通用户返回。';
COMMENT ON COLUMN public.job_skill_snapshots.job_id IS '使用 Skill 的创作任务。';
COMMENT ON COLUMN public.job_skill_snapshots.sequence_no IS '多个 Skill 在本任务中的应用顺序。';
COMMENT ON COLUMN public.job_skill_snapshots.skill_id IS '快照来源 Skill。';
COMMENT ON COLUMN public.job_skill_snapshots.revision_no IS '快照来源修订号。';
COMMENT ON COLUMN public.job_skill_snapshots.content_sha256 IS '任务固定正文摘要。';
COMMENT ON COLUMN public.job_skill_snapshots.applied_content IS '实际应用的私有正文快照，仅受控服务端可读。';
COMMENT ON COLUMN public.job_skill_snapshots.routing_reason IS '自动选择该 Skill 的内部路由依据。';
COMMENT ON COLUMN public.job_skill_snapshots.created_at IS '任务快照固化时间。';

CREATE TABLE public.usage_records (
    id uuid PRIMARY KEY,
    job_id uuid NOT NULL REFERENCES public.generation_jobs(id) ON DELETE RESTRICT,
    upstream_call_id uuid REFERENCES public.upstream_calls(id) ON DELETE RESTRICT,
    sequence_no integer NOT NULL CHECK (sequence_no > 0),
    source varchar(24) NOT NULL CHECK (source IN ('upstream_response','upstream_log','platform_adjustment')),
    upstream_request_id varchar(240),
    upstream_event_id varchar(240),
    usage_dimensions jsonb NOT NULL,
    upstream_consume numeric(20,6) NOT NULL DEFAULT 0,
    upstream_refund numeric(20,6) NOT NULL DEFAULT 0,
    user_charged_points numeric(20,6) NOT NULL DEFAULT 0 CHECK (user_charged_points >= 0),
    reconciliation_status varchar(20) NOT NULL CHECK (reconciliation_status IN ('pending','matched','mismatch','not_required')),
    occurred_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(job_id, sequence_no)
);
COMMENT ON TABLE public.usage_records IS '任务用量及上游成本子记录：支持 token、缓存、按次/张/秒、退款和组合调用对账。';
COMMENT ON COLUMN public.usage_records.id IS '用量记录 UUID。';
COMMENT ON COLUMN public.usage_records.job_id IS '所属创作任务。';
COMMENT ON COLUMN public.usage_records.upstream_call_id IS '对应上游子调用；平台调整记录可为空。';
COMMENT ON COLUMN public.usage_records.sequence_no IS '任务内上游子调用/调整顺序。';
COMMENT ON COLUMN public.usage_records.source IS '用量来源：响应、消费日志或平台调整。';
COMMENT ON COLUMN public.usage_records.upstream_request_id IS 'AICost 对账请求 ID。';
COMMENT ON COLUMN public.usage_records.upstream_event_id IS 'AICost 消费/退款日志事件 ID；用于防止重复导入同一日志事件。';
COMMENT ON COLUMN public.usage_records.usage_dimensions IS '可信计费维度和数量 JSON，不用字符估算 token。';
COMMENT ON COLUMN public.usage_records.upstream_consume IS '上游已结算消费值，单位由价格快照解释。';
COMMENT ON COLUMN public.usage_records.upstream_refund IS '上游退款值。';
COMMENT ON COLUMN public.usage_records.user_charged_points IS '该子记录归因的用户积分；任务钱包总账仍只扣一次。';
COMMENT ON COLUMN public.usage_records.reconciliation_status IS '对账状态：待核对、匹配、差异或无需对账。';
COMMENT ON COLUMN public.usage_records.occurred_at IS '上游事件实际发生时间。';
COMMENT ON COLUMN public.usage_records.created_at IS '本平台记录时间。';
CREATE INDEX usage_records_upstream_request_idx ON public.usage_records(upstream_request_id) WHERE upstream_request_id IS NOT NULL;
CREATE UNIQUE INDEX usage_records_upstream_event_idx ON public.usage_records(source, upstream_event_id) WHERE upstream_event_id IS NOT NULL;

CREATE TABLE public.wallet_ledger (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES public.users(id) ON DELETE RESTRICT,
    entry_type varchar(32) NOT NULL CHECK (entry_type IN ('manual_recharge','recharge_reversal','generation_reserve','generation_charge','generation_release','generation_refund')),
    source_id uuid NOT NULL,
    delta_available numeric(20,6) NOT NULL,
    delta_reserved numeric(20,6) NOT NULL,
    available_after numeric(20,6) NOT NULL CHECK (available_after >= 0),
    reserved_after numeric(20,6) NOT NULL CHECK (reserved_after >= 0),
    description varchar(240),
    occurred_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(entry_type, source_id)
);
COMMENT ON TABLE public.wallet_ledger IS '不可变积分账本：所有充值、预占、结算、释放、退款和冲正均追加记录。';
COMMENT ON COLUMN public.wallet_ledger.id IS '账本流水 UUID。';
COMMENT ON COLUMN public.wallet_ledger.user_id IS '流水所属用户。';
COMMENT ON COLUMN public.wallet_ledger.entry_type IS '业务流水类型。';
COMMENT ON COLUMN public.wallet_ledger.source_id IS '幂等业务来源 UUID；与类型联合唯一防重复入账。';
COMMENT ON COLUMN public.wallet_ledger.delta_available IS '本笔对可用积分的六位小数增减值。';
COMMENT ON COLUMN public.wallet_ledger.delta_reserved IS '本笔对预占积分的六位小数增减值。';
COMMENT ON COLUMN public.wallet_ledger.available_after IS '本笔事务完成后的可用积分快照。';
COMMENT ON COLUMN public.wallet_ledger.reserved_after IS '本笔事务完成后的预占积分快照。';
COMMENT ON COLUMN public.wallet_ledger.description IS '可审计但不含提示词/密钥的业务说明。';
COMMENT ON COLUMN public.wallet_ledger.occurred_at IS '业务发生时间。';
COMMENT ON COLUMN public.wallet_ledger.created_at IS '流水写入数据库时间。';
CREATE INDEX wallet_ledger_user_time_idx ON public.wallet_ledger(user_id, occurred_at DESC);

CREATE TABLE public.recharges (
    id uuid PRIMARY KEY,
    user_id uuid NOT NULL REFERENCES public.users(id) ON DELETE RESTRICT,
    operator_id uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    points numeric(20,6) NOT NULL CHECK (points > 0),
    reference_amount numeric(20,6) NOT NULL CHECK (reference_amount >= 0),
    source varchar(24) NOT NULL DEFAULT 'manual_recharge' CHECK (source = 'manual_recharge'),
    reason varchar(240) NOT NULL,
    external_reference varchar(160),
    idempotency_key varchar(128) NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
COMMENT ON TABLE public.recharges IS '运营人工积分充值单：不是支付实收，不计入下游真实付费或佣金。';
COMMENT ON COLUMN public.recharges.id IS '人工充值单 UUID。';
COMMENT ON COLUMN public.recharges.user_id IS '被充值用户。';
COMMENT ON COLUMN public.recharges.operator_id IS '执行充值的运营管理员。';
COMMENT ON COLUMN public.recharges.points IS '实际增加的积分，固定六位小数。';
COMMENT ON COLUMN public.recharges.reference_amount IS '按暂定汇率展示的非实收参考金额。';
COMMENT ON COLUMN public.recharges.source IS '本期固定 manual_recharge，未来支付来源另建订单。';
COMMENT ON COLUMN public.recharges.reason IS '人工充值原因或备注。';
COMMENT ON COLUMN public.recharges.external_reference IS '可选外部参考号，不代表支付渠道已收款。';
COMMENT ON COLUMN public.recharges.idempotency_key IS '客户端幂等键，防重试重复充值。';
COMMENT ON COLUMN public.recharges.created_at IS '充值入账时间。';

CREATE TABLE public.recharge_reversals (
    id uuid PRIMARY KEY,
    recharge_id uuid NOT NULL UNIQUE REFERENCES public.recharges(id) ON DELETE RESTRICT,
    operator_id uuid NOT NULL REFERENCES public.operators(id) ON DELETE RESTRICT,
    reason varchar(240) NOT NULL,
    recovered_points numeric(20,6) NOT NULL CHECK (recovered_points >= 0),
    unrecovered_points numeric(20,6) NOT NULL CHECK (unrecovered_points >= 0),
    idempotency_key varchar(128) NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
COMMENT ON TABLE public.recharge_reversals IS '人工误充值冲正：原单不改写，仅追加扣回流水，余额不足差额不追扣。';
COMMENT ON COLUMN public.recharge_reversals.id IS '冲正记录 UUID。';
COMMENT ON COLUMN public.recharge_reversals.recharge_id IS '被冲正的人工充值单；唯一约束保证最多成功一次。';
COMMENT ON COLUMN public.recharge_reversals.operator_id IS '执行冲正的运营管理员。';
COMMENT ON COLUMN public.recharge_reversals.reason IS '冲正原因，必填并留审计。';
COMMENT ON COLUMN public.recharge_reversals.recovered_points IS '从用户现有可用余额实际扣回积分。';
COMMENT ON COLUMN public.recharge_reversals.unrecovered_points IS '因余额不足未追回积分，仅审计且以后不追扣。';
COMMENT ON COLUMN public.recharge_reversals.idempotency_key IS '冲正请求幂等键。';
COMMENT ON COLUMN public.recharge_reversals.created_at IS '冲正执行时间。';
ALTER TABLE public.recharge_reversals ADD CONSTRAINT recharge_reversal_total_ck CHECK (recovered_points + unrecovered_points >= 0);

CREATE TABLE public.audit_events (
    id uuid PRIMARY KEY,
    actor_type varchar(16) NOT NULL CHECK (actor_type IN ('operator','user','system')),
    actor_id uuid,
    action varchar(120) NOT NULL,
    resource_type varchar(80) NOT NULL,
    resource_id uuid,
    request_id varchar(120),
    outcome varchar(16) NOT NULL CHECK (outcome IN ('succeeded','failed','denied')),
    metadata jsonb NOT NULL DEFAULT '{}'::jsonb,
    occurred_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
COMMENT ON TABLE public.audit_events IS '安全与运营审计事件：记录敏感操作结果，不记录密码、密钥、完整提示词或素材。';
COMMENT ON COLUMN public.audit_events.id IS '审计事件 UUID。';
COMMENT ON COLUMN public.audit_events.actor_type IS '操作者类型：运营、用户或系统。';
COMMENT ON COLUMN public.audit_events.actor_id IS '操作者 UUID；系统事件可为空。';
COMMENT ON COLUMN public.audit_events.action IS '稳定的操作动作代码。';
COMMENT ON COLUMN public.audit_events.resource_type IS '受影响资源类型。';
COMMENT ON COLUMN public.audit_events.resource_id IS '受影响资源 UUID，可为空。';
COMMENT ON COLUMN public.audit_events.request_id IS '关联 HTTP/上游请求 ID，用于排障。';
COMMENT ON COLUMN public.audit_events.outcome IS '操作结果：成功、失败或拒绝。';
COMMENT ON COLUMN public.audit_events.metadata IS '脱敏结构化审计元数据，禁止存敏感正文。';
COMMENT ON COLUMN public.audit_events.occurred_at IS '审计事件发生时间。';
CREATE INDEX audit_events_resource_idx ON public.audit_events(resource_type, resource_id, occurred_at DESC);
CREATE INDEX audit_events_actor_idx ON public.audit_events(actor_type, actor_id, occurred_at DESC);

INSERT INTO public.schema_migrations(version, name, checksum)
VALUES (1, 'initial_schema', '8536402b1f1329101484014f98d2b0a043a9a35dcc9592e524b2d3afd0dbba3b');
