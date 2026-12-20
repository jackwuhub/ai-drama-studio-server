<script setup lang="ts">
import { computed } from 'vue'
import type { listingPriceSummary } from './pricing'

const props = defineProps<{ price?: ReturnType<typeof listingPriceSummary> }>()
const formatter = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 8 })
const amount = (value: number) => value > 0 && value < 1e-8 ? value.toExponential(4) : formatter.format(value)
// Keep the two prices paired under the same billing dimension.
type PriceRate = ReturnType<typeof listingPriceSummary>['rates'][number]
const lowest = computed(() => (props.price?.rates ?? []).reduce<PriceRate | undefined>(
  (best, rate) => !best || rate.upstream < best.upstream ? rate : best, undefined))
const remaining = computed(() => (props.price?.rates ?? []).filter(rate => rate !== lowest.value))
</script>

<template>
  <div v-if="price?.markup !== undefined" class="listing-price">
    <span>加价 {{ price.markup }}%</span>
    <div v-if="lowest" class="listing-price-rate">
      <small class="muted">{{ lowest.label }}</small>
      <span>最低原价参考 ¥{{ amount(lowest.upstream) }}</span>
      <span>对应加价后 {{ amount(lowest.marked) }} 积分</span>
    </div>
    <details v-if="remaining.length" class="listing-price-details">
      <summary>其他计费明细（{{ remaining.length }}）</summary>
      <div v-for="rate in remaining" :key="rate.label" class="listing-price-rate">
        <small class="muted">{{ rate.label }}</small>
        <span>上游{{ rate.pinned ? '参考' : rate.saved ? '锁定价估算' : '最低参考' }} ¥{{ amount(rate.upstream) }}</span>
        <span>加价后参考 {{ amount(rate.marked) }} 积分</span>
      </div>
    </details>
    <small v-if="!price.rates.length" class="muted">暂无可核实预估</small>
  </div>
  <span v-else class="muted">—</span>
</template>

<style scoped>
.listing-price { display: grid; gap: 2px; font-variant-numeric: tabular-nums; }
.listing-price-rate { display: grid; gap: 2px; margin-top: 6px; overflow-wrap: anywhere; }
.listing-price-details summary { cursor: pointer; color: var(--pro-primary); margin-top: 3px; }
</style>
