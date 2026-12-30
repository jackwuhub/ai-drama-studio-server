<script setup lang="ts">
import { onMounted, onScopeDispose, ref } from 'vue'
import type { PointCode } from '../../api/types'
import { ApiError } from '../../api'
import { formatBusinessTime } from '../../shared/business-time'
import { notify } from '../../components/feedback/notify'
import type { WorkspaceState } from '../../workspace/use-workspace'
const props = defineProps<{ state: WorkspaceState }>()
const rows = ref<PointCode[]>([])
const cursor = ref('')
const busy = ref(false)
const open = ref(false)
const points = ref('')
const count = ref(1)
const duration = ref('1d')
const filter = ref('all')
const error = ref('')
const attempt = props.state.pointBatchAttempt
const controller = new AbortController()
const durations = [{ value: '1d', label: '1 天' }, { value: '7d', label: '7 天' }, { value: '1mo', label: '1 个月' }, { value: '1y', label: '1 年' }]
const statuses: Record<string, string> = { unused: '未兑换', redeemed: '已兑换', expired: '已过期' }
async function load(more = false) {
  const page = await props.state.api.pointCodes(more ? cursor.value : '')
  if (controller.signal.aborted) return
  rows.value = more ? [...rows.value, ...page.items] : page.items
  cursor.value = page.next_cursor || ''
}
async function refresh(more = false) {
  busy.value = true; error.value = ''
  try { await load(more) } catch (e) { error.value = props.state.explain(e) } finally { busy.value = false }
}
async function create() {
  if (busy.value) return
  const amount = points.value.trim()
  if (!/^\d+(\.\d{1,6})?$/.test(amount) || !/[1-9]/.test(amount) || !Number.isInteger(count.value) || count.value < 1 || count.value > 1000) {
    error.value = '请输入大于 0、最多六位小数的积分，数量为 1 至 1000。'; return
  }
  busy.value = true; error.value = ''
  try {
    await props.state.api.createPointCodes(amount, duration.value, count.value, attempt.keyFor({ amount, duration: duration.value, count: count.value }))
    attempt.clear(); open.value = false; notify('success', '兑换码已生成')
    await load()
  } catch (e) {
    if (e instanceof ApiError && e.code === 'ALREADY_COMMITTED') { attempt.clear(); open.value = false; await load(); notify('success', '已生成，请查看库存') }
    else {
      if (e instanceof ApiError && [400, 401, 403, 422].includes(e.status)) attempt.clear()
      error.value = props.state.explain(e)
    }
  } finally { busy.value = false }
}
async function download() {
  busy.value = true; error.value = ''
  try {
    const blob = await props.state.api.exportPointCodes(filter.value, controller.signal)
    if (controller.signal.aborted) return
    const url = URL.createObjectURL(blob); const a = document.createElement('a')
    a.href = url; a.download = 'point-codes.xlsx'; a.click(); setTimeout(() => URL.revokeObjectURL(url), 1000)
  } catch (e) { if (!controller.signal.aborted) error.value = props.state.explain(e) } finally { busy.value = false }
}
onMounted(() => { void refresh() })
onScopeDispose(() => controller.abort())
</script>
<template>
  <a-card title="积分兑换码">
    <template #extra><a-space wrap>
      <a-select :dropdown-match-select-width="false" v-model:value="filter" :options="[{value:'all',label:'全部'},{value:'redeemed',label:'已兑换'},{value:'unused',label:'未兑换'}]" aria-label="导出范围" />
      <a-button :loading="busy" @click="download">下载 Excel</a-button>
      <a-button type="primary" :disabled="busy" @click="error = ''; open = true">生成兑换码</a-button>
    </a-space></template>
    <a-alert v-if="error && !open" class="wallet-note" type="error" :message="error" show-icon />
    <a-table :data-source="rows" row-key="id" :loading="busy" :pagination="false" :scroll="rows.length ? { x: 1080 } : undefined">
      <a-table-column title="创建时间" :width="166"><template #default="{record}">{{ formatBusinessTime(record.created_at) }}</template></a-table-column>
      <a-table-column title="兑换码" data-index="code" :width="150" />
      <a-table-column title="积分" :width="100" align="right"><template #default="{record}">{{ state.formatPoints(record.points) }}</template></a-table-column>
      <a-table-column title="有效期" :width="85"><template #default="{record}">{{ durations.find(d => d.value === record.duration)?.label }}</template></a-table-column>
      <a-table-column title="到期时间" :width="166"><template #default="{record}">{{ formatBusinessTime(record.expires_at) }}</template></a-table-column>
      <a-table-column title="状态" :width="85"><template #default="{record}"><a-tag :color="record.status === 'redeemed' ? 'green' : record.status === 'unused' ? 'blue' : 'default'">{{ statuses[record.status] }}</a-tag></template></a-table-column>
      <a-table-column title="兑换人" :width="160" :ellipsis="true"><template #default="{record}">
        <span class="redeemer-name" :title="record.redeemed_username || undefined">{{ record.redeemed_username || '—' }}</span>
      </template></a-table-column>
      <a-table-column title="兑换时间" :width="166"><template #default="{record}">{{ formatBusinessTime(record.redeemed_at) }}</template></a-table-column>
    </a-table>
    <a-button v-if="cursor" class="more" :loading="busy" @click="refresh(true)">加载更多</a-button>
  </a-card>
  <a-modal :open="open" title="生成兑换码" :mask-closable="false" :confirm-loading="busy" @ok="create" @cancel="open = false; error = ''">
    <a-form layout="vertical" @submit.prevent="create">
      <a-form-item label="每码积分"><a-input v-model:value="points" placeholder="最多六位小数" /></a-form-item>
      <a-form-item label="有效期"><a-select :dropdown-match-select-width="false" v-model:value="duration" :options="durations" /></a-form-item>
      <a-form-item label="生成数量"><a-input-number v-model:value="count" :min="1" :max="1000" :precision="0" /></a-form-item>
      <a-alert v-if="error" class="form-error" type="error" :message="error" show-icon />
    </a-form>
  </a-modal>
</template>

<style scoped>
.form-error { margin-bottom: 14px; }
.redeemer-name { display: block; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
</style>
