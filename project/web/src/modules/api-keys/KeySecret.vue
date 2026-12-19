<script setup lang="ts">
import { ref, watch } from 'vue'
import { ApiError, type ApiClient } from '../../api/client'
import CredentialValue from '../../components/CredentialValue.vue'

const props = defineProps<{ api: Pick<ApiClient, 'keySecret' | 'hasSession'>; ownerId: string; keyId: string; revoked: boolean }>()
const attempt = ref(0)
const secret = ref('')
const status = ref<'loading' | 'ready' | 'missing' | 'error'>('loading')

watch(() => [props.api, props.ownerId, props.keyId, props.revoked, attempt.value] as const, async ([api, ownerId, keyId, revoked], _, onCleanup) => {
  secret.value = ''
  if (revoked) return

  status.value = 'loading'
  const controller = new AbortController()
  onCleanup(() => controller.abort())
  const isCurrent = () => !controller.signal.aborted && props.api === api && props.ownerId === ownerId && props.keyId === keyId && !props.revoked
  try {
    const result = await api.keySecret(keyId, controller.signal)
    if (!isCurrent()) return
    if (!api.hasSession() || typeof result?.secret !== 'string' || !result.secret) {
      status.value = 'error'
      return
    }
    secret.value = result.secret
    status.value = 'ready'
  } catch (error) {
    if (!isCurrent()) return
    status.value = error instanceof ApiError && error.status === 404 ? 'missing' : 'error'
  }
}, { immediate: true })
</script>

<template>
  <a-alert v-if="revoked" type="info" show-icon message="此 Key 已删除，完整密钥不可找回。" />
  <CredentialValue v-else-if="status === 'ready'" :value="secret" label="完整 API Key" />
  <p v-else-if="status === 'loading'" role="status">正在加载完整密钥…</p>
  <a-alert v-else-if="status === 'missing'" type="info" show-icon message="这把旧 Key 只有校验记录，无法显示原文。" description="如果你已在其他客户端保存并使用它，无需重建；仅在原文丢失时才需要更换。" />
  <a-alert v-else type="error" show-icon message="暂时无法加载完整密钥。">
    <template #action><a-button size="small" @click="attempt++">重试</a-button></template>
  </a-alert>
</template>
