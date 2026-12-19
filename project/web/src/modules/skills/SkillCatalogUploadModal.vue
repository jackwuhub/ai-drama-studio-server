<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { SKILL_CUSTOM_KINDS, SKILL_LABEL_LIMIT, SKILL_MARKDOWN_LIMIT, SKILL_PREVIEW_LIMIT, SKILL_SUGGESTION_LIMIT, skillCustomStageOptions } from '../../api/types'
import type { SkillCatalogCategory, SkillCatalogUpload } from '../../api/types'
import { notify } from '../../components/feedback/notify'

const props = defineProps<{
  categories: SkillCatalogCategory[]
  initialKind?: string
  submit: (input: SkillCatalogUpload) => Promise<boolean>
}>()
const emit = defineEmits<{ close: []; uploaded: [kind: SkillCatalogUpload['kind']] }>()
const labels = { art: '画风', era: '时代基准', cinema: '摄影风格', story: '题材', video_profile: '视频提示词协议' }
const options = computed(() => SKILL_CUSTOM_KINDS.map(value => ({ value, label: props.categories.find(category => category.id === value)?.label ?? labels[value] })))
const kind = ref(SKILL_CUSTOM_KINDS.find(value => value === props.initialKind) ?? SKILL_CUSTOM_KINDS[0])
const stageOptions = computed(() => skillCustomStageOptions(kind.value))
const stages = ref(stageOptions.value.map(({ value }) => value))
const label = ref('')
const suggestion = ref('')
const markdownFile = ref<HTMLInputElement>()
const previewFile = ref<HTMLInputElement>()
const submitting = ref(false)

watch(stageOptions, options => {
  stages.value = options.map(({ value }) => value)
}, { flush: 'sync' })

function close() { if (!submitting.value) emit('close') }

async function encodePreview(file: File) {
  if (!file.size || file.size > SKILL_PREVIEW_LIMIT) throw new Error('样图大小必须大于 0 且不超过 8 MiB')
  const bytes = new Uint8Array(await file.arrayBuffer())
  const png = bytes.length >= 8 && [137, 80, 78, 71, 13, 10, 26, 10].every((value, index) => bytes[index] === value)
  const jpeg = bytes[0] === 255 && bytes[1] === 216 && bytes[2] === 255
  if (!png && !jpeg) throw new Error('样图仅支持 PNG 或 JPEG')
  const parts: string[] = []
  // Multiples of three keep padding confined to the final Base64 chunk.
  for (let i = 0; i < bytes.length; i += 24576) parts.push(btoa(String.fromCharCode(...bytes.subarray(i, i + 24576))))
  return parts.join('')
}

async function upload() {
  if (submitting.value) return
  submitting.value = true
  try {
    const name = label.value.trim(), usage = suggestion.value.trim(), category = kind.value
    const selectedStages = stageOptions.value.filter(({ value }) => stages.value.includes(value)).map(({ value }) => value)
    const encoder = new TextEncoder()
    if (!selectedStages.length) throw new Error('请至少选择一项适用功能')
    if (!name || encoder.encode(name).length > SKILL_LABEL_LIMIT) throw new Error('请填写名称，最多 160 个 UTF-8 字节')
    if (!usage || encoder.encode(usage).length > SKILL_SUGGESTION_LIMIT) throw new Error('请填写推荐使用场景，最多 1024 个 UTF-8 字节')
    if (/\p{Cc}/u.test(name) || /\p{Cc}/u.test(usage)) throw new Error('名称和推荐使用场景不能包含换行或其他控制字符')
    const file = markdownFile.value?.files?.[0]
    const preview = previewFile.value?.files?.[0]
    if (!file || !/\.(md|markdown)$/i.test(file.name)) throw new Error('请上传 .md 或 .markdown 手册文件')
    if (!file.size || file.size > SKILL_MARKDOWN_LIMIT) throw new Error('Markdown 文件大小必须大于 0 且不超过 256 KiB')
    const bytes = await file.arrayBuffer()
    let markdown: string
    try { markdown = new TextDecoder('utf-8', { fatal: true }).decode(bytes) }
    catch { throw new Error('Markdown 文件必须使用 UTF-8 编码') }
    if (!markdown.trim()) throw new Error('Markdown 手册内容不能为空')
    if (markdown.includes('\0')) throw new Error('Markdown 手册不能包含空字符')
    const input: SkillCatalogUpload = { kind: category, label: name, suggestion: usage, markdown, stages: selectedStages }
    if (preview) input.preview_base64 = await encodePreview(preview)
    if (await props.submit(input)) {
      emit('uploaded', category)
      emit('close')
    }
  } catch (error) {
    notify('error', error instanceof Error ? error.message : '上传失败，请稍后重试')
  } finally { submitting.value = false }
}
</script>

<template>
  <a-modal :open="true" title="上传自定义 Skill" ok-text="上传" cancel-text="取消" :confirm-loading="submitting" :closable="!submitting" :mask-closable="!submitting" :keyboard="!submitting" :cancel-button-props="{ disabled: submitting }" @ok="upload" @cancel="close">
    <a-form layout="vertical" :disabled="submitting" @finish="upload">
      <a-form-item label="分类" html-for="skill-upload-kind" required>
        <a-select id="skill-upload-kind" v-model:value="kind" :options="options" />
      </a-form-item>
      <a-form-item label="适用功能" extra="默认全选；至少选择一项。切换分类将重置选择。" required>
        <a-checkbox-group v-model:value="stages" :options="stageOptions" role="group" aria-label="适用功能" />
      </a-form-item>
      <a-form-item label="名称" html-for="skill-upload-label" required>
        <a-input id="skill-upload-label" v-model:value="label" placeholder="最多 160 个 UTF-8 字节" />
      </a-form-item>
      <a-form-item label="推荐使用场景（展示用）" html-for="skill-upload-suggestion" required>
        <a-input id="skill-upload-suggestion" v-model:value="suggestion" placeholder="单行，最多 1024 个 UTF-8 字节" />
      </a-form-item>
      <a-form-item label="Markdown 手册" html-for="skill-upload-markdown" extra="UTF-8 的 .md 或 .markdown 文件，最大 256 KiB。" required>
        <input id="skill-upload-markdown" ref="markdownFile" type="file" accept=".md,.markdown" :disabled="submitting" />
      </a-form-item>
      <a-form-item label="样图（选填）" html-for="skill-upload-preview" extra="PNG 或 JPEG，最大 8 MiB。">
        <input id="skill-upload-preview" ref="previewFile" type="file" accept="image/png,image/jpeg" :disabled="submitting" />
      </a-form-item>
    </a-form>
  </a-modal>
</template>

<style scoped>
input[type='file'] { width: 100%; }
</style>
