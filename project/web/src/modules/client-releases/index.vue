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
const labels = { draft: '草稿', published: '已上架', withdrawn: '已下架' }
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
    notifySuccess('客户端已上架')
    open.value = false; selected.value = null; version.value = ''; notes.value = ''
    await refresh()
  } catch (error) { notifyError(error) }
  finally { uploading.value = false }
}
async function deleteRelease(row: Release) {
  loading.value = true
  try {
    await props.state.api.request('/admin/client-releases/' + encodeURIComponent(row.id), 'DELETE')
    notifySuccess('客户端版本已删除')
    await refresh()
  } catch (error) { notifyError(error) }
  finally { loading.value = false }
}
onMounted(refresh)
</script>
<template>
  <a-card title="客户端版本">
    <template #extra><a-button type="primary" @click="open = true">上传并上架</a-button></template>
    <a-table :data-source="rows" row-key="id" :loading="loading" :pagination="false" :scroll="{ x: 636 }" table-layout="fixed">
      <a-table-column title="版本" data-index="version" :width="100" />
      <a-table-column title="平台" :width="140"><template #default="{ record }">Windows · {{ record.architecture }}</template></a-table-column>
      <a-table-column title="文件"><template #default="{ record }"><div>{{ record.filename }}</div><small>{{ (record.size_bytes / 1048576).toFixed(1) }} MiB</small></template></a-table-column>
      <a-table-column title="状态" :width="90"><template #default="{ record }"><a-tag :color="record.status === 'published' ? 'green' : 'default'">{{ labels[record.status as keyof typeof labels] }}</a-tag></template></a-table-column>
      <a-table-column title="操作" fixed="right" :width="76"><template #default="{ record }">
        <a-popconfirm :title="record.status === 'published' ? '删除后用户将无法下载此版本，确认删除？' : '确认永久删除此版本？'" ok-text="删除" cancel-text="取消" @confirm="deleteRelease(record)">
          <TableAction label="删除客户端版本" text="删除" tone="danger" />
        </a-popconfirm>
      </template></a-table-column>
    </a-table>
  </a-card>
  <a-modal v-model:open="open" title="上传并上架 Windows 客户端" :footer="null" :mask-closable="!uploading">
    <a-form v-if="open" layout="vertical" @submit.prevent="upload">
      <a-form-item label="版本号" required><a-input v-model:value="version" placeholder="例如 1.0.0" /></a-form-item>
      <a-form-item label="CPU 架构"><a-select v-model:value="architecture" :options="[{ value: 'amd64', label: 'Windows x64' }, { value: 'arm64', label: 'Windows ARM64' }]" /></a-form-item>
      <a-form-item label="发布文件" required><input type="file" accept=".zip,.exe" @change="chooseFile" /><div class="muted">上传 ZIP 或 EXE，最大 512 MiB。</div></a-form-item>
      <a-form-item label="更新说明"><a-textarea v-model:value="notes" :maxlength="16000" :rows="4" /></a-form-item>
      <a-button type="primary" html-type="submit" :loading="uploading" :disabled="!selected || !version.trim()">上架</a-button>
    </a-form>
  </a-modal>
</template>
