<script setup lang="ts">
import { ref } from 'vue'
import { SKILL_LABEL_LIMIT, SKILL_SUGGESTION_LIMIT, skillCustomStageOptions } from '../../api/types'
import type { SkillCatalogItem, SkillCatalogUpdate, SkillCatalogUpload } from '../../api/types'

const props = defineProps<{
  item: SkillCatalogItem
  kind: SkillCatalogUpload['kind']
  submit: (id: string, input: SkillCatalogUpdate) => Promise<boolean>
}>()
const emit = defineEmits<{ close: [] }>()
const stageOptions = skillCustomStageOptions(props.kind)
const stages = ref(stageOptions.filter(({ value }) => props.item.stages.some(stage => stage.id === value)).map(({ value }) => value))
const label = ref(props.item.label)
const suggestion = ref(props.item.suggestion)
const submitting = ref(false)
const errorMessage = ref('')

function close() { if (!submitting.value) emit('close') }

async function save() {
  if (submitting.value) return
  submitting.value = true
  errorMessage.value = ''
  try {
    const name = label.value.trim(), usage = suggestion.value.trim()
    const selectedStages = stageOptions.filter(({ value }) => stages.value.includes(value)).map(({ value }) => value)
    const encoder = new TextEncoder()
    if (!selectedStages.length) throw new Error('请至少选择一项适用功能')
    if (!name || encoder.encode(name).length > SKILL_LABEL_LIMIT) throw new Error('请填写名称，最多 160 个 UTF-8 字节')
    if (!usage || encoder.encode(usage).length > SKILL_SUGGESTION_LIMIT) throw new Error('请填写推荐使用场景，最多 1024 个 UTF-8 字节')
    if (/\p{Cc}/u.test(name) || /\p{Cc}/u.test(usage)) throw new Error('名称和推荐使用场景不能包含换行或其他控制字符')
    if (await props.submit(props.item.id, { label: name, suggestion: usage, stages: selectedStages })) emit('close')
  } catch (error) {
    errorMessage.value = error instanceof Error ? error.message : '保存失败，请稍后重试'
  } finally { submitting.value = false }
}
</script>

<template>
  <a-modal :open="true" title="编辑 Skill" ok-text="保存" cancel-text="取消" :confirm-loading="submitting" :closable="!submitting" :mask-closable="!submitting" :keyboard="!submitting" :cancel-button-props="{ disabled: submitting }" @ok="save" @cancel="close">
    <a-alert v-if="errorMessage" class="edit-error" type="error" :message="errorMessage" show-icon />
    <a-form layout="vertical" :disabled="submitting" @finish="save">
      <a-form-item label="名称" html-for="skill-edit-label" required>
        <a-input id="skill-edit-label" v-model:value="label" placeholder="最多 160 个 UTF-8 字节" />
      </a-form-item>
      <a-form-item label="推荐使用场景（展示用）" html-for="skill-edit-suggestion" required>
        <a-input id="skill-edit-suggestion" v-model:value="suggestion" placeholder="单行，最多 1024 个 UTF-8 字节" />
      </a-form-item>
      <a-form-item label="适用功能" extra="至少选择一个适用阶段。" required>
        <a-checkbox-group v-model:value="stages" :options="stageOptions" role="group" aria-label="适用功能" />
      </a-form-item>
    </a-form>
  </a-modal>
</template>

<style scoped>
.edit-error { margin-bottom: 16px; }
</style>
