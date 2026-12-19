<script setup lang="ts">
import { onMounted, ref } from 'vue'
import type { ServerErrorLog } from '../../api'
import type { WorkspaceState } from '../../workspace/use-workspace'

const props = defineProps<{ state: WorkspaceState }>()
const rows = ref<ServerErrorLog[]>([])
const cursor = ref('')
const loading = ref(false)
const error = ref('')
const detail = ref<ServerErrorLog | null>(null)

async function load(reset = false) {
  if (loading.value) return
  loading.value = true
  error.value = ''
  try {
    const page = await props.state.api.adminServerErrorLogs(reset ? '' : cursor.value)
    if (reset) rows.value = page.items
    else rows.value.push(...page.items)
    cursor.value = page.next_cursor ?? ''
  } catch (failure) {
    error.value = failure instanceof Error ? failure.message : '无法加载服务器错误日志'
  } finally {
    loading.value = false
  }
}

function search() {
  if (loading.value) return
  cursor.value = ''
  rows.value = []
  void load(true)
}

onMounted(() => void load(true))
</script>

<template>
  <a-card title="服务器错误日志">
    <template #extra><span class="muted">最多保留最近 100 条，重启后清空</span></template>
    <a-alert v-if="error" type="error" :message="error" show-icon>
      <template #action><a-button size="small" @click="load(!rows.length)">重试</a-button></template>
    </a-alert>
    <a-table :data-source="rows" :loading="loading" row-key="id" :pagination="false" :scroll="{ x: 900 }">
      <template #emptyText>暂无服务器错误日志</template>
      <a-table-column title="时间" key="occurred_at" width="190"><template #default="{ record }">{{ new Date(record.occurred_at).toLocaleString('zh-CN') }}</template></a-table-column>
      <a-table-column title="级别" key="level" width="90"><template #default="{ record }"><a-tag color="red">错误</a-tag></template></a-table-column>
      <a-table-column title="消息" key="message"><template #default="{ record }"><a-typography-text :ellipsis="{ tooltip: record.message }" :content="record.message" /></template></a-table-column>
      <a-table-column title="上下文" key="attributes" width="180"><template #default="{ record }">{{ record.attributes && Object.keys(record.attributes).length ? `${Object.keys(record.attributes).length} 项` : '—' }}</template></a-table-column>
      <a-table-column title="详情" key="detail" width="90"><template #default="{ record }"><a-button type="link" @click="detail = record">查看</a-button></template></a-table-column>
    </a-table>
    <a-button v-if="cursor && !error" class="more-server-errors" :loading="loading" @click="load(false)">加载更多</a-button>
  </a-card>
  <a-drawer :open="!!detail" title="服务器日志详情" width="560" @close="detail = null">
    <template v-if="detail">
      <a-descriptions :column="1" bordered size="small">
        <a-descriptions-item label="时间">{{ new Date(detail.occurred_at).toLocaleString('zh-CN') }}</a-descriptions-item>
        <a-descriptions-item label="级别">错误</a-descriptions-item>
        <a-descriptions-item label="消息"><pre class="log-text">{{ detail.message }}</pre></a-descriptions-item>
      </a-descriptions>
      <a-divider>安全上下文</a-divider>
      <pre class="log-text">{{ detail.attributes && Object.keys(detail.attributes).length ? JSON.stringify(detail.attributes, null, 2) : '—' }}</pre>
    </template>
  </a-drawer>
</template>

<style scoped>
.server-error-filter { margin-bottom: 16px; }
.more-server-errors { margin-top: 16px; }
.log-text { white-space: pre-wrap; overflow-wrap: anywhere; margin: 0; font-family: inherit; }
</style>
