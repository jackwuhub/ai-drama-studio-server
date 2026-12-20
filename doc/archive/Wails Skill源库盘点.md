# Wails Skill 源库盘点

**结论：迁移 Wails 对外可选的配置 ID 和服务端手册装配，不迁移本地文件下载接口。** 本地库有题材 14 项、画风 23 项、摄影 22 项、时代手册 7 份，以及 9 种视频提示词协议。库里的 64 张分类封面和 15 段摄影预览是浏览素材，并不等于生成参考图。第三方参考库不随运行时目录整库发布。

## 1. 目录与数量

范围：相邻 Wails 仓库 `engine/skills` 的本地工作树快照；统计实际可见文件，不把目录、重复嵌套副本、压缩包或它们的文件数当作可选项。共 **3,372 个文件**（以下五组及根目录一份 [来源声明](</Users/jackwu/Code/ai-drama-studio/engine/skills/NOTICE.md>)）。这是源库数量，不代表生产数据库已导入、用户可见或实际被模型调用的数量。

| 目录 | 文件数与可选项 | 用途与样例 |
|---|---:|---|
| `core/` | 19 份 Markdown | 项目契约、来源写法、配置顾问、大纲、剧本、资产、分镜、运镜、视频提示词、音频、审校与恢复。例：[项目契约](</Users/jackwu/Code/ai-drama-studio/engine/skills/core/00_project_contract.md>)、[分镜导演](</Users/jackwu/Code/ai-drama-studio/engine/skills/core/40_storyboard_director.md>)、[镜头基础](</Users/jackwu/Code/ai-drama-studio/engine/skills/core/47_camera_essentials.md>)。阶段负责挑选，不能理解为 19 份同时注入。 |
| `library/story/` | 42 个文件，14 个题材包 | 每包 1 份世界观 JSON、1 份叙事 Markdown、1 张 PNG。JSON 提供展示名、情绪承诺及推荐等结构化数据；叙事手册指导写镜头。例：`mystery` 的[题材定义](</Users/jackwu/Code/ai-drama-studio/engine/skills/library/story/mystery/world.json>)和[叙事手册](</Users/jackwu/Code/ai-drama-studio/engine/skills/library/story/mystery/narrative.md>)。14 个 ID：`action`、`comedy`、`crime`、`drama`、`family`、`fantasy`、`horror`、`mystery`、`romance`、`scifi`、`urban`、`war`、`wuxia`、`xianxia`。 |
| `library/art/` | 176 个文件，23 个画风包 | 每包有主手册和 JPG，例如 `ghibli` 的[画风手册](</Users/jackwu/Code/ai-drama-studio/engine/skills/library/art/ghibli/style.md>)；另有 `guofeng-3d`、`photoreal-wuxia`、`spider-verse`、`ink-wash`。仅 16 包带按角色／场景／道具及其衍生、分镜视频拆分的 `art_prompt/`（每包 7 份）；另外 7 包没有这些细分手册：`90s-cel-citypop`、`euro-comic-gouache`、`grotesque-handdrawn`、`ink-wash`、`retro-pixel`、`shanghai-classic`、`wool-felt`。 |
| `library/cinema/` | 63 个文件，22 个摄影包 | 每包 1 份摄影手册、1 张 JPG；其中 15 包另有 MP4。用来约束机位、运镜、构图、光色和调色；例：`ozu-low-angle` 的[摄影手册](</Users/jackwu/Code/ai-drama-studio/engine/skills/library/cinema/ozu-low-angle/camera.md>)，其他如 `kubrick-one-point`、`film-noir-lowkey`、`toon-soft`。另有 4 份共用文档（基础、天气、分类、词汇），不计作 4 个可选摄影包。 |
| `library/era/` | 12 个文件，7 份时代形制手册，5 张 PNG | 现实和幻想形制：`china-1970s`、`modern-china`、`tang`、`song`、`ming`、`high_elven`、`third_age`；前两项无图。例：[当代都市](</Users/jackwu/Code/ai-drama-studio/engine/skills/library/era/modern-china.md>)。 |
| `library/combat/`、`library/directing/` | 25 + 6 份 Markdown | 前者是影视动作场面的分镜用词、节奏及连贯性，按镜按需注入；后者是开篇、节奏曲线、反派、创作合规等参考资料。本次未在 Go 主生成链定位到 `library/directing/` 的直接文件读取，不据目录存在判定已接入。 |
| `vprompt/` | 11 份 Markdown，其中 9 份协议手册 | 8 个专用协议 `h3`、`hailuo`、`seedance`、`jimeng`、`wan`、`cogvideox`、`kling`、`grok`，加 `generic` 兜底；`seeddrama` 并入 `seedance`，不是第 10 项。其余是跨协议的[表演层](</Users/jackwu/Code/ai-drama-studio/engine/skills/vprompt/performance.md>)和[目录说明](</Users/jackwu/Code/ai-drama-studio/engine/skills/vprompt/README.md>)。协议不是已上架或可计费模型列表。 |
| `h3/` | 2,913 个文件，179 个一级目录；178 个目录有直接入口文档，177 个有直接 `meta.yaml` | 第三方／本地化的研究资料、示例、脚本和媒体含重复嵌套、归档等；例 `h3-prompt-expert`、`3d-animation-short-generator`、`director-stage`。Wails 编辑器可浏览部分文本，[吸收路线图](</Users/jackwu/Code/ai-drama-studio/engine/skills/h3/ABSORPTION-PLAN.md#L11-L21>)记录择取方法到核心手册和代码的实践；没有证据显示生成主链运行时会遍历或启用这 178 个包。`h3` 协议手册来自 `vprompt/`，不是整个 `h3/` 目录。 |
| `modelscope/` | 104 个文件，9 个来源目录、11 个包入口 | 外部参考镜像，如 `seedance-director-prompt`、`comfyui-character-gen`、字幕烧录工具；[来源及授权](</Users/jackwu/Code/ai-drama-studio/engine/skills/modelscope/NOTICE.md#L28-L53>)包含未声明授权及 CC-BY-NC-4.0 的素材，不能默认商业分发，也不应执行包内脚本。 |

## 2. Wails 的实际调用

| 链路 | 实际读取和约束 |
|---|---|
| 配置目录 | `/api/bootstrap` 的 `skills.art/cinema/story` 是画风／摄影／题材下拉，包 ID 来自目录名；画风和摄影显示名取主手册首个一级标题，题材取 JSON 的 `label` 和 `emotion_promise`。Wails `skillPackEntries` 即使缺主文件也会把子目录列出来（退回目录名）；当前这三组的包都有对应入口。`art_default_cinema` 单独供 UI 显示画风绑定的默认摄影；`/api/skills/eras` 按全局时代池与包内扩展位（本快照无扩展目录）扫描，有推荐／默认规则；`/api/skills/genres` 单独列世界观。[目录与封面组装](</Users/jackwu/Code/ai-drama-studio/engineapi-skillsrc.go#L87-L213>) · [时代和题材路由](</Users/jackwu/Code/ai-drama-studio/engineapi-skills.go#L1304-L1318>) |
| 大纲／剧本／实体 | `newStageRunner` 把阶段指定的内置手册接进 `chain.Runner`；如大纲用 `15/12/10`，剧本区分剧本直用与改编，实体用 `15/20/50`。Wails 的 `custom_skill_dir`、`skill_inject` 和分镜四类本地手册覆盖是桌面能力，不应视为公网 API 的授权入口。手册用于写法，字段形状、时长、节奏档等硬契约优先。[阶段入口](</Users/jackwu/Code/ai-drama-studio/engineapi-stage.go#L108-L145>) · [手册优先级](</Users/jackwu/Code/ai-drama-studio/internal/chain/chain.go#L170-L183>) |
| 分镜／机位 | `storyboardManualsText` 取导演、镜头基础、共用表演、自然天气手册，再加所选题材的叙事手册和摄影包，影视动作场面按当镜/场文本匹配附加手册；不是整库查询。机位冲突以硬契约、摄影包、动作参考、通用镜头依次裁决。[分镜手册栈](</Users/jackwu/Code/ai-drama-studio/internal/chain/chain.go#L232-L280>) |
| 资产图提示词 | `buildArtPromptGo` 组合画风主手册、匹配资产类型的细分手册和时代手册，完整摄影手册只挂到场景图，不挂到角色／道具棚底图。代码另尝试读题材的 `world.md`，但本快照 14 包实际只有 `world.json` 和 `narrative.md`，此处不会注入题材 `world.md`。不能把分镜题材注入与资产图题材手册混为一谈。[资产手册栈](</Users/jackwu/Code/ai-drama-studio/engineapi-art.go#L620-L677>) |
| 视频提示词 | `/api/video-prompt-profiles` 从 Go `vidprompt.Catalog()` 发布下拉、版本状态、有效协议和手选错配告警；按 provider/model 自动识别或手选协议。确定性合成器按对应协议生成骨架；精修 LLM 叠加选定协议正文、跨协议表演层、`core/60`、题材叙事和适用的动作手册。协议目录里的时长、字段与说明不替代具体上游型号上线审核。[协议目录](</Users/jackwu/Code/ai-drama-studio/internal/vidprompt/catalog.go#L19-L96>) · [协议 API](</Users/jackwu/Code/ai-drama-studio/engineapi-vprompt.go#L49-L133>) · [精修装配](</Users/jackwu/Code/ai-drama-studio/engineapi-vexpand.go#L32-L70>) |
| 本地编辑器 | 本地 `bootstrap.skills.files` 列 `core`、`art`、`story`、`h3` 文本，每类最多 400 条，并跳过图片和特定构建目录；`GET/PUT /api/skills/content` 供本地读写正文。这和配置下拉不同，也不等于服务端应复制的开放接口。[本地清单/接口](</Users/jackwu/Code/ai-drama-studio/engineapi-skillsrc.go#L27-L85>) · [本地正文读取](</Users/jackwu/Code/ai-drama-studio/engineapi-skillsrc.go#L241-L258>) |

## 3. 图片：先区分展示与生成

- **候选展示素材**：`library` 有 64 张封面（23 画风 JPG + 22 摄影 JPG + 14 题材 PNG + 5 时代 PNG）；`/api/bootstrap` 的 `skills.images` 返回已找到的 URL，各包按 `reference.png`、`reference.jpg`、`cover.png`、`cover.jpg` 顺序查找，时代封面是 `library/era/images/<id>.*`。摄影悬停尝试 `images/preview.mp4`，源库只有 15 段，无文件降级到封面。[封面规则](</Users/jackwu/Code/ai-drama-studio/engineapi-skillsrc.go#L201-L213>) · [悬停预览](</Users/jackwu/Code/ai-drama-studio/engine/web/app.mjs#L1655-L1663>)
- **生成参考图**：镜头图从该镜 `entity_refs` 取项目里已生成的实体图；衍生图依赖父资产/演进前序状态图；视频按项目、镜头、生成模式及供应商能力挑选实体图与首尾帧等输入。不是把分类封面目录逐张发送，也不能承诺所有供应商支持同样的张数、输入字段或首帧/多参考共存。[镜头图](</Users/jackwu/Code/ai-drama-studio/engineapi-media.go#L475-L502>) · [衍生图](</Users/jackwu/Code/ai-drama-studio/engineapi-media-run.go#L1136-L1186>) · [视频字段约束](</Users/jackwu/Code/ai-drama-studio/engineapi-video-fields.go#L1-L47>)
- **其它图片不算封面**：`h3/` 另有 193 个 PNG/JPG/WebP/SVG（含示例和界面素材），ModelScope 另有 1 张 JPG（作者二维码）。目录来源、授权、内容和生成参考资格须分别审查。Wails 本地 `/skills-asset/` 使用文件系统直接读文件；服务端不可整根映射该路由，应仅暴露逐项批准的媒体资源，缺图允许为空；素材公开不赋予生成引用资格。[本地文件服务](</Users/jackwu/Code/ai-drama-studio/engineapi.go#L2800-L2809>)

## 4. 本服务已有覆盖与迁移边界

下文「原有」是本轮迁移前基线；现已收敛为 [Skill 查询与调用 API](Skill查询与调用API.md) 的阶段选项、样图和调用记录，旧运营 CRUD 下线。

- 已有运营手册工作台，支持按分类浏览、维护正文、修订和绑定阶段；导入和运行时注入是不同环节。离线 `import-skills` 可从可信 Wails 根枚举，通过路径和大小等校验后导入五个一级目录下的 `.md/.json/.txt/.yaml/.yml`（包括合规路径的题材 JSON），不导入图片、视频或脚本；整库无差别导入第三方内容不是生产发布建议。[运营方案](</Users/jackwu/Code/ai-drama-studio-server/doc/Skill匹配与维护方案.md#L7-L16>) · [导入命令](</Users/jackwu/Code/ai-drama-studio-server/project/cmd/import-skills/main.go#L81-L128>) · [导入文件白名单](</Users/jackwu/Code/ai-drama-studio-server/project/internal/skills/manual_repository.go#L82-L100>)
- 原有文本生成：显式 `skill.stage` 可选 `outline`、`entities`、`script`、`storyboard`、`derivatives`、`video_prompt`。阶段编排已有项目契约、阶段绑定、覆盖正文与补充文本；分镜已有题材、摄影和词命中规则。原有 `derivatives` 和 `video_prompt` 允许阶段请求，但其专用固定手册栈原先未在 `AssembleTextSystem` 分支展开；不能把文件可导入、可维护或可指定阶段当成已全链对齐。直接媒体生成拒绝文本阶段 `skill`，播放器／模型能力不能从目录反推。[原有阶段装配入口](</Users/jackwu/Code/ai-drama-studio-server/project/internal/skills/manual_repository.go#L310>) · [生成入口与约束](</Users/jackwu/Code/ai-drama-studio-server/project/internal/generation/service.go#L142-L175>)
- 云端目录应只返回审核后的显示元数据和规范 ID；Wails 提交明确的选项 ID，服务端校验后解析手册键、装配固定阶段规则，并限制长度。不接受任意文件路径、第三方包脚本或客户直接提交系统手册正文。服务端生成调用可用私有手册，普通 API 不提供私有正文下载；可用的媒体仅来自独立受控清单。库文件存在不代表数据库已发布、手册已生效、图片已授权或可被模型自动引用。

盘点依据：递归文件及命名统计、Go/前端调用点静态核验。未启动 Wails、未导入数据库、未调用真实模型；本子会话未找到 Go 可执行文件，未运行导入命令的 Go dry-run。
