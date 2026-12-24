<script setup lang="ts">
import type { PublicModel } from '../../api/types'
import { computed } from 'vue'
import { hasStartingPrice, publicPriceView } from './presentation'

const props = defineProps<{ price?: PublicModel['price'] }>()
const view = computed(() => publicPriceView(props.price))
const title = computed(() => props.price?.provisional === true || hasStartingPrice(props.price) ? '起步参考价' : '平台参考售价')
</script>

<template>
  <section class="price-panel" :aria-label="title">
    <div class="price-heading"><strong>{{ title }}</strong><span>{{ view.unitLabel || view.billing }}</span></div>
    <dl v-if="view.rates.length" class="price-rates">
      <div v-for="item in view.rates" :key="item.label"><dt>{{ item.label }}</dt><dd>{{ item.points }}</dd></div>
    </dl>
    <p v-if="view.note">{{ view.note }}</p>
  </section>
</template>

<style scoped>
.price-panel { min-width: 0; padding: 12px 14px; border-radius: 10px; background: var(--pro-tint); overflow-wrap: anywhere; }
.price-heading { display: flex; align-items: baseline; justify-content: space-between; flex-wrap: wrap; gap: 4px 10px; color: var(--pro-primary); }
.price-heading span, .price-rates dt { font-size: 12px; color: var(--pro-muted); }
.price-rates { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 8px 12px; margin: 8px 0 0; }
.price-rates > div:only-child { grid-column: 1 / -1; }
.price-rates dd { margin: 0; color: var(--pro-text); font-size: 16px; font-weight: 650; font-variant-numeric: tabular-nums; }
.price-panel p { margin: 6px 0 0; color: var(--pro-muted); }
</style>
