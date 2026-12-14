<script setup lang="ts">
import { ElEmpty } from 'element-plus'
import 'element-plus/es/components/base/style/css'
import 'element-plus/es/components/empty/style/css'

defineProps<{ title: string }>()
</script>

<template>
  <main>
    <h1>{{ title }}</h1>
    <ElEmpty description="账户功能待接入" />
  </main>
</template>

<style>
body {
  margin: 0;
  background: #f7f8fa;
  color: #182230;
  font-family: Inter, system-ui, sans-serif;
}

main {
  max-width: 48rem;
  margin-inline: auto;
  padding: 3rem 1.5rem;
}

h1 {
  margin: 0;
  font-size: 1.75rem;
}
</style>
