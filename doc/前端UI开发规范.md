# 前端 UI 开发规范

适用于 `project/web` 的用户端和运营端，包括登录、工作台、弹窗和抽屉。在新增或改造任何 Web 界面前先读本规范。本文只管视觉、布局、组件组合、交互反馈与可访问性，不定义业务功能、权限、接口、数据口径或发布流程。

## 1. 先复用默认效果，页面只组装

**Ant Design Vue 优先。** 新页面优先用 `a-card`、`a-form`、`a-input`、`a-select`、`a-button`、`a-table`、`a-tag`、`a-modal`、`a-drawer` 等。该用共享组件时直接用，不要为同一种控件再造一套。默认情况下，页面不需要声明控件字号、颜色、高度、圆角、卡片底色或玻璃参数。

| 要解决的问题 | 修改位置，按优先顺序选择 |
| --- | --- |
| 按钮用途、表单布局、表格列、标题、操作入口 | 先用 Ant 公开 props、插槽和现有共享组件 |
| 全站的基础颜色、字号、控件高度、主题算法 | [App.vue](../project/web/src/App.vue) 的 `ConfigProvider`，从 `--pro-*` 读实际颜色；两种主题的值在 [app.css](../project/web/src/styles/app.css) |
| 某类 Ant 组件在全站的默认样式 | 优先用当前 Ant Design Vue 版本支持的 `theme.components` token；没有可用 token，才在共享样式中按组件和范围覆盖 |
| 通用页面布局、表格、表单与筛选结构 | [WorkspaceLayout.vue](../project/web/src/layouts/WorkspaceLayout.vue) 和 [app.css](../project/web/src/styles/app.css) |
| 卡片、控件、弹层的玻璃材质与降级 | [liquid-glass.css](../project/web/src/styles/liquid-glass.css)，复用 `--material-*` |
| 多页面反复出现的组合或交互 | 抽成共享组件；已有的如 [TableAction](../project/web/src/components/TableAction.vue)、[BusinessDatePicker](../project/web/src/components/BusinessDatePicker.vue) |
| 仅该页面需要的布局 | 在页面内用 `scoped` 样式写网格、对齐、列宽、换行等，选择器限定到该模块 |

不改 Ant 依赖源码，不在页面内另起 `ConfigProvider` 改密度或颜色，不全局抹掉 Ant 默认间距或焦点态；不新增用 `!important` 抢覆盖的业务样式。新增共享覆盖前核对登录与概览、普通列表、传送到 `body` 的浮层及明暗主题。少数历史页面已有局部覆盖，不视为新开发的模板；规范和默认源码对不上时先标明差异，不靠新页面补丁掩盖。

## 2. 页面壳、字号与密度

- 工作台负责侧栏、顶栏、导航状态、面包屑、普通页面的大标题和简介。业务模块不要重复画壳或再放一个同名 `h1`；卡片标题说明本块内容。概览可保留自身版头和指标展示。
- 登录页、用户概览、运营概览使用 **Ant 标准尺寸**；其余工作台页面继承 **`small`**。普通页不在 Form、Picker、Table 或按钮上反复写 `size`，不另设单元格 padding。`TableAction` 自身的尺寸由共享组件管理。不得用浏览器缩放、CSS `zoom` 或整体 `scale()` 模拟页面密度。
- 当前默认基线：主题正文 **13 px**（基础控件高度 token **34 px**，不是 `small` 的实际高度）；普通页标题桌面 **24 px**、窄屏 **18 px**；卡片标题和区块标题 **14 px**；小节标题 **13 px**；表头、表格正文、筛选标签 **12 px**。描述列表和空态有既有的辅助字号，不把它复用为正文。数字卡使用 `a-statistic` 或现成指标组件，不另起字号系统。像素值用于审查，不在业务页重新声明一遍。
- 卡片之间走页面网格的 `--pro-section-gap`（桌面 **24 px**、窄屏 **20 px**）。工作台卡片内边距继承共享规则（内容区常规 **18 × 20 px**、窄屏 **14 px**）；只有特殊内容布局才单独调整。保持标题、正文、注释三级对比，醒目数字不等于整页加粗。

## 3. 卡片、控制区、表格的结构

**一个数据主题用一张 Card，不是一组控件一张 Card。** 推荐顺序：

```text
工作台提供的页面标题和简介
└─ a-card（列表/结果区块）
   ├─ title：区块标题；#extra：新增、导出、管理等区块级操作
   └─ body
      ├─ 可选：与该列表相关的提示或视图切换
      ├─ a-form.filter-form（有筛选时，位于列表上方）
      ├─ a-table（直接放在卡片主体，不再套同材质 Card）
      └─ Pagination 或 .more 加载更多（二选一）
与列表 Card 并列声明详情 Modal / Drawer，由 Ant 管理浮层
```

- 查询按钮属于筛选表单，不放卡头；批量操作如需出现，放在筛选区与列表之间的结果工具条。`#extra` 不塞整组筛选字段。卡头操作可用 `a-space wrap`，窄屏保持可读、可换行。
- 共用一套筛选的数据表、提示、分页放在同卡内；主题或用途独立的统计、创建表单、历史列表用并排或纵排的**同级** Card。没有标题、边框需求的内嵌控制区用语义容器或表单，不做“玻璃套玻璃”。详情优先用 `a-descriptions`，不为每个字段造卡片。
- 不在卡片或正文父级随意加 `overflow: hidden/auto`、固定高度或 `transform`。长表格横向滚动由 Table 自己处理；额外的滚动容器会影响表头停靠、固定列、键盘焦点和弹层定位。

### 标准列表模板（在已有业务脚本中使用）

```vue
<a-card title="记录列表">
  <template #extra>
    <a-button type="primary" @click="openCreate">新增记录</a-button>
  </template>

  <a-form class="filter-form" layout="vertical" @submit.prevent="applyFilters">
    <a-row :gutter="12" align="bottom">
      <a-col :xs="24" :sm="12" :xl="6">
        <a-form-item label="名称"><a-input v-model:value="filters.name" allow-clear /></a-form-item>
      </a-col>
      <a-col :xs="24" :sm="12" :xl="6">
        <a-form-item label="开始时间">
          <BusinessDatePicker v-model:value="filters.from" show-time format="YYYY-MM-DD HH:mm" />
        </a-form-item>
      </a-col>
      <a-col :xs="24" :sm="12" :xl="3">
        <a-form-item><a-button type="primary" html-type="submit" :loading="loading">查询</a-button></a-form-item>
      </a-col>
    </a-row>
  </a-form>

  <a-table :data-source="rows" row-key="id" :loading="loading" :pagination="false"
    :scroll="rows.length ? { x: 640 } : undefined">
    <a-table-column key="name" data-index="name" title="名称" />
    <a-table-column key="actions" title="操作" fixed="right" :width="88">
      <template #default="{ record }">
        <TableAction label="查看记录详情" text="详情" tone="view" @click="openDetail(record)" />
      </template>
    </a-table-column>
  </a-table>
  <a-button v-if="hasMore" class="more" :loading="loading" @click="loadMore">加载更多</a-button>
</a-card>
```

根据实际列宽决定是否需要 `scroll.x` 及其数值；示例不是所有列表的定宽。没有行操作就省略操作列。现成页面参考[运营充值记录](../project/web/src/modules/recharges/index.vue)和[用户邀请码](../project/web/src/modules/invites/index.vue)，优先借鉴同类页面的结构，不复制旧页的特例。

## 4. 筛选栏和输入控件

- 标准筛选容器是卡片内的 **`a-form.filter-form`**：共享样式提供 `--pro-subtle` 背景、内边距及与表格的间隔。不要另包深色框、加玻璃模糊或为每个控件涂不同底色。控件背景、边线和选中态交给 Ant 与材质层。
- 用 `a-row/a-col` 或现有 `.filter-grid` 二选一，避免两套网格叠用。桌面同排底部对齐、窄屏可换行，长选择器和日期字段给足列宽。标签放在 `a-form-item`，不要拿 placeholder 代替标签。
- **「查询」为纯文字的主题主按钮**，无搜索图标，随文字自然定宽，支持表单提交。只有实际提供重置时才放中性「重置」；清空、加载、禁用交给 Ant 公开 props，不手绘状态。`a-segmented` / `a-radio-group` / `a-tabs` 用来切换视图或互斥分类，不代替表单标签。
- 选择框的下拉宽度随选项内容展开，使用 Ant 的 `:dropdown-match-select-width="false"`。长选项可换行，浮层宽度不得超出视口。筛选框本身保持原有布局。该配置会关闭 Ant 的虚拟列表，超大选项集需单独评估性能并验证文字可读性。
- 业务日期输入用 `BusinessDatePicker`，沿用既有显示格式与值格式。标签、表头及提示里不额外写「上海时间」「UTC+8」；不要为改 UI 顺带改时间解析或查询契约。

## 5. 表格、分页和按钮

- 新列表使用 `a-table` 和稳定 `row-key`。表体是 `--pro-surface` **实底**，表头用 `--pro-subtle`，不在表体上叠磨砂、渐变或折射。列名简短并保持可扫读，长字段按情况换行或省略后提供可获取全文的详情/提示；不要一律 `nowrap`。金额、积分、计数等适合右对齐并使用等宽数字，不改业务格式化规则。
- 表格悬停使用共享的浅层表面色，固定列与普通列保持同一行底色。选中行保留共享选中色；业务页不单独覆盖固定列悬停色。
- 只有在列确实过宽时才设置 `scroll.x`；对长 ID、动作列等关键列明确宽度，未放得下时让表格自身横滚，不让整页横滚。有行操作时将「操作」列 `fixed="right"`，给足显示按钮文案的宽度；不要用自写 CSS 模拟固定列。
- 页面表头由[工作台表头机制](../project/web/src/layouts/workspace-table-header.ts)统一停靠到顶栏，并跟随横向滚动。普通正文表格不自行启用 Ant `sticky`、自造吸顶表头或再套独立纵向滚动区。弹窗、抽屉、展开行和嵌套表格不占用页面顶栏；图表明细或明确的内部滚动区可标 `data-local-table-scroll`，不要给普通表格加此标记规避共享样式。
- 空表保留表头，用全局「暂无数据」或更具体的空文本；不要用大图替换整张表。加载中保留表结构，按首读或刷新情况给 `loading`；请求失败与查无记录必须能区分。分页只留一个入口，游标列表用 `.more`，页码列表用 Ant Pagination，不同时挂两种。

| 操作语义 | 表格内 | 表格外 |
| --- | --- | --- |
| 查看、详情 | `TableAction tone="view"`（中性玻璃描边） | 普通详情入口可用 `a-button type="link" class="action-view"` |
| 新增、启用、配置、保存、查询 | `TableAction tone="primary"` | `a-button type="primary"` |
| 删除、下架、退款、冲正等危险操作 | `TableAction tone="danger"` | `a-button danger`；危险确认用 `type="primary" danger` |
| 取消、重置、加载更多等辅助操作 | 不额外占用常驻行操作，确有需要时沿用语义组件 | 默认按钮，不涂主色 |

行操作必须有可见文字，不用裸链接或只放图标；`label` 能独立说明操作，`text` 可缩为「详情」等短文案。相邻操作使用小间距（现有列表常用 `a-space :size="6"`）。按钮不手写蓝/红色，不用固定宽度凑齐；图标按钮需有可访问名称，明确的通栏按钮除外。状态用 `a-tag` 或业务现有状态组件，同时给文字，不只靠颜色区分。

## 6. 视觉风格：主题、玻璃与动效

### 主题与玻璃

- 默认深色；用户可切换浅色或跟随系统。只用共享 token，不按明暗主题在每个页面分写十六进制颜色。页面底色 `--pro-page`，可读表面 `--pro-surface`，内嵌弱层级 `--pro-subtle`，浮层实底回退 `--pro-elevated`，主文/辅助文字 `--pro-text` / `--pro-muted`，分割和控件边线分别用 `--pro-line` / `--pro-control-line`。
- 材质层负责卡片、浮层、按钮和分段控件的高光、边线、阴影和圆角。采用带 `title` 的 `a-card` 就能获得共享外观；定制指标卡确有需要才用 `--material-surface` / `--material-inset` 等组合，不给通用组件另叠“毛玻璃”。共享材质的常见圆角是外层 **22 px**、内嵌层 **14 px**；普通 Card 基础样式与材质覆盖分层，不把任一值硬编码回业务页面。
- 浅色卡片使用共享的浅灰阅读表面，保留轻微玻璃高光。用户端和运营端共用该配色，表格数据、按钮与浮层保留各自的表面规则。深色主题及减少透明度、强制颜色的回退继续独立处理。
- 浅色抽屉使用共享的浅色半透明表面和轻微背景模糊，降低纯白亮度并避免背后文字干扰阅读；深色抽屉保留独立材质。用户端和运营端使用同一规则。
- 侧栏/顶栏的折射是布局现成实现，不复制到卡片、表格、表单、图表或文字。浮层与正文是不同层级，浮层透明度、模糊及遮罩由共享材质管理；命中减少透明度、强制颜色或浏览器不支持背景模糊时仍应可读。不要使用整块 `opacity` 模拟玻璃，文字也会变淡。
- Modal、Drawer、Select 下拉、日期面板、Popover、Tooltip 可能挂载在 `body`。公共材质从 `:root[data-workspace-glass]` 作用，不依赖 `#app` 或业务页的 `scoped` 祖先。默认不改弹层挂载点、不加私有 `z-index`，先解决真实定位或裁切问题。

### 页面入场、表格与标签页动效

- 生成任务和运营模型测试的进度使用[共享进度组件](../project/web/src/components/SmoothProgress.vue)。已知进度平滑过渡到实际百分比，未知进度循环移动且不显示虚构百分比。开启减少动态效果时显示静态进度；未知进度保留静态标记和状态文字。

- 工作台的骨架屏和入场由[共享布局](../project/web/src/layouts/WorkspaceLayout.vue)与[卡片动效](../project/web/src/layouts/workspace-motion.ts)处理。页面级骨架延后 **180 毫秒**出现，内容就绪后并行退出。卡片首次进入视口时，整体用 **320 毫秒**缓动上移 **12 px**，前 **80 毫秒**完成外层淡入。卡内区块从第 **90 毫秒**开始，按阅读顺序相隔 **55 毫秒**依次上移 **8 px**，每块历时 **220 毫秒**。卡内额外错峰最多 **220 毫秒**，同批外框相隔 **70 毫秒**、额外错峰最多 **350 毫秒**；超出上限的区块仍入场，不直接跳过。目录承载卡与内部条目卡各自入场，但条目卡等承载卡的外框位移结束后才开始，避免三层叠加。此处是卡片级动效，不给整页或数据行增加位移。
- 标准 Card 自动识别卡头、筛选表单与结果表格；其他独立外框可标记 `data-workspace-reveal="surface"`，稳定的内部阅读区块可标记 `data-workspace-reveal="content"`，自定义筛选或结果也可标记 `filters` / `results`。目录用稳定的 `data-workspace-collection` 容器接收首批异步卡片，首读结束（包括空结果或错误）后设置 `data-workspace-collection-settled`。卡片不会因轮询、查询、筛选或替换结果重新入场；首读、刷新尽量保留可读内容和原布局。聚焦待入场的区块时立即显示；开启减少动态效果时不执行或立即停止入场，同一页面不补播。
- 异步目录的分类标签栏可用 `data-workspace-reveal="tab-strip"` 只让标签栏随首批卡片入场，不移动整个标签面板；同期挂载的说明可用 `collection-block`。若首读会替换整个卡内组件，可在稳定外框上使用 `data-workspace-surface-pending` 推迟首次入场，加载占位不隐藏；首读结束移除标记，后续查询不重新登记。

- [共享数据动效](../project/web/src/layouts/workspace-data-motion.ts)用于用户端、运营端正文和弹层。**先显示表格框架，数据行进入可见区域、加载遮罩消失且容器入场结束后，再从上到下淡入**：每行错开 **65 毫秒**，延迟上限 **650 毫秒**，淡入 **270 毫秒**。只改变透明度，不移动表头、不改变行高或固定列。翻页、筛选和轮询出现的新记录可入场，已显示的同行更新不重播。Ant 表格自动接入；原生业务表格的动态数据行标 `data-workspace-data-row`，静态说明表格和空占位行不参加。
- 切换标签时，新面板进入可见区域后淡入 **180 毫秒**，再播放面板内的数据行。Ant 标签面板自动接入；独立渲染的内容区用 `:data-workspace-tab-content="当前视图键"`。数据行和标签页淡入不随系统减少动态效果关闭；键盘焦点进入等待或播放中的内容时立即显示，不阻断操作。卡片级动效仍遵循原有的系统辅助设置。

## 7. 弹窗、抽屉与反馈

- **Modal** 用于短确认、短表单、简单详情；**Drawer** 用于字段较多的详情或上下文编辑；有复杂长流程时优先做独立页面。短弹窗沿用默认宽度，需要宽内容时使用受视口限制的宽度；窄屏检查长文案、长 ID 和操作按钮换行。
- 玻璃弹窗关闭时面板缩小并淡出，遮罩同步淡出，历时 160 毫秒。关闭通过 `open` 控制，正文与标题保留至退场结束。双端通过[共享弹层处理](../project/web/src/components/dialog-presence.ts)保留关闭中的内容，结束后释放；条件挂载的弹层组件使用 `DialogHost`。Modal 的清理时机为 `afterClose`，Drawer 为 `afterOpenChange(false)`。开启减少动态效果时不播放该动画。
- 所有 Ant Modal 由[共享弹窗样式](../project/web/src/styles/modal-viewport.css)限制在视口内，四周保留 16 px。长正文在弹窗内部纵向滚动，标题和底部操作保持可见。用户端和运营端共用此规则。 自定义操作放在 Modal 的 footer 插槽，表单提交按钮通过表单关联保留提交行为。没有操作时隐藏空底栏。
- 标题放在组件标题位置，主体只放说明、告警、字段或详情；操作放默认 footer 或显式操作组，不两头重复。如果自定义表单操作，保证只有一个提交入口，取消为中性，保存或危险确认的语义清楚；长内容滚主体，不把主要按钮埋在滚动区底部。复用 Ant 的焦点管理，不自造遮罩。
- 表单、弹窗、抽屉内独立内容块显式留白：**条件出现的错误、警告、说明与后续操作组垂直间隔至少 14 CSS px**。在同一个内容容器用 `display: grid; gap: 14px`，或在两块之间设明确边距；`gap` 和已有默认边距不要重复叠加。全局只对浮层正文直接相邻的元素做兜底，表单内部、插槽嵌套及自定义堆叠仍须自己保证间距。参考[充值订单详情](../project/web/src/modules/recharges/WechatOrderDetails.vue)。
- 字段校验贴近字段；阻断性的上下文错误用 `a-alert`，页面操作级成功/失败使用[共享通知](../project/web/src/components/feedback/notify.ts)，不同时重复弹 toast 和相同文字横幅。只读说明用正文或辅助色；需要用户立即处理的错误才用危险色。

## 8. 自查与验收

开工先找同类页面，确认使用的 Ant 组件、默认尺寸、Card 内部顺序和浮层形式。交付前逐项检查；AI 也应在交付说明里明确哪些实际验证、哪些没验。

- [ ] 普通页无私有主题、重复字号或控件尺寸；登录、两端概览的标准尺寸不被影响。
- [ ] Card、筛选、表格、页尾结构一致；控件对齐且查询为纯文本；整页无横向溢出。
- [ ] 浅色、深色和减少透明度/强制颜色下文字、表头、下拉、弹窗可读；主操作、危险操作、禁用态容易区分。
- [ ] 桌面和窄屏（建议至少测 **1280 / 390 CSS px**），浏览器 100% 下查看；有密度改动时补测用户常用的 90%，不要求用户靠缩放修布局。
- [ ] 正常、有数据、空结果、首次加载、刷新、错误、长内容和按钮禁用都有相应界面；长错误与按钮间至少 14 px。
- [ ] 表格横滚、固定操作列和顶栏表头停靠可用，窄屏仍能打开导航；弹窗、抽屉的表格不抢顶栏。
- [ ] 表格先显示框架，滚到数据行时才按顺序淡入；切换标签时内容重新入场，轮询更新已显示的行不重播。可用[浏览器数据动效回归](../project/web/test/browser-data-motion.mjs)验证触发时机。
- [ ] 键盘可提交或触发操作，焦点可见、关闭浮层后回到合理位置；状态不只靠颜色，图标按钮有名称。切页、快速加载和减少动态效果下无闪烁或空白卡死。
- [ ] 共享样式改动复核用户端和运营端，不只看被改页面。运行相关回归、类型检查和构建；单测和构建不能替代浏览器视觉验收。

已有定位入口：[前端架构回归](../project/web/test/frontend-architecture.test.mjs)、[表格与筛选回归](../project/web/test/sticky-query.test.mjs)、[弹层间距回归](../project/web/test/dialog-spacing.test.mjs)、[主题回归](../project/web/test/theme.test.mjs)、[页面动效回归](../project/web/test/workspace-motion.test.mjs)。修改共享默认值时，同步更新本规范和相关回归，不另建互相冲突的规则表。
