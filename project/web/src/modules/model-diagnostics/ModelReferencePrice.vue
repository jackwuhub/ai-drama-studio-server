<script setup lang="ts">
import { computed } from 'vue'
import type { UpstreamOffering } from '../../api/types'
import { formatBusinessPercent } from '../../shared/business-number'
import { listingPriceRange } from './pricing'

const props = defineProps<{ offering?: UpstreamOffering }>()
const summary = computed(() => props.offering?.reference_price_rule
  ? listingPriceRange({ ...props.offering, status: 'unpublished', pricing_rule: props.offering.reference_price_rule })
  : undefined)
</script>

<template>
  <div class="reference-price">
    <template v-if="summary?.range || summary?.rates.length">
      <span class="muted">{{ summary.unitLabel.replace('积分 / ', '元 / ') }}</span>
      <span v-if="summary.range">{{ summary.range }}</span>
      <template v-else>
        <span v-for="rate in summary.rates" :key="rate.label">{{ rate.label }} {{ rate.points }}</span>
        <span v-if="summary.note" class="muted">{{ summary.note }}</span>
      </template>
    </template>
    <span v-else class="muted">未记录参考价</span>
    <span v-if="offering?.markup_percent != null">加价 {{ formatBusinessPercent(offering.markup_percent) }}</span>
    <span v-else-if="summary?.range" class="muted">加价未设置</span>
  </div>
</template>

<style scoped>
.reference-price { display: grid; gap: 2px; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
</style>
