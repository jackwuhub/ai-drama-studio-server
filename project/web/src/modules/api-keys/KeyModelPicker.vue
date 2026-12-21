<script setup lang="ts">
import { computed, ref, useId } from 'vue'
import type { Model } from '../../api/types'
import { formatBusinessNumber } from '../../shared/business-number.ts'
import KeyModelInfo from './KeyModelInfo.vue'
import { keyModelCategories, keyModelLimit, keyModelName, keyModelSelection, type KeyModelCategory } from './model-picker'

const props = defineProps<{ models: readonly Model[]; disabled?: boolean; emptyAllowlist?: boolean }>()
const selectedIds = defineModel<string[]>({ required: true })
const search = ref('')
const category = ref<KeyModelCategory>('all')
const headingId = useId()
const ids = computed(() => [...new Set(selectedIds.value)])
const selection = computed(() => keyModelSelection(props.models, ids.value, category.value, search.value))
const modelById = computed(() => new Map(selection.value.selected.map(model => [model.offering_id, model])))
const atModelLimit = computed(() => ids.value.length >= keyModelLimit)

function resetFilters() {
  search.value = ''
  category.value = 'all'
}

function addModel(id: string) {
  if (props.disabled || atModelLimit.value || !selection.value.available.some(model => model.offering_id === id)) return
  selectedIds.value = [...ids.value, id]
}

function removeModel(id: string) {
  if (props.disabled) return
  selectedIds.value = ids.value.filter(value => value !== id)
}
</script>

<template>
  <div class="model-picker">
    <section class="model-panel" :aria-labelledby="`${headingId}-available`">
      <header class="model-panel-header">
        <div class="model-panel-heading"><h4 :id="`${headingId}-available`">可加入模型</h4><span>{{ formatBusinessNumber(selection.available.length) }} 个可加入</span></div>
        <a-input v-model:value="search" allow-clear placeholder="搜索模型名称" aria-label="搜索可加入模型" @press-enter.prevent />
        <div class="model-filters" role="group" aria-label="按模型类型筛选">
          <a-button v-for="item in keyModelCategories" :key="item.value" size="small" :type="category === item.value ? 'primary' : 'default'" :aria-pressed="category === item.value" @click="category = item.value">{{ item.label }}</a-button>
        </div>
      </header>
      <div class="model-panel-list" role="region" aria-label="可加入模型列表" tabindex="0">
        <ul v-if="selection.visible.length" class="model-list">
          <li v-for="model in selection.visible" :key="model.offering_id" class="model-row">
            <KeyModelInfo :model="model" />
            <a-button size="small" :disabled="disabled || atModelLimit" :aria-label="`加入 ${keyModelName(model)}`" @click="addModel(model.offering_id)">加入</a-button>
          </li>
        </ul>
        <a-empty v-else :description="selection.available.length ? '没有匹配的可加入模型' : models.length ? '所有可用模型均已加入' : '当前暂无可加入的模型'" />
        <a-button v-if="selection.available.length && !selection.visible.length" type="link" @click="resetFilters">清除筛选</a-button>
      </div>
    </section>
    <section class="model-panel selected-panel" :aria-labelledby="`${headingId}-selected`">
      <header class="model-panel-header">
        <div class="model-panel-heading"><h4 :id="`${headingId}-selected`">已加入模型</h4><span :class="{ 'all-models-badge': !ids.length && !emptyAllowlist }" aria-live="polite">{{ ids.length ? `${ids.length} / ${keyModelLimit}` : emptyAllowlist ? '空白名单' : '全部模型' }}</span></div>
        <p class="picker-hint">搜索和筛选不会改变已加入的模型。</p>
      </header>
      <div class="model-panel-list" :class="{ 'is-empty': !ids.length }" role="region" aria-label="已加入模型列表" tabindex="0">
        <ul v-if="ids.length" class="model-list">
          <li v-for="(id, index) in ids" :key="id" class="model-row">
            <KeyModelInfo v-if="modelById.get(id)" :model="modelById.get(id)!" />
            <div v-else><strong>历史授权模型（第 {{ index + 1 }} 项）</strong><p class="picker-hint">当前不可用；移除并保存后无法重新加入，除非模型恢复可用。</p></div>
            <a-button size="small" type="text" :disabled="disabled" :aria-label="`移除 ${modelById.get(id) ? keyModelName(modelById.get(id)!) : `第 ${index + 1} 项历史授权模型`}`" @click="removeModel(id)">移除</a-button>
          </li>
        </ul>
        <a-empty v-else class="selected-empty" :description="emptyAllowlist ? '白名单为空，当前未授权任何模型。' : false" />
      </div>
    </section>
  </div>
  <a-alert v-if="atModelLimit" class="limit-note" type="info" show-icon :message="`每个 Key 的模型白名单最多可添加 ${keyModelLimit} 个模型，移除后可继续加入。`" />
</template>

<style scoped>
.picker-hint { margin: 0; color: var(--pro-muted); font-size: 13px; }
.model-picker { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 14px; margin-top: 12px; }
.model-panel { display: grid; grid-template-rows: auto minmax(0, 1fr); min-width: 0; height: clamp(230px, 45vh, 440px); overflow: hidden; border: 1px solid var(--pro-line); border-radius: 10px; }
.model-panel-header { display: grid; gap: 10px; padding: 12px 14px; background: var(--pro-subtle); border-bottom: 1px solid var(--pro-line); }
.selected-panel .model-panel-header { background: var(--pro-tint); }
.model-panel-heading { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.model-panel-heading h4 { margin: 0; font-size: 14px; }
.model-panel-heading span { border-radius: 12px; padding: 2px 8px; background: var(--pro-surface); color: var(--pro-muted); font-size: 12px; }
.model-panel-heading .all-models-badge { padding: 3px 10px; border: 1px solid currentColor; background: color-mix(in srgb, var(--pro-good) 12%, var(--pro-surface)); color: var(--pro-good); font-size: 13px; font-weight: 700; }
.model-filters { display: flex; flex-wrap: wrap; gap: 6px; }
.model-panel-list { overflow: auto; overscroll-behavior: contain; padding: 0 14px; }
.model-panel-list.is-empty { display: grid; place-items: center; min-height: 112px; }
.selected-empty { margin: 0; }
.model-list { margin: 0; padding: 0; list-style: none; }
.model-row { display: grid; grid-template-columns: minmax(0, 1fr) auto; gap: 10px; align-items: center; padding: 10px 0; overflow-wrap: anywhere; }
.model-row + .model-row { border-top: 1px solid var(--pro-line); }
.limit-note { margin-top: 12px; overflow-wrap: anywhere; }
@media (max-width: 640px) {
  .model-picker { grid-template-columns: minmax(0, 1fr); }
  .model-panel { height: 250px; }
  .selected-panel { height: auto; }
  .selected-panel .model-panel-list { max-height: 180px; }
}
</style>
