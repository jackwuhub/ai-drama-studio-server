<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { ApiError } from '../../api/client'
import { SKILL_CUSTOM_KINDS, SKILL_MARKDOWN_LIMIT } from '../../api/types'
import type { SkillCatalogItem, SkillCatalogUpload, SkillManual } from '../../api/types'
import { formatBusinessNumber } from '../../shared/business-number.ts'
import type { WorkspaceState } from '../../workspace/use-workspace'
import SkillCatalogCard from './SkillCatalogCard.vue'
import SkillCatalogEditModal from './SkillCatalogEditModal.vue'
import SkillCatalogUploadModal from './SkillCatalogUploadModal.vue'
import { renderManualMarkdown } from './manual-markdown'

const props = defineProps<{ state: WorkspaceState }>()
const selection = ref('')
const categories = computed(() => props.state.skillCatalog?.categories ?? [])
const activeCategory = computed(() => categories.value.find(category => category.id === selection.value) ?? categories.value[0])
const uploadOpen = ref(false)
const editing = ref<{ item: SkillCatalogItem; kind: SkillCatalogUpload['kind'] }>()
const manualItem = ref<SkillCatalogItem>()
const manuals = ref<SkillManual[]>([])
const renderedManuals = computed(() => manuals.value.map(manual => ({
  ...manual,
  html: manual.available && manual.markdown ? renderManualMarkdown(manual.markdown) : '',
})))
const manualError = ref('')
const manualLoading = ref(false)
const manualDraft = ref<{ index: number; key: string; version: string; markdown: string }>()
const manualSaving = ref(false)
const manualConflict = ref(false)
const manualEditError = ref('')
const manualSaved = ref(false)
let manualRequest: AbortController | undefined

function openEdit(item: SkillCatalogItem, categoryId: string) {
  const kind = SKILL_CUSTOM_KINDS.find(kind => kind === categoryId)
  if (kind && item.editable === true && !props.state.busy) editing.value = { item, kind }
}

function closeManuals() {
  manualRequest?.abort()
  manualRequest = undefined
  manualItem.value = undefined
  manuals.value = []
  manualError.value = ''
  manualLoading.value = false
  manualSaving.value = false
  manualSaved.value = false
  cancelManualEdit()
}
async function refreshManuals() {
  const item = manualItem.value, signal = manualRequest?.signal
  if (!item || !signal) return
  manualError.value = ''
  manualLoading.value = true
  try {
    const result = await props.state.viewSkillManuals(item.id, signal)
    if (!signal.aborted) manuals.value = result
  } catch (error) {
    if (!signal.aborted) manualError.value = error instanceof Error ? error.message : '暂时无法读取手册，请重试'
  } finally {
    if (!signal.aborted) manualLoading.value = false
  }
}
function openManuals(item: SkillCatalogItem) {
  closeManuals()
  manualItem.value = item
  manualRequest = new AbortController()
  return refreshManuals()
}
function isEditableManual(manual: SkillManual): manual is SkillManual & { manual_key: string; version: string } {
  return manual.available && manual.editable === true && typeof manual.manual_key === 'string' && !!manual.manual_key &&
    typeof manual.version === 'string' && !!manual.version
}
function editManual(manual: SkillManual, index: number) {
  if (manualDraft.value || !isEditableManual(manual)) return
  manualSaved.value = false
  manualDraft.value = { index, key: manual.manual_key, version: manual.version, markdown: manual.markdown ?? '' }
}
function cancelManualEdit() {
  manualDraft.value = undefined
  manualConflict.value = false
  manualEditError.value = ''
}
async function reloadConflictingManual() {
  const item = manualItem.value, draft = manualDraft.value, signal = manualRequest?.signal
  if (!item || !draft || !signal || manualSaving.value || !manualConflict.value) return
  manualSaving.value = true
  try {
    const latest = await props.state.viewSkillManuals(item.id, signal)
    if (signal.aborted) return
    const index = latest[draft.index]?.manual_key === draft.key ? draft.index : latest.findIndex(manual => manual.manual_key === draft.key)
    const manual = latest[index]
    if (!manual || !isEditableManual(manual)) throw new Error('手册已不存在或不可编辑。请复制需要保留的草稿后关闭窗口。')
    manuals.value = latest
    draft.index = index
    draft.version = manual.version
    manualConflict.value = false
    manualEditError.value = '已读取最新手册，草稿仍保留。请对照下方当前版本，合并修改后再保存。'
  } catch (error) {
    if (!signal.aborted) manualEditError.value = error instanceof Error ? error.message : '读取最新手册失败，请重试'
  } finally {
    if (!signal.aborted) manualSaving.value = false
  }
}
async function saveManual() {
  const item = manualItem.value, draft = manualDraft.value, signal = manualRequest?.signal
  if (!item || !draft || !signal || manualSaving.value || manualConflict.value) return
  manualEditError.value = ''
  if (!draft.markdown.trim()) { manualEditError.value = 'Markdown 手册内容不能为空'; return }
  if (draft.markdown.includes('\0')) { manualEditError.value = 'Markdown 手册不能包含空字符'; return }
  if (new TextEncoder().encode(draft.markdown).length > SKILL_MARKDOWN_LIMIT) {
    manualEditError.value = 'Markdown 手册不能超过 256 KiB（UTF-8）'
    return
  }
  manualSaving.value = true
  try {
    await props.state.updateSkillManual(item.id, { manual_key: draft.key, version: draft.version, markdown: draft.markdown }, signal)
    if (!signal.aborted) {
      cancelManualEdit()
      manualSaved.value = true
      await refreshManuals()
    }
  } catch (error) {
    if (signal.aborted) return
    if (error instanceof ApiError && error.status === 409) {
      manualConflict.value = true
      manualEditError.value = '手册已被修改，草稿未保存。请读取最新版本后再合并修改。'
    } else manualEditError.value = error instanceof Error ? error.message : '保存手册失败，请重试'
  } finally {
    if (!signal.aborted) manualSaving.value = false
  }
}
onBeforeUnmount(closeManuals)
</script>

<template>
  <div class="catalog-toolbar" data-workspace-reveal="content">
    <p class="catalog-help">按分类查看各项 Skill 的推荐使用场景和适用功能。「可用」表示该阶段所需手册已配置，不代表每次调用都会触发；「待配置」表示所需手册未导入或尚未齐备。</p>
    <a-button type="primary" :disabled="state.busy" @click="uploadOpen = true">上传自定义 Skill</a-button>
  </div>
  <a-alert v-if="state.skillCatalogError" :message="state.skillCatalogError" class="catalog-error" type="error" show-icon>
    <template #action><a-button size="small" :disabled="state.busy" @click="state.loadTab">重试</a-button></template>
  </a-alert>
  <a-skeleton v-if="state.busy && !state.skillCatalog" active :paragraph="{ rows: 4 }" />
  <a-tabs v-else-if="activeCategory" :active-key="activeCategory.id" aria-label="Skill 分类" data-workspace-reveal="tab-strip" @change="selection = String($event)">
    <a-tab-pane v-for="category in categories" :key="category.id" :tab="`${category.label}（${formatBusinessNumber(category.items.length)}）`">
      <template v-if="category.id === activeCategory.id">
        <p v-if="category.description" class="catalog-description" data-workspace-reveal="collection-block">{{ category.description }}</p>
        <ul v-if="category.items.length" class="catalog-grid">
          <li v-for="item in category.items" :key="`${item.id}:${item.preview_url ?? ''}`">
            <SkillCatalogCard :item="item" :api="state.api" :busy="state.busy" @manual="openManuals(item)" @edit="openEdit(item, category.id)" @remove="state.removeSkillCatalogItem(item.id)" />
          </li>
        </ul>
        <a-empty v-else description="此分类暂无条目" />
      </template>
    </a-tab-pane>
  </a-tabs>
  <a-empty v-else-if="!state.skillCatalogError" description="暂无 Skill 分类" />
  <SkillCatalogUploadModal v-if="uploadOpen" :categories="categories" :initial-kind="activeCategory?.id" :submit="state.uploadSkillCatalogItem" @close="uploadOpen = false" @uploaded="selection = $event" />
  <SkillCatalogEditModal v-if="editing" :item="editing.item" :kind="editing.kind" :submit="state.updateSkillCatalogItem" @close="editing = undefined" />
  <a-modal v-if="manualItem" :open="true" :title="`${manualItem.label} · 手册`" :footer="null" :closable="!manualSaving" :mask-closable="!manualDraft && !manualSaving" :keyboard="!manualSaving" width="min(880px, calc(100vw - 32px))" @cancel="!manualSaving && closeManuals()">
    <a-alert v-if="manualSaved" class="catalog-error" type="success" message="Markdown 手册已保存" show-icon />
    <a-skeleton v-if="manualLoading" active :paragraph="{ rows: 4 }" />
    <a-alert v-else-if="manualError" type="error" :message="manualError" show-icon>
      <template #action><a-button size="small" @click="refreshManuals">重试</a-button></template>
    </a-alert>
    <div v-else-if="manuals.length" class="catalog-manuals">
      <section v-for="(manual, index) in renderedManuals" :key="index" class="catalog-manual">
        <h3>{{ manual.name }} <a-tag :color="manual.available ? 'green' : 'default'">{{ manual.available ? '可用' : '待配置' }}</a-tag></h3>
        <p v-if="manual.condition">适用条件：{{ manual.condition }}</p>
        <div v-if="manualDraft?.index === index" class="manual-editor">
          <a-alert v-if="manual.shared" type="warning" message="保存会影响所有引用此手册的功能或选项。" show-icon />
          <label for="skill-manual-markdown">Markdown 手册</label>
          <a-textarea id="skill-manual-markdown" v-model:value="manualDraft.markdown" :rows="9" :disabled="manualSaving" spellcheck="false" />
          <a-alert v-if="manualEditError" :type="manualConflict ? 'warning' : 'info'" :message="manualEditError" show-icon />
          <div class="manual-actions">
            <a-button v-if="manualConflict" :loading="manualSaving" @click="reloadConflictingManual">读取最新版本</a-button>
            <a-button type="primary" :loading="manualSaving && !manualConflict" :disabled="manualConflict" @click="saveManual">保存手册</a-button>
            <a-button :disabled="manualSaving" @click="cancelManualEdit">取消编辑</a-button>
          </div>
          <p class="manual-preview-label">当前已保存的版本</p>
        </div>
        <a-button v-else-if="isEditableManual(manual)" class="manual-edit-button" size="small" :disabled="!!manualDraft || manualSaving" @click="editManual(manual, index)">编辑 Markdown</a-button>
        <div v-if="manual.html" class="catalog-markdown" v-html="manual.html" />
        <p v-else>{{ manual.available ? '暂无手册内容' : '手册尚未配置' }}</p>
      </section>
    </div>
    <a-empty v-else description="暂无关联手册" />
  </a-modal>
</template>

<style scoped>
.catalog-toolbar { display: flex; flex-wrap: wrap; align-items: flex-start; gap: 12px; margin-bottom: 16px; }
.catalog-help { flex: 1 1 340px; margin: 0; color: var(--pro-muted); }
.catalog-description { margin: 0 0 16px; color: var(--pro-muted); }
.catalog-error { margin-bottom: 16px; }
.catalog-grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 270px), 1fr)); gap: 16px; margin: 0; padding: 0; list-style: none; }
.catalog-grid > li { min-width: 0; }
.catalog-manuals { max-height: 65vh; overflow-y: auto; overflow-wrap: anywhere; }
.catalog-manual + .catalog-manual { margin-top: 16px; border-top: 1px solid var(--pro-line); padding-top: 16px; }
.manual-edit-button { margin-bottom: 10px; }
.manual-editor { display: grid; gap: 8px; }
.manual-editor :deep(textarea) { font-family: ui-monospace, monospace; }
.manual-actions { display: flex; flex-wrap: wrap; gap: 8px; }
.manual-preview-label { margin: 0 0 4px; color: var(--pro-muted); }
.catalog-markdown { padding: 16px 20px; background: var(--pro-subtle); border: 1px solid var(--pro-line); border-radius: 8px; line-height: 1.7; overflow-x: auto; }
.catalog-markdown :deep(h1), .catalog-markdown :deep(h2), .catalog-markdown :deep(h3) { margin: 1em 0 .45em; line-height: 1.35; }
.catalog-markdown :deep(h1) { font-size: 1.45rem; }
.catalog-markdown :deep(h2) { font-size: 1.2rem; }
.catalog-markdown :deep(h3) { font-size: 1.05rem; }
.catalog-markdown :deep(:first-child) { margin-top: 0; }
.catalog-markdown :deep(pre) { padding: 12px; overflow-x: auto; background: var(--pro-raised); border-radius: 6px; }
.catalog-markdown :deep(code) { padding: 0 3px; background: var(--pro-raised); }
.catalog-markdown :deep(blockquote) { margin: 0 0 1em; padding-left: 12px; border-left: 3px solid var(--pro-accent-line); color: var(--pro-muted); }
.catalog-markdown :deep(table) { margin: 0 0 1em; border-collapse: collapse; }
.catalog-markdown :deep(th), .catalog-markdown :deep(td) { border: 1px solid var(--pro-line); padding: 6px 10px; text-align: left; }
.catalog-markdown :deep(th) { background: var(--pro-raised); }
</style>
