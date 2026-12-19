<script setup lang="ts">
import { computed, ref } from 'vue'
import { formatActualCharge, refundablePoints } from '../../api/client'
import type { AdminGeneration } from '../../api/types'
import ModelIcon from '../../components/ModelIcon.vue'
import type { WorkspaceState } from '../../workspace/use-workspace'
import StatusCards from '../generations/StatusCards.vue'
import { generationStatusLabel } from '../generations/status'
const props = defineProps<{ state: WorkspaceState }>()

const types: Record<string, string> = { text: '文本', image: '图片', video: '视频' }
// The wire field name is historical; this project's AiCost amounts are RMB.
function upstreamNetCost(task: AdminGeneration) { return props.state.formatPoints(task.upstream_net_usd) }
const refundTask = ref<AdminGeneration | null>(null)
const inspectedTask = ref<AdminGeneration | null>(null)
const refundReason = ref('')
const reasonLength = computed(() => [...refundReason.value.trim()].length)
const refundAmount = computed(() => refundTask.value ? refundablePoints(refundTask.value.actual_charged_points, refundTask.value.refunded_points) : '0')
function openRefund(task: AdminGeneration) {
  refundReason.value = ''
  refundTask.value = task
}
function closeRefund() { if (!props.state.busy) refundTask.value = null }
async function confirmRefund() {
  if (!refundTask.value || refundAmount.value === '0' || !reasonLength.value || reasonLength.value > 256) return
  if (await props.state.refundAdminGeneration(refundTask.value.id, refundReason.value.trim())) refundTask.value = null
}
</script>
<template>
  <StatusCards :status="state.adminGenerationStatus" :counts="state.adminGenerationCounts" :busy="state.busy" @select="state.selectAdminGenerationStatus" />
  <a-card title="生成任务运营列表" class="task-card"><p class="muted task-note">列表仅显示任务摘要；可查看完整编号和账务明细，不提供生成结果下载。</p>
  <a-form layout="vertical" class="filter-form" @submit.prevent="state.applyAdminGenerationFilters">
    <a-row :gutter="12" align="bottom">
      <a-col :xs="24" :sm="12" :xl="4"><a-form-item label="用户名（精确匹配）"><a-input v-model:value="state.adminGenerationFilters.username" maxlength="32" /></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="4"><a-form-item label="模型 ID（精确匹配）"><a-input v-model:value="state.adminGenerationFilters.model_id" allow-clear maxlength="160" /></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="3"><a-form-item label="类型"><a-select v-model:value="state.adminGenerationFilters.type"><a-select-option value="">全部</a-select-option><a-select-option value="text">文本</a-select-option><a-select-option value="image">图片</a-select-option><a-select-option value="video">视频</a-select-option></a-select></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="5"><a-form-item label="开始时间（含）"><a-date-picker v-model:value="state.adminGenerationFilters.from" show-time format="YYYY-MM-DD HH:mm:ss" value-format="YYYY-MM-DDTHH:mm:ss" style="width:100%" /></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="5"><a-form-item label="结束时间（不含）"><a-date-picker v-model:value="state.adminGenerationFilters.to" show-time format="YYYY-MM-DD HH:mm:ss" value-format="YYYY-MM-DDTHH:mm:ss" style="width:100%" /></a-form-item></a-col>
      <a-col :xs="24" :sm="12" :xl="3"><a-form-item><a-button type="primary" html-type="submit" :loading="state.busy">筛选任务</a-button></a-form-item></a-col>
    </a-row>
  </a-form>
  <a-table class="task-table" size="small" table-layout="fixed" :data-source="state.adminGenerations" :loading="state.busy" :pagination="false" row-key="id" :scroll="{ x: 1050 }">
    <template #emptyText>暂无匹配任务</template>
    <a-table-column key="username" title="用户" :width="136"><template #default="{ record }"><span class="cell-ellipsis" :title="record.username">{{ record.username || '—' }}</span></template></a-table-column>
    <a-table-column key="model" title="模型" :width="260">
      <template #default="{ record }">
        <span v-if="record.model" class="model-identity">
          <ModelIcon :model-id="record.model_id || record.model" :upstream="record.icon" />
          <span class="cell-ellipsis" :title="record.model">{{ record.model }}</span>
        </span>
        <span v-else>—</span>
      </template>
    </a-table-column>
    <a-table-column key="type" title="类型" :width="64"><template #default="{ record }">{{ types[record.type] ?? record.type }}</template></a-table-column>
    <a-table-column key="status" title="状态" :width="108"><template #default="{ record }">{{ generationStatusLabel(record.status) }}</template></a-table-column>
    <a-table-column key="actual_charged_points" title="实扣积分" align="right" :width="116"><template #default="{ record }"><span class="cell-ellipsis number" :title="formatActualCharge(record)">{{ formatActualCharge(record) }}</span></template></a-table-column>
    <a-table-column key="upstream_net_cost" title="上游净成本（元）" align="right" :width="132"><template #default="{ record }"><span class="cell-ellipsis number" :title="upstreamNetCost(record)">{{ upstreamNetCost(record) }}</span></template></a-table-column>
    <a-table-column key="created_at" title="创建时间" :width="146"><template #default="{ record }"><span class="cell-ellipsis number" :title="state.formatTime(record.created_at)">{{ state.formatTime(record.created_at) }}</span></template></a-table-column>
    <a-table-column key="actions" title="操作" fixed="right" :width="88"><template #default="{ record }"><a-button type="link" size="small" class="summary-link" @click="inspectedTask = record">查看摘要</a-button></template></a-table-column>
  </a-table>
  <a-button v-if="state.adminGenerationCursor" class="more" :disabled="state.busy" @click="state.nextAdminGenerations">加载更多</a-button>
  </a-card>
  <a-drawer title="任务摘要" :open="!!inspectedTask" width="min(100vw, 520px)" @close="inspectedTask = null">
    <template v-if="inspectedTask">
      <dl class="task-summary">
        <dt>任务 ID</dt><dd><code>{{ inspectedTask.id }}</code></dd>
        <dt>用户</dt><dd>{{ inspectedTask.username }}</dd>
        <dt>模型</dt>
        <dd>
          <span v-if="inspectedTask.model || inspectedTask.model_id" class="model-identity">
            <ModelIcon :model-id="inspectedTask.model_id || inspectedTask.model" :upstream="inspectedTask.icon" />
            <span>
              {{ inspectedTask.model || inspectedTask.model_id }}
              <code v-if="inspectedTask.model && inspectedTask.model_id && inspectedTask.model_id !== inspectedTask.model" class="summary-model-id">{{ inspectedTask.model_id }}</code>
            </span>
          </span>
          <span v-else>—</span>
        </dd>
        <dt>状态</dt><dd>{{ generationStatusLabel(inspectedTask.status) }}</dd>
        <dt>创建时间</dt><dd>{{ state.formatTime(inspectedTask.created_at) }}</dd>
        <dt>已退积分</dt><dd>{{ state.formatPoints(inspectedTask.refunded_points) }}</dd>
        <dt>实扣积分</dt><dd>{{ formatActualCharge(inspectedTask) }}</dd>
        <dt>预占积分</dt><dd>{{ state.formatPoints(inspectedTask.reserved_points) }}</dd>
        <dt>待扣积分</dt><dd>{{ state.formatPoints(inspectedTask.status === 'settlement_pending' ? inspectedTask.due_points : null) }}</dd>
        <dt>上游净成本（元）</dt><dd>{{ upstreamNetCost(inspectedTask) }}</dd>
        <dt>上游原始消耗（元）</dt><dd>{{ state.formatPoints(inspectedTask.upstream_consume_raw) }}</dd>
        <dt>上游原始退款（元）</dt><dd>{{ state.formatPoints(inspectedTask.upstream_refund_raw) }}</dd>
      </dl>
      <a-button v-if="inspectedTask.refundable" :disabled="state.busy" @click="openRefund(inspectedTask); inspectedTask = null">退还积分</a-button>
    </template>
  </a-drawer>
  <a-modal :open="!!refundTask" title="退还积分" ok-text="确认退还" cancel-text="取消" :confirm-loading="state.busy"
    :ok-button-props="{ disabled: !reasonLength || reasonLength > 256 || refundAmount === '0' }"
    :cancel-button-props="{ disabled: state.busy }" :mask-closable="false" @ok="confirmRefund" @cancel="closeRefund">
    <template v-if="refundTask">
      <p>将此任务尚未退还的 <strong>{{ refundAmount }}</strong> 积分退回用户 <strong>{{ refundTask.username }}</strong> 的钱包。已生成的结果不受影响。</p>
      <p class="muted">任务 ID：{{ refundTask.id }}</p>
      <a-form layout="vertical"><a-form-item label="退还原因（必填，最多 256 字）" html-for="generation-refund-reason">
        <a-textarea id="generation-refund-reason" v-model:value="refundReason" :rows="3" :disabled="state.busy" />
      </a-form-item></a-form>
      <a-alert v-if="state.alert" :message="state.alert" type="error" show-icon />
    </template>
  </a-modal>
</template>

<style scoped>
.task-card { min-width: 0; }
.task-note { margin: 0 0 16px; }
.task-table :deep(.ant-table-thead > tr > th), .task-table :deep(.ant-table-tbody > tr > td) { white-space: nowrap; vertical-align: middle; }
.model-identity { display: flex; align-items: center; gap: 8px; min-width: 0; }
.cell-ellipsis { display: block; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.number { font-variant-numeric: tabular-nums; }
.summary-link { padding-inline: 0; }
.task-summary { display: grid; grid-template-columns: minmax(105px, 1fr) minmax(0, 2fr); margin: 0 0 20px; }
.task-summary dt, .task-summary dd { margin: 0; padding-block: 8px; border-bottom: 1px solid var(--pro-line); }
.task-summary dd { overflow-wrap: anywhere; }
.summary-model-id { display: block; }
</style>
