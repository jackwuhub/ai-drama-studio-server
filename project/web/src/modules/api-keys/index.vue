<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { KeySummary } from '../../api/types'
import CredentialValue from '../../components/CredentialValue.vue'
import ModelIcon from '../../components/ModelIcon.vue'
import { notify } from '../../components/feedback/notify'
import type { WorkspaceState } from '../../workspace/use-workspace'
import KeyModelPicker from './KeyModelPicker.vue'
import KeyModels from './KeyModels.vue'
import KeySecret from './KeySecret.vue'
import { keyModelPublicId, keyModelSelection } from './model-picker'

const props = defineProps<{ state: WorkspaceState }>()
const createOpen = ref(false)
const secretOpen = ref(false)
const showDeleted = ref(false)
const visibleKeys = computed(() => props.state.keys.filter(item => (item.status === 'revoked') === showDeleted.value))
const keyCount = computed(() => props.state.keys.filter(item => item.status !== 'revoked' && (!item.expires_at || Date.parse(item.expires_at) > Date.now())).length)
const keyStatusLabel: Record<string, string> = { active: '启用', paused: '已暂停', revoked: '已删除' }
const selection = computed(() => keyModelSelection(props.state.models, props.state.selectedModels, 'all', ''))
const modelIcons = computed(() => new Map(props.state.models.map(model => [keyModelPublicId(model), model.icon])))
const canCreate = computed(() => props.state.modelCatalogLoaded && selection.value.selected.length > 0 && !props.state.busy)

function openCreate() {
  createOpen.value = true
}

async function createKey() {
  if (!canCreate.value) return
  if (!props.state.keyAlias.trim()) {
    notify('error', '请输入 Key 别名。')
    return
  }
  await props.state.makeKey()
}

watch(() => props.state.freshKey, result => {
  if (result) createOpen.value = false
  secretOpen.value = !!result?.secret
})

function updateKeySettings(keyId: string, count: number, pointsLimit: string | undefined) {
  const { state } = props
  const updated = { allowed_models_count: count, ...(pointsLimit === undefined ? {} : { points_limit: pointsLimit || null }) }
  if (state.selectedKey?.key_id === keyId) state.selectedKey = { ...state.selectedKey, ...updated }
  state.keys = state.keys.map(key => key.key_id === keyId ? { ...key, ...updated } : key)
  if (state.freshKey?.key_id === keyId) Object.assign(state.freshKey, updated)
  notify('success', 'API Key 设置已保存。')
}

function limitLabel(limit: KeySummary['points_limit']) {
  return limit === null ? '不限额' : props.state.formatPoints(limit)
}

function remaining(key: KeySummary) {
  if (key.points_limit === null) return '以钱包余额为准'
  const points = (value: string) => {
    const [whole, fraction = ''] = value.split('.')
    return BigInt(whole) * 1000000n + BigInt(fraction.padEnd(6, '0'))
  }
  const left = points(key.points_limit) - points(key.consumed_points) - points(key.reserved_points)
  const available = left > 0n ? left : 0n
  return props.state.formatPoints(`${available / 1000000n}.${String(available % 1000000n).padStart(6, '0')}`)
}
</script>
<template>
  <a-card :title="`我的 Key（${keyCount} / 10）`">
    <template #extra><a-space wrap><a-button href="/api-playground/" target="_blank" rel="noopener noreferrer">打开 API Key 测试台</a-button><a-button v-if="state.freshKey?.secret" @click="secretOpen = true">查看最近创建的 Key</a-button><a-button :aria-pressed="showDeleted" @click="showDeleted = !showDeleted">{{ showDeleted ? '返回 Key 列表' : '查看已删除 Key' }}</a-button><a-button type="primary" :disabled="state.busy || keyCount >= 10" @click="openCreate">创建 Key</a-button></a-space></template>
    <p v-if="showDeleted">已删除的 Key 无法再调用或查看完整密钥，但仍可查看历史任务及用量。</p>
    <p v-else>打开详情即可查看完整密钥。早期创建的 Key 原文不可找回，如需原文，请创建新的 Key。</p>
    <a-table v-if="visibleKeys.length" :data-source="visibleKeys" :pagination="false" row-key="key_id" :scroll="{ x: 1080 }">
      <a-table-column key="alias" data-index="alias" title="别名" />
      <a-table-column key="created_at" title="创建时间"><template #default="{ record }">{{ state.formatTime(record.created_at) }}</template></a-table-column><a-table-column key="expires_at" title="到期"><template #default="{ record }">{{ record.expires_at ? state.formatTime(record.expires_at) : '永久' }}</template></a-table-column><a-table-column key="points" title="消耗 / 限额"><template #default="{ record }">{{ state.formatPoints(record.consumed_points) }} / {{ limitLabel(record.points_limit) }}</template></a-table-column><a-table-column key="consumed_this_month" title="本月消耗"><template #default="{ record }">{{ state.formatPoints(record.consumed_this_month) }}</template></a-table-column>
      <a-table-column key="status" title="状态"><template #default="{ record }"><a-tag :color="record.status === 'active' ? 'green' : record.status === 'paused' ? 'orange' : 'default'">{{ keyStatusLabel[record.status] ?? record.status }}</a-tag></template></a-table-column>
      <a-table-column key="actions" title="操作"><template #default="{ record }"><a-space wrap><a-button type="link" @click="state.viewKey(record)">详情</a-button><a-popconfirm v-if="record.status === 'active'" title="确定暂停此 Key？暂停后将无法使用。" ok-text="暂停" cancel-text="取消" @confirm="state.updateKey(record, 'pause')"><a-button type="link" :disabled="state.busy">暂停</a-button></a-popconfirm><a-button v-if="record.status === 'paused'" type="link" :disabled="state.busy" @click="state.updateKey(record, 'resume')">恢复</a-button><a-popconfirm v-if="record.status !== 'revoked'" title="删除后此 Key 将无法恢复，历史任务和用量统计会保留。" ok-text="删除" cancel-text="取消" @confirm="state.updateKey(record, 'delete')"><a-button danger type="link" :disabled="state.busy">删除</a-button></a-popconfirm></a-space></template></a-table-column>
    </a-table>
    <a-empty v-else :description="showDeleted ? '暂无已删除的 API Key' : '暂无 API Key'" />
  </a-card>
  <a-modal v-model:open="createOpen" title="创建 API Key" :footer="null" width="960px" :mask-closable="false" :closable="!state.busy" :keyboard="!state.busy">
    <a-form layout="vertical" :disabled="state.busy" @submit.prevent="createKey">
      <div class="key-settings">
        <a-form-item label="别名" html-for="new-key-alias" required><a-input id="new-key-alias" v-model:value="state.keyAlias" maxlength="80" placeholder="例如：桌面端" /></a-form-item>
        <a-form-item label="累计积分上限（选填）" html-for="new-key-limit" extra="留空则此 Key 不限额，仍从账号钱包扣费。"><a-input id="new-key-limit" v-model:value="state.keyLimit" inputmode="decimal" placeholder="留空不限额" /></a-form-item>
        <a-form-item label="到期时间（留空为永久）" html-for="new-key-expiry"><a-date-picker id="new-key-expiry" v-model:value="state.keyExpiry" show-time format="YYYY-MM-DD HH:mm:ss" value-format="YYYY-MM-DDTHH:mm:ss" style="width: 100%" /></a-form-item>
      </div>

      <h3 class="picker-title">模型白名单</h3>
      <p class="picker-hint">此 Key 只能调用已加入的模型，至少选择 1 个。</p>
      <a-skeleton v-if="state.busy && !state.modelCatalogLoaded" active :paragraph="{ rows: 2 }" />
      <a-alert v-else-if="state.modelCatalogLoaded && !state.models.length" type="info" show-icon message="当前暂无可用于创建 API Key 的上架模型。" />
      <a-alert v-else-if="!state.modelCatalogLoaded" type="warning" show-icon message="可用模型未加载成功。">
        <template #action><a-button size="small" @click="state.loadTab">重试</a-button></template>
      </a-alert>
      <KeyModelPicker v-else-if="createOpen" v-model="state.selectedModels" :models="state.models" :disabled="state.busy" />
      <div class="create-footer">
        <span class="picker-hint">创建成功后将显示完整密钥，请及时复制。</span>
        <a-space><a-button :disabled="state.busy" @click="createOpen = false">取消</a-button><a-button type="primary" html-type="submit" :loading="state.busy" :disabled="!canCreate">创建 Key</a-button></a-space>
      </div>
    </a-form>
  </a-modal>
  <a-modal v-model:open="secretOpen" title="API Key 已创建" :footer="null" :mask-closable="false" width="620px">
    <template v-if="state.freshKey">
      <CredentialValue :value="state.freshKey.secret" label="完整 API Key" />
      <a-descriptions class="created-key" size="small" bordered :column="{ xs: 1, sm: 2 }">
        <a-descriptions-item label="别名">{{ state.freshKey.alias }}</a-descriptions-item>
        <a-descriptions-item label="授权模型">{{ state.freshKey.allowed_models_count }} 个</a-descriptions-item>
        <a-descriptions-item label="累计积分上限">{{ limitLabel(state.freshKey.points_limit) }}</a-descriptions-item>
        <a-descriptions-item label="到期">{{ state.freshKey.expires_at ? state.formatTime(state.freshKey.expires_at) : '永久' }}</a-descriptions-item>
        <a-descriptions-item label="创建时间">{{ state.formatTime(state.freshKey.created_at) }}</a-descriptions-item>
      </a-descriptions>
      <div class="create-footer"><span class="picker-hint">请复制并妥善保存，不要分享给他人。</span><a-button type="primary" @click="secretOpen = false">完成</a-button></div>
    </template>
  </a-modal>
  <a-drawer :open="!!state.selectedKey" title="API Key 详情" width="min(720px, 100vw)" @close="state.closeKey">
    <div v-if="state.selectedKey" class="key-detail">
      <KeySecret v-if="state.profile?.id" :api="state.api" :owner-id="state.profile.id" :key-id="state.selectedKey.key_id" :revoked="state.selectedKey.status === 'revoked'" />
      <a-descriptions bordered :column="{ xs: 1, sm: 2 }"><a-descriptions-item label="别名">{{ state.selectedKey.alias }}</a-descriptions-item><a-descriptions-item label="Key ID">{{ state.selectedKey.key_id }}</a-descriptions-item><a-descriptions-item label="状态"><a-tag :color="state.selectedKey.status === 'active' ? 'green' : state.selectedKey.status === 'paused' ? 'orange' : 'default'">{{ keyStatusLabel[state.selectedKey.status] ?? state.selectedKey.status }}</a-tag></a-descriptions-item><a-descriptions-item label="创建时间">{{ state.formatTime(state.selectedKey.created_at) }}</a-descriptions-item><a-descriptions-item label="到期">{{ state.selectedKey.expires_at ? state.formatTime(state.selectedKey.expires_at) : '永久' }}</a-descriptions-item><a-descriptions-item label="累计限额">{{ limitLabel(state.selectedKey.points_limit) }}</a-descriptions-item><a-descriptions-item label="已消耗">{{ state.formatPoints(state.selectedKey.consumed_points) }}</a-descriptions-item><a-descriptions-item label="预占">{{ state.formatPoints(state.selectedKey.reserved_points) }}</a-descriptions-item><a-descriptions-item label="剩余可用（扣除预占）">{{ remaining(state.selectedKey) }}</a-descriptions-item></a-descriptions>
      <KeyModels v-if="state.profile?.id" :api="state.api" :owner-id="state.profile.id" :key-id="state.selectedKey.key_id" :alias="state.selectedKey.alias" :points-limit="state.selectedKey.points_limit" :revoked="state.selectedKey.status === 'revoked'" :models="state.models" :catalog-loaded="state.modelCatalogLoaded" :catalog-busy="state.busy" @reload-catalog="state.loadTab" @saved="updateKeySettings" />
      <h3>逐模型汇总</h3>
      <a-alert v-if="state.keyUsageError" :message="state.keyUsageError" type="error" />
      <a-table v-else :data-source="state.keyUsage" :pagination="false" row-key="offering_id" :scroll="{ x: 520 }">
        <a-table-column key="public_model_id" title="模型">
          <template #default="{ record }"><span class="model-label"><ModelIcon :model-id="record.public_model_id" :upstream="modelIcons.get(record.public_model_id)" />{{ record.public_model_id }}</span></template>
        </a-table-column>
        <a-table-column key="jobs" data-index="jobs" title="任务数" />
        <a-table-column key="charged_points" title="扣费"><template #default="{ record }">{{ state.formatPoints(record.charged_points) }}</template></a-table-column>
        <a-table-column key="refunded_points" title="退还"><template #default="{ record }">{{ state.formatPoints(record.refunded_points) }}</template></a-table-column>
      </a-table>
      <h3>本人任务摘要</h3>
      <a-alert v-if="state.keyJobsError" :message="state.keyJobsError" type="error" />
      <a-table :data-source="state.keyJobs" :pagination="false" row-key="id" :scroll="{ x: 620 }">
        <a-table-column key="public_model_id" title="模型">
          <template #default="{ record }"><span class="model-label"><ModelIcon :model-id="record.public_model_id" :upstream="modelIcons.get(record.public_model_id)" />{{ record.public_model_id }}</span></template>
        </a-table-column>
        <a-table-column key="type" data-index="type" title="类型" />
        <a-table-column key="status" data-index="status" title="状态" />
        <a-table-column key="created_at" title="时间"><template #default="{ record }">{{ state.formatTime(record.created_at) }}</template></a-table-column>
        <a-table-column key="charged_points" title="扣费"><template #default="{ record }">{{ state.formatPoints(record.charged_points) }}</template></a-table-column>
      </a-table>
      <a-button v-if="state.keyJobsCursor" class="more" @click="state.moreKeyJobs">加载更多</a-button>
    </div>
  </a-drawer>
</template>

<style scoped>
.created-key { margin-top: 14px; }
.key-settings { display: grid; grid-template-columns: 1fr 1fr 1.25fr; gap: 12px; }
.key-settings :deep(.ant-form-item) { min-width: 0; margin-bottom: 14px; }
.picker-title { margin: 0 0 4px; font-size: 15px; }
.picker-hint { margin: 0; color: var(--pro-muted); font-size: 13px; }
.create-footer { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; margin-top: 16px; padding-top: 14px; border-top: 1px solid var(--pro-line); }
@media (max-width: 640px) {
  .key-settings { grid-template-columns: minmax(0, 1fr); gap: 0; }
}
.key-detail { display: grid; grid-template-columns: minmax(0, 1fr); gap: 12px; }
.key-detail h3 { margin: 8px 0 0; font-size: 14px; font-weight: 600; }
.key-detail .more { justify-self: start; }
.model-label { display: inline-flex; align-items: center; gap: 6px; overflow-wrap: anywhere; }
</style>
