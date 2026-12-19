<script setup lang="ts">
import type { ModelCapability } from '../../api/model-templates'
defineProps<{ capability: ModelCapability; values: Record<string, unknown>; disabled?: boolean }>()
const emit = defineEmits<{ value: [name: string, value: unknown]; files: [name: string, files: File[]] }>()
function selectedFiles(name: string, event: Event) {
  emit('files', name, Array.from((event.target as HTMLInputElement).files ?? []))
}
</script>
<template>
  <a-form layout="vertical">
    <a-form-item v-for="field in capability.parameters" :key="field.name" :label="field.label" :required="field.required">
      <a-select v-if="field.type === 'enum'" :value="values[field.name] as string | undefined" :disabled="disabled" allow-clear :options="field.options?.map(value => ({ value, label: value }))" @change="(value: unknown) => emit('value', field.name, value)" />
      <a-select v-else-if="field.allowed_values?.length" :value="values[field.name] as number | undefined" :disabled="disabled" allow-clear :options="field.allowed_values.map(value => ({ value, label:String(value) }))" @change="(value: unknown) => emit('value', field.name, value)" />
      <a-input-number v-else-if="field.type === 'integer' || field.type === 'number'" :value="values[field.name] as number | undefined" :min="field.minimum" :max="field.maximum" :step="field.step ?? 1" :precision="field.type === 'integer' ? 0 : undefined" :disabled="disabled" style="width:100%" @change="(value: unknown) => emit('value', field.name, value)" />
      <a-switch v-else-if="field.type === 'boolean'" :checked="values[field.name] as boolean | undefined" :disabled="disabled" @change="(value: unknown) => emit('value', field.name, value)" />
      <a-textarea v-else :value="values[field.name] as string | undefined" :disabled="disabled" :rows="3" @update:value="(value: unknown) => emit('value', field.name, value)" />
    </a-form-item>
    <a-form-item v-for="input in capability.inputs" :key="input.name" :label="input.label" :required="input.required" :extra="'最多 ' + input.max_count + ' 个，每个 ' + Math.round(input.max_bytes / 1024 / 1024 * 100) / 100 + ' MiB'">
      <input type="file" :accept="input.mime_types.join(',')" :multiple="input.max_count > 1" :disabled="disabled" @change="event => selectedFiles(input.name, event)">
    </a-form-item>
  </a-form>
</template>
