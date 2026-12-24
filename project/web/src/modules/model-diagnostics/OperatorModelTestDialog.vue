<script setup lang="ts">
import { ref } from 'vue'
import type { CapabilityTemplate } from '../../api/model-templates'
import type { WorkspaceState } from '../../workspace/use-workspace'
import OperatorModelTestModal from './OperatorModelTestModal.vue'
import type { XiaoxiaoVideoContract } from './xiaoxiao-catalog'

defineProps<{ state: WorkspaceState; modelId: string; legacyModelId?: string; blocker: string
  preferredMode?: 'text_to_image' | 'image_to_image'; candidateChannel?: string
  editingTemplate: CapabilityTemplate; videoContract?: XiaoxiaoVideoContract; xiaoxiao?: boolean }>()
const emit = defineEmits<{ cancel: [] }>()
const controls = ref<InstanceType<typeof OperatorModelTestModal>>()
</script>

<template>
  <a-modal open centered title="连通性测试" width="min(980px, calc(100vw - 24px))" :mask-closable="false" @cancel="emit('cancel')">
    <OperatorModelTestModal ref="controls" :state="state" :model-id="modelId" :legacy-model-id="legacyModelId"
      :blocker="blocker" :preferred-mode="preferredMode" :candidate-channel="candidateChannel"
      :editing-template="editingTemplate" :video-contract="videoContract" :xiaoxiao="xiaoxiao" current-only />
    <template #footer>
      <a-space v-if="controls && (controls.showStart || controls.canRetest)" wrap>
        <a-button v-if="controls.showStart" type="primary" :disabled="controls.startDisabled" @click="controls.startTest">开始测试</a-button>
        <a-button v-if="controls.showReload" @click="controls.reloadOptions">重新读取能力配置</a-button>
        <a-button v-if="controls.canRetest" type="primary" :disabled="controls.retestDisabled" @click="controls.prepareAnother">再次测试</a-button>
      </a-space>
    </template>
  </a-modal>
</template>
