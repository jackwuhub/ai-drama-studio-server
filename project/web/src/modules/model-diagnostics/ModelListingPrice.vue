<script setup lang="ts">
import { formatBusinessNumber, formatBusinessPercent, formatPriceEstimate } from '../../shared/business-number'
import type { listingPriceSummary, textListingPrice } from './pricing'

defineProps<{ price?: ReturnType<typeof listingPriceSummary> & { provisional?: boolean; historical?: boolean; textPrice?: ReturnType<typeof textListingPrice> };
  savedMarkup?: string; provisional?: boolean }>()

</script>

<template>
  <div v-if="savedMarkup != null" class="listing-price">
    <span :title="`${savedMarkup}%`">已保存加价 {{ formatBusinessPercent(savedMarkup) }}</span>
    <template v-if="price?.rates.length">
      <span class="muted">{{ price.historical ? '上次目录参考价' : provisional || price.provisional ? '起步参考价' : '平台售价' }} · {{ price.unitLabel }}</span>
      <span v-for="rate in price.rates" :key="rate.label">{{ rate.label }} {{ rate.points }}{{ price.provisional ? ' 起' : '' }}</span>
    </template>
    <span v-else class="muted">{{ price?.note || '暂无平台售价' }}</span>
  </div>
  <div v-else-if="price?.rates.length === 2 && price.rates[0]?.label === '输入（含缓存）'" class="listing-price">
    <span class="muted">{{ price.provisional ? '目录参考价 · ' : '' }}{{ price.unitLabel }}</span>
    <span v-for="rate in price.rates" :key="rate.label">{{ rate.label }} {{ rate.points }}</span>
  </div>
  <div v-else-if="price?.textPrice" class="listing-price">
    <span class="muted">积分 / 100 万 Token</span>
    <span>加价 {{ formatBusinessPercent(price.textPrice.markup) }}</span>
    <span>上游价 {{ formatPriceEstimate(price.textPrice.upstream) }}</span>
    <span>下游价 {{ formatBusinessNumber(price.textPrice.downstream) }}</span>
  </div>
  <span v-else-if="price?.rates.length" class="listing-price">{{ formatBusinessNumber(price.rates[0]?.points) }} {{ price.unitLabel }}</span>
  <span v-else class="muted">{{ price?.note || '—' }}</span>
</template>

<style scoped>
.listing-price { display: grid; gap: 2px; text-align: start; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
</style>
