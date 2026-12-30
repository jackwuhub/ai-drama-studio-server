<script setup lang="ts">
import { DownOutlined, InfoCircleOutlined } from '@ant-design/icons-vue'
import { computed, nextTick, onMounted, ref } from 'vue'
import type { Consumption } from '../../api/types'
import BusinessDatePicker from '../../components/BusinessDatePicker.vue'
import ModelIcon from '../../components/ModelIcon.vue'
import TableAction from '../../components/TableAction.vue'
import { formatBusinessPercent } from '../../shared/business-number.ts'
import { canonicalPoints } from '../../shared/points'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { taskDeliveryProgressLabel, taskSettlementLabel } from '../generations/status'
import { mediaParameterRows, requestMode, usageSummary } from './usage-presentation'
const props = defineProps<{ state: WorkspaceState }>()
const historyHeading = ref<HTMLElement>()
const modelOptions = computed(() => {
  const choices = new Map((props.state.consumption?.model_filters ?? []).map(item => [item.offering_id, item.model || '历史模型']))
  const focus = props.state.consumptionFocus
  if (focus && !choices.has(focus.offeringId)) choices.set(focus.offeringId, '指定模型')
  const counts = new Map<string, number>()
  for (const label of choices.values()) counts.set(label, (counts.get(label) ?? 0) + 1)
  const index = new Map<string, number>()
  return [...choices].map(([value, label]) => {
    const ordinal = (index.get(label) ?? 0) + 1
    index.set(label, ordinal)
    return { value, model: label, label: (counts.get(label) ?? 0) > 1 ? `${label}（${ordinal}）` : label }
  })
})
onMounted(async () => {
  if (props.state.consumptionFocus) {
    await nextTick()
    historyHeading.value?.focus({ preventScroll: true })
    historyHeading.value?.scrollIntoView({ block: 'start' })
  }
})
const segments = computed(() => {
  const page = props.state.consumption
  const usage = page?.usage_by_type
  return [
    { key: 'text', label: '文字', points: usage?.text },
    { key: 'image', label: '图片', points: usage?.image },
    { key: 'video', label: '视频', points: usage?.video },
    { key: 'reserved', label: '预占', points: usage ? page?.reserved_points ?? '0' : undefined },
    { key: 'remaining', label: '剩余', points: usage ? page?.available_points : undefined },
  ]
})
const pointWeight = (value: string) => {
  const points = Number(value)
  return Number.isFinite(points) && points > 0 ? points : 0
}
const barSegments = computed(() => segments.value.flatMap(item => {
  if (item.points == null) return []
  const weight = pointWeight(item.points)
  return weight ? [{ ...item, points: item.points, weight }] : []
}))
const usageStatus = computed(() => props.state.consumption?.usage_by_type ? '' : props.state.busy ? '正在读取积分分布…' : '暂无积分分布数据')
const billingInfoOpen = ref(false)
const selectedConsumption = ref<Consumption | null>(null)
const currentConsumption = computed(() => props.state.consumptionItems.find(item => item.job_id === selectedConsumption.value?.job_id) ?? selectedConsumption.value)
const tokenCount = (value: number | null | undefined) => value == null ? '—' : value.toLocaleString('en-US')
const charge = (row: Consumption) => row.net_charged_points != null ? canonicalPoints(row.net_charged_points) : '—'
const duration = (value: number | null | undefined) => value == null ? '—' : `${value.toFixed(1)}s`
const breakdown = (key: string) => props.state.consumption?.usage_by_model?.filter(item => item.type === key) ?? []
const modelShare = (points: string, total: string) => {
  const percent = pointWeight(total) ? pointWeight(points) / pointWeight(total) * 100 : 0
  return formatBusinessPercent(percent)
}
const taskTypes: Record<string, string> = { text: '文本', image: '图片', image_generation: '图片', image_edit: '图片编辑', video: '视频', video_generation: '视频' }
</script>
<template>
  <a-card class="wallet-usage" title="积分使用分布">
    <div class="points-bar" data-workspace-reveal="content" role="group" aria-label="积分使用分段条">
      <span v-if="usageStatus" class="points-status" role="status">{{ usageStatus }}</span>
      <a-popover v-for="item in barSegments" :key="item.key" :trigger="['hover', 'focus', 'click']" placement="bottom">
        <template #title>{{ item.label }} · {{ state.formatPoints(item.points) }} 积分</template>
        <template #content>
          <p v-if="item.key === 'remaining'" class="points-tooltip-note">当前可使用的剩余积分。</p>
          <p v-else-if="item.key === 'reserved'" class="points-tooltip-note">任务处理中暂时占用的积分，结算后按实际用量扣除，未使用部分退回可用余额。</p>
          <template v-else-if="breakdown(item.key).length">
            <p class="points-tooltip-note">按本类别累计净消耗计算占比</p>
            <ul class="points-breakdown">
              <li v-for="entry in breakdown(item.key)" :key="entry.model">
                <span>{{ entry.model || '其他模型' }}</span><strong>{{ state.formatPoints(entry.points) }} 积分</strong><span>{{ modelShare(entry.points, item.points) }}</span>
              </li>
            </ul>
          </template>
          <p v-else class="points-tooltip-note">暂无型号分布数据。</p>
        </template>
        <button type="button" class="points-segment" :class="`points-${item.key}`" :style="{ flexGrow: item.weight }" :aria-label="`查看${item.label}积分分布`" />
      </a-popover>
    </div>
    <ul class="points-legend" data-workspace-reveal="content" aria-label="积分使用分布">
      <li v-for="item in segments" :key="item.key"><i :class="`points-${item.key}`" aria-hidden="true" /><span>{{ item.label }}</span><strong>{{ item.points == null ? '—' : state.formatPoints(item.points) }} <small>积分</small></strong></li>
    </ul>
    <p class="points-note">消耗为累计实扣减退款；橙色为尚未结算的预占积分，灰色为可使用的剩余积分。预占不计入消耗或可用余额。下方筛选只影响明细。</p>
  </a-card>
  <a-card class="wallet-history" data-workspace-reveal="surface">
    <template #title><h2 ref="historyHeading" class="wallet-history-title" tabindex="-1">积分消耗记录</h2></template>
    <template #extra>
      <button type="button" class="billing-toggle" :aria-expanded="billingInfoOpen" aria-controls="wallet-billing-info" @click="billingInfoOpen = !billingInfoOpen">
        <InfoCircleOutlined aria-hidden="true" />
        <span>计费说明</span>
        <DownOutlined aria-hidden="true" class="billing-chevron" />
      </button>
    </template>
    <p v-show="billingInfoOpen" id="wallet-billing-info" class="billing-info">
      按次和按秒的任务可能先预占估算积分。列表显示已扣积分减去退款后的净额，账务调整后会更新。
    </p>
    <a-row :gutter="16" class="wallet-totals" data-workspace-reveal="content">
      <a-col :xs="24" :sm="12"><a-statistic title="总充值积分（净额）" :value="state.consumption ? state.formatPoints(state.consumption.total_recharged_points) : '—'" group-separator="" /></a-col>
      <a-col :xs="24" :sm="12"><a-statistic title="总消耗积分（净额）" :value="state.consumption ? state.formatPoints(state.consumption.total_consumed_points) : '—'" group-separator="" /></a-col>
    </a-row>
    <a-form layout="vertical" class="filter-form" @submit.prevent="state.loadTab">
      <a-row :gutter="12" align="bottom">
        <a-col :xs="24" :sm="12" :lg="6">
          <a-form-item label="模型">
            <a-select :dropdown-match-select-width="false" v-model:value="state.consumptionModel" :options="modelOptions" show-search option-filter-prop="label" allow-clear placeholder="全部模型" aria-label="筛选模型">
              <template #option="{ model, label }">
                <span class="model-filter-label"><ModelIcon :model-id="model" size="small" /><span>{{ label }}</span></span>
              </template>
              <template #optionLabel="option">
                <span v-if="option" class="model-filter-label"><ModelIcon :model-id="option.model" size="small" /><span>{{ option.label }}</span></span>
              </template>
            </a-select>
          </a-form-item>
        </a-col>
        <a-col :xs="24" :sm="12" :lg="4"><a-form-item label="任务类型"><a-select :dropdown-match-select-width="false" v-model:value="state.consumptionType" allow-clear placeholder="全部类型"><a-select-option value="text">文本</a-select-option><a-select-option value="image">图片</a-select-option><a-select-option value="video">视频</a-select-option></a-select></a-form-item></a-col>
        <a-col :xs="24" :sm="12" :lg="5"><a-form-item label="开始时间"><BusinessDatePicker v-model:value="state.consumptionFrom" show-time format="YYYY-MM-DD HH:mm" value-format="YYYY-MM-DDTHH:mm:ss" style="width:100%" /></a-form-item></a-col>
        <a-col :xs="24" :sm="12" :lg="5"><a-form-item label="结束时间"><BusinessDatePicker v-model:value="state.consumptionTo" show-time format="YYYY-MM-DD HH:mm" value-format="YYYY-MM-DDTHH:mm:ss" style="width:100%" /></a-form-item></a-col>
        <a-col :xs="24" :sm="12" :lg="4"><a-form-item><a-button type="primary" html-type="submit" :loading="state.busy">查询</a-button></a-form-item></a-col>
      </a-row>
    </a-form>
    <a-alert v-if="state.consumptionFocus" type="info" show-icon class="consumption-focus">
       <template #message>当前仅查看指定 API Key 的积分明细</template>
      <template #action><a-button size="small" :disabled="state.busy" @click="state.clearConsumptionFocus">查看全部</a-button></template>
    </a-alert>
    <a-table :data-source="state.consumptionItems" :loading="state.busy && !state.consumptionItems.length" :pagination="false" row-key="job_id" :scroll="state.consumptionItems.length ? { x: 1060 } : undefined" table-layout="fixed">
      <template #emptyText>{{ state.busy ? '正在读取…' : '暂无消耗记录' }}</template>
      <a-table-column key="called_at" title="时间" :width="166"><template #default="{ record }">{{ state.formatTime(record.called_at) }}</template></a-table-column>
      <a-table-column key="key_alias" title="令牌" :width="108" ellipsis><template #default="{ record }">{{ record.key_alias || '非 Key 调用' }}</template></a-table-column>
      <a-table-column key="model" title="模型">
        <template #default="{ record }"><span class="model-label"><ModelIcon v-if="record.model || record.icon" :model-id="record.model" :upstream="record.icon" />{{ record.model || '未命名模型' }}</span></template>
      </a-table-column>
      <a-table-column key="task_status" title="任务状态" :width="102">
        <template #default="{ record }"><a-tag>{{ taskDeliveryProgressLabel(record) }}</a-tag></template>
      </a-table-column>
      <a-table-column key="request_mode" title="请求方式" :width="80"><template #default="{ record }">{{ requestMode(record) }}</template></a-table-column>
      <a-table-column key="usage" title="用量" :width="150"><template #default="{ record }">
        <span class="token-count">{{ usageSummary(record) }}</span>
        <small v-if="record.type === 'text' && record.cache_read" class="token-cache">缓存读取 {{ tokenCount(record.cache_read) }}</small>
      </template></a-table-column>
      <a-table-column key="actual_charged_points" title="费用（积分）" :width="104"><template #default="{ record }">{{ charge(record) }}</template></a-table-column>
      <a-table-column key="task_seconds" title="任务耗时" :width="88"><template #default="{ record }">{{ duration(record.task_seconds) }}</template></a-table-column>
      <a-table-column key="actions" title="详情" fixed="right" :width="76"><template #default="{ record }">
        <TableAction label="查看积分消耗详情" text="详情" tone="view" @click="selectedConsumption = record" />
      </template></a-table-column>
    </a-table>
    <a-button v-if="state.consumptionCursor" class="more" :disabled="state.busy" @click="state.nextConsumption">加载更多</a-button>
  </a-card>
  <a-drawer :open="!!currentConsumption" title="积分消耗详情" width="min(540px, 100vw)" @close="selectedConsumption = null">
    <div v-if="currentConsumption" class="billing-detail">
      <section>
        <h3>调用信息</h3>
        <a-descriptions :column="1" bordered size="small">
          <a-descriptions-item label="任务编号"><span class="detail-id">{{ currentConsumption.job_id }}</span></a-descriptions-item>
          <a-descriptions-item label="时间">{{ state.formatTime(currentConsumption.called_at) }}</a-descriptions-item>
          <a-descriptions-item label="令牌">{{ currentConsumption.key_alias || '非 Key 调用' }}</a-descriptions-item>
          <a-descriptions-item label="模型">{{ currentConsumption.model || '未命名模型' }}</a-descriptions-item>
          <a-descriptions-item label="任务类型">{{ taskTypes[currentConsumption.type] ?? currentConsumption.type }}</a-descriptions-item>
          <a-descriptions-item label="任务状态">{{ taskDeliveryProgressLabel(currentConsumption) }}</a-descriptions-item>
          <a-descriptions-item v-if="requestMode(currentConsumption, '')" label="请求方式">{{ requestMode(currentConsumption) }}</a-descriptions-item>
          <a-descriptions-item v-if="usageSummary(currentConsumption, '')" label="用量">{{ usageSummary(currentConsumption) }}</a-descriptions-item>
          <a-descriptions-item v-if="currentConsumption.task_seconds != null" label="任务耗时">{{ duration(currentConsumption.task_seconds) }}</a-descriptions-item>
        </a-descriptions>
      </section>
      <section>
        <h3>计费详情</h3>
        <a-descriptions :column="1" bordered size="small">
          <a-descriptions-item v-if="currentConsumption.billing_details?.mode && currentConsumption.billing_details.mode !== '—'" label="计费模式">{{ currentConsumption.billing_details.mode }}</a-descriptions-item>
          <a-descriptions-item v-if="currentConsumption.billing_details?.matched_tier" label="命中阶梯">{{ currentConsumption.billing_details.matched_tier }}</a-descriptions-item>
          <a-descriptions-item v-if="currentConsumption.net_charged_points != null" label="净扣积分">{{ charge(currentConsumption) }}</a-descriptions-item>
          <a-descriptions-item label="退还积分">{{ canonicalPoints(currentConsumption.refunded_points) }}</a-descriptions-item>
          <a-descriptions-item v-if="taskSettlementLabel(currentConsumption) !== '—'" label="账务状态">{{ taskSettlementLabel(currentConsumption) }}</a-descriptions-item>
        </a-descriptions>
      </section>
      <section v-if="mediaParameterRows(currentConsumption).length">
        <h3>生成参数</h3>
        <a-descriptions :column="1" bordered size="small">
          <a-descriptions-item v-for="item in mediaParameterRows(currentConsumption)" :key="item.label" :label="item.label">{{ item.value }}</a-descriptions-item>
        </a-descriptions>
      </section>
      <section v-if="currentConsumption.billing_details?.usage.length">
        <h3>{{ currentConsumption.type === 'text' ? '用量参数' : '计费用量' }}</h3>
        <a-descriptions v-if="currentConsumption.billing_details?.usage.length" :column="1" bordered size="small">
          <a-descriptions-item v-for="item in currentConsumption.billing_details.usage" :key="item.label" :label="item.label">{{ item.value }}</a-descriptions-item>
        </a-descriptions>
      </section>
      <section v-if="currentConsumption.billing_details?.tiers.length">
        <h3>平台积分费率</h3>
        <a-list v-if="currentConsumption.billing_details?.tiers.length" bordered :data-source="currentConsumption.billing_details.tiers" size="small">
          <template #renderItem="{ item }">
            <a-list-item>
              <div class="tier-detail">
                <div class="tier-heading"><strong>{{ item.label }}</strong><a-tag v-if="item.matched" color="success">已命中</a-tag></div>
                <span v-if="item.condition" class="detail-note">{{ item.condition }}</span>
                <div v-for="rate in item.rates" :key="rate.label" class="tier-rate"><span>{{ rate.label }}</span><span>{{ rate.points }} 积分 / {{ rate.unit }}</span></div>
              </div>
            </a-list-item>
          </template>
        </a-list>
        <p class="detail-note">费率为任务创建时的参考积分费率，最终以实扣积分为准。</p>
      </section>
    </div>
  </a-drawer>
</template>

<style scoped>
.wallet-history-title { margin: 0; color: var(--pro-text); font-size: 14px; font-weight: 650; }
.consumption-focus { margin-bottom: 12px; }
.wallet-history :deep(.ant-card-head-wrapper) { gap: 8px; }
.billing-toggle { display: inline-flex; align-items: center; gap: 6px; min-height: 28px; padding: 2px 8px; border: 1px solid transparent; border-radius: 6px; color: var(--pro-primary); background: transparent; font-size: 12px; white-space: nowrap; cursor: pointer; }
.billing-toggle:hover, .billing-toggle[aria-expanded='true'] { background: var(--pro-tint); }
.billing-toggle:focus-visible { outline: 2px solid var(--pro-primary); outline-offset: 2px; }
.billing-chevron { font-size: 9px; }
.billing-toggle[aria-expanded='true'] .billing-chevron { transform: rotate(180deg); }
.billing-info { margin: 0 0 14px; padding: 8px 12px; border-inline-start: 2px solid var(--pro-info-line); border-radius: 4px; color: var(--pro-info-text); background: var(--pro-info-bg); font-size: 12px; }
.model-label { display: inline-flex; align-items: center; gap: 6px; overflow-wrap: anywhere; }
.token-count { font-variant-numeric: tabular-nums; white-space: nowrap; }
.token-cache { display: block; color: var(--pro-muted); }
.detail-id { overflow-wrap: anywhere; }
.billing-detail { display: grid; gap: 20px; }
.billing-detail section { min-width: 0; }
.billing-detail h3 { margin: 0 0 8px; color: var(--pro-text); font-size: 13px; font-weight: 650; }
.detail-note { margin: 8px 0 0; color: var(--pro-muted); overflow-wrap: anywhere; }
.tier-detail { display: grid; gap: 6px; width: 100%; min-width: 0; }
.tier-heading, .tier-rate { display: flex; justify-content: space-between; align-items: baseline; flex-wrap: wrap; gap: 4px 12px; }
.tier-rate { color: var(--pro-muted); font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.model-filter-label { display: inline-flex; align-items: center; gap: 6px; max-width: 100%; vertical-align: middle; }
.model-filter-label > span:last-child { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.wallet-usage { margin-bottom: 16px; }
.points-bar { display: flex; overflow: hidden; height: 22px; border-radius: 7px; background: var(--pro-progression-track, var(--pro-line)); }
.points-status { align-self: center; margin-inline: 8px; color: var(--pro-text); font-size: 12px; }
.points-segment { flex: 0 1 0; min-width: 2px; padding: 0; border: 0; cursor: help; }
.points-segment:focus-visible { outline: 2px solid var(--pro-text); outline-offset: -2px; }
.points-tooltip-note { margin: 0 0 6px; color: var(--pro-muted); font-size: 12px; }
.points-breakdown { display: grid; gap: 5px; max-width: min(390px, 72vw); margin: 0; padding: 0; list-style: none; }
.points-breakdown li { display: grid; grid-template-columns: minmax(0, 1fr) max-content max-content; column-gap: 12px; overflow-wrap: anywhere; font-variant-numeric: tabular-nums; }
.points-text { background: #397cf0; }
.points-image { background: #a16cf5; }
.points-video { background: #16a99b; }
.points-reserved { background: #e9a23b; }
.points-remaining { background: #9aa7ba; }
.points-legend { display: grid; grid-template-columns: repeat(auto-fit, minmax(130px, 1fr)); gap: 12px; padding: 0; margin: 16px 0 10px; list-style: none; }
.points-legend li { display: grid; grid-template-columns: auto 1fr; align-items: center; gap: 3px 7px; min-width: 0; color: var(--pro-muted); }
.points-legend i { width: 9px; height: 9px; border-radius: 3px; }
.points-legend strong { grid-column: 2; color: var(--pro-text); font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.points-legend small { color: var(--pro-muted); font-weight: 400; }
.points-note { margin: 8px 0 0; color: var(--pro-muted); font-size: 12px; }
</style>
