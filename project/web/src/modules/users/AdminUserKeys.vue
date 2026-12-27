<script setup lang="ts">
import { ref, watch } from 'vue'
import { ApiError, type ApiClient } from '../../api/client'
import type { KeySummary } from '../../api/types'

const props = defineProps<{
  api: Pick<ApiClient, 'adminUserKeys' | 'hasSession'>
  operatorId: string
  userId: string
}>()
const rows = ref<KeySummary[]>([])
const loading = ref(false)
const listError = ref('')
const attempt = ref(0)

const columns = [
  { title: '别名', key: 'alias', dataIndex: 'alias', width: 120, ellipsis: true },
  { title: '前缀', key: 'prefix', dataIndex: 'prefix', width: 140, ellipsis: true },
  { title: '状态', key: 'status', width: 90 },
]
const statuses: Record<string, { label: string; color: string }> = {
  active: { label: '启用', color: 'green' },
  paused: { label: '已暂停', color: 'orange' },
  revoked: { label: '已撤销', color: 'default' },
  expired: { label: '已过期', color: 'default' },
}

watch(() => [props.api, props.operatorId, props.userId, attempt.value] as const,
  async ([api, operatorId, userId], _, onCleanup) => {
    rows.value = []
    listError.value = ''
    loading.value = false
    if (!operatorId || !userId) return

    const controller = new AbortController()
    onCleanup(() => controller.abort())
    loading.value = true
    try {
      const result = await api.adminUserKeys(userId, controller.signal)
      if (controller.signal.aborted || !api.hasSession()) return
      rows.value = result.items
    } catch (error) {
      if (controller.signal.aborted) return
      listError.value = error instanceof ApiError && error.status === 403
        ? '当前运营账号没有权限查看该用户的 API Key。'
        : '无法加载该用户的 API Key。'
    } finally {
      if (!controller.signal.aborted) loading.value = false
    }
  }, { immediate: true, flush: 'sync' })
</script>

<template>
  <a-divider>用户 API Key</a-divider>
  <a-alert v-if="listError" :message="listError" type="error" show-icon>
    <template #action><a-button size="small" @click="attempt++">重新加载</a-button></template>
  </a-alert>
  <a-table v-else :data-source="rows" :columns="columns" :loading="loading" :pagination="false" row-key="key_id" :scroll="{ x: 350 }" table-layout="fixed" size="small" :locale="{ emptyText: '暂无 API Key' }">
    <template #bodyCell="{ column, record }">
      <a-tag v-if="column.key === 'status'" :color="statuses[record.status]?.color">{{ statuses[record.status]?.label ?? record.status }}</a-tag>
    </template>
  </a-table>
</template>
