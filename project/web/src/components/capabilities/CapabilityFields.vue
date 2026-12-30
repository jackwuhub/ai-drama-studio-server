<script setup lang="ts">
import { computed } from 'vue'
import type { CapabilityField, CapabilityInput, ModelCapability } from '../../api/model-templates'
const props = defineProps<{ capability: ModelCapability; values: Record<string, unknown>; disabled?: boolean }>()
const emit = defineEmits<{ value: [name: string, value: unknown]; files: [name: string, files: File[]] }>()
type FieldRow = { name: string; field: CapabilityField; input?: never } | { name: string; input: CapabilityInput; field?: never }
const rows = computed(() => {
  const rows: FieldRow[] = [
    ...props.capability.parameters.map(field => ({ name: field.name, field })),
    ...props.capability.inputs.map(input => ({ name: input.name, input })),
  ]
  const rank = new Map(props.capability.field_order?.map((name, index) => [name, index]))
  return rows.sort((a, b) => (rank.get(a.name) ?? rows.length) - (rank.get(b.name) ?? rows.length))
})
function durationBound(field: CapabilityField, side: 'minimum' | 'maximum') {
  if (field.allowed_values?.length) return side === 'minimum' ? Math.min(...field.allowed_values) : Math.max(...field.allowed_values)
  return field[side]
}
function selectedFiles(name: string, event: Event) {
  emit('files', name, Array.from((event.target as HTMLInputElement).files ?? []))
}
</script>
<template>
  <a-form layout="vertical">
    <template v-for="{ name, field, input } in rows" :key="name">
    <a-form-item v-if="field" :label="field.label" :required="field.required">
      <a-select :dropdown-match-select-width="false" v-if="field.type === 'enum'" :value="values[field.name] as string | undefined" :disabled="disabled" allow-clear :options="field.options?.map(value => ({ value, label: value }))" @change="(value: unknown) => emit('value', field.name, value)" />
      <div v-else-if="field.name === 'duration_seconds' && field.type === 'integer'" class="duration-input">
        <a-input-number :value="values[field.name] as number | undefined" :min="durationBound(field, 'minimum')" :max="durationBound(field, 'maximum')" :precision="0" :disabled="disabled" @change="(value: unknown) => emit('value', field.name, value)" />
        <a-select :dropdown-match-select-width="false" v-if="field.allowed_values?.length" aria-label="快捷时长" placeholder="快捷时长" :disabled="disabled" :options="field.allowed_values.map(value => ({ value, label: value + ' 秒' }))" @change="(value: unknown) => emit('value', field.name, value)" />
      </div>
      <a-select :dropdown-match-select-width="false" v-else-if="field.allowed_values?.length" :value="values[field.name] as number | undefined" :disabled="disabled" allow-clear :options="field.allowed_values.map(value => ({ value, label:String(value) }))" @change="(value: unknown) => emit('value', field.name, value)" />
      <a-input-number v-else-if="field.type === 'integer' || field.type === 'number'" :value="values[field.name] as number | undefined" :min="field.minimum" :max="field.maximum" :step="field.step ?? 1" :precision="field.type === 'integer' ? 0 : undefined" :disabled="disabled" style="width:100%" @change="(value: unknown) => emit('value', field.name, value)" />
      <a-select :dropdown-match-select-width="false" v-else-if="field.type === 'boolean'" :value="typeof values[field.name] === 'boolean' ? String(values[field.name]) : undefined" :disabled="disabled" allow-clear
        :options="[{value:'true', label:'是'}, {value:'false', label:'否'}]"
        @change="(value: unknown) => emit('value', field.name, value === undefined ? undefined : value === 'true')" />
      <a-textarea v-else :value="values[field.name] as string | undefined" :disabled="disabled" :rows="3" @update:value="(value: unknown) => emit('value', field.name, value)" />
    </a-form-item>
    <a-form-item v-else-if="input" :label="input.label" :required="input.required" :extra="'最多 ' + input.max_count + ' 个，每个 ' + Math.round(input.max_bytes / 1024 / 1024 * 100) / 100 + ' MiB'">
      <input type="file" :accept="input.mime_types.join(',')" :multiple="input.max_count > 1" :disabled="disabled" @change="event => selectedFiles(input.name, event)">
    </a-form-item>
    </template>
  </a-form>
</template>

<style scoped>
.duration-input { display: flex; gap: 8px; flex-wrap: wrap; }
.duration-input > * { flex: 1 1 120px; }
</style>
