<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, ref, watch } from 'vue'
import type { ApiClient } from '../../api/client'
import type { WorkspaceState } from '../../workspace/use-workspace'
import SkillOptionTile from './SkillOptionTile.vue'
import SkillLibraryModal from './SkillLibraryModal.vue'
import { wailsVideoProfile } from './wails-video-profile.ts'

const props = defineProps<{ state: WorkspaceState }>()
type Scope = Parameters<ApiClient['skillSceneOptions']>[0]
type Option = Awaited<ReturnType<ApiClient['skillSceneOptions']>>['items'][number]
type Result = Awaited<ReturnType<ApiClient['skillRehearsal']>>
const scenes = [
  { value: 'outline', label: '故事大纲', stage: 'outline' },
  { value: 'script', label: '编剧', stage: 'script' },
  { value: 'entities', label: '基础实体设计', stage: 'entities' },
  { value: 'derivatives', label: '衍生资产', stage: 'derivatives' },
  { value: 'draft', label: '直接分镜初稿', stage: 'storyboard', phase: 'draft' },
  { value: 'photography', label: '定切点摄影', stage: 'storyboard', phase: 'photography' },
  { value: 'direct', label: '组内摄影切镜', stage: 'storyboard', phase: 'direct_photography' },
  { value: 'character', label: '角色设定图', stage: 'asset_prompt', asset_kind: 'character' },
  { value: 'scene', label: '场景设定图', stage: 'asset_prompt', asset_kind: 'scene' },
  { value: 'prop', label: '道具设定图', stage: 'asset_prompt', asset_kind: 'prop' },
  { value: 'video', label: '定稿视频提示词精修', stage: 'video_prompt', phase: 'locked_refinement' },
]
const sources = [
  { value: 'novel', label: '小说／故事改编' }, { value: 'idea', label: '一句话灵感' },
  { value: 'poem', label: '诗歌／歌词' }, { value: 'news', label: '新闻／真实事件' },
  { value: 'sequel', label: '续写／下一季' }, { value: 'script', label: '成品剧本' },
]
const projectGroups = [
  { kind: 'art', label: '画风' }, { kind: 'cinema', label: '摄影风格' },
  { kind: 'era', label: '时代基准' }, { kind: 'story', label: '题材' },
]
const project = reactive<Record<string, string>>({ art: 'art.photoreal-filmic', cinema: 'cinema.nolan-imax', era: '', story: 'story.drama' })
const videoChoice = ref('auto')
const provider = ref('')
const model = ref('')
const selection = ref('outline')
const source = ref('novel')
const episode = ref<number | null>(1)
const options = ref<Option[]>([])
const catalogLoading = ref(false)
const error = ref('')
const optionsFailed = ref(false)
const busy = ref(false)
const result = ref<Result>()
const library = ref<{ path?: string }>()
let query: AbortController | undefined
let preview: AbortController | undefined
const scene = computed(() => scenes.find(item => item.value === selection.value) ?? scenes[0]!)
const writing = computed(() => scene.value.stage === 'outline' || scene.value.stage === 'script')
const scope = computed<Scope>(() => ({
  stage: scene.value.stage, phase: scene.value.phase, asset_kind: scene.value.asset_kind,
  source_mode: writing.value ? source.value : undefined,
}))
const projectViews = computed(() => projectGroups.map(group => {
  const items = (props.state.skillCatalog?.categories.find(category => category.id === group.kind)?.items ?? []).filter(item => item.id.startsWith(group.kind + '.'))
  const visible = items.map(item => ({ id: item.id, label: item.label, preview_url: item.preview_url }))
  if (group.kind === 'era') visible.unshift({ id: '', label: '不锁定', preview_url: undefined })
  return { ...group, items: visible }
}))
const resolvedVideo = computed(() => videoChoice.value === 'auto' ? wailsVideoProfile(provider.value, model.value) : videoChoice.value.replace(/^video_profile\./, ''))
const configured = computed(() => ({ ...project, video_profile: resolvedVideo.value ? `video_profile.${resolvedVideo.value}` : '' } as Record<string, string>))
const selectedOptions = computed(() => options.value.filter(option => configured.value[option.kind] === option.id))
const remoteOptions = computed(() => selectedOptions.value)
const videoUnavailable = computed(() => scene.value.stage === 'video_prompt' && (!resolvedVideo.value || !selectedOptions.value.some(option => option.kind === 'video_profile')))
const unsupported = computed(() => [...new Set(options.value.map(option => option.kind))].filter(kind => configured.value[kind] && !selectedOptions.value.some(option => option.kind === kind)))
const videos = computed(() => [{ value: 'auto', label: '自动（跟随媒体供应商和型号）' }, ...options.value.filter(item => item.kind === 'video_profile').map(item => ({ value: item.id, label: item.label }))])

function clearPreview() {
  preview?.abort()
  busy.value = false
  result.value = undefined
}
async function loadOptions() {
  query?.abort()
  clearPreview()
  options.value = []
  error.value = ''
  optionsFailed.value = false
  catalogLoading.value = true
  const { signal } = query = new AbortController()
  try {
    const data = await props.state.api.skillSceneOptions(scope.value, signal)
    if (!signal.aborted) options.value = data.items
  } catch (cause) {
    if (!signal.aborted) {
      optionsFailed.value = true
      error.value = cause instanceof Error ? cause.message : '场景选项暂不可用'
    }
  } finally {
    if (!signal.aborted) catalogLoading.value = false
  }
}
watch(scope, () => void loadOptions(), { immediate: true })
watch(episode, clearPreview)
watch(project, clearPreview)
watch([videoChoice, provider, model], clearPreview)
async function run() {
  if (busy.value || catalogLoading.value || optionsFailed.value || unsupported.value.length || videoUnavailable.value) return
  clearPreview()
  error.value = ''
  busy.value = true
  const { signal } = preview = new AbortController()
  try {
    const data = await props.state.api.skillRehearsal({ ...scope.value,
      episode: scene.value.stage === 'script' && source.value !== 'script' ? episode.value ?? undefined : undefined,
      option_ids: remoteOptions.value.map(item => item.id),
    }, signal)
    if (!signal.aborted) result.value = data
  } catch (cause) {
    if (!signal.aborted) error.value = cause instanceof Error ? cause.message : '手册预览暂不可用'
  } finally {
    if (!signal.aborted) busy.value = false
  }
}
onBeforeUnmount(() => { query?.abort(); preview?.abort() })
</script>

<template>
  <div class="skill-preview">
    <section class="preview-content" aria-labelledby="skill-project-heading" data-workspace-reveal="collection-block" :data-workspace-surface-pending="!state.skillCatalog && !state.skillCatalogError ? '' : undefined">
      <header class="section-heading preview-heading">
        <h2 id="skill-project-heading">项目配置</h2>
        <a-button @click="library = {}">查看全部手册</a-button>
      </header>
      <div class="preview-content">
        <p data-workspace-reveal="content">按 Wails 的顺序选择画风、摄影、时代与题材。配置保留在此预览中，不写回项目，也不会互相改选。</p>
        <a-alert v-if="state.skillCatalogError" type="error" :message="state.skillCatalogError" show-icon>
          <template #action><a-button @click="state.loadTab">重试</a-button></template>
        </a-alert>
        <a-skeleton v-else-if="state.busy && !state.skillCatalog" active />
        <fieldset v-for="group in projectViews" v-else :key="group.kind" class="choice-group" data-workspace-reveal="content">
          <legend>{{ group.label }}</legend>
          <div class="choice-grid">
            <SkillOptionTile v-for="item in group.items" :key="item.id" :item="item" :name="`skill-preview-${group.kind}`" :selected="project[group.kind] === item.id" :api="state.api" @select="id => project[group.kind] = id" />
          </div>
        </fieldset>
      </div>
    </section>
    <section class="preview-content preview-scene" aria-labelledby="skill-scene-heading" data-workspace-reveal="collection-block">
      <header class="section-heading preview-heading"><h2 id="skill-scene-heading">使用场景</h2></header>
      <div class="preview-content">
        <a-form layout="vertical" class="preview-fields" data-workspace-reveal="filters" @submit.prevent="run">
          <a-form-item label="场景" html-for="skill-preview-scene"><a-select id="skill-preview-scene" v-model:value="selection" :options="scenes" /></a-form-item>
          <a-form-item v-if="writing" label="来源方式" html-for="skill-preview-source"><a-select id="skill-preview-source" v-model:value="source" :options="sources" /></a-form-item>
          <a-form-item v-if="scene.stage === 'script' && source !== 'script'" label="集号" html-for="skill-preview-episode"><a-input-number id="skill-preview-episode" v-model:value="episode" :min="1" :max="10000" :precision="0" /></a-form-item>
          <a-form-item v-if="scene.stage === 'video_prompt'" label="提示词协议" html-for="skill-preview-video"><a-select id="skill-preview-video" v-model:value="videoChoice" :options="videos" :loading="catalogLoading" /></a-form-item>
          <a-form-item v-if="scene.stage === 'video_prompt' && videoChoice === 'auto'" label="媒体供应商" html-for="skill-preview-provider"><a-input id="skill-preview-provider" v-model:value="provider" placeholder="例如 minimax" /></a-form-item>
          <a-form-item v-if="scene.stage === 'video_prompt' && videoChoice === 'auto'" label="媒体型号" html-for="skill-preview-model"><a-input id="skill-preview-model" v-model:value="model" placeholder="例如 seedance-2.0" /></a-form-item>
        </a-form>
        <p v-if="scene.stage === 'video_prompt' && videoChoice === 'auto'">{{ resolvedVideo ? '按已填供应商和型号匹配协议。' : '未能解析协议。请输入可识别的供应商或型号，或手动选择；此处不查询桌面中转站。' }}</p>
        <p v-if="scene.stage === 'entities'">按当前题材、画风和时代预览基础实体设计的远程装配。</p>
        <p v-if="catalogLoading">正在查询此场景支持的配置…</p>
        <a-space v-else wrap><span>本次远程选项：</span><a-tag v-for="item in remoteOptions" :key="item.id">{{ item.label }}</a-tag><span v-if="!remoteOptions.length">无手选项</span></a-space>
        <a-alert v-if="unsupported.length" type="warning" message="当前配置在此场景的手册不可用，请重新选择。" show-icon />
        <a-alert v-if="error" type="error" :message="error" show-icon><template #action><a-button @click="loadOptions">重新读取选项</a-button></template></a-alert>
        <a-space wrap><a-button type="primary" :loading="busy" :disabled="catalogLoading || optionsFailed || Boolean(unsupported.length) || videoUnavailable" @click="run">预览手册引用</a-button><span class="preview-note">不调用模型、不扣费、不写调用记录。</span></a-space>
        <div v-if="result" class="preview-content" aria-live="polite">
          <p>{{ result.manuals.length ? `将引用 ${result.manuals.length} 份手册` : '此场景不注入额外手册' }} · 装配 {{ result.assembled_bytes }} 字节</p>
          <section class="preview-content" aria-label="回执预览">
            <h3 class="receipt-heading">回执预览</h3>
            <template v-if="result.manifest && result.manifest_headers">
              <pre class="receipt-value">{{ JSON.stringify(result.manifest, null, 2) }}</pre>
              <details>
                <summary>响应头原值</summary>
                <pre class="receipt-value">{{ Object.entries(result.manifest_headers).map(([name, value]) => `${name}: ${value}`).join('\n') }}</pre>
              </details>
            </template>
            <p v-else>此场景没有画风回执。请选择支持画风的场景和画风包。</p>
          </section>
          <ul v-if="result.manuals.length" class="preview-results">
            <li v-for="manual in result.manuals" :key="manual.path">
              <a-button type="link" @click="library = { path: manual.path }">{{ manual.path }}</a-button>
              <a-tag>{{ manual.part || '全文' }}</a-tag><span>{{ manual.source === 'override' ? '运营覆盖' : '内置' }} · 修订 {{ manual.revision }}</span>
            </li>
          </ul>
        </div>
      </div>
    </section>
    <DialogHost :open="!!(library)">
    <SkillLibraryModal v-if="library" :api="state.api" :initial-path="library.path" @close="library = undefined" />
    </DialogHost>
  </div>
</template>

<style scoped>
.skill-preview, .preview-content { display: grid; gap: 16px; min-width: 0; }
.preview-heading { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 8px; }
.preview-heading h2 { margin: 0; font-size: inherit; font-weight: 600; }
.preview-scene { border-top: 1px solid var(--pro-line); padding-top: 16px; }
.preview-content p { margin: 0; }
.preview-note { color: var(--pro-muted); }
.choice-group { border: 0; padding: 0; margin: 0; min-inline-size: 0; }
.choice-group legend { margin-bottom: 8px; }
.choice-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 90px), 1fr)); gap: 8px; padding: 4px; }
.preview-fields { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 220px), 280px)); gap: 12px; }
.preview-fields :deep(.ant-form-item) { margin: 0; }
.preview-results { display: grid; gap: 8px; padding: 0; margin: 0; list-style: none; }
.preview-results li { display: flex; align-items: baseline; flex-wrap: wrap; gap: 4px; overflow-wrap: anywhere; }
.preview-results :deep(.ant-btn-link) { white-space: normal; height: auto; padding-inline: 0; text-align: start; overflow-wrap: anywhere; }
.receipt-heading { margin: 0; font-size: inherit; font-weight: 600; }
.receipt-value { margin: 0; white-space: pre-wrap; overflow-wrap: anywhere; }
</style>
