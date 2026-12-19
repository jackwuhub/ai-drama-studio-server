<script setup lang="ts">
import { defineAsyncComponent } from 'vue'
import type { WorkspaceState } from '../../workspace/use-workspace'
const props = defineProps<{ state: WorkspaceState }>()
const View = defineAsyncComponent(() => import(props.state.admin ? '../admin-activations/index.vue' : '../user-activations/index.vue'))
</script>
<template><View :state="state" /></template>
