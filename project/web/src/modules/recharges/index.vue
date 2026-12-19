<script setup lang="ts">
import { ref } from 'vue'
import type { AdminRecharge } from '../../api'
import type { WorkspaceState } from '../../workspace/use-workspace'
const props = defineProps<{ state: WorkspaceState }>()
const detail = ref<AdminRecharge | null>(null)
const reverseRecord = ref<AdminRecharge | null>(null)
function openReverse(record: AdminRecharge) {
  detail.value = null
  reverseRecord.value = record
  props.state.reverseReason = ''
  props.state.rechargeResult = ''
  props.state.reverseId = record.id
}
function closeReverse() {
  if (props.state.busy) return
  props.state.reverseId = ''
  props.state.reverseReason = ''
  props.state.rechargeResult = ''
  reverseRecord.value = null
}
</script>
<template>
  <a-card title="充值记录">
    <template #extra><a-typography-text type="secondary">参考金额不代表实际收款</a-typography-text></template>
    <a-alert class="wallet-note" message="金额按 1 元 = 1 积分换算作为参考；用户自行充值尚未接入支付渠道。" type="info" show-icon />
    <a-form layout="vertical" class="filter-form" @submit.prevent="state.applyRechargeFilters">
      <a-row :gutter="12" align="bottom">
        <a-col :xs="24" :sm="12" :xl="6"><a-form-item label="用户名"><a-input v-model:value="state.rechargeFilters.username" /></a-form-item></a-col>
        <a-col :xs="24" :sm="12" :xl="6"><a-form-item label="开始时间"><a-date-picker v-model:value="state.rechargeFilters.from" show-time format="YYYY-MM-DD HH:mm" value-format="YYYY-MM-DDTHH:mm:ss" style="width:100%" /></a-form-item></a-col>
        <a-col :xs="24" :sm="12" :xl="6"><a-form-item label="结束时间"><a-date-picker v-model:value="state.rechargeFilters.to" show-time format="YYYY-MM-DD HH:mm" value-format="YYYY-MM-DDTHH:mm:ss" style="width:100%" /></a-form-item></a-col>
        <a-col :xs="24" :sm="12" :xl="4"><a-form-item label="最低积分"><a-input v-model:value="state.rechargeFilters.amount_min" inputmode="decimal" /></a-form-item></a-col>
        <a-col :xs="24" :sm="12" :xl="4"><a-form-item label="最高积分"><a-input v-model:value="state.rechargeFilters.amount_max" inputmode="decimal" /></a-form-item></a-col>
        <a-col :xs="24" :sm="12" :xl="5"><a-form-item label="来源"><a-select v-model:value="state.rechargeFilters.source"><a-select-option value="">全部</a-select-option><a-select-option value="manual_recharge">人工</a-select-option><a-select-option value="self">用户自行充值（未接入）</a-select-option></a-select></a-form-item></a-col>
        <a-col :xs="24" :sm="12" :xl="4"><a-form-item><a-button type="primary" html-type="submit" :loading="state.busy">筛选记录</a-button></a-form-item></a-col>
      </a-row>
    </a-form>
    <a-table v-if="state.rechargeRows.length" :data-source="state.rechargeRows" :pagination="false" row-key="id" :scroll="{ x: 900 }">
      <a-table-column key="username" data-index="username" title="用户" /><a-table-column key="points" title="积分"><template #default="{ record }">{{ state.formatPoints(record.points) }}</template></a-table-column><a-table-column key="reference_amount" title="换算参考金额"><template #default="{ record }">{{ state.formatPoints(record.reference_amount) }}（非实收）</template></a-table-column><a-table-column key="source" data-index="source" title="来源" /><a-table-column key="reason" data-index="reason" title="原因" /><a-table-column key="created_at" title="时间"><template #default="{ record }">{{ state.formatTime(record.created_at) }}</template></a-table-column>
      <a-table-column key="reversal" title="冲正"><template #default="{ record }"><span v-if="record.reversal">已冲正 {{ state.formatPoints(record.reversal.recovered_points) }}，未追回 {{ state.formatPoints(record.reversal.unrecovered_points) }}</span><a-button v-else-if="record.source === 'manual_recharge'" danger type="link" @click="openReverse(record)">冲正此笔</a-button></template></a-table-column>
      <a-table-column key="actions" title="操作"><template #default="{ record }"><a-button type="link" @click="detail = record">查看详情</a-button></template></a-table-column>
    </a-table>
    <a-empty v-else description="暂无匹配记录" />
    <a-button v-if="state.rechargeCursor" class="more" :disabled="state.busy" @click="state.nextRecharges">加载更多</a-button>
  </a-card>
  <a-modal :open="!!detail" title="充值记录详情" :footer="null" @cancel="detail = null">
    <a-descriptions v-if="detail" :column="1" bordered size="small">
      <a-descriptions-item label="记录 ID">{{ detail.id }}</a-descriptions-item>
      <a-descriptions-item label="用户">{{ detail.username }}</a-descriptions-item>
      <a-descriptions-item label="用户 ID">{{ detail.user_id }}</a-descriptions-item>
      <a-descriptions-item label="积分">{{ state.formatPoints(detail.points) }}</a-descriptions-item>
      <a-descriptions-item label="换算参考金额">{{ state.formatPoints(detail.reference_amount) }}（非实收）</a-descriptions-item>
      <a-descriptions-item label="来源">{{ detail.source }}</a-descriptions-item>
      <a-descriptions-item label="原因">{{ detail.reason || '—' }}</a-descriptions-item>
      <a-descriptions-item v-if="detail.external_reference" label="外部引用">{{ detail.external_reference }}</a-descriptions-item>
      <a-descriptions-item label="创建时间">{{ state.formatTime(detail.created_at) }}</a-descriptions-item>
      <a-descriptions-item label="冲正状态">{{ detail.reversal ? '已冲正' : '未冲正' }}</a-descriptions-item>
      <template v-if="detail.reversal">
        <a-descriptions-item label="实际扣回">{{ state.formatPoints(detail.reversal.recovered_points) }}</a-descriptions-item>
        <a-descriptions-item label="未追回">{{ state.formatPoints(detail.reversal.unrecovered_points) }}</a-descriptions-item>
        <a-descriptions-item label="冲正时间">{{ state.formatTime(detail.reversal.created_at) }}</a-descriptions-item>
      </template>
      <a-descriptions-item v-if="'reversal_reason' in detail && detail.reversal_reason" label="冲正原因">{{ detail.reversal_reason }}</a-descriptions-item>
    </a-descriptions>
    <a-button v-if="detail && !detail.reversal && detail.source === 'manual_recharge'" type="primary" danger class="more" @click="openReverse(detail)">冲正此笔</a-button>
  </a-modal>
  <a-modal :open="!!state.reverseId" title="冲正充值记录" :footer="null" :mask-closable="!state.busy" :closable="!state.busy" @cancel="closeReverse">
    <a-descriptions v-if="reverseRecord" :column="1" bordered size="small" class="wallet-note">
      <a-descriptions-item label="记录 ID">{{ reverseRecord.id }}</a-descriptions-item>
      <a-descriptions-item label="用户">{{ reverseRecord.username }}（{{ reverseRecord.user_id }}）</a-descriptions-item>
      <a-descriptions-item label="充值积分">{{ state.formatPoints(reverseRecord.points) }}</a-descriptions-item>
      <a-descriptions-item label="充值原因">{{ reverseRecord.reason || '—' }}</a-descriptions-item>
      <a-descriptions-item label="时间">{{ state.formatTime(reverseRecord.created_at) }}</a-descriptions-item>
    </a-descriptions>
    <a-alert message="冲正将扣回该用户积分；保留原充值记录，最多扣回当前可用积分，未追回部分不再追扣。请核对记录及原因。" type="warning" show-icon class="wallet-note" />
    <a-form layout="vertical" @submit.prevent="state.reverse"><a-form-item label="冲正原因" required><a-input v-model:value="state.reverseReason" maxlength="500" /></a-form-item><a-button type="primary" danger html-type="submit" :disabled="!state.reverseReason.trim()" :loading="state.busy">确认冲正</a-button></a-form>
  </a-modal>
</template>
