<script setup lang="ts">
import { WechatOutlined } from '@ant-design/icons-vue'
import { computed } from 'vue'
import type { PaymentPackage } from '../../api/payment-types.ts'
import { money as formatMoney } from './presentation.ts'

const props = defineProps<{ packages?: PaymentPackage[]; preview?: boolean; busy?: boolean; draft?: { name: string; points: number | null; basePriceFen: number | null; priceFen: number | null } }>()
const emit = defineEmits<{ purchase: [pkg: PaymentPackage] }>()
const cards = computed(() => props.preview && props.draft ? [{ ...props.draft, id: 'package-draft', purchasable: null }] : (props.packages ?? []).map(pkg => ({ ...pkg, purchasable: pkg })))
const money = (value: number | null) => value === null ? '–' : formatMoney(value)
</script>

<template>
  <div v-if="cards.length" class="package-grid" role="group" :aria-label="preview ? '积分套餐预览' : '可购买的积分套餐'">
    <article v-for="item in cards" :key="item.id" class="package-option">
      <span class="package-name" data-workspace-reveal="content">{{ item.name || '–' }}</span>
      <span class="package-points" data-workspace-reveal="content"><strong>{{ item.points?.toLocaleString('zh-CN') ?? '–' }}</strong> 积分</span>
      <dl class="package-breakdown" data-workspace-reveal="content">
        <dt>基础售价</dt><dd>{{ money(item.basePriceFen) }}</dd>
        <dt>平台手续费</dt><dd>{{ money(item.priceFen !== null && item.basePriceFen !== null ? item.priceFen - item.basePriceFen : null) }}</dd>
        <dt>合计</dt><dd class="package-price">{{ money(item.priceFen) }}</dd>
      </dl>
      <a-button type="primary" data-workspace-reveal="content" :disabled="preview || busy" :aria-label="preview ? '微信支付预览' : `购买${item.name}，${money(item.priceFen)}`" @click="!preview && item.purchasable && emit('purchase', item.purchasable)">
        <template #icon><WechatOutlined aria-hidden="true" /></template>微信支付 · {{ money(item.priceFen) }}
      </a-button>
    </article>
  </div>
  <a-empty v-else description="暂无可购买的积分套餐" />
</template>

<style scoped>
.package-grid { display: flex; flex-wrap: wrap; gap: 12px; container-type: inline-size; }
.package-option { display: grid; grid-template-rows: auto auto 1fr auto; flex: 1 1 100%; min-width: 0; gap: 8px; padding: 14px; border: 1px solid var(--pro-line); border-radius: 9px; color: var(--pro-text); background: var(--pro-subtle); }
@container (min-width: 452px) { .package-option { flex-basis: calc((100% - 12px) / 2); } }
@container (min-width: 684px) { .package-option { flex-basis: calc((100% - 24px) / 3); } }
@container (min-width: 1380px) { .package-option { flex-basis: calc((100% - 60px) / 6); } }
.package-option:hover { border-color: var(--pro-primary); }
.package-name { color: var(--pro-muted); overflow-wrap: anywhere; }
.package-points { font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.package-points strong { font-size: 24px; line-height: 1.2; }
.package-price { color: var(--pro-primary); font-size: 16px; font-variant-numeric: tabular-nums; font-weight: 650; }
.package-breakdown { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, auto); gap: 6px 10px; align-content: start; align-items: baseline; margin: 0; }
.package-breakdown dt, .package-breakdown dd { overflow-wrap: anywhere; }
.package-breakdown dt { color: var(--pro-muted); }
.package-breakdown dd { margin: 0; text-align: end; font-variant-numeric: tabular-nums; }
.package-option :deep(.ant-btn) { min-width: 0; width: 100%; }
</style>
