<script setup lang="ts">
import { UserOutlined, WechatOutlined } from '@ant-design/icons-vue'
defineProps<{ source: 'manual' | 'wechat' }>()
</script>

<template>
  <a-space :size="6">
    <WechatOutlined v-if="source === 'wechat'" aria-hidden="true" style="color: var(--pro-good)" />
    <UserOutlined v-else aria-hidden="true" />
    {{ source === 'wechat' ? '微信支付' : '人工充值' }}
  </a-space>
</template>
