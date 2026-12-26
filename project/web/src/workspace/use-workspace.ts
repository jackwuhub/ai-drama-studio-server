import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { openDetailTab, readDetailTab } from './detail-tab.ts'
import type { UnwrapNestedRefs } from 'vue'
import { ACCOUNT_REQUIREMENTS, ApiClient, ApiError, validAccount, validExistingAccount, validPassword, validPoints, formatPoints } from '../api'
import { SKILL_CUSTOM_KINDS, SKILL_RUN_PAGE_SIZE, XIAOXIAO_SCOPE, type SkillRunPage } from '../api/types'
import { formatBusinessTime as formatTime, parseBusinessWallTime, toBusinessWallTime as businessWallTime } from '../shared/business-time.ts'
import { SensitiveAttempt } from '../shared/sensitive-attempt'
import { canonicalPoints } from '../shared/points.ts'
import type { Domain, Profile, InviteCode, Referral, AdminReferral, AdminReferralFilters, Wallet, Consumption, ConsumptionPage, OperatorCode, KeySummary, Model, PublicModel, ModelUsage, AdminUser, AdminRecharge, AdminRedemption, RechargeFilters, SkillCatalog, Generation, AdminGeneration, AdminGenerationFilters, PriceDraftInput, PriceDraftResult, UpstreamCatalog, UpstreamModelSnapshot, UpstreamOffering, UpstreamSyncExit } from '../api'
import type { AdminUserDetail, CreatedInviteCode, CreatedKey, GenerationSummary, SkillCatalogUpdate, SkillCatalogUpload, SkillManualUpdate } from '../api/types'
import type { PaymentApi, PaymentPackage } from '../api/payment-types.ts'

/** Shared session/workspace state; feature view components only render and dispatch actions. */
export function useWorkspace(domain: Domain) {
const props = { domain }
const api = new ApiClient(domain, fetch, import.meta.env.VITE_API_BASE_URL || '', undefined, false, true)
const paymentEnabled = ref(false)
const paymentHistoryAvailable = ref(true)
function paymentApi(): Promise<PaymentApi> {
  return Promise.resolve(api)
}
const orderAttempt = new SensitiveAttempt()
const pendingOrderPackage = ref<PaymentPackage>()
const orderRecoveryKeys = new Map<string, string>()
const refundAttempts = new Map<string, SensitiveAttempt>()
const pendingRefundAmounts = new Map<string, number>()
function refundAttempt(id: string) {
  if (!refundAttempts.has(id)) refundAttempts.set(id, new SensitiveAttempt())
  return refundAttempts.get(id)!
}
const rechargeAttempt = new SensitiveAttempt()
const activationAttempt = new SensitiveAttempt()
const bindingAttempt = new SensitiveAttempt()
const reversalAttempt = new SensitiveAttempt()
const admin = props.domain === 'admin'
const title = admin ? '运营后台' : '用户后台'
const account = ref('')
const password = ref('')
const inviteCode = ref('')
const confirmPassword = ref('')
const mode = ref<'login' | 'register'>('login')
const profile = ref<Profile | null>(null)
let credentialSessionEpoch = 0
const restoringSession = ref(true)
const currentTab = ref('概览')
const busy = ref(false)
const alert = ref('')
const success = ref('')
const currentPassword = ref('')
const newPassword = ref('')
const newPasswordAgain = ref('')
const newAccount = ref('')
const inviteCodes = ref<InviteCode[]>([])
const inviteCursor = ref('')
const inviteNote = ref('')
const freshInvite = ref<CreatedInviteCode | null>(null)
const referrals = ref<Referral[]>([])
const referralCursor = ref('')
const adminReferrals = ref<AdminReferral[]>([])
const adminReferralCursor = ref('')
const adminReferralFilters = ref<AdminReferralFilters>({ upstream_username: '', from: '', to: '' })
const submittedReferralFilters = ref<AdminReferralFilters>({})
const adminReferralQueryRevision = ref(0)
const wallet = ref<Wallet | null>(null)
const consumption = ref<ConsumptionPage | null>(null)
const consumptionItems = ref<Consumption[]>([])
const consumptionCursor = ref('')
const consumptionType = ref('')
const consumptionFrom = ref('')
const consumptionTo = ref('')
type ConsumptionFocus = { keyId: string; offeringId: string }
const consumptionFocus = ref<ConsumptionFocus>()
const consumptionModel = ref<string>()
let submittedConsumption = ['', '', '', '', ''] as [string, string, string, string, string]
const operatorCodes = ref<OperatorCode[]>([])
const operatorCodeOffset = ref(0)
const operatorCodeCursor = ref('')
const operatorCodeHasMore = ref(false)
let operatorCodeEpoch = 0
const activationDuration = ref('1d')
const freshActivation = ref('')
const userSearch = ref('')
const userSearchSubmitted = ref('')
const users = ref<AdminUser[]>([])
const userCursor = ref('')
const selectedUser = ref<AdminUserDetail | null>(null)
const userActivations = ref<AdminRedemption[]>([])
const userActivationOffset = ref(0)
const userActivationCursor = ref('')
const userActivationHasMore = ref(false)
const userActivationDuration = ref('1d')
const boundActivationCode = ref('')
const rechargeOpen = ref(false)
const rechargeRows = ref<AdminRecharge[]>([])
const rechargeCursor = ref('')
const userRecharges = ref<AdminRecharge[]>([])
const userRechargeCursor = ref('')
const userRechargeError = ref('')
 const rechargeFilters = ref<Pick<RechargeFilters, 'username' | 'from' | 'to' | 'source'>>({ username: '', from: '', to: '', source: '' })
const rechargeSubmittedFilters = ref<RechargeFilters>({})
const skillTab = ref<'catalog' | 'runs'>('runs')
const skillCatalog = ref<SkillCatalog | null>(null)
const skillCatalogError = ref('')
const skillRunPage = ref<SkillRunPage | null>(null)
const skillRunOffset = ref(0)
const skillRunStage = ref('')
function resetSkillWorkbench() {
  skillTab.value = 'runs'
  skillCatalog.value = null
  skillCatalogError.value = ''
  skillRunPage.value = null
  skillRunOffset.value = 0
  skillRunStage.value = ''
}
const rechargePoints = ref('')
const rechargeReason = ref('')
const rechargeResult = ref('')
const reverseId = ref('')
const reverseReason = ref('')
const keys = ref<KeySummary[]>([])
const models = ref<Model[]>([])
const modelCatalogLoaded = ref(false)
const publicModels = ref<PublicModel[]>([])
const publicModelsLoading = ref(false)
const publicModelsLoaded = ref(false)
const publicModelsError = ref('')
let publicModelsEpoch = 0
// Review JSON values may contain arbitrary nested data: only display known public input names.
const publicParameterNames = new Set(['prompt', 'negative_prompt', 'width', 'height', 'size', 'aspect_ratio', 'duration', 'resolution', 'fps', 'seed', 'steps', 'style', 'quality', 'n', 'count', 'image', 'video', 'audio', 'text', 'reference_image'])
function visibleParameterNames(parameters: unknown): string[] {
  if (!parameters || typeof parameters !== 'object' || Array.isArray(parameters)) return []
  return Object.keys(parameters).filter(name => publicParameterNames.has(name)).slice(0, 12)
}
function publicText(value: unknown, limit = 160): string {
  return typeof value === 'string' ? value.slice(0, limit) : '—'
}
const freshKey = ref<CreatedKey | null>(null)
const keyAlias = ref('')
const keyLimit = ref('')
const keyExpiry = ref('')
const selectedModels = ref<string[]>([])
const selectedKey = ref<KeySummary | null>(null)
const keyUsage = ref<ModelUsage[]>([])
const keyUsageLoaded = ref(false)
const keyUsageError = ref('')
let keyDetailEpoch = 0
function closeKey() {
  keyDetailEpoch++
  selectedKey.value = null
  keyUsage.value = []; keyUsageLoaded.value = false; keyUsageError.value = ''
}
const generations = ref<Generation[]>([])
const generationCursor = ref('')
 const generationType = ref<'text' | 'image' | 'video' | ''>('')
 const generationStatus = ref('')
 const generationUnfinished = computed(() => generationStatus.value === 'unfinished')
 const generationLastChecked = ref('')
 let generationPoll: AbortController | undefined
 let generationTimer: number | undefined
const generationDownloadable = ref(false)
 const generationCounts = ref<Record<string, number> | null>(null)
 const generationSummary = ref<GenerationSummary | null>(null)
const selectedGeneration = ref<Generation | null>(null)
const adminGenerations = ref<AdminGeneration[]>([])
const adminGenerationCursor = ref('')
const adminGenerationStatus = ref('')
const adminGenerationCounts = ref<Record<string, number> | null>(null)
 const emptyAdminGenerationFilters = (): AdminGenerationFilters => ({ username: '', model_id: '', type: '', status: '', from: '', to: '' })
const adminGenerationFilters = ref(emptyAdminGenerationFilters())
const submittedAdminGenerationFilters = ref(emptyAdminGenerationFilters())
const upstreamSnapshot = ref<UpstreamModelSnapshot | null>(null)
const upstreamSnapshots = ref<UpstreamModelSnapshot[]>([])
const upstreamConfiguredExits = ref<UpstreamSyncExit[]>([])
const upstreamHasPrimary = ref<boolean | null>(null)
const modelImportsDisabled = ref(false)
const upstreamCatalog = ref<UpstreamCatalog | null>(null)
const upstreamOfferings = ref<UpstreamOffering[] | null>(null)
const modelCatalogWarnings = ref<string[]>([])
const upstreamChanges = ref<Awaited<ReturnType<typeof api.upstreamModelChanges>> | null>(null)
let upstreamCatalogEpoch = 0
let upstreamOfferingRefresh = 0
const tabs = computed(() => admin
  ? ['我的账户', '用户管理', '充值记录', '积分套餐', '激活码', '邀请关系', 'Skill 工作台', '生成任务', '模型配置', '客户端版本']
  : ['我的账户', '积分钱包', '购买积分', '我的充值记录', '邀请码', '模型目录', 'API Key', '生成任务'])
const displayName = computed(() => String(profile.value?.account ?? profile.value?.username ?? account.value))
watch(() => profile.value?.id, async (owner, _, onCleanup) => {
  orderAttempt.clear(); pendingOrderPackage.value = undefined; orderRecoveryKeys.clear(); refundAttempts.clear(); pendingRefundAmounts.clear()
  paymentEnabled.value = false
  paymentHistoryAvailable.value = true
  if (!owner) return
  let current = true
  onCleanup(() => { current = false })
  try {
    const result = await api.paymentStatus()
    if (current) {
      paymentEnabled.value = result.enabled === true
      paymentHistoryAvailable.value = result.history_available ?? result.enabled === true
    }
  } catch { /* Still try read-only history if the status endpoint is unavailable. */ }
}, { flush: 'sync' })

function clearMessages() { alert.value = ''; success.value = '' }
function explain(error: unknown) {
  if (error instanceof ApiError) {
    if (error.status === 401 && profile.value && !api.hasSession()) clearSession()
    if (error.code === 'REVIEW_UNAVAILABLE') return '模型实测或上架数据暂不可用，请检查服务端迁移和服务状态。'
    if (error.code === 'UPSTREAM_UNCONFIGURED') return '尚未配置上游目录凭据，不能同步；请由部署负责人检查服务端受控配置。'
    return `${error.message}${error.requestId ? `（请求编号：${error.requestId}）` : ''}`
  }
  if (error instanceof Error) return error.message
  return '操作失败，请稍后重试'
}
async function run(task: () => Promise<void>) {
  if (busy.value) return
  clearMessages()
  busy.value = true
  try { await task() } catch (error) { alert.value = explain(error) } finally { busy.value = false }
}
function clearCredentialReceipts() {
  credentialSessionEpoch++
  freshInvite.value = null
  freshKey.value = null
}
watch(() => profile.value?.id, clearCredentialReceipts, { flush: 'sync' })
function credentialSessionGuard() {
  const epoch = credentialSessionEpoch, owner = profile.value?.id
  return () => {
    if (!owner || profile.value?.id !== owner || credentialSessionEpoch !== epoch) return false
    if (api.hasSession()) return true
    clearCredentialReceipts()
    return false
  }
}
function clearSession() {
  clearCredentialReceipts()
  publicModelsEpoch++
  resetSkillWorkbench()
  operatorCodeEpoch++
  operatorCodes.value = []; operatorCodeOffset.value = 0; operatorCodeCursor.value = ''; operatorCodeHasMore.value = false
  publicModels.value = []; publicModelsLoaded.value = false; publicModelsLoading.value = false; publicModelsError.value = ''
  api.clearToken()
  profile.value = null
  password.value = ''
  currentPassword.value = ''
  newPassword.value = ''
  newPasswordAgain.value = ''
  currentTab.value = '概览'
  consumptionFocus.value = undefined
  consumptionModel.value = undefined
  submittedConsumption = ['', '', '', '', '']
  consumption.value = null; consumptionItems.value = []; consumptionCursor.value = ''
  freshActivation.value = ''
  resetUserDetail()
  rechargeRows.value = []; rechargeCursor.value = ''; rechargeSubmittedFilters.value = {}
  adminReferrals.value = []; adminReferralCursor.value = ''; submittedReferralFilters.value = {}
  adminReferralQueryRevision.value++
  closeKey()
  generations.value = []; generationCursor.value = ''; selectedGeneration.value = null
  adminGenerations.value = []; adminGenerationCursor.value = ''
  stopGenerationPoll(); generationLastChecked.value = ''
  generationStatus.value = ''; generationType.value = ''; generationDownloadable.value = false; generationCounts.value = null
  generationSummary.value = null
  adminGenerationStatus.value = ''; adminGenerationCounts.value = null
  adminGenerationFilters.value = emptyAdminGenerationFilters(); submittedAdminGenerationFilters.value = emptyAdminGenerationFilters()
  resetUpstreamCatalog()
  models.value = []; modelCatalogLoaded.value = false
  keyAlias.value = ''; keyLimit.value = ''; keyExpiry.value = ''; selectedModels.value = []
}
async function logout() {
  await run(async () => {
    clearCredentialReceipts()
    const revoked = await api.logout()
    clearSession()
    success.value = revoked ? '已退出并撤销服务端会话' : '本地已退出；服务端撤销结果未知，请勿在共享设备上继续使用，必要时重新登录并修改密码'
  })
}
function checkAccount(value: string) {
  if (!validAccount(value)) throw new Error(`账号须为 ${ACCOUNT_REQUIREMENTS}`)
}
function checkPassword(value: string) {
  if (!validPassword(value)) throw new Error('密码须为 6–16 个字符，且不能含控制字符')
}
async function authenticate() {
  await run(async () => {
    if (mode.value === 'register') checkAccount(account.value)
    else if (!validExistingAccount(account.value)) throw new Error('请输入有效的登录账号')
    checkPassword(password.value)
    if (mode.value === 'register') {
      if (password.value !== confirmPassword.value) throw new Error('两次密码不一致')
      await api.register(account.value, password.value, inviteCode.value.trim())
    }
    clearCredentialReceipts()
    const result = await api.login(account.value, password.value)
    if (!result.access_token) throw new Error('登录响应缺少会话令牌')
    try {
      profile.value = await api.me()
    } catch (error) {
      clearSession()
      throw error
    }
    password.value = ''
    confirmPassword.value = ''
    inviteCode.value = ''
    success.value = mode.value === 'register' ? '注册成功，已登录' : '登录成功'
    mode.value = 'login'
  })
  await restoreDetailTab()
}
onMounted(async () => {
  window.addEventListener('hashchange', onWorkspaceHashChange)
  if (!restoringSession.value) return
  try {
    profile.value = await api.me()
  } catch (error) {
    if (error instanceof ApiError && error.status === 401) clearSession()
    else alert.value = explain(error)
  } finally {
    restoringSession.value = false
  }
  await restoreDetailTab()
})
function onWorkspaceHashChange() {
  if (!admin && window.location.hash === '#wallet' && profile.value && currentTab.value !== '积分钱包') {
    void restoreDetailTab()
  }
}
onUnmounted(() => window.removeEventListener('hashchange', onWorkspaceHashChange))
let browserSessionTimer: number | undefined
async function maintainBrowserSession() {
  if (!profile.value || document.visibilityState !== 'visible') return
  try { await api.maintainBrowserSession() } catch (error) {
    if (error instanceof ApiError && error.status === 401 && !api.hasSession()) {
      clearSession()
      alert.value = '登录会话已失效，请重新登录。'
    }
  }
}
onMounted(() => {
  if (!admin && typeof window !== 'undefined') generationTimer = window.setInterval(pollGenerationProgress, 5_000)
  if (!admin && typeof document !== 'undefined') document.addEventListener('visibilitychange', syncGenerationVisibility)
  browserSessionTimer = window.setInterval(maintainBrowserSession, 15_000)
  document.addEventListener('visibilitychange', maintainBrowserSession)
})
onUnmounted(() => {
  clearCredentialReceipts()
  stopGenerationPoll()
  if (generationTimer !== undefined) window.clearInterval(generationTimer)
  if (!admin && typeof document !== 'undefined') document.removeEventListener('visibilitychange', syncGenerationVisibility)
  if (browserSessionTimer !== undefined) window.clearInterval(browserSessionTimer)
  document.removeEventListener('visibilitychange', maintainBrowserSession)
})
async function refreshProfile() {
  await run(async () => { profile.value = await api.me(); success.value = '资料已更新' })
}
async function changePassword() {
  await run(async () => {
    checkPassword(newPassword.value)
    if (newPassword.value !== newPasswordAgain.value) throw new Error('两次新密码不一致')
    await api.changePassword(currentPassword.value, newPassword.value)
    currentPassword.value = ''; newPassword.value = ''; newPasswordAgain.value = ''
    clearSession()
    success.value = '密码已修改，请重新登录'
  })
}
async function rename() {
  await run(async () => {
    checkAccount(newAccount.value)
    await api.rename(newAccount.value)
    profile.value = await api.me()
    newAccount.value = ''
    success.value = '用户名已更新'
  })
}
async function chooseTab(tab: string, taskFilter?: { status?: string; downloadable?: boolean }, useFocus?: ConsumptionFocus) {
  if (busy.value || tab === currentTab.value) return
  if (tab !== '概览' && !tabs.value.includes(tab)) return
  stopGenerationPoll(); generationLastChecked.value = ''
  publicModelsEpoch++
  resetSkillWorkbench()
  operatorCodeEpoch++
  publicModels.value = []; publicModelsLoaded.value = false; publicModelsLoading.value = false; publicModelsError.value = ''
  closeKey()
  currentTab.value = tab
  // Keep the user wallet open across reloads. Detail links retain their own
  // hash so a focused API Key consumption view can still be restored.
  if (!admin && typeof window !== 'undefined') {
    const url = new URL(window.location.href)
    if (tab === '积分钱包' && !useFocus && (!url.hash || url.hash === '#wallet')) {
      url.hash = 'wallet'
      window.history.replaceState(window.history.state, '', url)
    } else if (tab !== '积分钱包' && url.hash === '#wallet') {
      url.hash = ''
      window.history.replaceState(window.history.state, '', url)
    }
  }
  clearMessages()
  inviteCodes.value = []; referrals.value = []; adminReferrals.value = []
  adminReferralCursor.value = ''; submittedReferralFilters.value = {}
  adminReferralQueryRevision.value++
  wallet.value = null; consumption.value = null; consumptionItems.value = []; consumptionCursor.value = ''
  consumptionFocus.value = tab === '积分钱包' ? useFocus : undefined
  consumptionModel.value = useFocus?.offeringId
  if (useFocus) consumptionType.value = consumptionFrom.value = consumptionTo.value = ''
  operatorCodes.value = []; operatorCodeOffset.value = 0; operatorCodeCursor.value = ''; operatorCodeHasMore.value = false; keys.value = []; models.value = []; modelCatalogLoaded.value = false
  resetUserDetail()
  selectedGeneration.value = null; generations.value = []; generationCursor.value = ''
  adminGenerations.value = []; adminGenerationCursor.value = ''
  generationCounts.value = null; adminGenerationCounts.value = null
  generationSummary.value = null
  if (!admin && tab === '生成任务' && taskFilter) {
    generationType.value = ''
    generationStatus.value = taskFilter.status ?? ''
    generationDownloadable.value = taskFilter.downloadable ?? false
  }
  resetUpstreamCatalog()
  freshActivation.value = ''
  if (!admin && tab === '模型目录') await loadPublicModels()
  else await loadTab()
}
async function loadPublicModels() {
  const epoch = ++publicModelsEpoch
  publicModelsLoading.value = true
  publicModelsError.value = ''
  try {
    const page = await api.publicModels()
    if (epoch !== publicModelsEpoch || currentTab.value !== '模型目录' || !profile.value) return
    publicModels.value = Array.isArray(page.items) ? page.items : []
    publicModelsLoaded.value = true
  } catch (error) {
    if (epoch !== publicModelsEpoch || currentTab.value !== '模型目录') return
    publicModelsError.value = explain(error)
  } finally {
    if (epoch === publicModelsEpoch) publicModelsLoading.value = false
  }
}
async function loadTab() {
  const tab = currentTab.value
  if (tab === '概览') return
  if (['购买积分', '我的充值记录', '积分套餐', '充值记录'].includes(tab)) return // Loaded by the mounted payment/recharge view.
  if (!admin && tab === '模型目录') return loadPublicModels()
  if (tab === '我的账户') return
  if (tab === '生成任务') return run(async () => {
    if (admin) await loadAdminGenerationPage()
    else { selectedGeneration.value = null; await loadGenerationPage() }
  })
   if (admin && tab === '邀请关系') return queryAdminReferrals()
  if (admin && tab === 'Skill 工作台') {
    if (skillTab.value === 'runs') return loadSkillRuns(skillRunStage.value, skillRunOffset.value)
    return loadSkillCatalog()
  }
  await run(async () => {
    if (admin) {
      if (tab === '模型配置') await loadUpstreamCatalog()
       if (tab === '激活码') await loadOperatorCodes()
       if (tab === '用户管理') { const search = userSearch.value.trim(); const page = await api.adminUsers(search); userSearchSubmitted.value = search; users.value = page.items; userCursor.value = page.next_cursor || '' }
    } else {
      if (tab === '邀请码') {
        const [codes, linked] = await Promise.all([api.inviteCodes(), api.referrals()])
        inviteCodes.value = codes.items; inviteCursor.value = codes.next_cursor || ''
        referrals.value = linked.items; referralCursor.value = linked.next_cursor || ''
      }
      if (tab === '积分钱包') {
        const filters: typeof submittedConsumption = [consumptionType.value, consumptionFrom.value.trim(), consumptionTo.value.trim(), consumptionFocus.value?.keyId ?? '', consumptionModel.value ?? '']
        const from = referralLocalTime(filters[1], '开始时间')
        const to = referralLocalTime(filters[2], '结束时间')
        if (from !== null && to !== null && from >= to) throw new Error('结束时间必须晚于开始时间')
        const history = await api.consumption('', ...filters)
        submittedConsumption = filters
        consumption.value = history; consumptionItems.value = history.items; consumptionCursor.value = history.next_cursor || ''
      }
      if (tab === 'API Key') {
        modelCatalogLoaded.value = false
        const owner = profile.value?.id
        const [keyPage, modelPage] = await Promise.all([api.keys(), api.models()])
        if (!owner || profile.value?.id !== owner || currentTab.value !== tab) return
        keys.value = keyPage.items
        models.value = modelPage.items.filter(model => !!model.offering_id)
        modelCatalogLoaded.value = true
      }
    }
  })
}
async function loadOperatorCodes() {
  const epoch = ++operatorCodeEpoch
  operatorCodes.value = []; operatorCodeOffset.value = 0; operatorCodeCursor.value = ''; operatorCodeHasMore.value = false
  const page = await api.operatorCodes()
  if (epoch !== operatorCodeEpoch || currentTab.value !== '激活码' || !profile.value) return
  operatorCodes.value = page.items
  operatorCodeOffset.value = page.items.length
  operatorCodeCursor.value = page.next_cursor || ''
  operatorCodeHasMore.value = !!page.next_cursor
}
async function moreOperatorCodes() {
  if (!operatorCodeHasMore.value || currentTab.value !== '激活码' || !profile.value) return
  const epoch = operatorCodeEpoch, cursor = operatorCodeCursor.value
  await run(async () => {
    const page = await api.operatorCodes(cursor)
    if (epoch !== operatorCodeEpoch || currentTab.value !== '激活码' || !profile.value) return
    operatorCodes.value.push(...page.items)
    operatorCodeOffset.value += page.items.length
    operatorCodeCursor.value = page.next_cursor || ''
    operatorCodeHasMore.value = !!page.next_cursor
  })
}
function referralLocalTime(value: string, label: string): number | null {
  if (!value) return null
  const instant = parseBusinessWallTime(value)
  if (!Number.isFinite(instant)) throw new Error(`${label}无效，请重新选择`)
  return instant
}
async function queryAdminReferrals() {
  await run(async () => {
    const draft = adminReferralFilters.value
    const filters = { ...draft, upstream_username: draft.upstream_username?.trim(), from: draft.from?.trim(), to: draft.to?.trim() }
    const from = referralLocalTime(filters.from || '', '绑定开始时间')
    const to = referralLocalTime(filters.to || '', '绑定结束时间')
    if (from !== null && to !== null && from >= to) throw new Error('绑定结束时间必须晚于开始时间')
    const page = await api.adminReferrals(filters)
    submittedReferralFilters.value = filters
    adminReferrals.value = page.items; adminReferralCursor.value = page.next_cursor || ''
    adminReferralQueryRevision.value++
  })
}
function readAdminReferralBranch(account: string, cursor: string, signal: AbortSignal) {
  const { from, to } = submittedReferralFilters.value
  return api.adminReferrals({ upstream_username: account, from, to }, cursor, signal)
}
async function applyRechargeFilters(options?: { skipManual?: boolean; orderNo?: string; manualStatus?: 'credited' | 'reversed' }) {
  await run(async () => {
    const draft = rechargeFilters.value
    const filters = { username: draft.username?.trim(), from: draft.from?.trim(), to: draft.to?.trim(), source: draft.source }
    const from = referralLocalTime(filters.from || '', '开始时间')
    const to = referralLocalTime(filters.to || '', '结束时间')
    if (from !== null && to !== null && from >= to) throw new Error('结束时间必须晚于开始时间')
    if (options?.skipManual) {
      rechargeSubmittedFilters.value = filters
      rechargeRows.value = []; rechargeCursor.value = ''
    } else {
      await loadRechargePage({ ...filters, order_no: options?.orderNo, status: options?.manualStatus })
    }
  })
}
async function loadRechargePage(filters = rechargeSubmittedFilters.value) {
  const owner = profile.value?.id
  const page = await api.adminRecharges(filters)
  if (profile.value?.id !== owner) return
  rechargeSubmittedFilters.value = filters
  rechargeRows.value = page.items
  rechargeCursor.value = page.next_cursor || ''
}
async function loadAdminGenerationPage(status = adminGenerationStatus.value, filters = submittedAdminGenerationFilters.value, append = false) {
  const operator = profile.value
  const page = await api.adminGenerations({ ...filters, status }, append ? adminGenerationCursor.value : '')
  if (profile.value !== operator || currentTab.value !== '生成任务') return
  adminGenerationStatus.value = status
  submittedAdminGenerationFilters.value = filters
  adminGenerations.value = append ? [...adminGenerations.value, ...page.items] : page.items
  adminGenerationCursor.value = page.next_cursor || ''
  adminGenerationCounts.value = page.status_counts ?? null
}
function openModelFailureTasks(offeringId: string, fromISO: string, toISO: string): void {
  if (!admin || !profile.value || busy.value) return
  if (!offeringId || !(Date.parse(fromISO) < Date.parse(toISO))) return
  const next = { ...emptyAdminGenerationFilters(), offering_id: offeringId, from: fromISO, to: toISO }
  openAdminGenerationScope('failed', next, { ...next, status: 'failed', from: businessWallTime(fromISO), to: businessWallTime(toISO) })
}
function openQueueTasks(scope: Pick<AdminGenerationFilters, 'status' | 'settlement_status' | 'needs_review'>) {
  if (!admin || !profile.value || busy.value) return
  const next = { ...emptyAdminGenerationFilters(), ...scope }
  openAdminGenerationScope(next.status ?? '', next, { ...next })
}
function openAdminGenerationScope(status: string, filters: AdminGenerationFilters, draft: AdminGenerationFilters) {
  submittedAdminGenerationFilters.value = filters
  adminGenerationFilters.value = draft
  adminGenerationStatus.value = status
  if (currentTab.value === '生成任务') {
    adminGenerations.value = []; adminGenerationCursor.value = ''; adminGenerationCounts.value = null
    void loadTab()
  } else {
    void chooseTab('生成任务')
  }
}
async function selectAdminGenerationStatus(status: string) {
  if (adminGenerationStatus.value !== status) await run(() => loadAdminGenerationPage(status))
}
async function refreshAdminGenerations() {
  await run(() => loadAdminGenerationPage())
}
async function refundAdminGeneration(id: string, reason: string) {
  let done = false
  await run(async () => {
    const result = await api.refundGeneration(id, reason)
    adminGenerations.value = adminGenerations.value.map(task => task.id === id
      ? { ...task, refunded_points: result.refunded_points, refundable: false }
      : task)
    success.value = result.replayed ? '该任务已退还积分，未重复入账' : `已退还 ${formatPoints(result.refund_amount)} 积分`
    done = true
  })
  return done
}
async function closeAdminGeneration(id: string, reason: string) {
  if (!admin || !profile.value) return false
  let done = false
  await run(async () => {
    const result = await api.closeGeneration(id, reason)
    done = true
    // Commit the new status even if reloading the list fails after the mutation.
    adminGenerations.value = adminGenerations.value.flatMap(task => {
      if (task.id !== result.id) return [task]
      if (adminGenerationStatus.value && adminGenerationStatus.value !== result.status) return []
      return [{ ...task, status: result.status, status_reason: result.status_reason, delivery_status: 'closed' as const }]
    })
    success.value = result.replayed ? '该任务已结束，未重复操作' : '任务已结束'
    await loadAdminGenerationPage()
  })
  return done
}
async function applyAdminGenerationFilters(status = adminGenerationStatus.value) {
  await run(async () => {
    const draft = adminGenerationFilters.value
    // Keep the exact overview bounds unless the operator edits a picker.
    const originalFrom = submittedAdminGenerationFilters.value.from
    const originalTo = submittedAdminGenerationFilters.value.to
    const draftFrom = draft.from?.trim() ?? ''
    const draftTo = draft.to?.trim() ?? ''
    const fromValue = draftFrom && originalFrom && businessWallTime(originalFrom) === draftFrom ? originalFrom : draftFrom
    const toValue = draftTo && originalTo && businessWallTime(originalTo) === draftTo ? originalTo : draftTo
    const from = fromValue !== draftFrom ? Date.parse(fromValue) : referralLocalTime(draftFrom, '开始时间')
    const to = toValue !== draftTo ? Date.parse(toValue) : referralLocalTime(draftTo, '结束时间')
    if (from !== null && to !== null && from >= to) throw new Error('结束时间必须晚于开始时间')
    await loadAdminGenerationPage(status, { ...draft, username: draft.username?.trim(), model_id: draft.model_id?.trim(), from: fromValue, to: toValue })
  })
}
function resetUpstreamCatalog() {
  upstreamCatalogEpoch++
  upstreamSnapshot.value = null
  upstreamSnapshots.value = []
  upstreamConfiguredExits.value = []
  upstreamHasPrimary.value = null
  modelImportsDisabled.value = false
  upstreamCatalog.value = null
  upstreamOfferings.value = null
  upstreamChanges.value = null
  modelCatalogWarnings.value = []
}
async function selectUpstreamSnapshot(id: string) {
  await run(async () => loadUpstreamCatalog(id))
}
async function loadUpstreamCatalog(snapshotID?: string) {
  const epoch = ++upstreamCatalogEpoch
  const pageRequest = api.upstreamModels()
  const provider = pageRequest.then(page => {
    const exits = page.configured_exits?.filter(exit => exit === 'xiaoxiao') ?? []
    return { exits, snapshots: page.items.filter(item => item.source_scope === XIAOXIAO_SCOPE), importsDisabled: page.imports_disabled === true }
  })
  const changesRequest = provider.then(({ importsDisabled }) => !importsDisabled ? api.upstreamModelChanges() : null, () => null)
  const selection = provider.then(source => {
    const snapshot = source.snapshots.find(item => item.id === snapshotID) ?? source.snapshots[0] ?? null
    return { snapshot, ...source }
  })
  const [selected, catalog, offerings, changes] = await Promise.allSettled([
    selection, selection.then(({ snapshot }) => snapshot ? api.upstreamModelCatalog(snapshot.id) : null), api.upstreamOfferings(),
    changesRequest,
  ])
  if (epoch !== upstreamCatalogEpoch) return
  upstreamSnapshot.value = selected.status === 'fulfilled' ? selected.value.snapshot : null
  upstreamSnapshots.value = selected.status === 'fulfilled' ? selected.value.snapshots : []
  upstreamConfiguredExits.value = selected.status === 'fulfilled' ? selected.value.exits : []
  upstreamHasPrimary.value = false
  modelImportsDisabled.value = selected.status === 'fulfilled' && selected.value.importsDisabled
  upstreamCatalog.value = catalog.status === 'fulfilled' ? catalog.value : null
  upstreamOfferings.value = offerings.status === 'fulfilled' ? offerings.value.items : null
  upstreamChanges.value = changes.status === 'fulfilled' ? changes.value : null
  const warnings: string[] = []
  if (catalog.status === 'rejected') warnings.push(`上游目录加载失败（${explain(catalog.reason)}）`)
  if (offerings.status === 'rejected') warnings.push(`平台售价与上下架状态加载失败（${explain(offerings.reason)}）`)
  if (epoch === upstreamCatalogEpoch) modelCatalogWarnings.value = warnings
}
async function refreshUpstreamOfferings() {
  const epoch = upstreamCatalogEpoch
  const refresh = ++upstreamOfferingRefresh
  const isCurrent = () => epoch === upstreamCatalogEpoch && refresh === upstreamOfferingRefresh && currentTab.value === '模型配置'
  try {
    const page = await api.upstreamOfferings()
    if (!isCurrent()) return
    upstreamOfferings.value = page.items
    modelCatalogWarnings.value = modelCatalogWarnings.value.filter(warning => !warning.startsWith('平台售价与上下架状态加载失败'))
  } catch (error) {
    if (!isCurrent()) return
    modelCatalogWarnings.value = [
      ...modelCatalogWarnings.value.filter(warning => !warning.startsWith('平台售价与上下架状态加载失败')),
      `平台售价与上下架状态加载失败（${explain(error)}）`,
    ]
  }
}
async function saveUpstreamPriceDraft(id: string, input: PriceDraftInput) {
  let saved: PriceDraftResult | null = null
  await run(async () => {
    const epoch = upstreamCatalogEpoch
    try {
      saved = await api.saveUpstreamPriceDraft(id, input)
    } catch (error) {
      if (error instanceof ApiError && error.code === 'CATALOG_SNAPSHOT_STALE' && epoch === upstreamCatalogEpoch) {
        await loadUpstreamCatalog()
        throw new Error('目录已更新，请按最新报价重新配置售价。')
      }
      throw error
    }
    if (epoch !== upstreamCatalogEpoch) return
    success.value = input.apply_to_published ? '新售价已生效。' : '售价已保存。'
    await refreshUpstreamOfferings()
  })
  return saved
}
async function setUpstreamOfferingEnabled(id: string, enabled: boolean) {
  let updated = false
  await run(async () => {
    const epoch = upstreamCatalogEpoch
    try { await api.setUpstreamOfferingEnabled(id, enabled) }
    catch (error) {
      if (enabled && error instanceof ApiError && error.status === 409 && epoch === upstreamCatalogEpoch) await refreshUpstreamOfferings()
      throw error
    }
    if (epoch !== upstreamCatalogEpoch) return
    updated = true
    await refreshUpstreamOfferings()
    success.value = !enabled ? '已下架。' : '已上架。'
  })
  return updated
}
async function syncUpstream(exit?: UpstreamSyncExit) {
  await run(async () => {
    const epoch = upstreamCatalogEpoch
    let result
    try { result = await api.syncUpstreamModels(exit) }
    catch (error) {
      if (error instanceof ApiError && error.status === 0) throw new Error('同步结果未知，请先刷新目录核对。')
      throw error
    }
    if (epoch !== upstreamCatalogEpoch) return
    success.value = `已保存上游目录快照（${result.model_count} 个型号）。`
    await loadUpstreamCatalog(result.snapshot_id)
  })
}
async function nextInvites() { await run(async () => { const page = await api.inviteCodes(inviteCursor.value); inviteCodes.value.push(...page.items); inviteCursor.value = page.next_cursor || '' }) }
async function nextConsumption() { await run(async () => { const page = await api.consumption(consumptionCursor.value, ...submittedConsumption); consumptionItems.value.push(...page.items); consumptionCursor.value = page.next_cursor || ''; if (consumption.value) consumption.value = { ...page, items: consumptionItems.value } }) }
function openKeyConsumption(row: ModelUsage) {
  if (!keyUsage.value.some(item => item.offering_id === row.offering_id)) return
  openConfiguredModelConsumption(row.offering_id)
}
function openConfiguredModelConsumption(offeringId: string) {
  const key = selectedKey.value
  if (admin || !key || !offeringId || busy.value) return
  openDetailTab({ kind: 'consumption', id: key.key_id, offering: offeringId }, admin)
}
async function clearConsumptionFocus() {
  if (busy.value) return
  consumptionFocus.value = undefined
  consumptionModel.value = undefined
  await loadTab()
}
async function loadGenerationPage(status = generationStatus.value, type = generationType.value, downloadable = generationDownloadable.value, append = false) {
  stopGenerationPoll()
  const owner = profile.value?.id
  const cursor = append ? generationCursor.value : ''
  const taskType = type || 'media'
  const page = await api.generations(taskType, cursor, status, downloadable, undefined, undefined, { includeSummary: true })
  if (profile.value?.id !== owner || currentTab.value !== '生成任务') return
  generationStatus.value = status; generationType.value = type; generationDownloadable.value = downloadable
  generationSummary.value = page.summary ?? null
  generations.value = append ? [...generations.value, ...page.items] : page.items
  generationCursor.value = page.next_cursor || ''
  generationCounts.value = page.status_counts ?? null
  generationLastChecked.value = new Date().toISOString()
}
async function selectGenerationStatus(status: string) {
  if (generationStatus.value !== status || generationDownloadable.value) await run(() => loadGenerationPage(status, generationType.value, false))
}
async function selectGenerationType(type: typeof generationType.value) { await run(() => loadGenerationPage(generationStatus.value, type)) }
async function selectGenerationDownloadable(downloadable: boolean) { await run(() => loadGenerationPage('', generationType.value, downloadable)) }
async function selectGenerationUnfinished(value: boolean) { await selectGenerationStatus(value ? 'unfinished' : '') }
function stopGenerationPoll() { generationPoll?.abort(); generationPoll = undefined }
function syncGenerationVisibility() {
  if (document.visibilityState === 'visible') void pollGenerationProgress()
  else if (!busy.value) stopGenerationPoll()
}
async function readGenerationProgress(signal: AbortSignal, owner: string) {
  const status = generationStatus.value, type = generationType.value, available = generationDownloadable.value
  const taskID = selectedGeneration.value?.id
  const stillCurrent = () => !signal.aborted && profile.value?.id === owner && currentTab.value === '生成任务' &&
    generationStatus.value === status && generationType.value === type && generationDownloadable.value === available
  // Preserve the current viewing depth and recompute the cursor for that slice.
  const taskType = type || 'media'
  const limit = Math.min(100, Math.max(20, generations.value.length))
  const page = await api.generations(taskType, '', status, available, limit, signal, { includeSummary: true })
  if (!stillCurrent()) return
  if (generations.value.length <= 100) {
    generations.value = page.items
    generationCursor.value = page.next_cursor || ''
  } else {
    const updates = new Map(page.items.map(item => [item.id, item]))
    generations.value = generations.value.map(item => updates.get(item.id) ?? item)
  }
  generationCounts.value = page.status_counts ?? null
  generationSummary.value = page.summary ?? null
  generationLastChecked.value = new Date().toISOString()
  if (taskID && selectedGeneration.value?.id === taskID) {
    // The list is a summary; it does not carry verified detail evidence.
    const task = await api.generation(taskID, signal)
    if (stillCurrent() && selectedGeneration.value?.id === taskID) selectedGeneration.value = task
  }
}
async function pollGenerationProgress() {
  const owner = profile.value?.id
  if (!owner || busy.value || generationPoll || currentTab.value !== '生成任务' || document.visibilityState !== 'visible') return
  const request = generationPoll = new AbortController()
  const timeout = window.setTimeout(() => request.abort(), 30_000)
  try {
    // The server reconciliation worker already visits pending upstream jobs.
    // Read its results here instead of multiplying upstream calls by browser tabs.
    if (!request.signal.aborted && !busy.value) await readGenerationProgress(request.signal, owner)
  } catch { /* Keep last confirmed state; the next foreground tick can retry. */ }
  finally { window.clearTimeout(timeout); if (generationPoll === request) generationPoll = undefined }
}
async function refreshGenerationProgress(task: Generation) {
  const owner = profile.value?.id
  if (!owner) return
  stopGenerationPoll()
  await run(async () => {
    const request = generationPoll = new AbortController()
    const timeout = window.setTimeout(() => request.abort(), 30_000)
    try {
      let failure: unknown
      try { await api.refreshGeneration(task.id, request.signal) } catch (err) { failure = err }
      if (!request.signal.aborted) await readGenerationProgress(request.signal, owner)
      if (failure && !request.signal.aborted) throw failure
    } finally { window.clearTimeout(timeout); if (generationPoll === request) generationPoll = undefined }
  })
}
async function nextGenerations() { if (generationCursor.value) await run(() => loadGenerationPage(undefined, undefined, undefined, true)) }
async function viewGeneration(id: string) {
  const owner = profile.value?.id, tab = currentTab.value
  await run(async () => {
    selectedGeneration.value = null
    const task = await api.generation(id)
    if (owner && profile.value?.id === owner && currentTab.value === tab) selectedGeneration.value = task
  })
}
function openRecentGeneration(id: string) {
  if (admin || !profile.value || busy.value) return
  openDetailTab({ kind: 'task', id }, admin)
}
async function downloadGeneration(task: Generation, cachedContent?: Blob) {
  if (task.type === 'text' || !task.download_available) return
  await run(async () => {
    const link = await api.generationLink(task.id)
    if (link.url) {
      const anchor = document.createElement('a')
      const target = new URL(link.url)
      if (target.pathname.startsWith('/api/v1/generated-images/')) target.searchParams.set('download', '1')
      anchor.href = target.href
      anchor.target = '_blank'
      anchor.rel = 'noopener noreferrer'
      document.body.append(anchor)
      try { anchor.click() } finally { anchor.remove() }
      return
    }
    const cached = task.result_expires_at && Date.parse(task.result_expires_at) > Date.now() ? cachedContent : undefined
    const content = cached ?? await (task.type === 'image' ? api.generationImage(task.id) : api.generationVideo(task.id))
    const extension = content.type === 'image/jpeg' ? 'jpg' : content.type.split('/')[1]
    const url = URL.createObjectURL(content)
    try {
      const link = document.createElement('a')
      link.href = url
      link.download = `${task.id}.${extension}`
      document.body.append(link)
      try { link.click() } finally { link.remove() }
    } finally {
      window.setTimeout(() => URL.revokeObjectURL(url), 1000)
    }
  })
}
async function nextAdminGenerations() { if (adminGenerationCursor.value) await run(() => loadAdminGenerationPage(undefined, undefined, true)) }
async function nextReferrals() { await run(async () => { const page = await api.referrals(referralCursor.value); referrals.value.push(...page.items); referralCursor.value = page.next_cursor || '' }) }
async function nextAdminReferrals() {
  if (!adminReferralCursor.value) return
  await run(async () => {
    const revision = adminReferralQueryRevision.value
    const cursor = adminReferralCursor.value
    const page = await api.adminReferrals(submittedReferralFilters.value, cursor)
    if (revision !== adminReferralQueryRevision.value) return
    if (page.next_cursor === cursor) throw new Error('分页未推进，请重试。')
    adminReferrals.value.push(...page.items)
    adminReferralCursor.value = page.next_cursor || ''
  })
}
async function makeInvite() {
  await run(async () => {
    const sameSession = credentialSessionGuard()
    const isCurrent = () => sameSession() && currentTab.value === '邀请码'
    if (!isCurrent()) return
    const code = await api.createInviteCode(inviteNote.value)
    if (!sameSession()) return
    freshInvite.value = code
    inviteNote.value = ''
    if (!isCurrent()) return
    const { secret: _secret, ...summary } = code
    inviteCodes.value = [summary, ...inviteCodes.value.filter(item => item.id !== code.id)]
    success.value = '邀请码已创建'
    try {
      const page = await api.inviteCodes()
      if (isCurrent()) { inviteCodes.value = page.items; inviteCursor.value = page.next_cursor || '' }
    } catch { sameSession() /* creation succeeded; list can be refreshed later */ }
  })
}
async function makeActivation() { await run(async () => { const epoch = operatorCodeEpoch; const key = activationAttempt.keyFor({ duration: activationDuration.value }); try { const result = await api.createActivationCode(activationDuration.value, key); if (epoch !== operatorCodeEpoch || !profile.value || currentTab.value !== '激活码') return; freshActivation.value = result.code; activationAttempt.clear(); success.value = '激活码已创建'; try { await loadOperatorCodes() } catch { /* preserve creation result if inventory refresh fails */ } } catch (error) { if (error instanceof ApiError && error.code === 'ALREADY_COMMITTED') { activationAttempt.clear(); await loadOperatorCodes(); throw new Error('该操作已完成，请在激活码列表中查看，不要重复创建') }; throw error } }) }
async function nextUsers() { await run(async () => { const page = await api.adminUsers(userSearchSubmitted.value, userCursor.value); users.value.push(...page.items); userCursor.value = page.next_cursor || '' }) }
async function nextRecharges() { await run(async () => { const owner = profile.value?.id; const page = await api.adminRecharges(rechargeSubmittedFilters.value, rechargeCursor.value); if (profile.value?.id !== owner) return; rechargeRows.value.push(...page.items); rechargeCursor.value = page.next_cursor || '' }) }
function resetUserDetail() {
  selectedUser.value = null
  boundActivationCode.value = ''
  rechargeOpen.value = false
  rechargePoints.value = ''; rechargeReason.value = ''; rechargeResult.value = ''
  userRecharges.value = []; userRechargeCursor.value = ''; userRechargeError.value = ''
}
function closeUser() {
  if (!busy.value) resetUserDetail()
}
async function loadUserRecharges(user: AdminUser, cursor = '') {
  if (!cursor) { userRecharges.value = []; userRechargeCursor.value = '' }
  userRechargeError.value = ''
  try {
    const page = await api.adminRecharges({ username: user.username }, cursor)
    if (selectedUser.value?.id !== user.id) return
    userRecharges.value.push(...page.items.filter(record => record.user_id === user.id))
    userRechargeCursor.value = page.next_cursor || ''
  } catch (error) {
    const message = explain(error)
    if (selectedUser.value?.id === user.id) userRechargeError.value = message
  }
}
async function refreshUserRecharges() {
  const user = selectedUser.value
  if (user) await run(() => loadUserRecharges(user))
}
async function moreUserRecharges() {
  const user = selectedUser.value, cursor = userRechargeCursor.value
  if (user && cursor) await run(() => loadUserRecharges(user, cursor))
}
function openReferralUser(id: string) {
  if (!admin || !profile.value || busy.value) return
  openDetailTab({ kind: 'user', id }, admin)
}
async function restoreDetailTab() {
  const owner = profile.value?.id
  if (!owner || busy.value || typeof window === 'undefined') return
  if (!admin && window.location.hash === '#wallet') {
    await chooseTab('积分钱包')
    return
  }
  const detail = readDetailTab(window.location?.hash ?? '', admin)
  if (!detail) return
  const current = () => profile.value?.id === owner
  if (detail.kind === 'consumption') {
    await chooseTab('积分钱包', undefined, { keyId: detail.id, offeringId: detail.offering })
    return
  }
  if (detail.kind === 'user') {
    await chooseTab('用户管理')
    if (current() && currentTab.value === '用户管理') await viewUser({ id: detail.id })
  } else if (detail.kind === 'task') {
    await chooseTab('生成任务', {})
    if (current() && currentTab.value === '生成任务') await viewGeneration(detail.id)
  } else {
    await chooseTab('API Key')
    if (!current() || currentTab.value !== 'API Key') return
    const key = keys.value.find(item => item.key_id === detail.id)
    if (key) await viewKey(key)
    else if (!alert.value) alert.value = '未找到此 API Key，或当前账号无权查看。'
  }
}
async function viewUser(user: Pick<AdminUser, 'id'>) {
  await run(async () => {
    const operator = profile.value
    resetUserDetail()
    const [detail, history] = await Promise.all([api.adminUser(user.id), api.adminUserActivations(user.id)])
    if (profile.value !== operator || currentTab.value !== '用户管理') return
    selectedUser.value = detail
    userActivations.value = history.items
    userActivationOffset.value = history.items.length
    userActivationCursor.value = history.next_cursor || ''
    userActivationHasMore.value = !!history.next_cursor
    await loadUserRecharges(detail)
  })
}
async function moreUserActivations() { if (!selectedUser.value) return; await run(async () => { const page = await api.adminUserActivations(selectedUser.value!.id, userActivationCursor.value); userActivations.value.push(...page.items); userActivationOffset.value += page.items.length; userActivationCursor.value = page.next_cursor || ''; userActivationHasMore.value = !!page.next_cursor }) }
async function bindUserActivation() { if (!selectedUser.value) return; await run(async () => { const user = selectedUser.value!; const key = bindingAttempt.keyFor({ user: user.id, duration: userActivationDuration.value }); try { const result = await api.bindActivation(user.id, userActivationDuration.value, key); boundActivationCode.value = result.code.code; bindingAttempt.clear(); success.value = '新激活码已绑定用户；完整码仅本次展示'; try { selectedUser.value = await api.adminUser(user.id); users.value = users.value.map(item => item.id === user.id ? selectedUser.value! : item); const userHistory = await api.adminUserActivations(user.id); userActivations.value = userHistory.items; userActivationOffset.value = userHistory.items.length; userActivationCursor.value = userHistory.next_cursor || ''; userActivationHasMore.value = !!userHistory.next_cursor } catch { /* preserve one-time code; refresh details later */ } } catch (error) { if (error instanceof ApiError && error.code === 'ALREADY_COMMITTED') throw new Error('续期已提交但完整码不可恢复；请查看该用户激活记录'); throw error } }) }
function openRecharge() {
  clearMessages()
  rechargeResult.value = ''
  rechargeOpen.value = true
}
function closeRecharge() {
  if (!busy.value) {
    clearMessages()
    rechargeOpen.value = false
  }
}
async function recharge() {
  const user = selectedUser.value
  if (!user || !rechargeOpen.value) return
  await run(async () => {
    const username = user.username, points = canonicalPoints(rechargePoints.value.trim()), reason = rechargeReason.value.trim()
    if (!validPoints(points)) throw new Error('请输入有效的正数积分')
    if (!reason) throw new Error('请填写备注')
    if (new TextEncoder().encode(reason).length > 240) throw new Error('备注不能超过 240 字节')
    if (/[\u0000-\u001f\u007f]/.test(reason)) throw new Error('备注不能包含换行或其他控制字符')
    const key = rechargeAttempt.keyFor({ user: user.id, username, points, reason })
    const result = await api.rechargeUser(user.id, username, points, reason, key)
    rechargeAttempt.clear()
    rechargeResult.value = `充值记录 ${result.id}，入账 ${formatPoints(result.points)} 积分，余额 ${formatPoints(result.available_after)}${result.replayed ? '（幂等重放）' : ''}`
    rechargePoints.value = ''; rechargeReason.value = ''; rechargeOpen.value = false
    success.value = `人工积分充值已提交，不代表实际收款。${rechargeResult.value}`
    let detail = user
    try {
      detail = await api.adminUser(user.id)
      selectedUser.value = detail
      users.value = users.value.map(item => item.id === user.id ? detail : item)
    } catch { /* preserve the confirmed recharge result if account refresh fails */ }
    await loadUserRecharges(detail)
  })
}
function currentSkillCatalogOperator() {
  const operator = profile.value
  return () => admin && !!operator && currentTab.value === 'Skill 工作台' && skillTab.value === 'catalog' && profile.value === operator
}
async function refreshSkillCatalog(isCurrent: () => boolean) {
  skillCatalogError.value = ''
  try {
    const catalog = await api.skillCatalog()
    if (!isCurrent()) return
    if (!Array.isArray(catalog?.categories)) throw new Error('服务器返回了无效的 Skill 目录')
    skillCatalog.value = catalog
  } catch (error) {
    if (!isCurrent()) return
    const message = explain(error)
    if (isCurrent()) skillCatalogError.value = message
  }
}
async function loadSkillCatalog() {
  const isCurrent = currentSkillCatalogOperator()
  if (isCurrent()) await run(() => refreshSkillCatalog(isCurrent))
}
async function viewSkillManuals(id: string, signal: AbortSignal) {
  const isCurrent = currentSkillCatalogOperator()
  if (!isCurrent()) throw new Error('请先登录运营账号')
  try {
    const detail = await api.skillCatalogDetail(id, signal)
    if (!Array.isArray(detail?.items)) throw new Error('服务器返回了无效的 Skill 手册详情')
    return detail.items
  } catch (error) {
    if (signal.aborted || !isCurrent()) throw error
    throw new Error(explain(error))
  }
}
async function updateSkillManual(id: string, input: SkillManualUpdate, signal: AbortSignal) {
  const isCurrent = currentSkillCatalogOperator()
  if (!isCurrent()) throw new Error('请先登录运营账号')
  try { await api.updateSkillManual(id, input, signal) }
  catch (error) {
    if (signal.aborted || !isCurrent()) throw error
    if (error instanceof ApiError && error.status === 409) throw error
    throw new Error(explain(error))
  }
}
async function uploadSkillCatalogItem(input: SkillCatalogUpload) {
  const isCurrent = currentSkillCatalogOperator()
  if (!isCurrent()) return false
  let uploaded = false
  let failure: Error | undefined
  await run(async () => {
    try { await api.createSkillCatalogItem(input) }
    catch (error) {
      if (isCurrent()) failure = new Error(explain(error))
      return
    }
    if (!isCurrent()) return
    uploaded = true
    success.value = '自定义 Skill 已上传'
    await refreshSkillCatalog(isCurrent)
  })
  if (failure) throw failure
  return uploaded
}
async function updateSkillCatalogItem(id: string, input: SkillCatalogUpdate) {
  const isCurrent = currentSkillCatalogOperator()
  if (!isCurrent() || !skillCatalog.value?.categories.some(category =>
    SKILL_CUSTOM_KINDS.some(kind => kind === category.id) && category.items.some(item => item.id === id && item.editable === true))) return false
  let updated = false
  let failure: Error | undefined
  await run(async () => {
    try { await api.updateSkillCatalogItem(id, input) }
    catch (error) {
      if (isCurrent()) failure = new Error(explain(error))
      return
    }
    if (!isCurrent()) return
    updated = true
    success.value = 'Skill 已保存'
    await refreshSkillCatalog(isCurrent)
  })
  if (failure) throw failure
  return updated
}
async function removeSkillCatalogItem(id: string) {
  const isCurrent = currentSkillCatalogOperator()
  if (!isCurrent() || !skillCatalog.value?.categories.some(category => category.items.some(item => item.id === id && item.custom === true))) return
  await run(async () => {
    await api.deleteSkillCatalogItem(id)
    if (!isCurrent()) return
    if (skillCatalog.value) {
      skillCatalog.value = { categories: skillCatalog.value.categories.map(category => ({ ...category, items: category.items.filter(item => item.id !== id) })) }
    }
    success.value = '自定义 Skill 已删除；历史调用记录保留'
    await refreshSkillCatalog(isCurrent)
  })
}
async function chooseSkillTab(tab: unknown) {
  if ((tab !== 'catalog' && tab !== 'runs') || tab === skillTab.value || busy.value) return
  skillTab.value = tab
  clearMessages()
  if (tab === 'catalog' ? !skillCatalog.value : !skillRunPage.value) await loadTab()
}
async function loadSkillRuns(stage: string, offset = 0) {
  const operator = profile.value
  if (!admin || currentTab.value !== 'Skill 工作台' || !operator) return
  const isCurrent = () => currentTab.value === 'Skill 工作台' && skillTab.value === 'runs' && profile.value === operator
  await run(async () => {
    const loadPage = async () => {
      const page = await api.skillRuns(offset, stage)
      if (!isCurrent()) return
      skillRunPage.value = page
      skillRunStage.value = stage
      skillRunOffset.value = offset
    }
    const [page] = await Promise.allSettled([loadPage(), !skillCatalog.value && refreshSkillCatalog(isCurrent)])
    if (page.status === 'rejected' && isCurrent()) throw page.reason
  })
}
async function turnSkillRunPage(direction: -1 | 1) {
  if (direction === -1 ? skillRunOffset.value === 0 : !skillRunPage.value?.has_more) return
  await loadSkillRuns(skillRunStage.value, skillRunOffset.value + direction * SKILL_RUN_PAGE_SIZE)
}
async function reverse() { await run(async () => { const id = reverseId.value.trim(), reason = reverseReason.value.trim(); const key = reversalAttempt.keyFor({ id, reason }); const result = await api.reverseRecharge(id, reason, key); reversalAttempt.clear(); rechargeResult.value = `冲正记录 ${result.ID}，实际扣回 ${formatPoints(result.RecoveredPoints)}，未追回 ${formatPoints(result.UnrecoveredPoints)}，余额 ${formatPoints(result.AvailableAfter)}`; reverseId.value = ''; reverseReason.value = ''; success.value = '冲正已提交'; await loadRechargePage() }) }
async function makeKey() {
  await run(async () => {
    const sameSession = credentialSessionGuard()
    const isCurrent = () => sameSession() && currentTab.value === 'API Key'
    if (!isCurrent()) return
    const alias = keyAlias.value.trim()
    if (!alias || new TextEncoder().encode(alias).length > 80 || /[\u0000\r\n]/.test(alias)) throw new Error('请输入有效的 API Key 别名（最多 80 字节）')
    const limit = keyLimit.value.trim()
    if (limit && !validPoints(limit)) throw new Error('积分上限须为有效正数；留空表示不限额')
    const offeringIds = [...selectedModels.value]
    if (offeringIds.length && (!modelCatalogLoaded.value || offeringIds.some(id => !models.value.some(model => model.offering_id === id)))) throw new Error('请选择经服务端确认的可用 offering；公开模型 ID 不可代替 offering ID')
    const expiry = referralLocalTime(keyExpiry.value, '到期时间')
    if (expiry !== null && expiry <= Date.now()) throw new Error('到期时间必须是未来的有效时间')
    const result = await api.createKey(alias, offeringIds, limit || null, expiry === null ? null : new Date(expiry).toISOString()).catch((error: unknown) => {
      // The previous release rejects an omitted points_limit with a generic 422.
      if (!limit && error instanceof ApiError && error.code === 'INVALID_INPUT' && ['输入不符合要求', '输入不符合规则'].includes(error.message)) {
        throw new ApiError('当前服务可能尚未支持不限额创建。请暂时填写积分上限，或升级服务端并应用数据库迁移 26 后再留空。', error.status, error.code, error.requestId)
      }
      throw error
    })
    if (!sameSession()) return
    freshKey.value = result
    keyAlias.value = ''; keyLimit.value = ''; keyExpiry.value = ''; selectedModels.value = []
    if (!isCurrent()) return
    const { secret: _secret, ...summary } = result
    keys.value = [summary, ...keys.value.filter(item => item.key_id !== result.key_id)]
    success.value = 'API Key 已创建'
    try {
      const page = await api.keys()
      if (isCurrent()) keys.value = page.items
    } catch { sameSession() /* preserve secret unless authentication was lost */ }
  })
}
async function updateKey(key: KeySummary, action: 'pause' | 'resume' | 'delete') {
  await run(async () => {
    const sameSession = credentialSessionGuard()
    if (!sameSession()) return
    if (action === 'delete') await api.deleteKey(key.key_id)
    else await api.keyStatus(key.key_id, action)
    if (!sameSession()) return
    if (action === 'delete' && freshKey.value?.key_id === key.key_id) freshKey.value = null
    if (currentTab.value !== 'API Key') return
    const status = action === 'delete' ? 'revoked' : action === 'pause' ? 'paused' : 'active'
    keys.value = keys.value.map(item => item.key_id === key.key_id ? { ...item, status } : item)
    if (selectedKey.value?.key_id === key.key_id) selectedKey.value = { ...selectedKey.value, status }
    success.value = action === 'delete' ? 'API Key 已删除，历史任务和用量统计仍保留' : '状态已更新'
  })
}
async function viewKey(key: KeySummary) {
  closeKey()
  selectedKey.value = key
  const epoch = keyDetailEpoch
  await run(async () => {
    try {
      const usage = await api.keyUsage(key.key_id)
      if (epoch === keyDetailEpoch && selectedKey.value?.key_id === key.key_id) { keyUsage.value = usage.items; keyUsageLoaded.value = true }
    } catch (error) {
      if (epoch === keyDetailEpoch) { const message = explain(error); if (epoch === keyDetailEpoch) keyUsageError.value = message }
    }
  })
}
function modelId(model: Model) { return model.offering_id || '' }

  return { adminReferralQueryRevision, readAdminReferralBranch, paymentEnabled, paymentHistoryAvailable, paymentApi, orderAttempt, pendingOrderPackage, orderRecoveryKeys, refundAttempt, pendingRefundAmounts, consumptionFocus, consumptionModel, openConfiguredModelConsumption, openKeyConsumption, clearConsumptionFocus, userRecharges, userRechargeCursor, userRechargeError, refreshUserRecharges, moreUserRecharges, closeUser, openReferralUser, openRecharge, closeRecharge,
    generationCounts, generationSummary, generationStatus, generationDownloadable, generationUnfinished, generationLastChecked, selectGenerationStatus, selectGenerationType, selectGenerationDownloadable, selectGenerationUnfinished, refreshGenerationProgress, loadGenerationPage, openRecentGeneration, downloadGeneration,
    adminGenerationCounts, adminGenerationStatus, selectAdminGenerationStatus, refreshAdminGenerations, refundAdminGeneration, closeAdminGeneration, openModelFailureTasks, openQueueTasks,
  skillTab, skillCatalog, skillCatalogError, chooseSkillTab, viewSkillManuals, updateSkillManual, uploadSkillCatalogItem, updateSkillCatalogItem, removeSkillCatalogItem,
  skillRunPage, skillRunOffset, skillRunStage, loadSkillRuns, turnSkillRunPage, upstreamSnapshots, upstreamConfiguredExits, upstreamHasPrimary, modelImportsDisabled, selectUpstreamSnapshot, refreshUpstreamOfferings, props, api, consumptionFrom, consumptionTo, rechargeSubmittedFilters, rechargeAttempt, activationAttempt, bindingAttempt, reversalAttempt, admin, title, account, password, inviteCode, confirmPassword, mode, profile, restoringSession, currentTab, busy, alert, success, currentPassword, newPassword, newPasswordAgain, newAccount, inviteCodes, inviteCursor, referralCursor, inviteNote, freshInvite, referrals, adminReferrals, adminReferralCursor, adminReferralFilters, submittedReferralFilters, wallet, consumption, consumptionItems, consumptionCursor, consumptionType, operatorCodes, operatorCodeOffset, operatorCodeCursor, operatorCodeHasMore, operatorCodeEpoch, activationDuration, freshActivation, userSearch, userSearchSubmitted, users, userCursor, selectedUser, userActivations, userActivationOffset, userActivationCursor, userActivationHasMore, userActivationDuration, boundActivationCode, rechargeOpen, rechargeRows, rechargeCursor, rechargeFilters, rechargePoints, rechargeReason, rechargeResult, reverseId, reverseReason, keys, models, modelCatalogLoaded, publicModels, publicModelsLoading, publicModelsLoaded, publicModelsError, publicModelsEpoch, publicParameterNames, visibleParameterNames, publicText, freshKey, keyAlias, keyLimit, keyExpiry, selectedModels, selectedKey, keyUsage, keyUsageLoaded, keyUsageError, keyDetailEpoch, closeKey, generations, generationCursor, generationType, selectedGeneration, adminGenerations, adminGenerationCursor, adminGenerationFilters, upstreamSnapshot, upstreamCatalog, upstreamOfferings, upstreamChanges, modelCatalogWarnings, tabs, displayName, clearMessages, explain, run, clearSession, logout, checkAccount, checkPassword, authenticate, refreshProfile, changePassword, rename, chooseTab, loadPublicModels, loadTab, loadOperatorCodes, moreOperatorCodes, queryAdminReferrals, applyRechargeFilters, applyAdminGenerationFilters, loadUpstreamCatalog, saveUpstreamPriceDraft, setUpstreamOfferingEnabled, syncUpstream, nextInvites, nextConsumption, nextGenerations, viewGeneration, nextAdminGenerations, nextReferrals, nextAdminReferrals, makeInvite, makeActivation, nextUsers, nextRecharges, viewUser, moreUserActivations, bindUserActivation, recharge, reverse, makeKey, updateKey, viewKey, modelId, formatTime, formatPoints }
}

export type WorkspaceState = UnwrapNestedRefs<ReturnType<typeof useWorkspace>>
