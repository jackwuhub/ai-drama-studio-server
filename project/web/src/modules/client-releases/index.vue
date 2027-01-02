<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { notify } from '../../components/feedback/notify'

type Architecture = 'amd64' | 'arm64'
type Release = { id: string; version: string; architecture: Architecture; filename: string; size_bytes: number; notes: string; published_at?: string }
type ReleasePage = { items: Release[]; next_versions: Record<Architecture, string> }

const props = defineProps<{ state: WorkspaceState }>()
const architectures: { id: Architecture; label: string }[] = [
  { id: 'amd64', label: 'Windows x64' },
  { id: 'arm64', label: 'Windows ARM64' },
]
const rows = ref<Release[]>([])
const nextVersions = ref<Record<Architecture, string>>({ amd64: '', arm64: '' })
const loading = ref(false)
const uploading = ref(false)
const loadError = ref('')
const uploadError = ref('')
const selected = ref<File | null>(null)
const version = ref('')
const architecture = ref<Architecture>('amd64')
const notes = ref('')
const open = ref(false)
const current = computed(() => rows.value.find(row => row.architecture === architecture.value))
const releaseFor = (arch: Architecture) => rows.value.find(row => row.architecture === arch)

async function refresh() {
  loading.value = true
  loadError.value = ''
  try {
    const page = await props.state.api.request<ReleasePage>('/admin/client-releases')
    rows.value = page.items
    nextVersions.value = page.next_versions
  } catch (error) {
    loadError.value = error instanceof Error ? error.message : '读取客户端版本失败'
  } finally { loading.value = false }
}
function openUpload(arch: Architecture) {
  architecture.value = arch
  version.value = nextVersions.value[arch]
  selected.value = null
  notes.value = ''
  uploadError.value = ''
  open.value = true
}
function chooseFile(event: Event) {
  selected.value = (event.target as HTMLInputElement).files?.[0] ?? null
  uploadError.value = ''
}
async function upload() {
  if (!selected.value || !version.value.trim() || uploading.value) return
  const form = new FormData()
  form.set('version', version.value.trim())
  form.set('architecture', architecture.value)
  form.set('notes', notes.value)
  form.set('file', selected.value)
  uploading.value = true
  uploadError.value = ''
  try {
    await props.state.api.request('/admin/client-releases', 'POST', form)
    notify('success', '当前客户端安装包已更新')
    open.value = false
    await refresh()
  } catch (error) {
    uploadError.value = error instanceof Error ? error.message : '上传失败'
  } finally { uploading.value = false }
}
async function deleteRelease(row: Release) {
  if (loading.value) return
  loading.value = true
  try {
    await props.state.api.request('/admin/client-releases/' + encodeURIComponent(row.id), 'DELETE')
    notify('success', '当前客户端安装包已删除')
    await refresh()
  } catch (error) {
    notify('error', error instanceof Error ? error.message : '删除失败')
  } finally { loading.value = false }
}
onMounted(refresh)
</script>

<template>
  <a-card title="客户端版本">
    <a-alert v-if="loadError" type="error" show-icon :message="loadError" class="load-error">
      <template #action><a-button @click="refresh">重试</a-button></template>
    </a-alert>
    <a-spin :spinning="loading">
      <a-row :gutter="[16, 16]">
        <a-col v-for="arch in architectures" :key="arch.id" :xs="24" :md="12">
          <a-card :title="arch.label" class="release-card">
            <template v-if="releaseFor(arch.id)">
              <a-descriptions :column="1" size="small">
                <a-descriptions-item label="当前版本">{{ releaseFor(arch.id)?.version }}</a-descriptions-item>
                <a-descriptions-item label="发布时间">{{ releaseFor(arch.id)?.published_at ? state.formatTime(releaseFor(arch.id)!.published_at!) : '—' }}</a-descriptions-item>
                <a-descriptions-item label="安装包">{{ releaseFor(arch.id)?.filename }}</a-descriptions-item>
                <a-descriptions-item label="文件大小">{{ (releaseFor(arch.id)!.size_bytes / 1048576).toFixed(1) }} MiB</a-descriptions-item>
              </a-descriptions>
              <details v-if="releaseFor(arch.id)?.notes" class="release-notes">
                <summary>更新说明</summary>
                <p>{{ releaseFor(arch.id)?.notes }}</p>
              </details>
            </template>
            <p v-else class="muted">暂无已发布安装包</p>
            <a-space wrap class="release-actions">
              <a-button type="primary" :disabled="!!loadError" @click="openUpload(arch.id)">{{ releaseFor(arch.id) ? '替换安装包' : '上传安装包' }}</a-button>
              <a-popconfirm v-if="releaseFor(arch.id)" title="删除后该架构将没有可下载的安装包，确认删除？" ok-text="删除" cancel-text="取消" @confirm="deleteRelease(releaseFor(arch.id)!)">
                <a-button danger>删除</a-button>
              </a-popconfirm>
            </a-space>
          </a-card>
        </a-col>
      </a-row>
    </a-spin>
  </a-card>
  <a-modal v-model:open="open" :title="(current ? '替换' : '上传') + (architecture === 'amd64' ? ' Windows x64' : ' Windows ARM64') + ' 安装包'"
    :mask-closable="!uploading" :closable="!uploading" :keyboard="!uploading">
    <a-form id="client-release-upload" v-if="open" layout="vertical" @submit.prevent="upload">
      <a-alert v-if="current" type="warning" show-icon message="上传成功后将覆盖该架构的当前包，旧版本将无法下载。" class="upload-notice" />
      <a-form-item label="版本号" required>
        <a-input v-model:value="version" :maxlength="64" placeholder="例如 1.2.3" :disabled="uploading" />
        <div class="muted">默认递增末位，修改后须高于当前线上版本。</div>
      </a-form-item>
      <a-form-item label="发布文件" required>
        <input type="file" accept=".zip,.exe" :disabled="uploading" @change="chooseFile" />
        <div class="muted">ZIP 或 EXE，最大 512 MiB。版本号和架构须与构建产物一致。</div>
      </a-form-item>
      <a-form-item label="更新说明"><a-textarea v-model:value="notes" :maxlength="16000" :rows="4" :disabled="uploading" /></a-form-item>
      <a-alert v-if="uploadError" type="error" show-icon :message="uploadError" class="upload-notice" />
    </a-form>
    <template #footer>
      <a-space wrap>
        <a-button :disabled="uploading" @click="open = false">取消</a-button>
        <a-button type="primary" html-type="submit" form="client-release-upload" :loading="uploading" :disabled="!selected || !version.trim()">{{ current ? '确认替换' : '上传并上架' }}</a-button>
      </a-space>
    </template>
  </a-modal>
</template>

<style scoped>
.release-actions, .load-error { margin-top: 14px; }
.upload-notice { margin-bottom: 14px; }
.release-notes { overflow-wrap: anywhere; margin-top: 14px; padding-top: 12px; border-top: 1px solid var(--pro-line); }
.release-notes summary { cursor: pointer; color: var(--pro-primary); }
.release-notes p { white-space: pre-wrap; margin: 8px 0 0; }
</style>
