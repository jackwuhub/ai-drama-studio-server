<script setup lang="ts">
import { formatBusinessNumber, formatBusinessPercent, formatPriceEstimate } from '../../shared/business-number'
import type { listingPriceSummary, textListingPrice } from './pricing'

defineProps<{ price?: ReturnType<typeof listingPriceSummary> & { textPrice?: ReturnType<typeof textListingPrice> } }>()
</script>

<template>
  <div v-if="price?.textPrice" class="listing-price">
    <span class="muted">积分 / 100 万 Token</span>
    <span>加价 {{ formatBusinessPercent(price.textPrice.markup) }}</span>
    <span>上游参考价（元） {{ formatPriceEstimate(price.textPrice.upstream) }}</span>
    <span>下游价 {{ formatBusinessNumber(price.textPrice.downstream) }}</span>
  </div>
  <span v-else-if="price?.rates.length" class="listing-price">{{ formatBusinessNumber(price.rates[0]?.points) }} {{ price.unitLabel }}</span>
  <span v-else class="muted">{{ price?.note || '—' }}</span>
</template>

<style scoped>
.listing-price { display: grid; gap: 2px; text-align: start; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
</style>
