<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { ApiError, type ApiClient } from '../../api/client'
import type { KeySummary } from '../../api/types'
import CredentialValue from '../../components/CredentialValue.vue'

const props = defineProps<{
  api: Pick<ApiClient, 'adminUserKeys' | 'adminUserKeySecret' | 'hasSession'>
  operatorId: string
  userId: string
}>()
const rows = ref<KeySummary[]>([])
const canReveal = ref(false)
const loading = ref(false)
const listError = ref('')
const attempt = ref(0)
const selected = ref<KeySummary | null>(null)
const revealState = ref<'loading' | 'ready' | 'missing' | 'error'>('loading')
const secret = ref('')
let revealRequest: AbortController | undefined

const columns = [
  { title: '别名', key: 'alias', dataIndex: 'alias' },
  { title: '前缀', key: 'prefix', dataIndex: 'prefix' },
  { title: '状态', key: 'status', width: 90 },
  { title: '原文', key: 'reveal', width: 130 },
]
const statuses: Record<string, { label: string; color: string }> = {
  active: { label: '启用', color: 'green' },
  paused: { label: '已暂停', color: 'orange' },
  revoked: { label: '已撤销', color: 'default' },
  expired: { label: '已过期', color: 'default' },
}

function hideSecret() {
  revealRequest?.abort()
  revealRequest = undefined
  secret.value = ''
  selected.value = null
  revealState.value = 'loading'
}

watch(() => [props.api, props.operatorId, props.userId, attempt.value] as const,
  async ([api, operatorId, userId], _, onCleanup) => {
    hideSecret()
    rows.value = []
    canReveal.value = false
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
      canReveal.value = result.can_reveal === true
    } catch (error) {
      if (controller.signal.aborted) return
      listError.value = error instanceof ApiError && error.status === 403
        ? '当前运营账号没有权限查看该用户的 API Key。'
        : '无法加载该用户的 API Key。'
    } finally {
      if (!controller.signal.aborted) loading.value = false
    }
  }, { immediate: true, flush: 'sync' })

async function reveal(key: KeySummary) {
  const { api, operatorId, userId } = props
  if (!operatorId || !canReveal.value || !api.hasSession() || revealRequest || key.status === 'revoked' ||
    !rows.value.some(row => row.key_id === key.key_id)) return

  hideSecret()
  selected.value = key
  const request = new AbortController()
  revealRequest = request
  const isCurrent = () => !request.signal.aborted && revealRequest === request &&
    api === props.api && operatorId === props.operatorId && userId === props.userId
  try {
    const result = await api.adminUserKeySecret(userId, key.key_id, request.signal)
    if (!isCurrent()) return
    if (!api.hasSession() || typeof result?.secret !== 'string' || !result.secret) {
      revealState.value = 'error'
      return
    }
    secret.value = result.secret
    revealState.value = 'ready'
  } catch (error) {
    if (!isCurrent()) return
    if (error instanceof ApiError && error.status === 403) {
      hideSecret()
      canReveal.value = false
    } else {
      revealState.value = error instanceof ApiError && error.status === 404 ? 'missing' : 'error'
    }
  } finally {
    if (revealRequest === request) revealRequest = undefined
  }
}

onBeforeUnmount(hideSecret)
</script>

<template>
  <a-divider>用户 API Key</a-divider>
  <a-alert v-if="listError" :message="listError" type="error" show-icon>
    <template #action><a-button size="small" @click="attempt++">重新加载</a-button></template>
  </a-alert>
  <template v-else>
    <p v-if="!loading && !canReveal" class="muted">当前运营账号没有查看 API Key 原文的权限。</p>
    <p v-else-if="canReveal && rows.length" class="muted">原文须逐条查看，成功查看会记录到运营操作日志。</p>
    <a-table :data-source="rows" :columns="columns" :loading="loading" :pagination="false" row-key="key_id" :scroll="{ x: 460 }" size="small" :locale="{ emptyText: '暂无 API Key' }">
      <template #bodyCell="{ column, record }">
        <a-tag v-if="column.key === 'status'" :color="statuses[record.status]?.color">{{ statuses[record.status]?.label ?? record.status }}</a-tag>
        <template v-else-if="column.key === 'reveal'">
          <span v-if="record.status === 'revoked'" class="muted">不可找回</span>
          <a-button v-else-if="canReveal" size="small" type="link" :disabled="!!selected && revealState === 'loading'" :aria-label="`查看 ${record.alias} 的原文`" @click="reveal(record)">查看原文</a-button>
          <span v-else class="muted">—</span>
        </template>
      </template>
    </a-table>
    <section v-if="selected" class="key-reveal" aria-label="API Key 原文">
      <div class="key-reveal-heading">
        <strong>{{ selected.alias }} · {{ selected.prefix }}</strong>
        <a-button size="small" @click="hideSecret">隐藏原文</a-button>
      </div>
      <p v-if="revealState === 'loading'" role="status">正在读取原文…</p>
      <CredentialValue v-else-if="revealState === 'ready'" :value="secret" label="API Key 原文" />
      <a-alert v-else-if="revealState === 'missing'" type="info" show-icon message="此 Key 为历史密钥或已撤销，原文不可找回。" />
      <a-alert v-else type="error" show-icon message="暂时无法读取原文，请重试。" />
    </section>
  </template>
</template>

<style scoped>
.key-reveal { display: grid; gap: 8px; margin-top: 12px; padding: 12px; border: 1px solid var(--pro-line); border-radius: 6px; }
.key-reveal-heading { display: flex; flex-wrap: wrap; justify-content: space-between; align-items: center; gap: 8px; overflow-wrap: anywhere; }
.key-reveal > p { margin-bottom: 0; }
</style>
