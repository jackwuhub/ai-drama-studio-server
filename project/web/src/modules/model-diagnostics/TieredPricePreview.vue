<script setup lang="ts">
import { computed, ref } from 'vue'
import type { UpstreamCatalogModel } from '../../api/types'
import { formatBusinessNumber as amount, formatPriceEstimate } from '../../shared/business-number'
import { buildTieredPreview } from './tiered-preview'

const props = defineProps<{ model: UpstreamCatalogModel; markup?: string; compact?: boolean }>()
const branch = ref<'lower' | 'upper'>('lower')
const serviceTier = ref('')
const expanded = ref(false)
const groups = computed(() => {
  const declared = Array.isArray(props.model.upstream_spec.enable_groups)
    ? props.model.upstream_spec.enable_groups.filter((value): value is string => typeof value === 'string') : []
  const rates = props.model.upstream_spec.group_ratios
  const known = typeof rates === 'object' && rates && !Array.isArray(rates) ? rates as Record<string, unknown> : {}
  const grouped = new Map((props.model.channel_prices ?? []).map(item => [item.group, item.group_ratio]))
  const names = [...new Set([...declared, ...Object.keys(known), ...grouped.keys()])]
  return names.map(name => {
    const raw = grouped.get(name) ?? known[name]
    const rate = typeof raw === 'number' || (typeof raw === 'string' && /^(?:0|[1-9]\d*)(?:\.\d+)?$/.test(raw)) ? Number(raw) : NaN
    return { name, ratio: rate, known: Number.isFinite(rate) && rate > 0 }
  })
})
const expression = computed(() => props.model.upstream_spec.billing_expr)
const preview = computed(() => typeof expression.value === 'string'
  ? buildTieredPreview(expression.value, groups.value.filter(group => group.known), serviceTier.value, branch.value) : null)
const factor = computed(() => {
  if (props.markup == null || !/^(?:0|[1-9]\d*)(?:\.\d+)?$/.test(props.markup.trim())) return undefined
  const n = 1 + Number(props.markup) / 100
  return Number.isFinite(n) ? n : undefined
})
function serviceName(value: string) {
  if (value === '\u200bpriority') return '优先（特殊参数）'
  return ({ priority: '优先', fast: '快速', ultrafast: '极速' } as Record<string, string>)[value] ?? '其他（独立档位）'
}
</script>

<template>
  <details v-if="compact" class="tiered-disclosure" @toggle="expanded = ($event.currentTarget as HTMLDetailsElement).open">
    <summary><strong>动态计费</strong><span v-if="expanded">收起分组示例</span><span v-else>展开分组示例</span></summary>
    <div v-if="expanded" class="tiered-disclosure-body" role="region" aria-label="分组价格示例" tabindex="0">
      <TieredPricePreview :model="model" :markup="markup" />
    </div>
  </details>
  <div v-else class="tiered-preview" aria-label="动态计费示例">
    <template v-if="preview && preview.rows.length">
      <strong>示例 · 约 100 万 Token</strong>
      <p class="muted">每次 {{ amount(preview.example.inputTokens) }} 输入 + {{ amount(preview.example.outputTokens) }} 输出，无缓存。AICost 上游金额按人民币元计，不换汇；示例不代表实际结算。</p>
      <div class="scenario">
        <div class="scenario-field">上下文 <a-select :dropdown-match-select-width="false" v-model:value="branch" size="small" aria-label="上下文档位"><a-select-option value="lower">短档</a-select-option><a-select-option value="upper">长档</a-select-option></a-select></div>
        <div class="scenario-field">服务档位 <a-select :dropdown-match-select-width="false" v-model:value="serviceTier" size="small" aria-label="服务档位"><a-select-option value="">默认</a-select-option><a-select-option v-for="tier in preview.serviceTiers" :key="tier.value" :value="tier.value">{{ serviceName(tier.value) }} · {{ amount(tier.multiplier) }}×</a-select-option></a-select></div>
      </div>
      <p class="muted">以 {{ amount(preview.threshold) }} Token 为上下文分档点。本例按 {{ amount(preview.example.repetitions) }} 次请求折算至 {{ amount(preview.example.totalTokens) }} Token；不同分组、上下文与服务档位结果不同。</p>
      <table class="tiered-table">
        <thead><tr><th>分组</th><th>示例参考（元）</th><th v-if="markup != null">加价后参考（积分）</th></tr></thead>
        <tbody>
          <tr v-for="row in preview.rows" :key="row.group" data-workspace-data-row>
            <th scope="row">{{ row.group }}</th><td>{{ formatPriceEstimate(row.example.total) }}</td>
            <td v-if="markup != null">{{ factor === undefined ? '—' : formatPriceEstimate(row.example.total * factor) }}</td>
          </tr>
          <tr v-for="group in groups.filter(item => !item.known)" :key="group.name" data-workspace-data-row>
            <th scope="row">{{ group.name }}</th><td :colspan="markup == null ? 1 : 2" class="muted">缺少分组倍率</td>
          </tr>
        </tbody>
      </table>
      <details>
        <summary>查看各用量维度的每百万参考值</summary>
        <table class="tiered-table">
          <thead><tr><th>分组</th><th>输入</th><th>输出</th><th>缓存读</th><th>缓存写</th></tr></thead>
          <tbody><tr v-for="row in preview.rows" :key="row.group" data-workspace-data-row>
            <th scope="row">{{ row.group }}</th>
            <td>{{ amount(row[branch].input) }}</td><td>{{ amount(row[branch].output) }}</td>
            <td>{{ amount(row[branch].cacheRead) }}</td><td>{{ amount(row[branch].cacheWrite) }}</td>
          </tr></tbody>
        </table>
      </details>
    </template>
    <span v-else class="muted">{{ groups.some(item => item.known) ? '暂无法估算：该分档结构还不支持示例计算。' : '暂无法估算：目录没有有效的分组倍率。' }}</span>
    <details v-if="typeof expression === 'string'" class="muted">
      <summary>查看计费依据（原始表达式）</summary>
      <code class="tiered-source">{{ expression }}</code>
    </details>
  </div>
</template>

<style scoped>
.tiered-preview { display: grid; gap: 6px; min-width: 0; margin-bottom: 12px; }
.tiered-preview p { margin: 0; }
.tiered-table { width: 100%; border-collapse: collapse; }
.tiered-table th, .tiered-table td { text-align: left; padding: 5px 8px 5px 0; overflow-wrap: anywhere; border-bottom: 1px solid var(--pro-line); }
.tiered-table td { font-variant-numeric: tabular-nums; }
.scenario { display: flex; gap: 14px; flex-wrap: wrap; }
.scenario-field { display: flex; align-items: center; gap: 5px; }
.scenario-field :deep(.ant-select) { min-width: 72px; }
.tiered-source { white-space: pre-wrap; overflow-wrap: anywhere; }
.tiered-disclosure { min-width:0 }
.tiered-disclosure > summary { color:var(--pro-primary); cursor:pointer; padding-block:2px }
.tiered-disclosure > summary span { margin-inline-start:8px; font-size:12px }
.tiered-disclosure-body { max-height:min(240px, 36vh); min-width:0; overflow:auto; padding:6px 4px 0 0; scrollbar-gutter:stable }
</style>
