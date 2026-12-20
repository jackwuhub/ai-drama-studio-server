2026-12-20 平台 ID 迁移 60 按确认已执行：共享库 121 条全部符合映射，遗留 ID 0；256 条任务/上游调用完整，配置引用错误 0，上架数及报价数未变。本地 API 自动重载并就绪；带模拟上游的真实 handler 集成通过。未部署公网、未调用付费上游。迁移前私有逻辑备份已读验。

2026-12-20 原生用户登录不再有服务端绝对期限或闲置期限；短期 access token 继续后台刷新，退出、改密、停用与重放撤销不变。旧有效会话在刷新时升级，网页/运营/Key 不变。隔离 PostgreSQL 集成和 Go 竞态回归通过（跳过既有失败项），未部署或改共享库。

2026-12-20 已上架模型保存时同事务创建生效合同（同售价、不同执行版本），未上架仍存草稿；四种已配置的原生文本协议准确对外展示，不查测试状态。隔离 PostgreSQL 及前后端定向回归通过；未部署、未改共享库或执行付费测试。

2026-12-20 平台 ID 迁移预检：共享库版本 59，121 条待切换，绑定/现有 ID/配置目标三类冲突均 0，256 条任务和上游调用。只读未迁移。能力抽屉显示双 ID 及渠道，主渠道内部录入也使用映射；相关 Go 及前端通过，全量 Go 当时受并行 jobs/close.go 的架构检查影响。

2026-12-20 标准模型网关支持可选顶层 `skill`／multipart 文本字段；不变更登录、计费或响应协议，旧包装接口保留，纯超分拒绝。Go 竞态回归通过（排除已有 SQL 分层和浏览器会话断言），未部署、改库或真实上游验证。

2026-12-20 域名分工：用户/运营各走独立子域根路径，旧运营页面路径不兼容、返回 404；公网模型网关仅由 API 子域代理，教程区分 HTTPS API 和官网。前端全量、类型、生产构建、发布脚本回归通过；未部署，三个项目子域证书仍不匹配。

2026-12-20 模型 ID 标准化进行中：迁移 60 在含旧激活合同、价目、已保存模板和探针引用的隔离夹具通过；真实 Go handler 验证旧 ID 不可查询、新 ID 可鉴权派发并按旧价查单，前端类型及回归通过。未执行共享库迁移或部署；需核对共享绑定冲突及真实历史任务切换。

2026-12-20 用户端 API 使用文档已合并到单模型详情，按生效协议给出 Base URL、认证、可复制 cURL 和异步取件路径。仅页面改动，未部署、未改库或调用生成。

2026-12-20 运营任务增加「结束任务」确认与审计，终态保留上游证据，不补扣不重发。共享库中已确认的 11 条历史卡单全部关单，核对活跃数零和原账单证据不变。相关 Go 竞态与前端 227 项、类型/构建通过；无迁移或线上应用部署。

2026-12-20 按确认仅移除 API Key 浏览器测试台及其入口、构建和专用测试；保留 API Key 管理、正式网关和运营模型诊断。前端 217 项回归、类型检查和生产构建通过，未部署。

2026-12-20 用户模型教程打开或刷新详情时重新读取当前上架合同的公开投影，展示协议实际参数、默认值、素材限制及组合规则。未部署、未改数据或正式网关。

2026-12-20 Haiku 四协议八组合直连：Chat/Messages 两种模式通过，Responses/Gemini 两种模式均遭当前 AICost 渠道拒绝。运营测试明确提示协议转换未实现；另过滤 Responses 已验证的非内容元数据。相关 Go race 回归通过（排除两项既有会话用例）；本地开发 API 自动重载，未部署、未改模型配置或共享库。

2026-12-20 模型管理：未上架空闲草稿支持物理移除，历史引用拒绝；添加不显示价格，主按钮及铃铛配色调整。运营诊断可选正式 Skill，带 Skill 只回显状态，不输出可能含私有内容的结果。共享库已按确认迁移 59，只读确认非草稿无可删除项；未删业务记录、未部署。Go（排除已知浏览器会话）、前端类型和回归通过。

2026-12-20 更新提醒收入口：模型表右上角用铃铛及未读数量，限高弹窗显示来源和可展开明细，关闭弹窗不清除；未改同步、数据库或部署。前端类型和回归通过。

2026-12-20 运营测试弹窗移除定价、上架和手动查原测试状态；保留自动进度，结果结束或等待停止可「再次测试」回表单，不自动发单。前端类型及回归通过，未部署、未改库。

2026-12-20 模型能力抽屉：普通、独立渠道及未上架型号可只读查看生效合同公开投影、已保存配置、AICost 建议，以及参数、素材和联动限制。隔离联合验收、Go（排除既有会话）、前端类型与回归通过。未部署、未改数据库。

2026-12-20 运营模型配置流程：「未上架」以服务端正式配置版本为准；仅选型、预填或已有价目但无配置版本的型号留在「添加模型」，不删记录。确认保存才进入「未上架」。隔离 SQL/HTTP、Go（排除既有浏览器用例）、前端类型与回归通过；未部署、未改数据库。

2026-12-20 运营模型页改版：主列表只显示已上架；普通「添加模型」按钮移至表格右侧，渠道弹窗以限高小表显示待确认、草稿及未上架型号；既有型号进入配置不重建。移除手动新建入口和后台路由，保留历史记录。文本连通性测试支持原生流式/非流式，默认流式。未部署或改数据库。

2026-12-20 共享 RDS `manju` 经用户确认由 39 升至 58；迁移前私有逻辑备份已完整解读，迁移后核对最高版本 58、API `/readyz` 正常、上架模型和生成任务计数不变。未部署、未重启；未代用户创建模型。

2026-12-20 平台模型改造离线验收完成：迁移 58 要求新型号保存配置后上架，旧合同不变。联合验收覆盖目录选型、两表物理移除、手工添加、配置、真实平台 Key 鉴权/媒体派发/查单、历史价格结算；上游为模拟。Go 全量（排除已知浏览器会话用例）、前端类型和 220 项通过。

2026-12-20 目录可停用：`APP_DISABLE_MODEL_IMPORTS=1` 同时阻断依赖原目录的旧审核/试点入口、未绑定配置编辑与测试回退，保留已绑定模型和现有任务路径。回归覆盖未绑定旧模板不查询目录；全量 Go（排除既有会话）通过，未部署、未动共享库。

2026-12-20 手工录入与渠道隔离：AICost 手工支持文本、OpenAI 文生图/图生图、视频生成；媒体必填已核实美元单价，图片按次、视频按次或秒，结算仍核对原账单。重复声明复用证据，独立渠道计费分组隔离。相关 Go 全量（排除既有浏览器会话）及前端 220 项通过；未联调真实付费或部署、未改共享库。

2026-12-20 配置测试：已保存和未保存配置按绑定渠道执行。Chat/Responses 文本诊断已用原生内联图片并复用校验，含图诊断不写旧文本证据。未保存配置只生成回执。Go 定向竞态通过；未部署或真实付费。

2026-12-20 配置读写：已有平台模型的分类与配置读写不再查询原始目录；主渠道和独立渠道均通过所选快照的建议接口预填，已保存时不覆盖。仅目录、尚无平台记录的旧入口仍使用兼容查询。Go 定向及前端 219 项通过，未部署、未改共享库。

2026-12-20 运营异步恢复：配置驱动诊断回执的表单 ID 与实际媒体执行模式按明确映射验证；修复统一视频/图片测试在重启时被错误跳过。已知任务按原渠道最多恢复一次有界 GET，未知或不匹配的回执不重发、不补写证据；Go 定向竞态通过，未联调真实上游。

2026-12-20 运行时解耦：46–48 消除直接激活读目录、固化并回填可验证价目来源。历史审核的目录、报价、生成与探针仅在渠道/快照 ID/上游 ID 三者完全一致时使用钉住价目，否则保留旧快照回退。旧审核写入、历史外键、创建新价目仍依赖快照。隔离库 1–49、全量 Go（排除既有浏览器会话）通过；未部署、未改共享库。

2026-12-20 媒体发布：同价媒体修订、已有规格与时长联动、视频本地文件槽与图片编辑单图槽已接入；超分可发布已适配帧率的子集，保留其定价、固定分辨率与旧默认。全量 Go（排除既有浏览器会话）、前端类型与 220 项测试通过。普通视频帧率能力未开放；未部署、未改共享库。

2026-12-20 文本发布：冻结原生协议、统一输出 Token 上限及 Chat/Responses 的内联图片槽（单图 ≤512 KiB，总文本 JSON ≤1 MiB）；运营预检、目录和执行按冻结配置。迁移 44 支持同价下架重发并保留旧合同。Go 定向、前端类型与 219 项测试通过。文本图片未做真实上游/运营测试台联动；旧快照解耦待做。未部署、未改共享库。

2026-12-20 存储边界：迁移 41 增加无业务外键的导入建议；42 将渠道写入既有模型主表；43 将现有追加能力版本绑定到平台主键，渠道表单用上游 ID 获取建议、按平台 ID 保存。隔离 PGlite 已验证 1–43、跨渠道不串配置、删除建议表不影响能力版本。新增渠道 ID 不再被公开目录误判为历史别名。旧历史快照外键仍保留。未部署、未改共享库。

2026-12-20 第二段：添加模型弹窗新增手动文本入口，指定渠道、上游 ID、协议、计费分组和加价；无需拉分销目录，但须通过所选凭据的模型可见性校验，只支持按核对实际账单计费。手动来源不进入目录刷新、目录变化和基础模板快照查询；未改 RDS、无真实请求验证。图片/视频手动接入、能力发布同源与未保存配置测试待做。

2026-12-20 多渠道改造第一段：`APP_UPSTREAM_CHANNELS_FILE` 可配置多个 AICost 连接；运营按连接添加目录候选，新增连接使用独立平台 ID，旧 ID 保留。迁移 40 在离线 PostgreSQL 兼容实例验证解除测试硬门槛，未应用共享 RDS；已知测试任务本次进程继续 GET，重启后只保留回执。手动添加、完整能力发布和非 AICost 实际接入待做，未部署。

2026-12-19 已移除 HTTP 登录限制，前端 `r-cc2098b8ab064d34bef51bf76d0cba2a`、后端 `r-b52b11497eda49e08fefd25e8bda0bfc`。Nginx 不再拦截带凭据的 HTTP 请求，前端降级为无 Web Locks 串行操作并使用 HTTP 兼容的 UUID 生成，后端允许 HTTP cookie。用户端和运营端可在 HTTP 下正常登录使用。官网未改动。

2026-12-19 项目经理确认暂无公网域名，临时素材域名留配置示例、默认禁用，后续补齐后再做真实AICost取图验收。模型自动关联解析已实现，但逐模型完整模板填库/发布尚未完成，不能声称已有全部生效配置。

2026-12-19 输入临时托管：tempassets 私有目录+签名 HTTPS GET/HEAD/Range、配额、持久任务关联、终态宽限与硬TTL清理；generation按冻结media_input_transport=url转换本地图片/视频/音频，运营售价表单可选。不新增DDL。默认24h/15min，需APP_TEMP_ASSET_DIR/ORIGIN/SECRET和公网代理；尚未部署/真实取图。统一模板发布与客户端同源能力闭环仍待开发。

2026-12-19 共享 RDS `manju` 已从 34 迁至 37，使用 app.env。迁移前生成并完整读取本地私有逻辑备份；迁移后核对 1–37 校验和、执行证据表及上架门槛触发器。按要求未部署应用。

2026-12-19 已通过/tmp独立检出的SSH推送改造前基线535e3b0至GitHub main，原工作区.git只读未更新。能力模板第一阶段：新增modeltemplate包、运营编辑/预览/版本保存API及页面；迁移33已应用，真实运营登录保存尚未验收。草稿不影响已上架合同，无客户端发布或真实生成联动。详见doc/模型能力模板改造.md。

2026-12-19 运营连通性测试只按已保存能力验证填写值、上传素材及上游接口，不选售价；迁移 37 记录独立执行证据，上架单独核对售价及匹配的执行证据，纯价格变化不要求重测。公开客户端接口未改；未部署或付费验收，URL 素材测试需公网 HTTPS 托管。

2026-12-19 客户端能力模板：必须API公开返回当前身份可用的已上架模型参数/素材限制，客户端据此动态生成选项与本地图片/视频/音频上传。视频含参考图/首尾帧。与服务端校验共享模板版本；内部渠道/成本/Skill正文不公开。完整统一能力契约仍待实现。

2026-12-19 项目经理确认取消Skill ZIP上传，不列为缺口或待办。沿用已实现的stage+option_ids、在线编辑及单份Markdown上传维护。

2026-12-19 当前核对：Skill主流程为stage+option_ids确定性加载，文字及媒体均接入；分镜仍有combat关键词补充。运营已含元数据/阶段及manual编辑，旧自动识别建议已过时。当前进度见doc/当前开发进度与Skill口径-2026-12-19.md；本轮Go全量剩1项视频合同失败，网页190项189通过1项媒体秒数失败，Node26。无本轮数据库/部署/付费验收。

2026-12-19 自动关联：ImportAICostSnapshot 接入逐模型协议解析，运营snapshot增加request_association及完整request-associations接口；模板内嵌JSON，规则版本2026-12-19.1，描述只提取审核线索。不自动改已上架合同；无迁移/真实同步/付费生成。说明见doc/AICost自动关联解析程序.md；全量尚有3项视频合同/媒体观察测试失败。

2026-12-19 生成任务进度：对账 Worker 启动立即扫描、5秒调度、6并发、批48/等待48，同进程排队与刷新去重，输出启动停止日志和实际active；用户任务列表/详情5秒只读刷新、真实百分比或不定阶段等待条。AICost视频文档提供progress，图片不保证；迁移31保存可空进度，未迁移兼容。未执行迁移/付费生成/部署，多节点无集群租约。

2026-12-19 媒体读取窗口：平台新观测结果的读取截止时间暂设为 3 天，最后 1 天提醒；仅平台策略，不保证 AICost 保留。服务端不落盘、不缓存媒体；刷新仅查状态/引用，客户端主动下载时媒体字节才短暂经过内存。既有任务截止时间不回填。定向 Go 测试通过；未执行迁移/付费生成/部署，需观察三天可用性。

2026-12-19 运营错误日志：新增进程内 100 条环形缓冲，仅捕获 ERROR 级 slog，消息和安全上下文限长脱敏；新增运营专用 `/api/v1/admin/server-error-logs` 游标分页及后台页签。重启清空，未部署未执行共享库迁移。

2026-12-19 模型网关：当前只接 AiCost，标准 API Key 调用与 Wails/Skill/会话解耦。按冻结模型合同开放 OpenAI Chat、Responses、Claude Messages、Gemini 与已适配媒体，目录下发协议、流式、异步及素材限制，运营可为无可靠参考价的已知文本合同按实际账单加价。不代传 OSS，不开放超分未核实时长、MJ 多结果/动作；未部署或付费联调。对接见 `doc/模型网关API.md`。

2026-12-19 Skill：运营分类条目支持查看关联手册、上传单份 Markdown 与可选样图、软删除上传项（不删内置和历史）。需迁移 22；上传项沿用 Wails 目录及 option_ids，不公开正文。保留分类建议、调用和识别记录。未部署；ZIP 上传已取消，沿用在线编辑及单份 Markdown 上传。对接详见 `doc/Skill查询与调用API.md`。

本轮变更：运营库存六位激活码及 Excel 导出（迁移 19、独立 `APP_ACTIVATION_CODE_SECRET`，未部署）、新 Key `sk-` 兼容旧 Key、双网页自动会话（30 天滚动空闲、Wails 原流程不变）、前端数字尾零裁剪。图片可直接按文生图/图生图测试，Gemini 两个预览型号适配通用生成请求。Go 全量/race/vet 与前端 85 项测试/类型/构建通过；无共享数据库写入、真实付费上游或 Wails 实机联调。

2026-12-16 后续离线补强：文本 SSE 传输拒绝重复/冲突 usage 帧，防止尾包覆盖；定向和全量 Go test、race、vet 通过。此项不证明上游用量最终性，仍缺可信报价 writer、逐型号计费证据与共享库备份/权限隔离，故报价和新生成入口保持关闭。

2026-12-16 模拟进展：运营只读候选工具基于 AICost 目录与显式令牌分组，离线计算固定价/秒价和 token 倍率的假设用量；真实只读 GET 可见 112、目录 123、交集 107。当前未配置显式分组，未对真实型号输出分组价格；模拟不证明币种、积分换算、费用最终性和最大用量，仍不开放报价或新生成入口。全量 Go test、race、vet 通过，未调用付费生成或执行共享库 DDL。

# 当前项目状态（2026-12-15）

阶段：基础设施与首批业务模块。应用代码位于 `project/`；Gin API 已接 pgx 和 `/readyz`。已在 `manju` 数据库执行两版迁移，建立 31 张带表/字段备注的首版业务表并清除确认无关的旧表。本轮 S01 身份/会话、双网页账户页面和 S02/S03/S04/S05/S06/S11 的局部后端逻辑已写并通过本地单测；创作调用、实际账务结算、真实 AICost、全量页面/Worker 仍未完成。2026-12-16 服务端续做补齐 typed-nil 预占事务拒绝及模型专用视频 Skill 拼装总长上限；全量 Go test、race、vet 通过，但不代表真实计费/共享 RDS 验收。共享库版本 3–6 未迁移，报价与生成入口仍关闭，需逐型号最终用量及受信报价写者、备份恢复/权限隔离证据后再审议开放；本轮未执行付费请求或共享库 DDL。Docker 已移除，使用私有配置与 `make deploy`；静态原型待恢复，生产部署未验证。

前端结构已整理为用户端与运营端双入口、按功能懒加载页面；API、workspace 状态、layout、共享组件、modules、shared/utils/styles 分层，Element Plus 组件与主题 CSS 按需导入。Node 24 下前端测试 34/34、类型检查与构建通过；主 JS 约 115 KB（gzip 43 KB），页面样式按功能分包。浏览器联调仍未验收。

已定：两个浏览器后台（运营、用户）及 Wails 客户端；用户账户密码登录；运营管理 Skill、用户、上架模型、积分售价、人工充值和上下游关系，并生成 Wails 激活码；用户管理余额、分享码、受邀关系、激活记录、任务及近期下载。A 创建分享码，B 仅首次注册时可绑定 A，关系不可改绑；本期不计算/发放分佣，也不向上游填充积分。支付渠道充值不在本期；下游实际支付充值积分查询待支付功能接入后才有数据，本期不可把人工积分充值或创作消费冒充实付。邀请码数量暂不限；人工充值指定用户与积分数，暂按人民币 1 元=1 积分。单次创作，不做跨步骤断点恢复和永久作品库。文字 AICost SSE 实时呈现，尽量保持上游事件/内容格式；服务端仍负责鉴权、Skill、计费和错误边界。模型先配置、实测通过后才上架。

待确认/验证：AICost 每模型计费公式/货币换算和平台加价形式、价格同步可信度与缺失处理；文本售价单位。激活码月/年历法边界；运营批量生成/撤销及用户网页兑换待设计。支付渠道及退款后续接入。本期下游实付无数据。受控数据库维护改密、部署环境、原型文件恢复、AICost 测试令牌及首批模型待提供。GitHub 远端已指定 `jackwuhub/ai-drama-studio-server`，`main` 分支。AICost 各型号参数、usage 尾包/消费日志、图片规格/交付、视频进度/下载须实测。

来源：旧 Wails `/Users/jackwu/Code/ai-drama-studio` 的 `engineapi-relay.go`、`internal/llm/llm.go`、`engine/skills/`、`engineapi-art.go`、`engineapi-stage.go`；当前文档见 `doc/`。旧根目录 `DEVELOPMENT.md` 是早期草案，以本轮审核后的五份 `doc/` 为准。

API Key 新需求：用户创建平台 Key 供客户端调用，给每把 Key 设别名、已上架模型白名单、累计积分消费上限及可使用期限；可暂停、恢复、删除/停用，在用户后台看创建/到期时间、累计消费、限额、本月消费、状态与逐模型用量。每用户最多 10 把有效 Key，共用用户钱包且只扣一次；Key 限额和会员有效期/钱包余额分别限制，不允许通过并发预占突破限额。仅获准创作、可用模型目录及本人任务读取；限流和轮换待选型。

实施顺序更新：身份 ID、角色、用户账户密码与会话权限从首版开发；不接入邮件/验证码。平台 API Key 已改为本期交付，包含用户页面、鉴权、按 Key 用量和模型目录查询；具体开发先后仍可按依赖排期，但本期验收包含 Key。生产环境禁用开发身份注入，正式用户账户密码登录必须完成验收后才上线。

新确认：邀请码仅新账号首次注册使用，已注册账号不能补绑；人工充值无需复核，直接事务写入充值和积分记录并标记人工充值；运营后台由受控流程创建账号，使用密码登录并支持修改密码。用户改为账户密码登录，平台 API Key 本期交付。

当前约定：Skill 无匹配时直接用原始描述继续创作；首位运营管理员部署初始化，后续账号由管理员在后台创建。误充值保留原记录并追加负向流水；注册绑定的上游永久不可改绑。早先拟定的佣金比例、向下取整、充值时额外发放及对应佣金冲正均已撤回本期范围，当前不应执行。

误充冲正时被充值账户仅扣现有可用积分至 0；未追回差额记入冲正记录，后续不再追扣。因不产生佣金，本期无上游佣金冲正。

已确认：本期用户平台 Key 可选永久或指定到期，创建时配置逐 Key 累计积分上限；AICost 明确失败且无可交付结果时全额释放积分预占；运营后台不提供忘记密码、找回或管理员代重置，负责人通过受控数据库维护更新密码校验值。文字部分输出或提交状态未知的结算待模型联调。

新确认（2026-12-14）：两个网页后台按当前文档作为功能基准；Wails 仅做少量接入改造。创作接口尽量保持 AICost 原有请求、SSE、响应及错误数据结构，服务端作为受控转发层，不随意改写上游业务数据；鉴权、模型/Skill 编排、积分预占与结算、任务归属及必要安全校验仍由服务端负责，具体不能原样透传的边界待契约设计。数据库已购阿里云 PostgreSQL；技术选型由 AI 决定，应用部署环境待定。

新确认（覆盖先前虚拟邮箱和邮件服务方案）：普通用户自行在用户网页端注册，可在首次注册时填写邀请码；之后 Wails 与用户后台共用该账户密码及用户身份。Wails 只登录，不提供注册入口；不再设计用户邮箱验证码、邮件发送和虚拟邮箱免验证登录。用户自建账户密码，支持注册、登录、自助改密；不做依赖邮件的找回方案。用户将账户规则授权 AI 调整：建议账号 3–32 位 ASCII 英文字母、数字、下划线（大小写不敏感且唯一）；密码 12–128 个 Unicode 字符，允许字母、数字、空格及常用符号，不强制字符组合，不去除首尾空格，拒绝控制字符及过大输入；注册与改密服务端校验，强哈希、限速、参数化 SQL 与输出编码防护。该规则是方案建议，尚无实现；测试不可硬编码通用密码或绕过认证。

最新范围：用户平台 API Key 恢复为本期交付；Key 可查询本平台已上架且对该用户可用的模型及公开规格/售价，具体兼容 DeepSeek 的目录路径和字段待契约审核。此前原型曾按文本输入/输出 token、图片每张、视频每规格建议定价；文本在调用完成后依据上游可信用量结算是目标，上游是否返回 prompt/completion token、流式尾包须逐模型验证，缺失/断流不靠字符估算直接扣费。**逐型号 AICost 计费维度现以文末“最新模型与定价原则”为准，不能把该原型口径当通用规则。**

最新邀请范围：本期只做邀请码和永久上下游绑定，不计算佣金、不设比例、不发放或补入上游积分，也不生成佣金流水。下游实际支付充值积分的统计口径保留为后续支付功能接入时使用；本期无支付功能和真实支付记录，不伪造该指标，人工充值及创作消费均不计入。

最新激活需求：本期运营网页生成 Wails 激活码，期限可选 1 天/7 天/1 个月/1 年；Wails 在用户已登录身份下提交激活码；激活码与兑换用户关联，累计有效期，用户网页查看已绑定激活码及激活记录，运营网页查看每码是否使用及使用者，用户接口可查询激活状态。未激活或会员有效期已过的用户不得调用文本、图片、视频等模型能力；服务端按用户身份和自身时间校验，登录会话与平台 API Key 均不能绕过，积分余额也不替代有效期。登录、兑换、查询状态仍可用；会员到期后允许按原有用户归属权限继续查询到期前已提交任务并在上游结果仍有效时下载，不允许新建模型调用；Wails 本地功能不纳入本项目限制。一次性兑换、防重复使用、码安全存储及累计有效期算法待方案审核；未编码。

激活续期规则已确认：已有有效会员兑换新码时，新码先与用户绑定并排队，不立即消耗；前一码有效期结束后新码才开始生效。无有效会员（首次或过期）时，新码从服务端成功兑换时刻开始。多个排队码按成功兑换顺序依次生效，不重叠、不丢时长；显示每码的兑换时间、实际生效时间与截止时间。月/年具体长度及日历边界尚待定义。

计费精度新确认：用户积分余额、报价/预占、模型售价和结算流水统一支持小数点后 6 位，不再用整积分；超出六位的小数按“截断”理解，即向零舍弃多余位，不做四舍五入，也不向正/负无穷取整。账务需使用定点数/整数微积分而非二进制浮点，单笔原始计算金额小于 0.000001 积分向零截断为 0，清零且不跨调用累积；零费用调用仍留用量/审计记录。外部输入超六位建议拒绝，计算结果在入账边界截断一次，避免逐步骤截断。Wails 侧只需调用用户激活状态/可用时间查询与激活码兑换接口；不改动或控制其本地项目、剪辑、导出行为。服务端仍须对模型调用实施激活资格校验。

运营端原型修改（2026-12-14）：运营创建账号不分角色，当前统一管理员；“我的”中只能修改自身用户名和密码。用户详情显示剩余有效 API Key 与已使用激活码张数，可跳转本人激活记录；运营可在用户详情直接生成新激活码并绑定该用户（沿用顺延规则）。人工充值仅从用户详情发起，弹窗输入用户名；服务端拟复用批量充值接口传单条，充值记录支持用户名/时间/金额/来源筛选并显示金额。用户自行充值来源仅预留空筛选，本期无支付渠道，人工充值人民币金额若无凭据不得冒充真实付款。邀请关系折叠树按一级用户名/时间筛选。运营模型页拟通过服务端读取 AICost 模型目录与上游价格，测试连通后才允许上架，第三方价格与平台售价分离。Skill 页面为 Markdown 编辑及草稿/直接发布/编辑/下架/删除，摄影/仙侠/滤镜分类；不显示版本管理（后台需保留任务使用快照及审计，已发布内容删除语义待设计）。运营不设独立 Key 用量页，仅用户详情显示剩余有效 Key 数；任务页筛时间/用户名/状态/文本图片视频，显示模型名与用户消耗积分，不在界面展示上游成本/调用来源。上述为产品 UI 与接口需求，运营 HTML 仍是静态原型，未接真实上游。

用户端原型修改（2026-12-14）：积分页改“积分消耗记录”，顶部可用积分/总充值积分/总消耗积分；任务消耗表仅列时间、文本 token/图片/视频分类、模型、任务、消耗与退还积分，不列逐行余额。分享关系只列下游账号及绑定时间。API Key 创建需别名、允许模型白名单、累计积分上限及到期时间；列表含创建/到期、累计消费/限额、本月消费和状态，可暂停恢复与删除停用，详情显示逐模型用量/积分。生成任务页仅图片和视频，显示完成进度并可保存仍有效结果；用户账户编辑可改密。Key 限额与可选模型覆盖先前“无单 Key 消费限额”，本期恢复限额功能；具体限额是否必填、暂停是否计入 10 把及删除的保留语义待实现设计。

最新界面调整：运营邀请关系只展示一层上游与直属下游，每个下游仅一个注册时绑定的上游；折叠表不递归展示孙级。用户 Key 页面保留创建设置与精简列表，点击详情改右侧抽屉，显示该 Key 基本信息/额度/剩余额度、逐模型使用与本人任务摘要及消耗积分；不在主页面堆多层筛选和明细，抽屉不得泄漏私有 Skill/内部提示词或他人任务。原型仅模拟，服务端仍保留既定 Key 限额与账本归因能力。

最新模型与定价原则：用户要求“尽量按 AICost 原有计费维度和各模型参数/能力接入，抓取目录及配置入本平台，加价后对外发布，可在安全边界内拼装新功能”。这覆盖此前所有图片一律每张、视频一律按固定规格、文本只按两档 token 的简单口径：实际逐模型计费可含 token/cache/固定按次/按秒/阶梯表达式/组价覆盖，参数因模型而异；新编排的多次上游调用都须计入报价与账本。官方目录只是参考，不代表最终实扣/完整参数/可用性。服务端仅运营可访问上游目录与原始价格，保留来源和快照；具体加价算法、汇率、复杂模型是否允许自动上线待方案审核和真实测试。无令牌未做付费联调，不宣称已完成模型配置。

本轮开发记录（2026-12-15）：用户授权按完整计划自主开发、循环测试；允许本地启动和连接现有 RDS，但不推送 GitHub，暂无 ECS。已写 S01 身份/会话、首次管理员交互 CLI、账户网页；S02 Key、S03 邀请、S04 人工积分与冲正、S05 模型目录门槛、S06 Skill 修订/匹配、S11 激活码为局部服务，部分已接 HTTP 和页面；Go 全量测试/vet 与网页测试/build 通过，真实 RDS 5432 从本机 TCP 超时，API 启动因数据库连接失败即退出且无残留进程。创作、真实上游、结算、Worker 与完整管理页面未完成。当前安全默认：Key 限额必填且大于零，暂停 Key 计入 10 把；激活月年采用 UTC 月末夹取，待产品复核；模型目录未有审核发布仓储，公共目录空且不可创建 Key。`APP_AUTH_SECRET` 必须单独配置高熵值。未向真实 RDS 写入业务数据或推送。

续开发记录（2026-12-15）：用户提供 AICost API 令牌，已存入 Git 忽略且权限 0600 的 `project/config/app.env`，绝不写入源码/日志/聊天回显；只读 GET 两目录已连接成功（可见 110、价格目录 119、交集 103），未请求付费创作。新增受限目录客户端、真实数据形态导入、私有快照仓储和运营同步路由，因 RDS TCP 超时未存库。运营用户列表/详情、充值记录与用户名二次确认的详情充值、Skill Markdown CRUD 已接页面/路由；去掉旧无用户名验证的充值入口。本人消费汇总和钱包预占/可信结算/明确失败释放状态机已写，尚未接模型调用。Go race/vet 和网页测试/build 通过；模型仍无已发布审核记录，公开目录空。真实性及完整性以测试验收日志为准，不推送、不部署。

安全与任务进展（2026-12-15）：新增运营激活生成/绑定的同键幂等事务，重复提交不再加时；一次性码不存可重放明文，结果未知须查记录。人工充值在钱包事务内锁用户并二次核对用户名；前端敏感请求在结果未知时保留同参数尝试键。新增用户媒体任务、运营任务的只读安全投影和页面，暂不开放结果下载或上游 URL 代理。平台积分报价纯函数与 SSE 内部传输测试通过，但模型数据库审核字段尚未齐备，公开模型目录为空，`/quotes` 故意拒绝，未有真实生成接口。Go race/vet 与网页 14 项测试/build 通过；真实 RDS 仍未联调。历史前两段为阶段记录，以本段与验收日志为准。

模型审核设计进展（2026-12-15）：追加第 3 版审核迁移文件（**尚未执行**），默认撤下旧无证据 published，增加只追加审核记录、审查时间/证据及 DB 发布门禁。公开模型只读查询和平台 Key 白名单现共同要求最新 approved 审查+当前目录/能力/真实测试/价格匹配；没有迁移或证据时 fail closed。内部文本生成纯状态机和逐型媒体参数/URL 静态安全校验已测，不等于开放生成或下载。集成测试被限制仅在本机 `ai_drama_test_` 可丢弃 PostgreSQL 上运行；未有本地测试库，数据库 SQL 尚未实测，不能执行生产迁移。全部 Go race/vet 通过，未改 RDS、未推送。

环境选择更新（2026-12-15）：项目经理明确**不安装/使用本地 PostgreSQL**，允许直接用阿里云 RDS 的正式/测试共用环境。曾启动 Homebrew 安装尝试，在接到指示后立即取消并核查：PostgreSQL 未安装、无数据库目录/服务/进程残留；Homebrew 自身 stash 属其已有状态，未清除用户数据。现有 RDS 5432 连续 TCP timeout，当前没有可执行的 SQL 写入路径；只做网络只读检测和离线代码测试。第 3 版审核迁移需先确认共用库内受影响 published 数据及备份，再执行，不能以本地测试库守卫变量指向正式库绕过防误写。模型审核迁移已追加写入锁和更严格证据匹配，仍未在 PostgreSQL 实测。

RDS 只读复核（2026-12-15）：本机到共享阿里云 RDS 的 TCP 恢复，用只读限时 pgx 会话确认 `manju` 迁移版本最高 2、public 表 31、published 模型 0，users/operators/jobs/quotes 均 0；没有执行迁移或业务写入。第 4 版报价用量证据迁移已写文件但仍未执行，其布尔标志、参数指纹和用量由 writer 提供，当前缺可信 writer 复算和 DB 最小权限，因此新生成 `ReserveTx` 继续 fail closed。运营审核页面/只读预检已接，Go/网页测试通过。此段覆盖前段关于 RDS 持续不可达的时间性描述；真实性见验收日志。

迁移验证决策（2026-12-15）：RDS 仍可做只读计数（版本 2、31 表、业务行 0）；第三/四版迁移及回滚演练均未在共享正式/测试库执行。审查确认即使在事务内 ROLLBACK，大范围 DDL 仍会造成表锁、WAL/审计和潜在自定义触发器外部副作用，因此仅编写默认跳过、三项门控的隔离 RDS 克隆演练测试；没有隔离克隆便不将 SQL-only 测试冒充 PostgreSQL 实测。用户允许共享库操作不等于必须无备份盲写；当前仍需真实受控报价 writer、完整创作/结算和数据权限测试。未推送、未部署。

S01 真实身份冒烟（2026-12-15）：共用 RDS `manju` 中采用随机一次性用户做进程内 HTTP 完整链路，注册、登录、me、刷新旧会话失效、改密旧会话/旧密码拒绝、新密码登录及退出通过；修复注册 INSERT 参数类型歧义导致的 PostgreSQL `42P08`。受控清理精确删除本次 session、零余额 wallet、用户，最后只读计数 users/operators/jobs/quotes 均 0。未留 API 进程、未运行迁移 3/4、未推送。其他业务与浏览器联调仍待完成。

S03 邀请关系真实冒烟（2026-12-15）：共用 RDS `manju` 中两个随机临时用户，进程内 HTTP 注册上游/登录/生成邀请码、非法码拒绝、下游带码注册、直属下游查询、重复注册拒绝及关系不变均通过。初次测试临时账号超过 32 位，调整测试账号后通过；邀请码 active 检查加入 FOR SHARE，序列化潜在停用写入。两用户/邀请码/绑定/会话/零余额钱包按 UUID+账号受控清理，最终 users/operators/jobs/quotes 均 0；无需管理员或付费生成。钱包充值、激活码、浏览器及 Wails 仍未真实验收。

RDS 业务冒烟（2026-12-15）：临时运营身份域（bootstrap/登录/改名改密/创建第二管理员/隔离）通过；人工充值 1 积分、同键重放/异参冲突、全额冲正、钱包账本和消费汇总通过；激活直绑 1d、同键不重复加时、库存 7d 排队兑换/重复拒绝通过。修正运营 SQL 参数类型和消费无任务合计六位小数；激活两种响应的 snake_case/Go 字段差异仅在冒烟测试中调整。所有临时用户/运营/账务/激活行受限事务清理，db-inspect users/operators/jobs/quotes=0，第 3/4 版迁移仍未执行。真实模型生成、Key、浏览器/Wails 不因此算通过。

S05/S06 实库增量（2026-12-15）：运营 Skill 草稿/修订发布/匹配/下架软删在 `manju` 真实 RDS 进程内 HTTP 通过；修复 Skill status 参数重复用于 INSERT/CASE 时的 PostgreSQL 类型歧义。运营上游 AICost 只读目录经 HTTP 固定端点拉取并存一个私有快照、运营摘要及匿名拒绝真实通过，无 offering/价格/测试行自动产生。两项临时运营/Skill/快照行均受控删除，最终全业务表空、users/operators/jobs/quotes=0。尚未进行逐型号付费测试、公开模型真实上架、Key/生成和浏览器/Wails 端到端。

S02/任务只读实库边界（2026-12-15）：临时普通用户在 RDS v2 真实登录后，模型与 Key 列表均空，未审型号 Key 创建拒绝 422，报价拒绝 PRICE_UNAVAILABLE，伪 Key 不能冒用用户会话；无 Key/模型/账本写入。另临时用户/运营查空媒体任务、消费、会员、用户/运营任务列表及匿名越权拒绝通过，未注册下载代理。公共模型 SQL 补充排除额外未审 capability 与平台 Key 同享门槛；仅空数据验证，未验有数据时分页/归属。临时身份/零余额钱包清理后所有业务表空，版本仍2；迁移3/4、真实创作及 Wails 仍待做。

报价上界离线准备（2026-12-15）：新增受审规格 Contract 的 DeriveBounds/NewBoundedQuote，服务端固定 request/image/second 的期望/上界和参数 SHA256，拒绝客户注入额外字段/重复键/溢出以及 token/tiered/未实测合同；按 pricing.Calculate 检查审核积分上限。没有可信数据库 writer、已审真实型号或付费测试，生成仓储仍 hard fail；绝不可把纯函数当已开放报价。身份与 Skill 重复参数显式 SQL 类型补防回退测试。Go 全量 race/vet、网页 17/17/构建/typecheck 通过，无服务进程，未动 RDS 迁移。

安全体验与指纹补强（2026-12-15）：报价纯函数指纹现在绑定完整受审合同、offering ID、价格规则、预计/最大用量及规范参数，补同 ID 改价/改审核上界/枚举指纹失效测试；但未持久化、无真实审核证据，不能上线报价。用户 Key 页空模型明确为未通过审核定价，运营审核迁移缺失时提示只读预检不可用且无发布入口。Go race/vet 全通过，网页 19/19、构建通过；未对 RDS 写入/执行迁移，浏览器真实联调仍待做。

RDS 权限只读审计（2026-12-15）：新增 cmd/db-audit，RDS 迁移 1/2 checksum 均 match、最高版本 2，public 非内部 trigger 0、约束 434；**当前连接账号**仍有 public CREATE 与 quotes INSERT/UPDATE/DELETE 权限，尚未隔离 runtime/受控 writer，不能信任未来 evidence writer 标志。模型审核预检/公开投影同步拒绝嵌套敏感字段及重复 JSON 键，当前缺安全公开参数时预检出缺口；第 3 版 SQL 上架 trigger 与公开目录仍有最新价格/计费单位/公开价形状不一致，未在共享库执行。需先隔离克隆实测与权限整改，保留生成 hard fail。

待执行 SQL 草案补强（2026-12-15）：000003 上架 trigger 增当前有效最高价格、单位及公开 rule shape 检查；000004 在新 quote INSERT 强制数据库 created_at、证据拒未来时间；隔离克隆 rollback 测试已重锁新摘要和第 12 个 trigger。仅 SQL 文本静态测试，**没有在 PostgreSQL 或共享 RDS 执行**。000004 仍不重算金额/指纹、未复核全部动态审核或收敛权限，不能开放报价/预占；迁移 3/4 需隔离克隆实测和备份/角色审查。未推送。

报价证据只读值校验（2026-12-15）：新增 generation.VerifyQuoteEvidence 原语，受信读接口必须提供现时 published、完整冻结价格/受审合同及消费状态；重推规范参数和预期/最大用量及指纹、精确重算报价金额，篡改/同 ID 改价/失效时拒绝。没有 DB 读取器/权限/锁及认证，不返回预占许可，更不能代替当前 ReserveTx hard fail。部署文档补 migrator、runtime、未来 writer 的最小权限准备和隔离 RDS 克隆/备份要求；未改共享 RDS 权限、未运行迁移/付费调用。未推送。

双域退出前端修复（2026-12-15）：用户与运营网页均按身份域 POST logout 撤销 refresh 会话，之前运营仅清本地令牌；服务端撤销未知时不重试、仅清本地令牌且明确提示未知，不虚报成功。Node24 网页 21/21 测试和双入口构建通过，仍无真实浏览器验收；未启动服务、未操作 RDS，未推送。

显式续签（2026-12-15）：用户/运营账户页增加手动单次 refresh，成功轮换内存中的双令牌并查本人资料；未知结果/缺新 token/并发变化清凭据、要求重新登录，不自动重试写请求。网页 23/23 与构建通过。CUA 检测桌面 sessionLocked=true，未做浏览器操作；浏览器端到端需用户解锁后验收。未写 RDS、未部署/推送。

媒体结果字节与未知结算防护（2026-12-15）：内部媒体下载器不再仅信 Content-Type，逐型检 PNG/JPEG/GIF/WebP/MP4 基本结构、拒非 identity 编码/伪媒体/206；独立 TLS httptest race 测通过，仍无 HTTP 下载路由或真实 AICost 字节验证。生成状态机表驱动补 submit_unknown 无可信 usage/超上界/错 callID 不结算、NoResult 未确认不释放、终态不可重复和 SSE [DONE] 无正常 EOF 持有资金。尚无可运行的 Worker/可信报价写入器，不能称生成交付。未写 RDS、未推送。

结果归属与跳转（2026-12-15）：新增只读 jobs.ResultLookup，认证用户+任务 UUID、成功媒体、非空引用、DB 当前时间未过期同时成立才返回内部 URL；无公开 HTTP 下载路由。媒体下载测试再覆盖同域获批多跳、私网 DNS 第二跳不拨号、限 5 跳/HTTP 降级/外域及无 Cookie/Authorization 传播；race 测通过。无真实任务记录和 AICost 结果字节，不能称实际可下载；未写 RDS、未推送。

用户允许少量真实 AICost 生成、不设总费用上限但优先廉价（2026-12-15）：先 mock 测默认禁用一次性付费 CLI，再只读目录/可见ID/日志；日志真实 currency USD、quota_per_unit 500000。文本 glm-5.3-flash 单次 SSE HTTP200 usage/requestID 存在；图片 gpt-image-2 单次 POST 后解析失败但时间窗口有 consume 0.007 USD，结果未知不重发；视频 VT-Happywan-Prime-480p 4s 480p 单次 POST，GET queued→processing→succeeded，结果 HTTPS aicost.me .mp4 且仅 Range 抽32字节 ftyp；窗口日志分别见文本0.000004、视频0.48 USD，无精确 requestID 匹配，不能当最终对账或平台积分。新内部 owner 下载组合器+下载后到期重查仅离线测试，无公开路由；迁移3/4仍未应用、用户生成仍关闭，未写 RDS/推送。

请求号精确对账（2026-12-15）：用户确认先对账后可再测一张廉价图片。新增内部 aicosttest.ReconcileUsage 固定日志 GET，按请求ID/型号、USD/quota_per_unit、分页去重用整数额度精确算净美元；空/不一致拒绝。gpt-image-2 第二次 POST 取得有效 X-Oneapi-Request-Id，但 shape unavailable/图像结果未知；按此 ID 唯一日志 consume quota3500=0.007 USD 无退款，ID 不是 taskID、GET 图片任务404，不能重发或称成功。待补仅安全结构诊断区分 HTTP 状态/超1MiB/非法 JSON/读超时。没有平台钱包结算、迁移仍 v2、未推送。

图片诊断（2026-12-15）：内部图片探针现在仅输出 allowlist HTTP status、MIME/长度类别、限量读字节及 outcome；无响应正文/URL/base64/任意上游错误。mock race 测通过；两次旧图片响应没有这些元数据，不能追溯原因。官方日志 task_id 可选，已知第二次请求 ID 的日志有一行 consume 0.007 USD 但无 task_id；目前无法只读恢复图片，不再次付费重发。用户接口/钱包仍关闭；未写 RDS、未推送。

日志分页审查（2026-12-15）：本地 aicosttest.ReconcileUsage 严格校验每页 ID 递减、跨页小于 before_id、重复 ID 拒绝而不去重掩盖乱序；正常42→41消费/退款与恶意重放 mock race 测通过。即使同 ID 非空日志计算美元净额，接口无最终性标记，延迟费用/退款仍可能补记；不能据一次查询结算平台钱包。无新上游付费 POST、无 RDS 变动。

验收清单校准（2026-12-15）：用户要求依现有项目文档与验收标准自主推进，避免所有功能逐一询问。修正工作计划/项目文档过时总述和 U/O 状态，新增迁移3/4+隔离克隆/DB 角色、真实型号与积分换算、报价/Worker、网页/Wails/服务器外部依赖清单；区分真实 RDS 临时账号局部通过、上游实验和完整产品未验。仅文档，无业务变更/付费新调用/RDS 写入/推送。

任务分页（2026-12-15）：用户与运营任务列表由数字 OFFSET 改不透明 v1 keyset 时间/UUID 游标，修复跨页头部插删的重复/漏行；HTTP 接受有界游标，网页透明回传、切筛选清零，旧数字 422。Go race/vet 全量通过，真实 RDS `read-smoke` 只核空数据、前后业务全空；尚未在 RDS 对有任务数据/并发验证 SQL 和游标。未迁移、付费调用或推送。

有数据任务 SQL 隔离验证（2026-12-15）：新增默认禁用 cmd/jobs-tx-smoke，RDS v2 全业务空前检后仅在事务中临时造零积分 failed 任务+draft 模型，直接测 user/admin SQL 等价 ID 投影的 owner/type/status/time/keyset tie，显式 rollback 后全表空后检；首次 INSERT 触发 PostgreSQL 类型推断错误，显式 cast 修复后通过，前后 db-inspect users/operators/jobs/quotes=0。事务从未提交且未运行生产 jobs.Service/HTTP，有任务 HTTP 仍未验；不执行迁移、上游付费或推送。

生产任务 Service 事务验证（2026-12-15）：jobs.Service 增受限注入只读 Queryer（nil fail closed、HTTP pool guard 保留），jobs-tx-smoke 在同一未提交 RDS v2 事务内直接调用 UserList/UserDetail/AdminList 验本人分页/外人404/运营筛选游标；rollback 后 db-inspect users/operators/jobs/quotes=0。Go race/vet 通过；有数据 HTTP/浏览器、付费生成仍未验，不在共享库提交假任务。

任务游标 scope（2026-12-15）：keyset v2 不透明游标加入 user/admin 域及 owner/筛选摘要，防跨用户/筛选误用跳页；旧数字/v1 422，HTTP上限256、Service最长192。Go单测+生产 Service 回滚 RDS smoke 通过，后检 users/operators/jobs/quotes=0；仅解决误用不提供事务快照，有任务 HTTP/浏览器未验，未推送。

独立账单复核（2026-12-15）：默认禁用 cmd/aicost-usage-check，固定 GET、显式 ID/型号/令牌、仅打印精确 USD 与日志条数；已知第二次图片响应头 ID 的真实只读调用再得 0.007000 USD/1 行，仍不能证明生成结果或永久最终费用。离线 fake race 测通过，无新付费 POST、RDS 写入或部署；照片原响应缺失仍无法恢复。

持续目标与范围纠正（2026-12-15）：自动 goal 原 30 轮耗尽被工具标为 blocked，并非项目完成；按用户要求已将上限扩至 100 并 resume 为 active。真实 Wails 客户端开发/改接/联调不属本项目，以模拟 agent/API（必要时独立测试网页）验证服务端契约，用户/运营网页浏览器验收仍保留。`cmd/read-smoke` 增普通/运营会话对任务旧/非法游标 422 与跨身份 401 的进程内 HTTP/RDS 实测，临时身份清理后 db-inspect 业务空；网页游标 mock 改 v2 不透明。仍不得把模拟称真实 Wails 验收；迁移/报价/Worker/生成结算未完成。

Key 历史摘要（2026-12-15）：新增本人 Key owner-scoped GET /api-keys/:id/jobs，按用户+Key 双条件仅返回任务 ID/公开模型/状态/时间/已扣已退，v2游标绑定 owner+Key；撤销/过期 Key 仍可查历史，不展示提示词/Skill/结果引用/上游成本。用户网页详情分离逐模型用量与分页任务摘要，换 Key/登出清状态、防迟到响应；模拟 fetch 24/24 与构建、Go race/vet通过。RDS 当前无已审模型/Key/任务，有数据和浏览器未验；未开放生成/付费结算。

Key 历史验证（2026-12-15）：默认禁用 key-smoke 的模拟 HTTP 新增匿名/伪Key 401、登录者查不存在 Key jobs 404，真实 RDS v2 执行后全业务空；jobs-tx-smoke 的 rollback-only 事务加入两把随机 hash 已撤销零积分 Key，前两 failed jobs 归首 Key，生产 apikey.JobSummaries 注入同事务 reader 验两页、外人404、另Key空及跨Key游标拒绝，回滚后 db-inspect users/operators/jobs/quotes=0。尚无有数据 HTTP/浏览器或真实上游任务结算；不推送。

公开目录与 Key 映射（2026-12-15）：发现 PublicModel.id 是公开名称而 Key allowed_offering_ids 要 UUID；为完整审核通过的目录投影增加真实 o.id 的 offering_id 并校验 UUID，网页 Key 仅接受该字段，不再误用 public ID。用户新增独立模型目录 tab，限长文本展示审核公开名称/能力/描述与积分上界、不展示任意 JSON rule/私有字段；web 26/26+build、Go models 通过。RDS v2 未上架模型，真实 Key 创建/浏览器未验；迁移3/4未跑、不开放付费生成。

公开文案安全门禁（2026-12-15）：模型审核投影和内存纯路径共同验证公开 name/description/rule 与 parameters 递归键值，拒明显 URL/Bearer/sk 类秘密、超长/控制字符/无效 UTF-8、过深 JSON；不合法型号不输出。Go models race 测对抗输入通过。此过滤不替代人工审价/文案，v3 未执行仍无真实公开型号，不开放报价或付费生成。

生成夹具同步（2026-12-15）：公共文案门禁令 generation.TestPlanFailClosed 的旧 approved fixture 因缺展示名按预期拒绝；给测试 fixture 补安全 DisplayName 后 Go 全量 race/vet 与变更检查通过，未放宽生产门禁。迁移3审核表未实库验证，用户报价/生成仍关。

审核迁移草案安全审查（2026-12-15）：发现审批后 p.billing_unit 可在合法单位间改变、c/t 端点协同改变和 model_tests 原地变造证据仍可过旧发布读门禁；未应用的迁移3现记录 reviewed_billing_unit/reviewed_endpoint_type 并在 trigger+publicModelsQuery 比较，model_tests 全量 append-only 触发器禁更新/删除/截断，纠错靠追加。SQL 静态 race 测通过，隔离克隆演练 SHA 摘要及触发器数同步；迁移3/4在 PostgreSQL仍未执行，需隔离克隆、备份及 DB 角色审核，不能开放用户报价/生成。

审核关联证据冻结（2026-12-15）：迁移3未应用草案追加目录快照、能力/测试记录 append-only，价格核心字段不可重写/删截、retired_at 仅 NULL→当前或未来；克隆演练摘要与 21 trigger 清单更新。能力 v1 同 offering+endpoint 唯一且新草案不可编辑，需另设计版本化，不能称 O04 完成。Go 静态 race/vet 通过但 SQL 未在 PostgreSQL 执行；共享 RDS 未改、报价/生成仍关。

预检/版本化审查（2026-12-15）：运营模型 preflight 补对已审 endpoint_type、billing_unit 的等值校验及公开参数递归安全 validator，防与真实发布门禁不一致的假绿；Go race 测通过。能力同端点版本化仅完成只读方案：需追加 immutable capability 修订/具体 test FK/current 唯一/审查及报价绑定，迁移3/4未在 PostgreSQL 执行，不把方案当实现或开放上架。

邀请筛选（2026-12-15）：运营邀请网页新增绑定起止时间与已提交筛选快照分页；直属/运营邀请 v2 游标分别绑定 owner、筛选且拒旧游标，邀请码列表仍原契约。网页 28/28+build、Go race/vet；真实 RDS invite-smoke 用户绑定及旧游标拒绝/跨身份401通过，清理后业务空。运营有数据时间筛选和折叠 UI 未验，不推送。

邀请折叠（2026-12-15）：运营邀请网页按上游 UUID 折叠已加载直属行，跨 keyset 页合并、同名不同 UUID 分离、不递归孙级；刷新/切页/会话清展开，已加载数量不冒充全量。纯函数/模拟 UI 测 + web 32/32/build 通过，真实运营有数据和浏览器未验；无新 RDS 写入/推送。

运营邀请实测（2026-12-15）：invite-smoke 临时 bootstrap operator 登录，真实 RDS v2 进程内 HTTP 验准确上游/绑定时间窗口单行、空窗、逆序422、普通用户401及旧游标422；修正测试误读 Tokens.User→Operator；独立清理后 db-inspect users/operators/jobs/quotes=0。折叠浏览器/多页真实数据仍未验；无迁移/付费调用/推送。

邀请跨页实测（2026-12-15）：invite-smoke 增同一上游两名随机测试下游；本人和运营模拟 HTTP limit=1 两页真实 RDS v2 通过，筛选窗口跨页、错域/错过滤游标422，精确事务清理后 db-inspect 业务空。浏览器折叠/大规模并发仍未验，无迁移/付费调用/推送。

激活历史翻页（2026-12-15）：用户/运营网页按已有 limit+offset 增加载更多、切 tab/登出清理及迟到响应隔离；web 34/34+build。activation-smoke 的真实 RDS v2 两条兑换/码库存 HTTP limit=1 offset 0/1/2、跨域401与完整码不泄漏通过，清理后业务空。OFFSET 并发新增会位移，稳定游标及浏览器待验；无迁移/上游付费/推送。

激活分页契约审计（2026-12-15）：三条 activation 列表此前忽略 cursor 内容导致重复 OFFSET 0，现显式 cursor 即使空也422、offset 保留；activation-smoke 真 RDS 两码回归与清理通过。发现 OperatorCodes 是经管理员身份检查后的全局码库存，网页标题从“我创建的”改为“运营激活码库存”，不暗改服务端权限。稳定 keyset/多管理员可见性决策仍未冻结，浏览器未验。

服务端职责调整与游标（2026-12-15）：用户明确本会话只负责服务端，网页交另一助理，后续不改 project/web 页面。现有 Go httpapi 路由作为 controller、internal/activation 等 Service 承载业务，但 SQL 尚混在 Service；按模块逐步抽 PostgreSQL repository，保持既有公开接口/事务锁顺序。激活三条列表新增 opt-in cursor= keyset 与原 offset 兼容，scope 绑定身份/路由/目标，invalid/混用422；第一次真 RDS smoke 因缺 next_cursor JSON tag 失败，修后两页及跨域拒绝通过，清理后业务空。游标非签名仅防误用，不能作为权限；网页仍用 offset，后续交另一助理接入。

activation 读侧分层（2026-12-15）：read_repository.go 负责三种列表的 OFFSET/keyset SQL+scan，Service 负责校验/运营授权/cursor/page，HTTP controller 无 SQL；写侧事务未变。Go race/internal/httpapi 与真 RDS activation-smoke 复跑通过，db-inspect v2 users/operators/jobs/quotes=0。不碰网页，其他模块 repository 分层继续。

activation 写侧分层（2026-12-15）：write_repository.go 承载激活幂等创建/行锁/code/兑换/权益 SQL，Service 保留随机原文、业务错误/排队与事务 Begin/Commit、原锁顺序；Tx mock 与真 RDS v2 activation-smoke 回归通过，清理后业务空。仅激活模块完成读写 repository，其他模块仍待分层；不碰网页/付费调用。

invitation 分层（2026-12-15）：read_repository.go 承载邀请码/直属及运营直属查询，write_repository.go 承载邀请 code INSERT、注册事务 code FOR SHARE 与绑定 INSERT；Service 仍管随机码、错误/游标与分页，注册事务外层不改。mock/race 与真实 RDS v2 invite-smoke 双下游跨页回归通过，清理后业务空；不碰网页/付费调用，其他业务模块待分层。

jobs 读侧分层（2026-12-15）：用户媒体任务/详情和运营任务只读 SQL+scan 抽 read_repository.go，Service 保留 Pool/nil guard、owner/filter、v2 cursor、404/类型映射；mock race 与真实 RDS v2 jobs-tx-smoke 未提交零积分 failed 任务经生产 Queryer 验通过，rollback 后业务空。没有已提交有任务 HTTP 或付费执行，不碰网页/迁移。

apikey 读侧分层（2026-12-15）：List/Usage/AllowedOfferings/JobSummaries SQL+scan 归 read_repository.go，Service 保留归属/审核 eligible/游标/错误映射，JobSummaries tx reader typed-nil 仍失败关闭；Go race 与真 RDS jobs-tx-smoke 回滚读路径通过，业务空。Create/Auth/Reserve/Settle/Release 写侧暂不动，付费仍关；未改网页。

apikey 写侧分层（2026-12-15）：write_repository.go 收 Create user FOR UPDATE/count/Key+白名单 INSERT、Authenticate digest/last_used、SetStatus、AuthorizeModel 与 Reserve/Settle/Release SQL，Service 保留资格审核与事务/定点/错误，Reserve 同语句重查 eligible+限额。Go mock/race 与真实 RDS v2 key-smoke 未审模型失败关闭通过，业务空；没有审核模型创建或真实付费结算，不碰网页。

auth 读侧分层（2026-12-15）：read_repository.go 只用固定 user/operator SQL 查登录 hash、active session、Me、Operators；Service 仍负责 Argon2 dummy/password、MAC/domain/签发，Refresh FOR UPDATE 写事务未动。Go mock/race 与真 RDS v2 auth-smoke 进程内 HTTP 通过，临时身份清理后业务空；不碰网页/密钥输出，写侧待续。

auth 写侧分层（2026-12-15）：write_repository.go 负责注册/钱包、会话 issue/Refresh lock→rotate 或 family revoke、Logout、改密 lock→撤销、管理员创建/初始化固定 SQL；Service 保留 KDF/MAC、邀请绑定同事务、Begin/Commit 和错误映射，未知 domain 不派发。mock/race 与真 RDS v2 auth-smoke HTTP 回归通过，清理后业务空；不碰网页/密钥输出。

wallet 读侧分层（2026-12-15）：read_repository.go 承担余额、消费页用户存在/净充值/净消费/cursor 归属及安全任务投影 SQL，GetBalance 单 SQL pool 不新增事务，ConsumptionHistory 保留 RR/RO 事务与分页逻辑；mock/race 和真实 RDS v2 read-smoke 空钱包 HTTP 通过、清理后业务空。写侧人工充值/冲正与预占未动，付费仍关，不碰网页。

wallet 写侧分层（2026-12-16）：write_repository.go 承载人工充值/冲正的幂等、active operator、用户/钱包/充值行锁与金额流水 SQL；Service 持金额解析/回收口径、重放映射与事务锁序。Go mock/race、真 RDS WALLET_SMOKE 临时充值重放冲正通过，所有测试账务/身份清理后库空；无支付实收/生成费用，网页未动。

adminview 读侧分层（2026-12-16）：read_repository.go 承载运营用户列表/详情、充值+冲正审计 projection、确认用户 SQL 与扫描；Service 管 offset/筛选验证/余量派生/禁止 self 虚构支付。mock/race+真实 RDS read-smoke 临时身份页面 HTTP 通过，清理业务空；无网页修改，后续其他模块继续。

Skills repo + 架构复核（2026-12-16）：Skill CRUD/当前发布修订 SELECT SQL 与 tx 锁 revision→更新→append 原子写迁移到 `internal/skills/repository.go`，Service 管 Markdown 校验、状态选择、匹配。Skills/httpapi race 通过。用户提出企业级分层担忧：现架构不是全站 MVC；httpapi 是 transport/controller，各业务 `internal/<domain>` 逐渐 Service/repository，测试与生产 Go 同包目录属惯例，不宜机械挪动。项目文档已写层职责、单向依赖、跨 repo tx 归 Service、渐进迁移与目录建议。剩余重点 catalog/review models、generation/pricing/media/aicost 等边界和实库验证，网页不在本会话范围。
Models repository 修复验证（2026-12-16）：并行拆 models catalog/public/review adapter 初次全测发现 reviewQueryer 不满足自身授权接口、SQL mock nullable timestamp 及参数索引误用；修后 `go test -race ./internal/models ./internal/httpapi` 与全仓 `go test -race ./...`、`go vet ./...`、`git diff --check` 均通过。SQL query guard/version 3 unchanged，未连 RDS/未跑迁移。

generation/jobs/wallet persistence（2026-12-16）：generation ReserveTx 的已有 job 幂等 replay SELECT 移 repository，保留 FOR UPDATE 与缺 expected/max usage 时拒绝新任务；jobs result lookup SQL 抽 repo，仍 owner/expiry/success scoped 且无公开路由；wallet reservation 所有 tx SQL 抽 transaction repo，Service 保留锁序与 caller transaction。模块测试及全仓 race/vet/diff-check 通过。未连RDS、不启付费、无下载接口。

Activation Membership 同轮抽读 repo；新增 architecture AST import test 防业务层依赖 Gin/httpapi，pricing 确认为纯规则计算不造 DB repo。全仓 race/vet通过。剩余 models.eligibility 与 public review gaps 直接 SQL，报价写/Generation跨域编排/worker 缺失；不启付费。

models eligibility/public review gaps SQL 也抽入 repository；保留迁移3 fail closed 与完整公开审核证据查询。mock+全仓 race/vet 通过，未连RDS。架构直接 SQL service 漏洞目前主要是 models其余store/eligibility 已结束，billing writer/worker 仍缺且付费路由关闭。
复核发现前轮说 eligibility 已抽但遗漏原 EligibleIDs helper；本轮补齐至 transaction-aware repo，已对 grep inventory 后全仓 race/vet/diff-check 通过。

Architecture guard 增补 AST 检查，非 transport 业务不依赖 Gin/httpapi，SQL API 限 repository 文件（testdb 是测试 infra 例外）；全仓 race/vet/diff-check 通过。其为结构守卫非 SQL 语义验证，未连 RDS。

HTTP handlers 按邀请、wallet、public-model 域拆到单独 route 文件，business_routes 保留 router composition 与 activation/API-key 注册函数；全仓race/vet通过，route contracts通过。未改契约和网页，未连RDS。
Activation/API Key route handlers and router wiring are now in separate files; business_routes is reduced to shared error/param helpers. Full route tests pass; router auth and protected routes kept by contracts. No RDS/UI.
Verified composition: NewBusinessRouter wires job/quote, shared user/admin routes, activation, API Key, Skills, catalog, and model review exactly once. Full race/vet/diff-check pass; workspace contains pre-existing web changes untouched this round.
Added job route registry tests asserting only owner/admin job reads register, no content/download proxy, nil service fail closed. Full race/vet pass. RDS/AICost not touched.
Auth body helper maps streamed MaxBytesReader overflow to 413; contract tests cover known/streamed overflow, malformed JSON, no-store/no reflection and nil service fail-close. Full race/vet/diff-check pass; disposable auth DB integration not run.
Pagination helper now rejects duplicate query keys (limit/offset/cursor) with INVALID_INPUT 422; tests cover duplicates, bounds, oversized cursor. Job routes share helper. Full race/vet/diff-check pass, no DB/upstream activity.
Jobs nil/typed-nil service methods fail closed; ReservationService test confirms it does not own Commit/Rollback; optional invitation/wallet/API Key routes absent when unconfigured and empty PublicStore models endpoint stays fail-closed. Full race/vet pass, no RDS.
Added public model controller duplicate/unknown capability rejection and legacy empty projection tests, plus unauthenticated quote fail-closed input variants. Full race/vet pass. Quote writer/usage evidence/worker remain external implementation milestones.
User approved initial Skill auto-composition port: service ComposeSystem selects published tagged current revisions under fixed stage/category and byte limits; AppendVideoPromptSkill appends private video Skills after base system. Mock tests cover published filtering, fallback, ordering, NUL and max bytes. Not wired to AICost because quotes/generation stay fail closed. Wails prompt library/category replacement/model applicability/revision snapshot still incomplete.
Skill resolver now enforces requested category and returns in-memory SkillSnapshot (revision/hash/body) with selected IDs; checks final prompt cap after hard rules. Whole Go race/vet/diff-check passes. No migration/AICost; durable task snapshot not wired.
Skill applicable_models now accepted/validated in operator CRUD and projected; repository persists/scans JSONB, SelectForModel filters category/tags/model allow-list. ComposeSystem excludes restricted skills without server-selected model context. Full Go race/vet pass; no RDS verification, capability not yet used for endpoint-specific filter, generation remains unwired. Older Select remains compatibility-only; do not wire it to generation.
Skill HTTP contract now tests empty/single/multiple, duplicate/unsafe applicable_models, trailing JSON/unknown fields/size bounds; shared ValidateDraft agrees with service validation. Registrar missing auth/service adds no routes. Full race/vet/diff-check pass; no RDS.
S06 lifecycle reviewed: updated Skill body wire limit 800 KiB for 128 KiB raw UTF-8 worst escapes, Service rejects Markdown controls, read detail uses current-revision non-deleted query, PATCH follow-up uses separate FOR UPDATE query. Added lifecycle/body tests and retained Service.Select compatibility solely per user choice (do not use for generation). Full race/vet pass, no RDS verification.
Improved Skill PATCH: repository uses transactional UPDATE RETURNING for new metadata/timestamps, appends the immutable revision and returns matching Markdown/revision; Service.UpdateAndGet/controller return directly, avoiding post-commit read race/failure. Compatibility Update APIs preserved. Full race/vet/diff-check pass; no actual PostgreSQL run.
Removed redundant DetailForUpdate/duplicate snapshot repository path after PATCH switched to UPDATE RETURNING. Ordinary Skill detail uses one unlocked current-revision query excluding deleted rows. Full Go race/vet passes; DB unverified.
Added Skill applicable_capabilities to operator CRUD, JSONB repository read/write and prompt resolver. Composer requires allowlisted capability, filters published matching category/tag/model/capability; missing/unknown capability fail closed. Full Go race/vet/diff-check passes; no RDS, generation still unwired.
Current correction: initial schema does NOT contain applicable_capabilities. Added unapplied migration 000005_skill_capabilities.sql and repaired INSERT target column/value mismatch; migration 1 left unchanged. Previous capability CRUD test results did not prove SQL worked. User now prioritizes feature/API implementation; defer repeated full regression to unified testing, keep necessary compilation checks. Publish model revalidation remains pending (must be revision-bound to avoid TOCTOU).
Added internal SaveSnapshotsTx: caller-owned query-only pgx.Tx subset locks existing owner-scoped reserved job, verifies each selected published current revision+SHA against Markdown, inserts job_skill_snapshots sequence. No generation route or quote/wallet integration; Go build only. Deferred transaction/mock/RDS verification per user speed preference. Publish model revalidation must be revision-bound; still pending.
SaveSnapshotsTx now binds to job's actual offering public_model_id and capability, rejects any existing snapshot, checks current Skill revision/hash/category/model/capability under locks before inserting. Go build passed; transaction/DB tests deferred under user's feature-first request. Generation reservation/quote service still unwired.
Added GET /api/v1/capabilities static public capability type list (not model availability). Focused HTTP test and go build pass; no RDS/upstream and no whole-suite test this round. Paid quote/generation remain fail-closed.
Added GET /v1/models minimal Key-only listing: authenticate active unexpired Key, intersect its allowed offering IDs with currently reviewed public catalog, project only model id/object. Focused invalid-Key HTTP test and go build pass; actual valid-Key/RDS and simulated agent deferred. No price/Skill/upstream data exposed; quotes remain fail-closed.
Refactored /v1/models domain work to apikey.Service.ListModelsWithSecret (Key auth, allowed offerings, reviewed catalog intersection, minimal DTO); HTTP only Bearer parsing and response mapping. Focused invalid-Key test/build pass; valid-Key RDS pending. No new paid generation route.
Added GET /v1/models/:id backed by apikey.Service.FindModelWithSecret, resolving only the existing authenticated Key/reviewed catalog intersection. Missing/foreign IDs indistinguishable 404; no raw upstream data. Invalid-Key focused tests and go build passed; positive RDS still deferred.
Skill applicable_models writes now inject reviewed PublicStore catalog validation at BusinessRouter; Create/Update reject stale/unpublished IDs, catalog errors, or unavailable migration 3 schema; generic skills remain valid. HTTP maps failure to 422 MODEL_UNAVAILABLE. Full race/vet pass; no RDS or migration 3 execution.
New route registry test asserts selected root routes exactly once; jobs nil/typed nil service register no routes. Initial expectation error corrected to respect intentional fail-closed optional service. Full race/vet pass; no RDS.

HTTP controllers 取消 pool/DB 字段读取；wallet consumption 走 Service facade，jobs/adminview/skills/catalog/review routes 用 Service Available，review storage 经 PublicStore 提供。grep 生产 httpapi 无 Pool/DB 访问，全仓 race/vet 通过，HTTP contract无变更。

Wallet Service exported pool 收为 unexported walletPool interface，仅 NewService 注入；consumption free function 改成最小事务接口，构造点更新；全量 race/vet/diff-check 通过。其他 Service 暴露 pool 后续逐个收口。
API Key Service DB 改 private，使用 apikey.New 与显式 JobQueryer 工厂；全仓 race/vet/diff-check 通过，typed nil/无DB继续失败关闭，未改资格策略。
Invitation Service DB 改 private，route 由 Available 控制，注册 BindRegistration Tx API 保持独立；全仓 race/vet通过。
Activation Service pgxpool 改私有 activationDB（read+tx），Available 控路由，状态读取/写锁语义未变；全量race/vet通过，未连RDS。
Skills Service pool removed via NewPostgresService repository; Jobs Service pool private with New/NewWithQueryer and Available. All race/vet/diff-check pass. Remaining exported pool fields: auth DB, adminview Pool, models PublicStore/ReviewPreflightStore (Catalog Store already repository-backed but exported Pool).
Models PublicStore/ReviewPreflightStore now hold repositories behind constructors; all cmd/http test callsites updated. Full race/vet pass. Inventory shows adminview.Service is only remaining exported Pool/DB field under internal package business stores, plus auth's DB documented there previously.
Adminview Service Pool now private; full race/vet/diff-check pass. Inventory `Pool *pgxpool.Pool|DB *pgxpool.Pool` finds no exported internal business storage fields; auth DB has spaces and remains to private-ize.
Auth Service DB now private behind New(pool,secret); disposable schema integration helper adjusted. Grep exposed pool field inventory is empty; full race/vet/diff-check passes. No disposable DB URL was used this round.
CatalogStore Pool now private behind NewCatalogStore repository factory. Wallet consumption query remains in Wallet Service and readRepository with repeatable-read tx. Full race/vet/diff-check pass; no RDS activity. Internal exported pool field inventory empty.
CatalogStore constructor maintained, wallet consumption free DB helper is now unexported; Wallet Service is sole public entry preserving RR/read-only tx. Full race/vet pass, no RDS.
2026-12-20 存储边界调整：迁移 41 增加可移除的 `model_import_defaults`，仅运营指定快照建议入口按需填充，按快照/型号/解析器版本隔离，无业务外键。模板、HTTP 和迁移定向 Go 测试通过。下一段复用 model_offerings 明确绑定渠道，并将实际配置版本接入发布和执行；旧历史快照外键仍保留。未部署或改共享库。
