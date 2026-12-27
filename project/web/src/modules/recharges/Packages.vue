<script setup lang="ts">
import TableAction from '../../components/TableAction.vue'
import { computed, onScopeDispose, ref, watch } from 'vue'
import { formatPoints } from '../../shared/points.ts'
import type { PaymentPackage, PaymentPackageInput } from '../../api/payment-types.ts'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { computePackagePrice, money, parseHundredths } from '../payment/presentation.ts'
import PackageCards from '../payment/PackageCards.vue'

const props = defineProps<{ state: WorkspaceState }>()
const editing = ref<{ id?: string; name: string; yuan: string; markup: string; points: string; sort: string; enabled: boolean } | null>(null)
const error = ref('')
const notice = ref('')
const packages = ref<PaymentPackage[]>([])
const cursor = ref('')
const loading = ref(false)
const saving = ref(false)
const deletingId = ref('')
const deleteError = ref('')
const loadError = ref('')
const actionsDisabled = computed(() => loading.value || saving.value || !!deletingId.value || !!editing.value)
let disposed = false
onScopeDispose(() => { disposed = true })
watch(() => props.state.paymentEnabled, enabled => { if (enabled) void loadPackages() }, { immediate: true })

async function loadPackages(more = false) {
  if (!props.state.paymentEnabled || loading.value) return
  loading.value = true; loadError.value = ''
  try {
    const api = await props.state.paymentApi()
    const page = await api.adminPaymentPackages(more ? cursor.value : '')
    if (!disposed) { packages.value = more ? [...packages.value, ...page.items] : page.items; cursor.value = page.next_cursor ?? '' }
  } catch (error) { if (!disposed) loadError.value = props.state.explain(error) }
  finally { loading.value = false }
}
const draftFields = computed(() => {
  const draft = editing.value
  if (!draft) return null
  const basePriceFen = parseHundredths(draft.yuan)
  const markupText = draft.markup.trim()
  const markupBps = !markupText ? 0 : parseHundredths(markupText, true)
  const priceFen = basePriceFen !== null && markupBps !== null ? computePackagePrice(basePriceFen, markupBps) : null
  const points = /^\d+$/.test(draft.points.trim()) ? Number(draft.points) : NaN
  const sort = /^\d+$/.test(draft.sort.trim()) ? Number(draft.sort) : NaN
  const name = draft.name.trim()
  return { id: draft.id, name, basePriceFen, markupBps, priceFen, points: Number.isSafeInteger(points) && points > 0 ? points : null, sort, enabled: draft.enabled }
})
const parsedDraft = computed(() => {
  const draft = draftFields.value
  if (!draft) return null
  const { name, basePriceFen, markupBps, priceFen, points, sort } = draft
  if (!name || basePriceFen === null || markupBps === null || priceFen === null || points === null || !Number.isSafeInteger(sort)) return null
  return { ...draft, basePriceFen, markupBps, priceFen, points }
})

function openEditor(item?: PaymentPackage) {
  if (!props.state.paymentEnabled || actionsDisabled.value) return
  error.value = ''
  notice.value = ''
  deleteError.value = ''
  editing.value = item
    ? { id: item.id, name: item.name, yuan: money(item.basePriceFen).slice(1), markup: String(item.markupBps / 100), points: String(item.points), sort: String(item.sort), enabled: item.enabled }
    : { name: '', yuan: '', markup: '0', points: '', sort: String((packages.value.at(-1)?.sort ?? 0) + 1), enabled: false }
}

async function saveEditor() {
  if (!props.state.paymentEnabled || !editing.value || saving.value) return
  const draft = parsedDraft.value
  if (!draft) { error.value = '请填写名称、正整数积分和非负排序；基础售价须大于零，手续费率不能为负，两者最多两位小数。'; return }
  const { id, priceFen: _priceFen, ...input } = draft
  saving.value = true; error.value = ''
  try {
    const api = await props.state.paymentApi()
    const result = id ? await api.updatePaymentPackage(id, input satisfies PaymentPackageInput) : await api.createPaymentPackage(input)
    if (disposed) return
    packages.value = [...packages.value.filter(item => item.id !== result.id), result].sort((a, b) => a.sort - b.sort || a.id.localeCompare(b.id))
    editing.value = null
    notice.value = '套餐已保存。'
    await loadPackages()
  } catch (cause) {
    if (!disposed) error.value = props.state.explain(cause)
  } finally { saving.value = false }
}

async function deletePackage(item: PaymentPackage) {
  if (!props.state.paymentEnabled || actionsDisabled.value) return
  deletingId.value = item.id
  deleteError.value = ''; notice.value = ''
  try {
    const api = await props.state.paymentApi()
    await api.deletePaymentPackage(item.id)
    if (disposed) return
    packages.value = packages.value.filter(pkg => pkg.id !== item.id)
    notice.value = '套餐已删除。'
    if (cursor.value) await loadPackages()
  } catch (cause) {
    if (!disposed) deleteError.value = props.state.explain(cause)
  } finally { deletingId.value = '' }
}
</script>

<template>
  <a-card v-if="!state.paymentEnabled" title="积分套餐">
    <a-alert type="info" message="微信支付暂不可用" description="请完成服务端微信支付配置并启用支付，之后可在此管理积分套餐。人工充值不受影响。" show-icon />
  </a-card>
  <a-card v-else title="充值套餐">
    <template #extra><a-button type="primary" :disabled="actionsDisabled" @click="openEditor()">新增套餐</a-button></template>
    <p v-if="notice" role="status" class="muted">{{ notice }}</p>
    <a-alert v-if="deleteError" class="wallet-note" :message="deleteError" type="error" show-icon />
    <a-alert v-if="loadError" class="wallet-note" :message="loadError" type="error" show-icon />
    <a-button v-if="loadError" class="wallet-note" :disabled="actionsDisabled" @click="loadPackages()">重新加载</a-button>
    <a-table :loading="loading" :data-source="packages" :pagination="false" row-key="id"  :scroll="{ x: 732 }" table-layout="fixed">
      <a-table-column title="套餐名称" data-index="name" />
      <a-table-column title="最终售价" :width="100"><template #default="{ record }">{{ money(record.priceFen) }}</template></a-table-column>
      <a-table-column title="到账积分" :width="110"><template #default="{ record }">{{ formatPoints(record.points) }}</template></a-table-column>
      <a-table-column title="排序" data-index="sort" :width="72" />
      <a-table-column title="状态" :width="90"><template #default="{ record }"><a-tag :color="record.enabled ? 'green' : 'default'">{{ record.enabled ? '已上架' : '已停用' }}</a-tag></template></a-table-column>
      <a-table-column title="操作" fixed="right" :width="180">
        <template #default="{ record }">
          <a-space>
            <TableAction :label="`编辑${record.name}`" text="编辑套餐" tone="primary" :disabled="actionsDisabled" @click="openEditor(record)" />
            <a-popconfirm :title="`确定删除「${record.name}」？`" description="删除后不可恢复，用户无法再购买此套餐，已有订单不受影响。"
              ok-text="删除" cancel-text="取消" :ok-button-props="{ danger: true }" :disabled="actionsDisabled" @confirm="deletePackage(record)">
              <TableAction :label="`删除${record.name}`" text="删除套餐" tone="danger" :disabled="actionsDisabled" :loading="deletingId === record.id" />
            </a-popconfirm>
          </a-space>
        </template>
      </a-table-column>
    </a-table>
    <a-button v-if="cursor" class="more" :loading="loading" :disabled="actionsDisabled" @click="loadPackages(true)">加载更多</a-button>
  </a-card>
  <a-modal :open="!!editing" :width="860" :title="editing?.id ? '编辑套餐' : '新增套餐'" :footer="null" :mask-closable="!saving" :closable="!saving" :keyboard="!saving" @cancel="!saving && (editing = null)">
    <template v-if="editing">
    <div class="package-editor">
    <a-form layout="vertical" :disabled="saving" @submit.prevent="saveEditor" @input="error = ''">
      <a-form-item label="套餐名称" required><a-input v-model:value="editing.name" maxlength="60" /></a-form-item>
      <a-form-item label="基础售价（元）" required><a-input v-model:value="editing.yuan" inputmode="decimal" /></a-form-item>
       <a-form-item label="手续费率"><a-input v-model:value="editing.markup" inputmode="decimal" suffix="%" placeholder="0" /></a-form-item>
       <p class="editor-price">平台手续费：{{ draftFields?.priceFen != null && draftFields.basePriceFen != null ? money(draftFields.priceFen - draftFields.basePriceFen) : '–' }} · 合计：<strong>{{ draftFields?.priceFen != null ? money(draftFields.priceFen) : '–' }}</strong><br />按基础售价计算，四舍五入到分；不改变到账积分。</p>
      <a-form-item label="到账积分" required><a-input v-model:value="editing.points" inputmode="numeric" /></a-form-item>
      <a-form-item label="展示顺序" required extra="数值越小越靠前。"><a-input v-model:value="editing.sort" inputmode="numeric" /></a-form-item>
      <a-form-item label="套餐状态"><a-switch v-model:checked="editing.enabled" aria-label="套餐状态" checked-children="启用" un-checked-children="停用" /></a-form-item>
      <div class="package-form-ending">
        <a-alert v-if="error" type="error" :message="error" show-icon />
        <a-space wrap>
            <a-button type="primary" html-type="submit" :loading="saving">保存套餐</a-button>
           <a-button :disabled="saving" @click="editing = null">取消</a-button>
        </a-space>
      </div>
    </a-form>
    <section class="package-preview" aria-label="用户端套餐卡片预览">
      <h3>用户端卡片预览</h3>
      <p class="muted">仅预览当前套餐，支付按钮不会下单。</p>
      <PackageCards v-if="draftFields" :draft="draftFields" preview />
      <a-alert v-if="!editing.enabled" type="info" message="停用时，用户端不会显示此卡片。" show-icon />
    </section>
    </div>
    </template>
  </a-modal>
</template>

<style scoped>
.package-editor { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 24px; align-items: start; }
.editor-price { margin: 0 0 16px; color: var(--pro-muted); }
.editor-price strong { color: var(--pro-text); }
.package-form-ending { display: grid; gap: 14px; }
.package-form-ending :deep(.ant-alert-message) { overflow-wrap: anywhere; }
.package-preview { min-width: 0; display: grid; gap: 14px; padding: 16px; border: 1px solid var(--pro-line); border-radius: 10px; }
.package-preview > p, .package-preview > h3 { margin: 0; }
@media (max-width: 640px) { .package-editor { grid-template-columns: minmax(0, 1fr); } }
</style>
