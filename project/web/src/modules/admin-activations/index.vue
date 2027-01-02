<script setup lang="ts">
import { onUnmounted, ref } from 'vue'
import { ApiError } from '../../api'
import CredentialValue from '../../components/CredentialValue.vue'
import { notify } from '../../components/feedback/notify'
import { formatBusinessTime } from '../../shared/business-time.ts'
import type { WorkspaceState } from '../../workspace/use-workspace'
const props = defineProps<{ state: WorkspaceState }>()
const createOpen = ref(false)
const exporting = ref(false)
const exportStatus = ref('all')
const count = ref(1)
const creating = ref(false)
const countError = ref('')
const attempt = props.state.activationBatchAttempt
let exportRequest: AbortController | undefined
const durationLabel: Record<string, string> = { '1d': '1 天', '7d': '7 天', '1mo': '1 个月', '1y': '1 年' }
const statusLabel: Record<string, string> = { unused: '未使用', redeemed: '已兑换', revoked: '已撤销' }

async function createBatch() {
  if (creating.value) return
  if (!Number.isInteger(count.value) || count.value < 1 || count.value > 1000) { countError.value = '数量须为 1 至 1000 的整数'; return }
  creating.value = true; countError.value = ''
  try {
    await props.state.api.createActivationBatch(props.state.activationDuration, count.value, attempt.keyFor({ duration: props.state.activationDuration, count: count.value }))
    attempt.clear(); createOpen.value = false
    notify('success', '激活码已生成')
    await props.state.loadOperatorCodes()
  } catch (e) {
    if (e instanceof ApiError && e.code === 'ALREADY_COMMITTED') { attempt.clear(); createOpen.value = false; await props.state.loadOperatorCodes(); notify('success', '已生成，请查看库存') }
    else {
      if (e instanceof ApiError && [400, 401, 403, 422].includes(e.status)) attempt.clear()
      notify('error', props.state.explain(e))
    }
  } finally { creating.value = false }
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
    const file = await props.state.api.exportOperatorCodes(controller.signal, exportStatus.value)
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
    <template #extra><a-space wrap><a-select :dropdown-match-select-width="false" v-model:value="exportStatus" aria-label="导出范围" :options="[{value:'all',label:'全部'},{value:'redeemed',label:'已兑换'},{value:'unused',label:'未兑换'}]" /><a-button :loading="exporting" @click="exportCodes">下载 Excel</a-button><a-button type="primary" :disabled="state.busy" @click="createOpen = true">生成激活码</a-button></a-space></template>
    <p class="muted">有完整内容的激活码直接显示；原文不可找回的记录仅显示前缀。可按状态下载 Excel，请妥善保存。</p>
    <a-table :data-source="state.operatorCodes" :loading="state.busy && !state.operatorCodes.length" :pagination="false" row-key="ID" :scroll="state.operatorCodes.length ? { x: 918 } : undefined" table-layout="fixed">
      <template #emptyText>{{ state.busy ? '正在读取…' : '暂无激活码记录' }}</template>
      <a-table-column key="CreatedAt" title="创建时间" :width="166"><template #default="{ record }">{{ formatBusinessTime(record.CreatedAt) }}</template></a-table-column>
      <a-table-column key="Code" title="激活码"><template #default="{ record }"><code v-if="record.Code">{{ record.Code }}</code><span v-else class="muted">{{ record.Prefix }}（仅前缀）</span></template></a-table-column>
      <a-table-column key="Duration" title="有效期" :width="76"><template #default="{ record }">{{ durationLabel[record.Duration] || '未知期限' }}</template></a-table-column>
      <a-table-column key="Status" title="状态" :width="80"><template #default="{ record }"><a-tag :color="record.Status === 'unused' ? 'blue' : record.Status === 'redeemed' ? 'green' : 'default'">{{ statusLabel[record.Status] || '未知状态' }}</a-tag></template></a-table-column>
      <a-table-column key="RedeemedUserID" title="兑换人" :width="210"><template #default="{ record }">{{ record.RedeemedUserID || '—' }}</template></a-table-column>
      <a-table-column key="RedeemedAt" title="兑换时间" :width="166"><template #default="{ record }">{{ formatBusinessTime(record.RedeemedAt) }}</template></a-table-column>
    </a-table>
    <a-button v-if="state.operatorCodeHasMore" class="more" :disabled="state.busy" @click="state.moreOperatorCodes">加载更多激活码</a-button>
  </a-card>
  <a-modal :open="createOpen" title="生成激活码"  :mask-closable="false" :closable="!creating" :keyboard="!creating" @cancel="closeCreate">
    <template v-if="state.freshActivation">
      <a-alert type="success" show-icon message="激活码已生成"><template #description><CredentialValue :value="state.freshActivation" label="完整激活码" /></template></a-alert>
    </template>
    <a-form v-else id="activation-create" layout="vertical" @submit.prevent="createBatch">
      <p>选择会员有效期和生成数量。</p>
      <a-form-item label="有效期"><a-select :dropdown-match-select-width="false" v-model:value="state.activationDuration" :disabled="state.busy"><a-select-option v-for="(label, duration) in durationLabel" :key="duration" :value="duration">{{ label }}</a-select-option></a-select></a-form-item>
      <a-form-item label="生成数量" :validate-status="countError ? 'error' : undefined" :help="countError || undefined"><a-input-number v-model:value="count" :min="1" :max="1000" :precision="0" /></a-form-item>
    </a-form>
    <template #footer>
      <a-button v-if="state.freshActivation" type="primary" @click="closeCreate">完成</a-button>
      <a-space v-else><a-button :disabled="creating" @click="closeCreate">取消</a-button><a-button type="primary" html-type="submit" form="activation-create" :loading="creating">生成激活码</a-button></a-space>
    </template>
  </a-modal>
</template>
