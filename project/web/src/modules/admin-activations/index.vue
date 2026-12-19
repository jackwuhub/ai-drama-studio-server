<script setup lang="ts">
import { onUnmounted, ref } from 'vue'
import CredentialValue from '../../components/CredentialValue.vue'
import { notify } from '../../components/feedback/notify'
import type { WorkspaceState } from '../../workspace/use-workspace'
const props = defineProps<{ state: WorkspaceState }>()
const createOpen = ref(false)
const exporting = ref(false)
let exportRequest: AbortController | undefined
const durationLabel: Record<string, string> = { '1d': '1 天', '7d': '7 天', '1mo': '1 个月', '1y': '1 年' }
const statusLabel: Record<string, string> = { unused: '未使用', redeemed: '已兑换', revoked: '已撤销' }

function utcTime(value: string | null) {
  return value ? new Date(value).toISOString().slice(0, 19).replace('T', ' ') : '—'
}
function closeCreate() {
  createOpen.value = false
  props.state.freshActivation = ''
}
async function exportCodes() {
  if (exporting.value) return
  exporting.value = true
  const controller = new AbortController()
  exportRequest = controller
  const owner = props.state.profile?.id
  try {
    const file = await props.state.api.exportOperatorCodes(controller.signal)
    if (controller.signal.aborted || !owner || props.state.profile?.id !== owner) return
    const url = URL.createObjectURL(file)
    const link = document.createElement('a')
    link.href = url
    link.download = 'activation-codes.xlsx'
    document.body.append(link)
    link.click()
    link.remove()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  } catch (error) {
    if (!controller.signal.aborted) notify('error', error instanceof Error ? error.message : '无法导出激活码')
  } finally {
    exporting.value = false
    exportRequest = undefined
  }
}
onUnmounted(() => { exportRequest?.abort(); props.state.freshActivation = '' })
</script>
<template>
  <a-card title="运营激活码库存">
    <template #extra><a-space wrap><a-button :loading="exporting" @click="exportCodes">下载 Excel</a-button><a-button type="primary" :disabled="state.busy" @click="createOpen = true">生成激活码</a-button></a-space></template>
    <p class="muted">有完整内容的激活码直接显示；原文不可找回的记录仅显示前缀。Excel 导出全部库存，请妥善保存。</p>
    <a-table v-if="state.operatorCodes.length" :data-source="state.operatorCodes" :pagination="false" row-key="ID" :scroll="{ x: 780 }">
      <a-table-column key="Code" title="激活码"><template #default="{ record }"><code v-if="record.Code">{{ record.Code }}</code><span v-else class="muted">{{ record.Prefix }}（仅前缀）</span></template></a-table-column>
      <a-table-column key="Duration" title="有效期"><template #default="{ record }">{{ durationLabel[record.Duration] || '未知期限' }}</template></a-table-column>
      <a-table-column key="Status" title="状态"><template #default="{ record }"><a-tag :color="record.Status === 'unused' ? 'blue' : record.Status === 'redeemed' ? 'green' : 'default'">{{ statusLabel[record.Status] || '未知状态' }}</a-tag></template></a-table-column>
      <a-table-column key="CreatedAt" title="创建时间（UTC）"><template #default="{ record }">{{ utcTime(record.CreatedAt) }}</template></a-table-column>
      <a-table-column key="RedeemedUserID" title="兑换用户 ID"><template #default="{ record }">{{ record.RedeemedUserID ?? '—' }}</template></a-table-column>
      <a-table-column key="RedeemedAt" title="兑换时间（UTC）"><template #default="{ record }">{{ utcTime(record.RedeemedAt) }}</template></a-table-column>
    </a-table>
    <a-empty v-else description="暂无激活码记录" />
    <a-button v-if="state.operatorCodeHasMore" class="more" :disabled="state.busy" @click="state.moreOperatorCodes">加载更多激活码</a-button>
  </a-card>
  <a-modal :open="createOpen" title="生成激活码" :footer="null" :mask-closable="false" :closable="!state.busy" :keyboard="!state.busy" @cancel="closeCreate">
    <template v-if="state.freshActivation">
      <a-alert type="success" show-icon message="激活码已生成"><template #description><CredentialValue :value="state.freshActivation" label="完整激活码" /></template></a-alert>
      <a-button type="primary" class="more" @click="closeCreate">完成</a-button>
    </template>
    <a-form v-else layout="vertical" @submit.prevent="state.makeActivation">
      <p>选择会员有效期后生成一枚 6 位激活码。</p>
      <a-form-item label="有效期"><a-select v-model:value="state.activationDuration" :disabled="state.busy"><a-select-option v-for="(label, duration) in durationLabel" :key="duration" :value="duration">{{ label }}</a-select-option></a-select></a-form-item>
      <a-space><a-button :disabled="state.busy" @click="closeCreate">取消</a-button><a-button type="primary" html-type="submit" :loading="state.busy">生成一枚</a-button></a-space>
    </a-form>
  </a-modal>
</template>
