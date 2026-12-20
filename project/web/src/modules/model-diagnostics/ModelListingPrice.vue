<script setup lang="ts">
import type { listingPriceSummary } from './pricing'

defineProps<{ price?: ReturnType<typeof listingPriceSummary> }>()
const formatter = new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 8 })
const amount = (value: number) => value > 0 && value < 1e-8 ? value.toExponential(4) : formatter.format(value)
</script>

<template>
  <div v-if="price?.markup !== undefined" class="listing-price">
    <span>加价 {{ price.markup }}%</span>
    <div v-for="rate in price.rates" :key="rate.label" class="listing-price-rate">
      <small class="muted">{{ rate.label }}</small>
      <span>上游{{ rate.pinned ? '参考' : rate.saved ? '锁定价估算' : '最低参考' }} {{ rate.reference ? '' : '¥' }}{{ amount(rate.upstream) }}</span>
      <span>加价后参考 {{ amount(rate.marked) }}{{ rate.reference ? '' : ' 积分' }}</span>
    </div>
    <small v-if="!price.rates.length" class="muted">暂无可核实预估</small>
  </div>
  <span v-else class="muted">—</span>
</template>

<style scoped>
.listing-price { display: grid; gap: 2px; font-variant-numeric: tabular-nums; }
.listing-price-rate { display: grid; gap: 2px; margin-top: 6px; overflow-wrap: anywhere; }
</style>
