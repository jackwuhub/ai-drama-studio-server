<script setup lang="ts">
import { formatBusinessNumber } from '../../shared/business-number'
import type { listingPriceSummary } from './pricing'

defineProps<{ price?: ReturnType<typeof listingPriceSummary> }>()
</script>

<template>
  <div v-if="price?.rates.length" class="listing-price">
    <span class="muted">{{ price.unitLabel }}</span>
    <dl class="listing-price-rates">
      <div v-for="rate in price.rates" :key="rate.label">
        <dt>{{ rate.label }}</dt><dd>{{ formatBusinessNumber(rate.points) }}</dd>
      </div>
    </dl>
  </div>
  <span v-else class="muted">{{ price?.note || '—' }}</span>
</template>

<style scoped>
.listing-price { display: grid; gap: 2px; font-variant-numeric: tabular-nums; }
.listing-price-rates { display: grid; gap: 2px; margin: 0; font-size: 12px; line-height: 1.4; overflow-wrap: anywhere; }
.listing-price-rates > div { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, auto); gap: 4px; }
.listing-price-rates dd { margin: 0; text-align: end; }
</style>
