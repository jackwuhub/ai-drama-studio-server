<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import type { ApiClient } from '../../api/client'
import type { SkillCatalogCategory } from '../../api/types'

const props = defineProps<{ api: Pick<ApiClient, 'skillRehearsal'>; categories: SkillCatalogCategory[] }>()
defineEmits<{ close: [] }>()
const scenarios = [
  { value: 'photo', label: '定稿摄影', stage: 'storyboard', phase: 'photography', kinds: ['cinema'] },
  { value: 'scene', label: '场景设定图', stage: 'asset_prompt', asset_kind: 'scene', kinds: ['art', 'era', 'cinema'] },
  { value: 'character', label: '角色设定图', stage: 'asset_prompt', asset_kind: 'character', kinds: ['art', 'era'] },
  { value: 'prop', label: '道具设定图', stage: 'asset_prompt', asset_kind: 'prop', kinds: ['art', 'era'] },
  { value: 'refine', label: '定稿视频提示词精修', stage: 'video_prompt', phase: 'locked_refinement', kinds: ['video_profile'] },
]
const selection = ref('photo')
const scenario = computed(() => scenarios.find(item => item.value === selection.value) ?? scenarios[0])
const choices = ref<Record<string, string>>({})
const result = ref<Awaited<ReturnType<ApiClient['skillRehearsal']>>>()
const error = ref('')
const busy = ref(false)
let active: AbortController | undefined
watch(selection, () => { choices.value = {}; result.value = undefined; error.value = '' })
function options(kind: string) {
  const stage = scenario.value?.stage
  return (props.categories.find(item => item.id === kind)?.items ?? []).filter(item => item.stages.some(s => s.id === stage && s.available)).map(item => ({ value: item.id, label: item.label }))
}
async function run() {
  if (!scenario.value || busy.value) return
  const { stage, phase, asset_kind, kinds } = scenario.value
  busy.value = true
  error.value = ''
  result.value = undefined
  const { signal } = active = new AbortController()
  try {
    const current = await props.api.skillRehearsal({ stage, phase, asset_kind, option_ids: kinds.map(kind => choices.value[kind]).filter(Boolean) }, signal)
    if (!signal.aborted) result.value = current
  } catch (cause) {
    if (!signal.aborted) error.value = cause instanceof Error ? cause.message : '暂时无法复测'
  } finally {
    if (!signal.aborted) busy.value = false
  }
}
onBeforeUnmount(() => active?.abort())
</script>

<template>
  <a-modal :open="true" title="Skill 装配复测" :footer="null" width="min(760px, calc(100vw - 32px))" @cancel="$emit('close')">
    <div class="rehearsal-body">
      <p>只核对实际读取的手册和片段，不提交模型任务、不扣积分。</p>
      <a-select v-model:value="selection" :disabled="busy" :options="scenarios" aria-label="复测场景" />
      <a-select v-for="kind in scenario?.kinds ?? []" :key="kind" v-model:value="choices[kind]" :disabled="busy" :options="options(kind)" allow-clear :placeholder="`可选：${categories.find(item => item.id === kind)?.label ?? kind}`" />
      <a-button type="primary" :loading="busy" @click="run">运行复测</a-button>
      <a-alert v-if="error" type="error" :message="error" show-icon />
      <section v-if="result">
        <p>命中 {{ result.manuals.length }} 份手册 · 装配 {{ result.assembled_bytes }} 字节</p>
        <ul><li v-for="(manual, index) in result.manuals" :key="index">{{ manual.path }} · 修订 {{ manual.revision }}<span v-if="manual.part"> · {{ manual.part }}</span></li></ul>
      </section>
    </div>
  </a-modal>
</template>

<style scoped>
.rehearsal-body { display: grid; gap: 16px; overflow-wrap: anywhere; }
.rehearsal-body p { margin: 0; }
.rehearsal-body ul { margin-top: 16px; }
</style>
