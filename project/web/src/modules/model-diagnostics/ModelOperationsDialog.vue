<script setup lang="ts">
import { computed, onMounted, onBeforeUnmount, ref } from 'vue'
import { DialogHost } from '../../components/dialog-presence'

defineProps<{ open: boolean; busy: boolean; title: string }>()
const emit = defineEmits<{ close: [] }>()
const narrow = ref(false)
function updateViewport() { narrow.value = window.innerWidth <= 900 }
onMounted(() => { updateViewport(); window.addEventListener('resize', updateViewport) })
onBeforeUnmount(() => window.removeEventListener('resize', updateViewport))
const width = computed(() => narrow.value ? 'calc(100vw - 32px)' : 'min(70vw, 1400px)')
</script>

<template>
  <DialogHost :open="open">
    <a-modal :open="open" :title="title" centered :width="width" wrap-class-name="model-operations-modal-wrap"
      :closable="!busy" :mask-closable="false" :keyboard="!busy"
      :body-style="{ flex: '1 1 auto', minHeight: 0, overflowY: 'auto', overscrollBehavior: 'contain' }"
      @cancel="!busy && emit('close')">
      <slot />
      <template #footer><slot name="footer" /></template>
    </a-modal>
  </DialogHost>
</template>

<style>
.model-operations-modal-wrap { overflow:hidden }
.model-operations-modal-wrap .ant-modal { padding-bottom:0; margin:0 auto; max-width:calc(100vw - 32px) }
.model-operations-modal-wrap .ant-modal-content { height:70dvh; box-sizing:border-box; display:flex; flex-direction:column }
.model-operations-modal-wrap .ant-modal-header,
.model-operations-modal-wrap .ant-modal-footer { flex:0 0 auto }
@media (max-width: 900px) {
  .model-operations-modal-wrap .ant-modal-content { height:calc(100dvh - 32px); }
}
</style>
