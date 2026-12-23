<script setup lang="ts">
import { computed } from 'vue'
import type { UpstreamOffering } from '../../api/types'
import { operatorPublishedPrice } from '../public-models/presentation'

const props = defineProps<{ offering?: UpstreamOffering }>()
const price = computed(() => operatorPublishedPrice(props.offering))
</script>

<template>
  <span v-if="price.rates.length" class="listing-price">{{ price.rates[0]?.points }} {{ price.unitLabel }}</span>
  <span v-else class="muted">{{ price.note }}</span>
</template>

<style scoped>
.listing-price { font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
</style>
