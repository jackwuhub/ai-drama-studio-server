<script setup lang="ts">
import { GiftOutlined, UserOutlined, WechatOutlined } from '@ant-design/icons-vue'
defineProps<{ source: 'manual' | 'wechat' | 'point_code' }>()
</script>

<template>
  <a-space class="recharge-source" :size="6">
    <WechatOutlined v-if="source === 'wechat'" aria-hidden="true" style="color: var(--pro-good)" />
    <GiftOutlined v-else-if="source === 'point_code'" aria-hidden="true" />
    <UserOutlined v-else aria-hidden="true" />
    {{ source === 'wechat' ? '微信支付' : source === 'point_code' ? '充值码兑换' : '人工充值' }}
  </a-space>
</template>

<style scoped>
.recharge-source { white-space: nowrap; }
</style>
