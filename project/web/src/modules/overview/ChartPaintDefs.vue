<script setup lang="ts">
import { chartTones, type ChartPaintKind } from './chart-paint'
import { chartBlue, chartColor, chartDepth } from '../../shared/chart-palette.ts'
defineProps<{ paintId: (tone: string, kind: ChartPaintKind) => string }>()
</script>

<template>
  <defs>
    <template v-for="tone in chartTones" :key="tone">
      <linearGradient :id="paintId(tone, 'fill')" x1="0%" y1="0%" x2="100%" y2="100%">
        <stop offset="0%" :stop-color="tone" />
        <stop offset="100%" :stop-color="chartDepth(tone)" />
      </linearGradient>
      <linearGradient :id="paintId(tone, 'bar')" x1="0%" y1="0%" x2="0%" y2="100%">
        <stop offset="0%" :stop-color="tone" />
        <stop offset="100%" :stop-color="chartDepth(tone)" />
      </linearGradient>
      <linearGradient :id="paintId(tone, 'area')" x1="0%" y1="0%" x2="0%" y2="100%">
        <stop offset="0%" :stop-color="tone === chartBlue ? chartColor('wash') : tone" :stop-opacity="tone === chartBlue ? 1 : .28" />
        <stop offset="100%" :stop-color="tone === chartBlue ? chartColor('clear') : tone" :stop-opacity="tone === chartBlue ? 1 : 0" />
      </linearGradient>
    </template>
  </defs>
</template>
