<script setup lang="ts">
defineProps<{ title: string; description?: string }>()
</script>

<template>
  <a-empty :description="title">
    <template #default><p v-if="description" class="muted">{{ description }}</p><slot /></template>
  </a-empty>
</template>
