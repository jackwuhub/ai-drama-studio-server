<script setup lang="ts">
import { onMounted, ref } from 'vue'
import TableAction from '../../components/TableAction.vue'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { notify } from '../../components/feedback/notify'

const notifyError = (error: unknown) => notify('error', error instanceof Error ? error.message : '操作失败')
const notifySuccess = (message: string) => notify('success', message)

type Release = { id: string; version: string; architecture: string; filename: string; size_bytes: number; sha256: string; notes: string; status: 'draft' | 'published' | 'withdrawn'; published_at?: string }
const props = defineProps<{ state: WorkspaceState }>()
const rows = ref<Release[]>([])
const loading = ref(false)
const uploading = ref(false)
const selected = ref<File | null>(null)
const version = ref('')
const architecture = ref('amd64')
const notes = ref('')
const open = ref(false)
const labels = { draft: '草稿', published: '已发布', withdrawn: '已撤回' }
async function refresh() {
  loading.value = true
  try { rows.value = (await props.state.api.request<{ items: Release[] }>('/admin/client-releases')).items }
  catch (error) { notifyError(error) }
  finally { loading.value = false }
}
function chooseFile(event: Event) {
  selected.value = (event.target as HTMLInputElement).files?.[0] ?? null
}
async function upload() {
  if (!selected.value || !version.value.trim()) return
  const form = new FormData()
  form.set('version', version.value.trim()); form.set('architecture', architecture.value)
  form.set('notes', notes.value); form.set('file', selected.value)
  uploading.value = true
  try {
    await props.state.api.request('/admin/client-releases', 'POST', form)
    notifySuccess('客户端版本已保存为草稿')
    open.value = false; selected.value = null; version.value = ''; notes.value = ''
    await refresh()
  } catch (error) { notifyError(error) }
  finally { uploading.value = false }
}
async function changeStatus(row: Release, action: 'publish' | 'withdraw') {
  loading.value = true
  try {
    await props.state.api.request('/admin/client-releases/' + encodeURIComponent(row.id) + '/' + action, 'POST')
    notifySuccess(action === 'publish' ? '版本已发布' : '版本已撤回')
    await refresh()
  } catch (error) { notifyError(error) }
  finally { loading.value = false }
}
onMounted(refresh)
</script>
<template>
  <a-card title="客户端版本">
    <template #extra><a-button type="primary" @click="open = true">上传版本</a-button></template>
    <a-table :data-source="rows" row-key="id" :loading="loading" :pagination="false" :scroll="{ x: 800 }">
      <a-table-column title="版本" data-index="version" />
      <a-table-column title="平台"><template #default="{ record }">Windows · {{ record.architecture }}</template></a-table-column>
      <a-table-column title="文件"><template #default="{ record }"><div>{{ record.filename }}</div><small>{{ (record.size_bytes / 1048576).toFixed(1) }} MiB</small></template></a-table-column>
      <a-table-column title="状态"><template #default="{ record }"><a-tag :color="record.status === 'published' ? 'green' : 'default'">{{ labels[record.status as keyof typeof labels] }}</a-tag></template></a-table-column>
      <a-table-column title="操作" fixed="right" :width="100"><template #default="{ record }">
        <TableAction v-if="record.status !== 'published'" label="发布客户端版本" text="发布" tone="primary" @click="changeStatus(record, 'publish')" />
        <a-popconfirm v-else title="撤回后官网下载将不可用，继续吗？" @confirm="changeStatus(record, 'withdraw')">
          <TableAction label="撤回客户端版本" text="撤回" tone="danger" />
        </a-popconfirm>
      </template></a-table-column>
    </a-table>
  </a-card>
  <a-modal v-model:open="open" title="上传 Windows 客户端" :footer="null" :mask-closable="!uploading">
    <a-form v-if="open" layout="vertical" @submit.prevent="upload">
      <a-form-item label="版本号" required><a-input v-model:value="version" placeholder="例如 1.0.0" /></a-form-item>
      <a-form-item label="CPU 架构"><a-select v-model:value="architecture" :options="[{ value: 'amd64', label: 'Windows x64' }, { value: 'arm64', label: 'Windows ARM64' }]" /></a-form-item>
      <a-form-item label="发布文件" required><input type="file" accept=".zip,.exe" @change="chooseFile" /><div class="muted">上传 ZIP 或 EXE，最大 512 MiB。</div></a-form-item>
      <a-form-item label="更新说明"><a-textarea v-model:value="notes" :maxlength="16000" :rows="4" /></a-form-item>
      <a-button type="primary" html-type="submit" :loading="uploading" :disabled="!selected || !version.trim()">保存草稿</a-button>
    </a-form>
  </a-modal>
</template>
