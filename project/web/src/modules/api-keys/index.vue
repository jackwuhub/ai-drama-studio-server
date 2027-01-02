<script setup lang="ts">
import TableAction from '../../components/TableAction.vue'
import { computed, ref, watch } from 'vue'
import type { KeySummary, ModelAccessMode } from '../../api/types'
import { formatBusinessNumber } from '../../shared/business-number.ts'
import CredentialValue from '../../components/CredentialValue.vue'
import BusinessDatePicker from '../../components/BusinessDatePicker.vue'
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
const keyModelsPanel = ref<InstanceType<typeof KeyModels>>()
const showDeleted = ref(false)
const revealedKeyId = ref('')
const visibleKeys = computed(() => props.state.keys.filter(item => (item.status === 'revoked') === showDeleted.value))
const keyCount = computed(() => props.state.keys.filter(item => item.status !== 'revoked' && (!item.expires_at || Date.parse(item.expires_at) > Date.now())).length)
const keyStatusLabel: Record<string, string> = { active: '启用', paused: '已暂停', revoked: '已删除' }
const selection = computed(() => keyModelSelection(props.state.models, props.state.selectedModels, 'all', ''))
const modelIcons = computed(() => new Map(props.state.models.map(model => [keyModelPublicId(model), model.icon])))
function usageModelName(name: string) {
  return name && !/^mdl-[0-9a-f]{32}$/i.test(name) && !/^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i.test(name) ? name : '历史模型'
}
const missingSelections = computed(() => props.state.selectedModels.length > selection.value.selected.length)
const canCreate = computed(() => !props.state.busy && (!props.state.selectedModels.length || (props.state.modelCatalogLoaded && !missingSelections.value)))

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

watch(() => [props.state.profile?.id, props.state.selectedKey?.key_id, showDeleted.value], () => {
  revealedKeyId.value = ''
}, { flush: 'sync' })

function updateKeySettings(keyId: string, count: number, pointsLimit: string | undefined, mode: ModelAccessMode) {
  const { state } = props
  const updated = { allowed_models_count: count, model_access_mode: mode, ...(pointsLimit === undefined ? {} : { points_limit: pointsLimit || null }) }
  if (state.selectedKey?.key_id === keyId) state.selectedKey = { ...state.selectedKey, ...updated }
  state.keys = state.keys.map(key => key.key_id === keyId ? { ...key, ...updated } : key)
  if (state.freshKey?.key_id === keyId) Object.assign(state.freshKey, updated)
  notify('success', 'API Key 设置已保存。')
}

function limitLabel(limit: KeySummary['points_limit']) {
  return limit === null ? '不限额' : props.state.formatPoints(limit)
}

function modelAccessLabel(key: KeySummary) {
  return key.model_access_mode === 'all' ? '全部模型' : `${key.allowed_models_count} 个`
}

function remaining(key: KeySummary) {
  if (key.points_limit === null) return '以钱包余额为准'
  const units = (value: string) => {
    const [whole, fraction = ''] = value.split('.')
    return BigInt(whole) * 1_000_000n + BigInt(fraction.padEnd(6, '0'))
  }
  const left = units(key.points_limit) - units(key.consumed_points) - units(key.reserved_points)
  const available = left > 0n ? left : 0n
  return props.state.formatPoints(`${available / 1_000_000n}.${String(available % 1_000_000n).padStart(6, '0')}`)
}

</script>
<template>
  <a-card class="key-list-card" :title="`我的 Key（${keyCount} / 10）`">
    <template #extra><a-space wrap><a-button :aria-pressed="showDeleted" @click="showDeleted = !showDeleted">{{ showDeleted ? '返回 Key 列表' : '查看已删除 Key' }}</a-button><a-button type="primary" :disabled="state.busy || keyCount >= 10" @click="openCreate">创建 Key</a-button></a-space></template>
    <p v-if="showDeleted">已删除的 Key 无法再调用，但仍可查看历史用量。</p>
    <p v-else>列表默认显示密钥前缀。可点「显示」查看并复制完整密钥，请勿分享给他人。</p>
    <a-table class="key-list-table" :data-source="visibleKeys" :loading="state.busy && !visibleKeys.length" :pagination="false" row-key="key_id" :scroll="visibleKeys.length ? { x: 1164 } : undefined" table-layout="fixed">
      <template #emptyText>{{ state.busy ? '正在读取…' : showDeleted ? '暂无已删除的 API Key' : '暂无 API Key' }}</template>
      <a-table-column key="created_at" title="创建时间" :width="156"><template #default="{ record }">{{ state.formatTime(record.created_at) }}</template></a-table-column>
      <a-table-column key="alias" data-index="alias" title="别名" :width="100" ellipsis />
      <a-table-column key="credential" title="API Key" :width="180">
        <template #default="{ record }">
          <div class="key-list-value">
            <div class="key-list-actions">
              <code v-if="record.prefix && revealedKeyId !== record.key_id" :title="record.prefix">{{ `${record.prefix}…` }}</code>
              <span v-else-if="!record.prefix && revealedKeyId !== record.key_id">—</span>
              <TableAction v-if="state.profile?.id && record.status !== 'revoked'" :label="revealedKeyId === record.key_id ? '隐藏完整密钥' : '显示完整密钥'"
                :text="revealedKeyId === record.key_id ? '隐藏' : '显示'" tone="view"
                :aria-expanded="revealedKeyId === record.key_id" @click="revealedKeyId = revealedKeyId === record.key_id ? '' : record.key_id" />
            </div>
            <KeySecret v-if="state.profile?.id && revealedKeyId === record.key_id && record.status !== 'revoked'"
              :key="record.key_id" :api="state.api" :owner-id="state.profile.id" :key-id="record.key_id" :revoked="false" />
          </div>
        </template>
      </a-table-column>
      <a-table-column key="expires_at" title="到期" :width="156"><template #default="{ record }">{{ record.expires_at ? state.formatTime(record.expires_at) : '永久' }}</template></a-table-column><a-table-column key="points" title="消耗 / 限额" :width="124"><template #default="{ record }">{{ state.formatPoints(record.consumed_points) }} / {{ limitLabel(record.points_limit) }}</template></a-table-column><a-table-column key="consumed_this_month" title="本月消耗" :width="84"><template #default="{ record }">{{ state.formatPoints(record.consumed_this_month) }}</template></a-table-column>
      <a-table-column key="status" title="状态" :width="80"><template #default="{ record }"><a-tag :color="record.status === 'active' ? 'green' : record.status === 'paused' ? 'orange' : 'default'">{{ keyStatusLabel[record.status] ?? record.status }}</a-tag></template></a-table-column>
      <a-table-column key="model_access" title="授权模型" :width="88" ellipsis><template #default="{ record }">{{ modelAccessLabel(record) }}</template></a-table-column>
      <a-table-column key="actions" title="操作" fixed="right" :width="196">
        <template #default="{ record }">
          <div class="key-row-actions">
             <TableAction label="查看 Key 详情" text="详情" tone="view" @click="state.viewKey(record)" />
            <a-popconfirm v-if="record.status === 'active'" title="确定暂停此 Key？暂停后将无法使用。" ok-text="暂停" cancel-text="取消" :ok-button-props="{ danger: true }" @confirm="state.updateKey(record, 'pause')">
              <TableAction label="暂停 Key" text="暂停" tone="danger" :disabled="state.busy" />
            </a-popconfirm>
            <TableAction v-if="record.status === 'paused'" label="恢复 Key" text="恢复" tone="primary" :disabled="state.busy" @click="state.updateKey(record, 'resume')" />
            <a-popconfirm v-if="record.status !== 'revoked'" title="删除后此 Key 将无法恢复，历史任务和用量统计会保留。" ok-text="删除" cancel-text="取消" :ok-button-props="{ danger: true }" @confirm="state.updateKey(record, 'delete')">
              <TableAction label="删除 Key" text="删除" tone="danger" :disabled="state.busy" />
            </a-popconfirm>
          </div>
        </template>
      </a-table-column>
    </a-table>
  </a-card>
  <a-modal v-model:open="createOpen" title="创建 API Key" width="960px" :mask-closable="false" :closable="!state.busy" :keyboard="!state.busy">
    <a-form id="key-create" layout="vertical" :disabled="state.busy" @submit.prevent="createKey">
      <div class="key-settings">
        <a-form-item label="别名" html-for="new-key-alias" required><a-input id="new-key-alias" v-model:value="state.keyAlias" maxlength="80" placeholder="例如：桌面端" /></a-form-item>
        <a-form-item label="累计积分上限（选填）" html-for="new-key-limit" extra="留空则此 Key 不限额，仍从账号钱包扣费。"><a-input id="new-key-limit" v-model:value="state.keyLimit" inputmode="decimal" placeholder="留空不限额" /></a-form-item>
        <a-form-item label="到期时间（留空为永久）" html-for="new-key-expiry"><BusinessDatePicker id="new-key-expiry" v-model:value="state.keyExpiry" show-time format="YYYY-MM-DD HH:mm:ss" value-format="YYYY-MM-DDTHH:mm:ss" style="width: 100%" /></a-form-item>
      </div>

      <h3 class="picker-title">模型授权</h3>
      <p class="model-access-hint">不添加模型，则默认可使用全部模型。</p>
      <a-skeleton v-if="state.busy && !state.modelCatalogLoaded" active :paragraph="{ rows: 2 }" />
      <a-alert v-else-if="!state.modelCatalogLoaded" type="warning" show-icon message="可用模型未加载成功。可重试以选择白名单。">
        <template #action><a-button size="small" @click="state.loadTab">重试</a-button></template>
      </a-alert>
      <KeyModelPicker v-else-if="createOpen" v-model="state.selectedModels" :models="state.models" :disabled="state.busy" />
      <a-alert v-if="state.modelCatalogLoaded && !state.models.length" type="info" show-icon message="当前暂无上架模型，仍可创建授权全部模型的 Key。" />
      <a-alert v-if="state.modelCatalogLoaded && missingSelections" type="warning" show-icon message="部分已选模型不可用。请检查并移除不可用选项后再创建。" />
    </a-form>
    <template #footer>
      <div class="create-footer">
        <span class="picker-hint">创建成功后将显示完整密钥，请及时复制。</span>
        <a-space><a-button :disabled="state.busy" @click="createOpen = false">取消</a-button><a-button type="primary" html-type="submit" form="key-create" :loading="state.busy" :disabled="!canCreate">创建 Key</a-button></a-space>
      </div>
    </template>
  </a-modal>
  <a-modal v-model:open="secretOpen" title="API Key 已创建" :mask-closable="false" width="620px" @after-close="state.freshKey = null">
    <template v-if="state.freshKey">
      <CredentialValue :value="state.freshKey.secret" label="完整 API Key" />
      <a-descriptions class="created-key" size="small" bordered :column="{ xs: 1, sm: 2 }">
        <a-descriptions-item label="别名">{{ state.freshKey.alias }}</a-descriptions-item>
        <a-descriptions-item label="授权模型">{{ modelAccessLabel(state.freshKey) }}</a-descriptions-item>
        <a-descriptions-item label="累计积分上限">{{ limitLabel(state.freshKey.points_limit) }}</a-descriptions-item>
        <a-descriptions-item label="到期">{{ state.freshKey.expires_at ? state.formatTime(state.freshKey.expires_at) : '永久' }}</a-descriptions-item>
        <a-descriptions-item label="创建时间">{{ state.formatTime(state.freshKey.created_at) }}</a-descriptions-item>
      </a-descriptions>
    </template>
    <template #footer><div class="create-footer"><span class="picker-hint">请复制并妥善保存，不要分享给他人。</span><a-button type="primary" @click="secretOpen = false">完成</a-button></div></template>
  </a-modal>
  <a-drawer :open="!!state.selectedKey" title="API Key 详情" width="min(720px, 100vw)" @close="state.closeKey">
    <template #extra><a-button v-if="state.selectedKey && state.selectedKey.status !== 'revoked'" type="primary" :disabled="!keyModelsPanel?.editable || state.busy" @click="keyModelsPanel?.openEdit()">编辑 Key</a-button></template>
    <div v-if="state.selectedKey" class="key-detail">
      <section v-if="state.profile?.id" class="key-detail-credential" aria-label="API Key">
        <h3>API Key</h3>
        <KeySecret :key="state.selectedKey.key_id" :api="state.api" :owner-id="state.profile.id" :key-id="state.selectedKey.key_id" :revoked="state.selectedKey.status === 'revoked'" />
      </section>
      <a-descriptions bordered :column="{ xs: 1, sm: 2 }">
        <a-descriptions-item label="别名">{{ state.selectedKey.alias }}</a-descriptions-item>
        <a-descriptions-item label="Key 状态"><a-tag :color="state.selectedKey.status === 'active' ? 'green' : state.selectedKey.status === 'paused' ? 'orange' : 'default'">{{ keyStatusLabel[state.selectedKey.status] ?? state.selectedKey.status }}</a-tag></a-descriptions-item>
        <a-descriptions-item label="创建时间">{{ state.formatTime(state.selectedKey.created_at) }}</a-descriptions-item>
        <a-descriptions-item label="到期时间">{{ state.selectedKey.expires_at ? state.formatTime(state.selectedKey.expires_at) : '永久' }}</a-descriptions-item>
        <a-descriptions-item label="累计限额">{{ limitLabel(state.selectedKey.points_limit) }}</a-descriptions-item>
        <a-descriptions-item label="已消耗">{{ state.formatPoints(state.selectedKey.consumed_points) }}</a-descriptions-item>
        <a-descriptions-item label="预占">{{ state.formatPoints(state.selectedKey.reserved_points) }}</a-descriptions-item>
        <a-descriptions-item label="剩余可用（扣除预占）">{{ remaining(state.selectedKey) }}</a-descriptions-item>
      </a-descriptions>
      <KeyModels v-if="state.profile?.id" ref="keyModelsPanel" external-edit link-usage :api="state.api" :owner-id="state.profile.id" :key-id="state.selectedKey.key_id" :alias="state.selectedKey.alias" :points-limit="state.selectedKey.points_limit" :revoked="state.selectedKey.status === 'revoked'" :models="state.models" :catalog-loaded="state.modelCatalogLoaded" :catalog-busy="state.busy" @reload-catalog="state.loadTab" @saved="updateKeySettings" @view-usage="state.openConfiguredModelConsumption" />
      <h3>模型积分使用情况</h3>
      <a-alert v-if="state.keyUsageError" :message="state.keyUsageError" type="error" />
      <a-table v-else :data-source="state.keyUsage" :loading="state.busy && !state.keyUsageLoaded" :pagination="false" row-key="offering_id" :scroll="state.keyUsage.length ? { x: 548 } : undefined" table-layout="fixed">
        <template #emptyText>这把 Key 暂无模型调用记录</template>
        <a-table-column key="public_model_id" title="模型" ellipsis>
          <template #default="{ record }"><span class="model-label"><ModelIcon v-if="record.public_model_id" :model-id="record.public_model_id" :upstream="modelIcons.get(record.public_model_id)" />{{ usageModelName(record.public_model_id) }}</span></template>
        </a-table-column>
         <a-table-column key="jobs" title="任务数" :width="76"><template #default="{ record }">{{ formatBusinessNumber(record.jobs) }}</template></a-table-column>
        <a-table-column key="charged_points" title="扣费" :width="100"><template #default="{ record }">{{ state.formatPoints(record.charged_points) }}</template></a-table-column>
         <a-table-column key="refunded_points" title="退还" :width="100"><template #default="{ record }">{{ state.formatPoints(record.refunded_points) }}</template></a-table-column>
         <a-table-column key="usage-actions" title="操作" fixed="right" :width="72"><template #default="{ record }">
            <TableAction v-if="record.jobs > 0" label="查看积分明细" text="明细" tone="view" :disabled="state.busy" @click="state.openKeyConsumption(record)" />
         </template></a-table-column>
      </a-table>
    </div>
  </a-drawer>
</template>

<style scoped>
.created-key { margin-top: 14px; }
.key-settings { display: grid; grid-template-columns: 1fr 1fr 1.25fr; gap: 12px; }
.key-settings :deep(.ant-form-item) { min-width: 0; margin-bottom: 14px; }
.picker-title { margin: 0 0 4px; font-size: 15px; }
.picker-hint { margin: 0; color: var(--pro-muted); font-size: 13px; }
.model-access-hint { margin: 0; color: var(--pro-warning-text); font-size: 13px; font-weight: 600; }
.create-footer { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; margin-top: 16px; padding-top: 14px; border-top: 1px solid var(--pro-line); }
@media (max-width: 640px) {
  .key-settings { grid-template-columns: minmax(0, 1fr); gap: 0; }
}
.key-detail { display: grid; grid-template-columns: minmax(0, 1fr); gap: 12px; }
.key-detail h3 { margin: 8px 0 0; font-size: 14px; font-weight: 600; }
.key-list-value, .key-detail-credential { display: grid; gap: 6px; min-width: 0; }
.key-list-table { max-width: 1164px; }
.key-list-card { min-width: 0; }
@media (max-width: 640px) {
  .key-list-card :deep(.ant-card-head-wrapper) { flex-wrap: wrap; gap: 4px 12px; }
  .key-list-card :deep(.ant-card-head-title), .key-list-card :deep(.ant-card-extra) { padding-block: 8px; }
}
.key-list-actions { display: flex; align-items: center; flex-wrap: nowrap; gap: 4px; min-width: 0; }
.key-list-actions code { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.key-list-actions :deep(.table-action) { flex: none; }
.key-row-actions { display: inline-flex; align-items: center; flex-wrap: nowrap; gap: 4px; white-space: nowrap; }
.key-row-actions :deep(.ant-btn-link) { flex: none; padding-inline: 2px; }
.key-detail .more { justify-self: start; }
.model-label { display: inline-flex; align-items: center; gap: 6px; overflow-wrap: anywhere; }
</style>
