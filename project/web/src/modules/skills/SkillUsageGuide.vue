<script setup lang="ts">
const example = JSON.stringify({
  model_id: '<从平台模型目录选择文本模型>',
  capability: 'text',
  skill: { stage: 'storyboard', option_ids: ['story.wuxia'] },
  body: { stream: true, messages: [{ role: 'user', content: '将以下剧本整理为分镜：……' }] },
}, null, 2)
const stages = [
  ['outline', '故事大纲', 'story'], ['entities', '实体提取', '无手选项'],
  ['script', '写剧本／整理剧本', 'story'], ['storyboard', '剧本转分镜', 'story、cinema'],
  ['derivatives', '衍生资产', '无手选项'], ['asset_prompt', '资产提示词', 'art、era；另填 asset_kind'],
  ['video_prompt', '视频提示词精修', 'video_profile、story、cinema'],
]
</script>

<template>
  <a-collapse class="skill-guide" :bordered="false">
    <a-collapse-panel key="guide" header="使用说明与 API 接入（Wails / 其他平台）">
      <h3>1. 在工作台管理 Skill</h3>
      <p>在“分类与预览”中查看分类、适用功能、手册和样图。上传自定义 Skill 时填写分类、标题、使用建议、Markdown 和适用功能，可附样图。保存后，客户端重新获取该阶段的选项；只有依赖手册齐备的选项才会出现在调用目录中。</p>
      <p>编辑共用手册会影响所有引用它的新调用。“调用记录”可检查任务使用的阶段、选项和手册版本；有调用记录表示已随任务提交，最终成功与扣费仍以任务状态为准。</p>
      <h3>2. 选择鉴权方式</h3>
      <p>已有用户登录：使用用户 access token，请求前缀为 <code>/api/v1</code>。独立客户端：使用平台 API Key，请求前缀为 <code>/v1</code>。两者均发送 <code>Authorization: Bearer &lt;凭证&gt;</code>。运营会话只用于工作台管理，不交给外部客户端。</p>
      <h3>3. 获取阶段与选项</h3>
      <p><code>GET /v1/skills/stages</code> 获取阶段；<code>GET /v1/skills/options?stage=storyboard</code> 获取选项。响应均为 <code>{"items":[...]}</code>；选项含 <code>id、kind、label、preview_url?</code>。以实际返回 ID 提交，不传手册文件名。样图需使用同一平台源和凭证单独读取。</p>
      <div class="guide-table"><table><thead><tr><th>stage</th><th>功能</th><th>可选分类</th></tr></thead><tbody><tr v-for="row in stages" :key="row[0]"><td v-for="cell in row" :key="cell">{{ cell }}</td></tr></tbody></table></div>
      <h3>4. 提交文本生成</h3>
      <p><code>POST /v1/generations</code>，发送 <code>Content-Type: application/json</code>、Bearer 鉴权和每次逻辑任务唯一的 <code>Idempotency-Key</code>。请求示例：</p>
      <pre>{{ example }}</pre>
      <p>每种分类最多选一项。<code>asset_prompt</code> 另填 <code>skill.asset_kind</code>，例如 character、scene、prop。整理现成剧本可传 <code>skill.source_mode: "script"</code>。目录查询不产生模型用量，生成按所选文本模型计费，需满足会员、余额及 Key 模型权限。</p>
      <h3>5. 读取结果与接入 Wails</h3>
      <p>Wails 建议由 Go 层保管凭证、发起 HTTP POST 并解析 SSE，再把文本增量和完成状态通知 WebView。按空行拆 SSE 帧，用 choices[].delta 更新文字；收到 [DONE] 后继续读平台 event: result 或 event: error，未收到平台终态时保留任务并标记待确认。</p>
      <p>Skill 用来生成或精修文字。需要出图、出视频时，将确认后的文字用于独立媒体请求：先读取模型报价参数，再报价并提交媒体任务；媒体请求不传 skill。视频协议选项不代表已经选择视频生成模型。</p>
      <p>网络中断重试应保留原幂等键、凭证和完整请求。422 SKILL_OPTION_UNAVAILABLE 时刷新选项并重新确认；401 检查凭证；409 检查幂等冲突。普通客户端不能获取私有手册正文。</p>
    </a-collapse-panel>
  </a-collapse>
</template>

<style scoped>
.skill-guide { margin-bottom: 20px; background: var(--pro-tint); }
h3 { margin: 18px 0 8px; font-size: 14px; }
p { line-height: 1.8; }
pre { overflow: auto; padding: 16px; border-radius: 8px; background: var(--pro-bg); }
code { overflow-wrap: anywhere; }
.guide-table { overflow-x: auto; }
table { width: 100%; border-collapse: collapse; }
th, td { padding: 8px 12px; border-bottom: 1px solid var(--pro-line); text-align: left; }
</style>
