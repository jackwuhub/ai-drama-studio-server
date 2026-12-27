<script setup lang="ts">
import type { listingPriceRange } from './pricing'

defineProps<{ price?: ReturnType<typeof listingPriceRange> }>()
</script>

<template>
  <div class="listing-price">
    <template v-if="price?.range || price?.rates.length">
      <span class="muted">{{ price.unitLabel }}</span>
      <span v-if="price.range">{{ price.range }}</span>
      <template v-else>
        <span v-for="rate in price.rates" :key="rate.label">{{ rate.label }} {{ rate.points }}</span>
      </template>
    </template>
    <span v-else class="muted">{{ price?.note || '暂无平台售价' }}</span>
  </div>
</template>

<style scoped>
.listing-price { display: grid; gap: 2px; text-align: start; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
</style>
