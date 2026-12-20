# AICost 自动关联解析程序

## 当前行为

模型同步先读取上游目录，再由 ImportAICostSnapshot 调用 ParseAICostRequestAssociations 解析，最后按已有事务保存上游原始快照。手动同步与启动/每小时自动同步共用该入口。没有新增迁移。历史快照保留原始资料，读取时用当前解析器重新派生关联，原始数据不变。

每个目录模型都有一条关联记录，包含 model_id、catalog_type、bindings、parameter_hints、description、billing_mode、billing_expr、issues。bindings 关联模板，列出请求方法、完整URL、依据和状态。规则版本为 2026-12-19.1。

模板定义在 project/internal/models/request_templates.json，当前11种模板覆盖Chat、Responses、Claude、Gemini、Gemini图片、图片生成/编辑、视频、超分和MJ生成/编辑。新增已有协议模型自动关联。新协议、接口路径变更或分类冲突记录待核验。已知精确型号文档覆盖目录标签。

parameter_hints 从描述提取时长、比例、清晰度和素材数量文本，只供审核，不会生成硬性校验值或自动宣布支持。否定、互斥和复合限制保留在 description。协议字段为模板候选范围，具体模型的可选字段支持仍需核验。

## 运营接口

- POST /api/v1/admin/upstream/models/sync：已有同步接口新增 association_summary 和 association_parser_version。
- GET /api/v1/admin/upstream/models/snapshots/{snapshot_id}/request-associations：完整解析报告，包括模板、逐模型结果和汇总，需运营登录。
- GET /api/v1/admin/upstream/models/snapshots/{snapshot_id}：每个模型新增 request_association，现有响应字段保留。

状态包括 declared（目录声明）、documented（精确型号文档）、family_documented（系列文档）、candidate（候选）。unresolved表示没有模板关联，needs_review表示有问题项。有关联不代表请求、计费或下载验收通过。

原始supported_endpoint路径不直接成为可执行URL；固定本站origin和已支持的模板，路径变化记录endpoint_mapping_changed。Gemini路径按真实模型ID填充。程序不执行动态计费表达式。

## 本地导出

在 project 目录运行以下命令，输入原始 distributor 响应JSON：

```sh
go run ./cmd/aicost-associations < catalog.json > associations.json
```

命令仅解析本地文件。模板/官方已确认覆盖规则随服务版本更新，程序不会自动把新抓取的Markdown变成可执行代码。用户侧已上架合同、售价、模型权限不会因关联解析自动改写。

本次对124个目录模型生成147条关联；此前130条汇总中的另外6个仅令牌列表模型不在该目录中，不能由目录解析器虚构对应参数。新协议和完全未知型号保留记录与待核验项。

## 验证状态

新增测试覆盖新型号自动关联、MJ/Gemini/视频/超分覆盖、未知协议、恶意或变化的上游路径、快照更新与移除、描述线索和否定保留、重复端点去重、运营目录投影和模板隔离。定向测试及HTTP接口测试通过。

Go全量检查仍发现3项失败，分别涉及现有视频激活合同的2个测试和生成任务媒体观察的1个测试。本次未改动对应业务实现，也未为使测试通过修改这些预期。需继续处理，不能视为整体验收通过。未运行真实同步、数据库写入、付费生成或部署。最新快照离线程序输出见 AICost程序解析结果-2026-12-19.json。
