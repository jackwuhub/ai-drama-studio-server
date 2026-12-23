import type { CapabilityDraft, CapabilitySuggestion, CapabilityTemplate, CapabilityValues, CapabilityCheck, CapabilitySaveStatus, CreateOperatorModelInput, CreateOperatorModelResult, ModelCapability, OperatorModelConfiguration, UpdateOperatorModelInput } from './model-templates'
import { randomUUID } from '../shared/uuid.ts'
import { businessFilterISO } from '../shared/business-time.ts'
import type { PaymentApi, PaymentOrder, PaymentOrderFilters, PaymentPackage, PaymentPackageInput, PaymentRefund } from './payment-types.ts'
import type {
  ActivationCode, AdminGeneration, AdminGenerationClose, AdminGenerationFilters, AdminMediaDetail, AdminOverview, AdminOverviewAiPressure, AdminOverviewHistory, AdminOverviewLive, AdminOverviewTask, AdminOverviewTaskFilter, AdminRecharge, AdminRedemption,
  AdminReferral, AdminReferralFilters, AdminUser, AdminUserDetail, AdminUserKeys, AsyncTextResult, BoundActivation, ConsumptionPage,
  CreatedInviteCode, CreatedKey, Domain, Generation, GenerationDetail, GenerationListOptions, GenerationPage, GenerationRefund, GenerationSubmission, InviteCode, KeyJob, KeyModels, KeySummary, LoginResult,
  MediaGenerationInput, Membership, Model, ModelReviewGap, ModelUsage, OperatorCode, Page, PendingModelSnapshot, TextGenerationInput,
  Profile, PublicModel, RechargeFilters, RechargeResult, Redemption, ReverseResult,
  DraftModelProbePlan, DraftModelProbeResult, ModelTestEvidence, ModelTestImport, PriceDraftInput, PriceDraftResult, Quote, QuoteInput, QuoteParameters, SkillCatalog, SkillCatalogDetail, SkillCatalogUpdate, SkillCatalogUpload, SkillManualUpdate, SkillRunPage,
  UpstreamCatalog, UpstreamCatalogChanges, UpstreamMarkup, UpstreamModelSnapshot, UpstreamModelStatistics, UpstreamOffering, UpstreamSyncResult,
  OverviewRange, UsageAlerts, UsageDashboard, UsageDetailFilter, UsageDetailItem, UsageWindow, UserOverview, UserRechargeResult, Wallet,
  OperatorConfiguredTestMode, OperatorModelTest, OperatorModelTestOptions, OperatorModelTestRequest, OperatorModelTestSkillOptions,
} from './types'
import { SKILL_RUN_PAGE_SIZE } from './types.ts'
import { canonicalPoints, formatPoints } from '../shared/points.ts'
export { formatPoints } from '../shared/points.ts'

/** Transport error with safe public details, shared by feature modules. */
export class ApiError extends Error {
  readonly status: number
  readonly code?: string
  readonly requestId?: string
  readonly jobId?: string
  constructor(message: string, status: number, code?: string, requestId?: string, jobId?: string) {
    super(message)
    this.status = status
    this.code = code
    this.requestId = requestId
    this.jobId = jobId
    this.name = 'ApiError'
  }
}

/** Browser mode keeps its short-lived access token in memory only. */
export class ApiClient implements PaymentApi {
  private token = ''
  private refreshToken = ''
  private expiresAt = 0
  private refreshing?: Promise<LoginResult>
  readonly domain: Domain
  private readonly fetcher: typeof fetch
  private readonly baseUrl: string
  private readonly storageKey: string
  private readonly storage?: Storage
  private readonly browserSession: boolean
  private browserSessionID = ''
  private browserSessionBlocked = false

  constructor(domain: Domain, fetcher: typeof fetch = fetch, baseUrl = '', storage?: Storage, persist = true, browserSession = false) {
    this.domain = domain
    this.fetcher = fetcher
    this.baseUrl = baseUrl.trim().replace(/\/+$/, '')
    this.storageKey = `drama-studio:session:${domain}:${this.baseUrl}`
    this.browserSession = browserSession
    if (browserSession) {
      try { window.sessionStorage.removeItem(this.storageKey) } catch { /* Remove credentials left by the old client. */ }
      return
    }
    try {
      this.storage = persist ? storage ?? (typeof window === 'undefined' ? undefined : window.sessionStorage) : undefined
      const saved = this.storage?.getItem(this.storageKey)
      if (!saved) return
      const session = JSON.parse(saved)
      if (typeof session?.token === 'string' && session.token && typeof session.refreshToken === 'string') {
        this.token = session.token
        this.refreshToken = session.refreshToken
        if (typeof session.expiresAt === 'number' && Number.isFinite(session.expiresAt)) this.expiresAt = session.expiresAt
      } else {
        this.clearToken()
      }
    } catch {
      this.clearToken()
    }
  }

  hasSession() { return !!this.token }

  setToken(token: string, refreshToken = '', expiresIn?: number) {
    if (!token) { this.clearToken(); return }
    this.token = token
    this.refreshToken = this.browserSession ? '' : refreshToken
    this.expiresAt = typeof expiresIn === 'number' && Number.isFinite(expiresIn) && expiresIn > 0 ? Date.now() + expiresIn * 1000 : 0
    try {
      this.storage?.setItem(this.storageKey, JSON.stringify({ token, refreshToken, expiresAt: this.expiresAt }))
    } catch { /* Keep the active session in memory if storage is unavailable. */ }
  }

  clearToken() {
    this.token = ''
    this.refreshToken = ''
    this.expiresAt = 0
    try { this.storage?.removeItem(this.storageKey) } catch { /* Storage may be unavailable. */ }
  }

  private needsRefresh() {
    return this.refreshing !== undefined || ((this.browserSession ? !this.browserSessionBlocked : !!this.refreshToken) &&
      (!this.token || (this.expiresAt > 0 && this.expiresAt <= Date.now() + 30_000)))
  }

  private browserPath(action: 'login' | 'refresh' | 'logout') { return `${this.domain === 'admin' ? '/admin' : ''}/auth/browser/${action}` }
  private get logoutMarkerKey() { return `drama-studio:browser-logout:${this.domain}:${this.baseUrl}` }
  private readLogoutMarker() {
    try { return window.localStorage.getItem(this.logoutMarkerKey) || '' } catch { return '' }
  }
  private writeLogoutMarker(value: string) {
    try {
      if (value) window.localStorage.setItem(this.logoutMarkerKey, value)
      else window.localStorage.removeItem(this.logoutMarkerKey)
    } catch { /* Logout still attempts server revocation if storage is disabled. */ }
  }

  private async withBrowserLock<T>(task: () => Promise<T>): Promise<T> {
    if (typeof navigator === 'undefined' || (this.baseUrl && new URL(this.baseUrl, window.location.href).origin !== window.location.origin)) {
      throw new ApiError('浏览器会话需要同源访问', 403)
    }
    if (!navigator.locks) {
      // Fallback for HTTP: serialize operations without Web Locks
      return task()
    }
    // The cookie is attached only once the lock is held, after the other tab's
    // Set-Cookie response. Never send the same rotating credential concurrently.
    return navigator.locks.request(`drama-studio:browser-session:${this.domain}`, task)
  }

  private acceptBrowserSession(result: LoginResult) {
    if (!result?.access_token || !result.browser_session || typeof result.expires_in !== 'number' || !Number.isFinite(result.expires_in) || result.expires_in <= 0) {
      throw new ApiError('服务器返回了无效的登录会话', 502)
    }
    this.browserSessionID = result.browser_session
    this.browserSessionBlocked = false
    this.setToken(result.access_token, '', result.expires_in)
    return result
  }

  private async send(path: string, method: string, body: unknown, authenticated: boolean, idempotencyKey?: string, accept = 'application/json', signal?: AbortSignal, browserRetry = true, cache?: RequestCache): Promise<Response> {
    if (signal?.aborted) throw signal.reason
    if (authenticated && path !== '/auth/logout' && path !== '/admin/auth/logout' && this.needsRefresh()) await this.refreshSession()
    if (signal?.aborted) throw signal.reason
    const token = this.token
    const browserSessionID = this.browserSessionID
    if (authenticated && !token) throw new ApiError('请先登录', 401)
    const headers: Record<string, string> = { Accept: accept }
    const cookieAction = this.browserSession && [this.browserPath('login'), this.browserPath('refresh'), this.browserPath('logout')].includes(path)
    const skillPreview = path.startsWith('/admin/skill-catalog/previews/')
    if (cookieAction) {
      headers['X-Drama-Browser-Session'] = '1'
      if (this.browserSessionID && path !== this.browserPath('login')) headers['X-Drama-Session-Id'] = this.browserSessionID
    }
    const multipart = body instanceof FormData
    if (body !== undefined && !multipart) headers['Content-Type'] = 'application/json'
    if (authenticated) headers.Authorization = `Bearer ${token}`
    if (method !== 'GET' && method !== 'HEAD') idempotencyKey = headers['Idempotency-Key'] = idempotencyKey || randomUUID()
    let response: Response
    try {
      const url = `${this.baseUrl}/api/v1${path}`
      const fetcher = this.fetcher
      response = await fetcher(url, { method, headers, ...(cookieAction || skillPreview ? { mode: 'same-origin', credentials: 'same-origin', redirect: 'error' } : {}), ...(signal ? { signal } : {}), ...(cache ? { cache } : {}), ...(body === undefined ? {} : { body: multipart ? body : JSON.stringify(body) }) })
    } catch (error) {
      if (signal?.aborted) throw error
      throw new ApiError('无法连接服务端', 0)
    }
    if (!response.ok) {
      const payload = await response.json().catch(() => null)
      const error = payload?.error
      const apiError = new ApiError(typeof error?.message === 'string' ? error.message : response.status === 401 ? '登录已失效，请重新登录' : `请求失败（HTTP ${response.status}）`, response.status,
        typeof error?.code === 'string' ? error.code : undefined,
        typeof error?.request_id === 'string' ? error.request_id : undefined,
        typeof payload?.job_id === 'string' ? payload.job_id : undefined)
      if (response.status === 401 && authenticated) {
        if (this.browserSession && response.headers.get('X-Drama-Session-Rejected') === '1') {
          if (browserRetry && !this.browserSessionBlocked && browserSessionID === this.browserSessionID) {
            if (!this.token || this.token === token) await this.refreshSession()
            // The server rejected before invoking the handler. Keep the same
            // idempotency key and never replay an application-level failure.
            return this.send(path, method, body, authenticated, idempotencyKey, accept, signal, false, cache)
          }
          if (this.token === token) this.clearToken()
        } else if (!this.browserSession && this.token === token) this.clearToken()
      }
      throw apiError
    }
    return response
  }

  async request<T>(path: string, method = 'GET', body?: unknown, authenticated = true, idempotencyKey?: string, signal?: AbortSignal, cache?: RequestCache): Promise<T> {
    const response = await this.send(path, method, body, authenticated, idempotencyKey, 'application/json', signal, true, cache)
    const payload = await response.json().catch(() => null)
    if (payload === null && response.status !== 204) throw new ApiError('服务器返回了无法解析的数据', response.status)
    return payload as T
  }
  login(account: string, password: string) {
    if (this.browserSession) return this.withBrowserLock(async () => {
      const result = this.acceptBrowserSession(await this.request<LoginResult>(this.browserPath('login'), 'POST', { account, password }, false))
      this.writeLogoutMarker('')
      return result
    })
    return this.request<LoginResult>(this.domain === 'admin' ? '/admin/auth/login' : '/auth/login', 'POST', { account, password }, false)
  }
  async refreshSession() {
    if (this.refreshing) return this.refreshing
    if (this.browserSessionBlocked || (!this.browserSession && (!this.token || !this.refreshToken))) throw new ApiError('请先登录', 401)
    const pending = this.browserSession ? this.withBrowserLock(async () => {
      const marker = this.readLogoutMarker()
      if (marker && (!this.browserSessionID || marker === this.browserSessionID)) {
        const previous = this.browserSessionID
        let newerLogin = false
        // The tab that requested logout may have lost connectivity. Revoke
        // when possible, but never restore or accidentally revoke a newer login.
        this.browserSessionID = marker === 'pending' ? '' : marker
        try {
          await this.request(this.browserPath('logout'), 'POST', undefined, false)
          if (this.readLogoutMarker() === marker) this.writeLogoutMarker('')
        } catch (error) {
          if (error instanceof ApiError && error.code === 'BROWSER_SESSION_CHANGED') {
            if (this.readLogoutMarker() === marker) this.writeLogoutMarker('')
            newerLogin = !previous
          }
          // Other failures leave the marker so a later tab can retry revocation.
        }
        if (!newerLogin) {
          this.browserSessionBlocked = true
          this.clearToken()
          throw new ApiError('请先登录', 401)
        }
        this.browserSessionID = ''
      }
      try {
        return this.acceptBrowserSession(await this.request<LoginResult>(this.browserPath('refresh'), 'POST', undefined, false))
      } catch (error) {
        if (error instanceof ApiError && (error.status === 401 || error.code === 'BROWSER_SESSION_CHANGED')) {
          this.browserSessionBlocked = true
          this.clearToken()
          if (error.code === 'BROWSER_SESSION_CHANGED') throw new ApiError(error.message, 401, error.code)
        }
        if (error instanceof ApiError && (error.status === 0 || error.status >= 500 || error.status === 200)) {
          // If the server committed rotation but Set-Cookie was lost, blindly
          // trying again would submit a spent token and trigger replay revocation.
          // Remember only a non-secret logout marker; never persist a credential.
          this.browserSessionBlocked = true
          this.writeLogoutMarker(this.browserSessionID || 'pending')
          this.clearToken()
          throw new ApiError('无法确认登录会话是否已更新，请重新登录', 401)
        }
        throw error
      }
    }) : this.rotateSession()
    this.refreshing = pending
    try { return await pending } finally { if (this.refreshing === pending) this.refreshing = undefined }
  }
  async maintainBrowserSession() {
    if (this.browserSession && this.token && this.needsRefresh()) await this.refreshSession()
  }
  private async rotateSession() {
    const access = this.token, refresh = this.refreshToken
    try {
      const result = await this.request<LoginResult>(this.domain === 'admin' ? '/admin/auth/refresh' : '/auth/refresh', 'POST', { refresh_token: refresh }, false)
      if (!result.access_token || !result.refresh_token || result.refresh_token === refresh || this.token !== access || this.refreshToken !== refresh) throw new ApiError('会话续签响应不完整，请重新登录', 502)
      this.setToken(result.access_token, result.refresh_token, result.expires_in)
      return result
    } catch (error) { if (this.token === access && this.refreshToken === refresh) this.clearToken(); throw error }
  }
  async logout() {
    if (this.browserSession) {
      this.browserSessionBlocked = true
      this.clearToken()
      const marker = this.browserSessionID || 'pending'
      this.writeLogoutMarker(marker)
      try {
        await this.withBrowserLock(async () => {
          this.browserSessionBlocked = true
          this.clearToken()
          await this.request(this.browserPath('logout'), 'POST', undefined, false)
          if (this.readLogoutMarker() === marker) this.writeLogoutMarker('')
        })
        return true
      } catch { return false }
    }
    if (!this.token || !this.refreshToken) { this.clearToken(); return false }
    try {
      if (this.needsRefresh()) await this.refreshSession()
      await this.request(this.domain === 'admin' ? '/admin/auth/logout' : '/auth/logout', 'POST', { refresh_token: this.refreshToken })
      return true
    }
    catch { return false }
    finally { this.clearToken() }
  }
  register(account: string, password: string, inviteCode: string) { return this.request('/auth/register', 'POST', { account, password, ...(inviteCode ? { invite_code: inviteCode } : {}) }, false) }
  me() { return this.request<Profile>(this.domain === 'admin' ? '/admin/me' : '/me') }
  changePassword(currentPassword: string, newPassword: string) { return this.request(this.domain === 'admin' ? '/admin/me/change-password' : '/auth/change-password', 'POST', { current_password: currentPassword, new_password: newPassword }) }
  rename(account: string) { return this.request<Profile>('/admin/me', 'PATCH', { account }) }
  wallet() { return this.request<Wallet>('/wallet') }
  rechargeHistory(cursor = '', signal?: AbortSignal) {
    const query = new URLSearchParams({ limit: '20' })
    if (cursor) query.set('cursor', cursor)
    return this.request<Page<import('./payment-types.ts').RechargeHistoryItem>>(`/wallet/recharges?${query}`, 'GET', undefined, true, undefined, signal, 'no-store')
  }
  consumption(cursor = '', type = '', from = '', to = '', keyId = '', offeringId = '') {
    const q = new URLSearchParams({ limit: '20' })
    if (cursor) q.set('cursor', cursor)
    if (type) q.set('type', type)
    if (from) q.set('from', businessFilterISO(from))
    if (to) q.set('to', businessFilterISO(to))
    if (keyId) q.set('api_key_id', keyId)
    if (offeringId) q.set('offering_id', offeringId)
    return this.request<ConsumptionPage>(`/wallet/consumption?${q}`, 'GET', undefined, true, undefined, undefined, 'no-store')
  }
  createInviteCode(note: string) { return this.request<CreatedInviteCode>('/invite-codes', 'POST', { note }) }
  inviteCodes(cursor = '') { return this.request<Page<InviteCode>>(`/invite-codes?limit=20${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}`) }
  referrals(cursor = '') { return this.request<Page<{ user_id: string; account: string; bound_at: string }>>(`/referrals?limit=20${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}`) }
  adminReferrals(filters: AdminReferralFilters = {}, cursor = '', signal?: AbortSignal) {
    const q = new URLSearchParams({ limit: '20' })
    if (filters.upstream_username) q.set('upstream_username', filters.upstream_username)
    if (filters.from) q.set('from', businessFilterISO(filters.from))
    if (filters.to) q.set('to', businessFilterISO(filters.to))
    if (cursor) q.set('cursor', cursor)
    return this.request<Page<AdminReferral>>(`/admin/referrals?${q}`, 'GET', undefined, true, undefined, signal)
  }
  membership() { return this.request<Membership>('/me/activation') }
  redemptions(cursor = '') { return this.request<Page<Redemption>>(`/me/activation-codes?limit=20${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}`) }
  redeem(code: string) { return this.request('/activation-codes/redeem', 'POST', { code }) }
  createActivationCode(duration: string, key: string) { return this.request<ActivationCode>('/admin/activation-codes', 'POST', { duration }, true, key) }
  operatorCodes(cursor = '') { return this.request<Page<OperatorCode>>(`/admin/activation-codes?limit=20&cursor=${encodeURIComponent(cursor)}`) }
  async exportOperatorCodes(signal?: AbortSignal) {
    const mime = 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'
    const response = await this.send('/admin/activation-codes/export', 'GET', undefined, true, undefined, mime, signal)
    if (response.headers.get('Content-Type')?.split(';')[0] !== mime) throw new ApiError('服务器未返回 Excel 文件', response.status)
    return response.blob()
  }
  bindActivation(userId: string, duration: string, key: string) { return this.request<BoundActivation>(`/admin/users/${encodeURIComponent(userId)}/activation-codes`, 'POST', { duration }, true, key) }
  adminUsers(search = '', cursor = '') { const encodedSearch = encodeURIComponent(search); const q = `limit=20${search ? `&search=${encodedSearch}` : ''}${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}`; return this.request<Page<AdminUser>>(`/admin/users?${q}`) }
  adminUser(id: string, signal?: AbortSignal) {
    return this.request<AdminUserDetail>(`/admin/users/${encodeURIComponent(id)}`, 'GET', undefined, true, undefined, signal, 'no-store')
  }
  async adminUserKeys(id: string, signal?: AbortSignal) {
    if (this.domain !== 'admin') throw new ApiError('资源不存在', 404)
    return this.request<AdminUserKeys>(`/admin/users/${encodeURIComponent(id)}/api-keys`, 'GET', undefined, true, undefined, signal, 'no-store')
  }
  async adminUserKeySecret(userId: string, keyId: string, signal?: AbortSignal) {
    if (this.domain !== 'admin') throw new ApiError('资源不存在', 404)
    return this.request<{ secret: string }>(`/admin/users/${encodeURIComponent(userId)}/api-keys/${encodeURIComponent(keyId)}/secret`, 'GET', undefined, true, undefined, signal, 'no-store')
  }
  adminOperatorCodes(cursor = '') { return this.request<Page<OperatorCode>>(`/admin/activation-codes?limit=20&cursor=${encodeURIComponent(cursor)}`) }
  adminUserActivations(id: string, cursor = '') { return this.request<Page<AdminRedemption>>(`/admin/users/${encodeURIComponent(id)}/activation-codes?limit=20${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}`) }
  rechargeUser(id: string, username: string, points: string, reason: string, key: string) { return this.request<UserRechargeResult>(`/admin/users/${encodeURIComponent(id)}/recharge`, 'POST', { username, points, reason }, true, key) }
  adminRecharges({ order_no: _orderNo, status: _status, ...filters }: RechargeFilters = {}, cursor = '') { const q = new URLSearchParams({ limit: '20' }); for(const [k,v] of Object.entries(filters)) if(v) q.set(k, (k === 'from' || k === 'to') ? businessFilterISO(v) : v); if(cursor) q.set('cursor',cursor); return this.request<Page<AdminRecharge>>(`/admin/recharges?${q}`) }
  reverseRecharge(id: string, reason: string, key: string) { return this.request<ReverseResult>(`/admin/recharges/${encodeURIComponent(id)}/reverse`, 'POST', { reason }, true, key) }
  paymentStatus() { return this.request<{ enabled: boolean }>('/payments/status', 'GET', undefined, false, undefined, undefined, 'no-store') }
  rechargePackages() { return this.request<Page<PaymentPackage>>('/me/recharge-packages', 'GET', undefined, true, undefined, undefined, 'no-store') }
  createPaymentOrder(packageId: string, key: string, signal?: AbortSignal) { return this.request<PaymentOrder>('/me/payment-orders', 'POST', { packageId }, true, key, signal) }
  paymentOrders(cursor = '') { return this.request<Page<PaymentOrder>>(`/me/payment-orders?${this.paymentQuery(cursor)}`, 'GET', undefined, true, undefined, undefined, 'no-store') }
  paymentOrder(id: string, signal?: AbortSignal) { return this.request<PaymentOrder>(`/me/payment-orders/${encodeURIComponent(id)}`, 'GET', undefined, true, undefined, signal, 'no-store') }
  adminPaymentPackages(cursor = '') { return this.request<Page<PaymentPackage>>(`/admin/payment-packages?${this.paymentQuery(cursor)}`, 'GET', undefined, true, undefined, undefined, 'no-store') }
  createPaymentPackage(input: PaymentPackageInput) { return this.request<PaymentPackage>('/admin/payment-packages', 'POST', input) }
  updatePaymentPackage(id: string, input: PaymentPackageInput) { return this.request<PaymentPackage>(`/admin/payment-packages/${encodeURIComponent(id)}`, 'PATCH', input) }
  deletePaymentPackage(id: string) { return this.request<void>(`/admin/payment-packages/${encodeURIComponent(id)}`, 'DELETE') }
  adminPaymentOrders(filters: PaymentOrderFilters = {}, cursor = '') {
    return this.request<Page<PaymentOrder>>(`/admin/payment-orders?${this.paymentQuery(cursor, filters)}`, 'GET', undefined, true, undefined, undefined, 'no-store')
  }
  adminPaymentOrder(id: string) { return this.request<PaymentOrder>(`/admin/payment-orders/${encodeURIComponent(id)}`, 'GET', undefined, true, undefined, undefined, 'no-store') }
  refreshPaymentOrder(id: string) { return this.request<PaymentOrder>(`/admin/payment-orders/${encodeURIComponent(id)}/refresh`, 'POST') }
  refundPaymentOrder(id: string, amountFen: number, key: string) { return this.request<PaymentRefund>(`/admin/payment-orders/${encodeURIComponent(id)}/refunds`, 'POST', { amountFen }, true, key) }
  private paymentQuery(cursor: string, filters: PaymentOrderFilters = {}) {
    const query = new URLSearchParams({ limit: '20' })
    for (const [key, value] of Object.entries(filters)) {
      if (value) query.set(key, key === 'from' || key === 'to' ? businessFilterISO(value) : value)
    }
    if (cursor) query.set('cursor', cursor)
    return query
  }
  skillCatalog() { return this.request<SkillCatalog>('/admin/skill-catalog') }
  skillLibrary(signal?: AbortSignal) {
    return this.request<{ items: { path: string; title: string; format: string }[] }>('/admin/skill-library', 'GET', undefined, true, undefined, signal, 'no-store')
  }
  skillLibraryDocument(path: string, signal?: AbortSignal) {
    const query = new URLSearchParams({ path })
    return this.request<{ path: string; title: string; format: string; body: string; source: string; revision: number }>(`/admin/skill-library?${query}`, 'GET', undefined, true, undefined, signal, 'no-store')
  }
  skillSceneOptions(scope: { stage: string; phase?: string; asset_kind?: string; source_mode?: string }, signal?: AbortSignal) {
    const query = new URLSearchParams()
    for (const [key, value] of Object.entries(scope)) if (value) query.set(key, value)
    return this.request<{ items: { id: string; kind: string; label: string; preview_url?: string }[] }>(`/admin/skill-options?${query}`, 'GET', undefined, true, undefined, signal, 'no-store')
  }
  skillRehearsal(input: { stage: string; phase?: string; asset_kind?: string; source_mode?: string; episode?: number; option_ids?: string[]; story_text?: string }, signal?: AbortSignal) {
    return this.request<{ manuals: { path: string; source: string; revision: number; part?: string }[]; assembled_bytes: number }>('/admin/skill-rehearsal', 'POST', input, true, undefined, signal)
  }
  private skillCatalogItemPath(id: string) {
    if (!id || id === '.' || id === '..' || /[^a-z0-9._-]/i.test(id)) throw new ApiError('Skill 编号无效', 0)
    return `/admin/skill-catalog/${id}`
  }
  async skillCatalogDetail(id: string, signal?: AbortSignal) {
    return this.request<SkillCatalogDetail>(this.skillCatalogItemPath(id), 'GET', undefined, true, undefined, signal)
  }
  async updateSkillManual(id: string, input: SkillManualUpdate, signal?: AbortSignal) {
    await this.request<void>(`${this.skillCatalogItemPath(id)}/manual`, 'PUT', input, true, undefined, signal)
  }
  createSkillCatalogItem(input: SkillCatalogUpload) { return this.request<{ id: string }>('/admin/skill-catalog', 'POST', input) }
  async updateSkillCatalogItem(id: string, input: SkillCatalogUpdate) { await this.request<void>(this.skillCatalogItemPath(id), 'PATCH', input) }
  async deleteSkillCatalogItem(id: string) { await this.request<void>(this.skillCatalogItemPath(id), 'DELETE') }
  async skillCatalogPreview(url: string, signal?: AbortSignal) {
    const prefix = '/api/v1/admin/skill-catalog/previews/'
    const id = url.slice(prefix.length)
    if (!url.startsWith(prefix) || !id || /[^a-z0-9._-]/i.test(id) || id === '.' || id === '..') {
      throw new ApiError('图片预览地址无效', 0)
    }
    const allowed = ['image/png', 'image/jpeg', 'image/webp', 'image/gif']
    const response = await this.send(url.slice('/api/v1'.length), 'GET', undefined, true, undefined, allowed.join(', '), signal)
    const mime = response.headers.get('Content-Type')?.split(';', 1)[0].trim().toLowerCase()
    if (!mime || !allowed.includes(mime)) throw new ApiError('服务器未返回有效的图片预览', response.status)
    const image = await response.blob()
    if (!image.size) throw new ApiError('服务器未返回有效的图片预览', response.status)
    return image
  }
  skillRuns(offset = 0, stage = '') {
    const query = new URLSearchParams({ limit: String(SKILL_RUN_PAGE_SIZE), offset: String(offset) })
    if (stage) query.set('stage', stage)
    return this.request<SkillRunPage>(`/admin/skill-runs?${query}`)
  }
  keys() { return this.request<Page<KeySummary>>('/api-keys') }
  keySecret(id: string, signal?: AbortSignal) {
    return this.request<{ secret: string }>(`/api-keys/${encodeURIComponent(id)}/secret`, 'GET', undefined, true, undefined, signal, 'no-store')
  }
  keyModels(id: string, signal?: AbortSignal) {
    return this.request<KeyModels>(`/api-keys/${encodeURIComponent(id)}/models`, 'GET', undefined, true, undefined, signal, 'no-store')
  }
  async updateKeyModels(id: string, allowedOfferingIds?: readonly string[], signal?: AbortSignal, pointsLimit?: string): Promise<void> {
    await this.request<null>(`/api-keys/${encodeURIComponent(id)}/models`, 'PATCH', {
      ...(allowedOfferingIds === undefined ? {} : { allowed_offering_ids: allowedOfferingIds }), ...(pointsLimit === undefined ? {} : { points_limit: pointsLimit }),
    }, true, undefined, signal)
  }
  models() { return this.request<Page<Model>>('/models') }
  publicModels() { return this.request<Page<PublicModel>>(this.domain === 'admin' ? '/admin/models' : '/models', 'GET', undefined, true, undefined, undefined, 'no-store') }
  publicModel(id: string, signal?: AbortSignal) {
    return this.request<PublicModel>(`/models/${encodeURIComponent(id)}`, 'GET', undefined, true, undefined, signal, 'no-store')
  }
  quoteParameters(id: string) { return this.request<QuoteParameters>(`/models/${encodeURIComponent(id)}/quote-parameters`) }
  createQuote(input: QuoteInput) { return this.request<Quote>('/quotes', 'POST', input) }
  createKey(alias: string, allowedOfferingIds: string[] = [], pointsLimit: string | null = null, expiresAt: string | null = null) {
    return this.request<CreatedKey>('/api-keys', 'POST', {
      alias, allowed_offering_ids: allowedOfferingIds, ...(pointsLimit ? { points_limit: pointsLimit } : {}),
      expiration_mode: expiresAt ? 'at' : 'permanent', ...(expiresAt ? { expires_at: expiresAt } : {}),
    })
  }
  keyStatus(id: string, action: 'pause' | 'resume') { return this.request(`/api-keys/${encodeURIComponent(id)}/${action}`, 'POST') }
  deleteKey(id: string) { return this.request(`/api-keys/${encodeURIComponent(id)}`, 'DELETE') }
  keyUsage(id: string) { return this.request<Page<ModelUsage>>(`/api-keys/${encodeURIComponent(id)}/usage`) }
  keyJobs(id: string,cursor='') { return this.request<Page<KeyJob>>(`/api-keys/${encodeURIComponent(id)}/jobs?limit=20${cursor?`&cursor=${encodeURIComponent(cursor)}`:''}`) }
  userOverview(days: OverviewRange, timezone: string, signal?: AbortSignal) {
    const q = new URLSearchParams({ days: String(days), timezone })
    return this.request<UserOverview>(`/me/overview?${q}`, 'GET', undefined, true, undefined, signal)
  }
  usageDashboard(window: UsageWindow, keyID = '', signal?: AbortSignal) {
    const q = new URLSearchParams({ window })
    if (keyID) q.set('key_id', keyID)
    return this.request<UsageDashboard>(`/me/usage-dashboard?${q}`, 'GET', undefined, true, undefined, signal)
  }
  usageDetails(filter: UsageDetailFilter, cursor = '', signal?: AbortSignal) {
    const q = new URLSearchParams({ kind: filter.kind, start: filter.start, end: filter.end })
    if (filter.model_filter) q.set('model_filter', filter.model_filter)
    if (filter.model_id) q.set('model_id', filter.model_id)
    if (filter.key_id) q.set('key_id', filter.key_id)
    if (cursor) q.set('cursor', cursor)
    return this.request<Page<UsageDetailItem>>(`/me/usage-dashboard/details?${q}`, 'GET', undefined, true, undefined, signal)
  }
  usageAlerts(signal?: AbortSignal) {
    return this.request<UsageAlerts>('/me/usage-dashboard/alerts', 'GET', undefined, true, undefined, signal)
  }
  generations(type: Generation['type'] | 'media' | 'media_or_async_text' | '' = '', cursor = '', status = '', downloadable = false, limit = 20, signal?: AbortSignal, { includeSummary, apiKeyId }: GenerationListOptions = {}) {
    const q = new URLSearchParams({ limit: String(limit) })
    if (type) q.set('type', type)
    if (status) q.set('status', status)
    if (downloadable) q.set('download_available', 'true')
    if (includeSummary || apiKeyId !== undefined) q.set('include_summary', 'true')
    if (apiKeyId) q.set('api_key_id', apiKeyId)
    if (cursor) q.set('cursor', cursor)
    return this.request<GenerationPage<Generation>>(`/generations?${q}`, 'GET', undefined, true, undefined, signal)
  }
  generation(id: string, signal?: AbortSignal) { return this.request<GenerationDetail>(`/generations/${encodeURIComponent(id)}`, 'GET', undefined, true, undefined, signal) }
  asyncGenerationText(id: string, signal?: AbortSignal) { return this.request<AsyncTextResult>(`/text/batches/tasks/${encodeURIComponent(id)}/result`, 'GET', undefined, true, undefined, signal, 'no-store') }
  submitMediaGeneration(input: MediaGenerationInput, key: string) {
    return this.request<GenerationSubmission>('/generations', 'POST', input, true, key)
  }
  async streamTextGeneration(input: TextGenerationInput, key: string, signal?: AbortSignal) {
    const response = await this.send('/generations', 'POST', input, true, key, 'text/event-stream', signal)
    if (!response.body || response.headers.get('Content-Type')?.split(';', 1)[0] !== 'text/event-stream') {
      throw new ApiError('服务器返回了无效的生成流', response.status)
    }
    return response.body
  }
  startOperatorModelTest(request: OperatorModelTestRequest, files: Readonly<Record<string, readonly File[]>>, key: string, signal?: AbortSignal) {
    const { model_id, mode, template_version, template, parameters, stream, skill, candidate_channel } = request
    const form = new FormData()
    form.append('request', JSON.stringify({ model_id, mode, template_version, template, parameters, stream, skill, candidate_channel }))
    for (const [name, selected] of Object.entries(files)) {
      for (const file of selected) form.append(name, file)
    }
    return this.request<OperatorModelTest>('/admin/model-tests', 'POST', form, true, key, signal)
  }
  operatorModelTestAttempt(key: string, signal?: AbortSignal) {
    return this.request<OperatorModelTest>(`/admin/model-tests?${new URLSearchParams({ attempt_key: key })}`, 'GET', undefined, true, undefined, signal)
  }
  operatorModelTest(id: string, signal?: AbortSignal) {
    return this.request<OperatorModelTest>(`/admin/model-tests/${encodeURIComponent(id)}`, 'GET', undefined, true, undefined, signal)
  }
  operatorModelTestOptions(model: string, signal?: AbortSignal) {
    const query = new URLSearchParams({ model_id: model })
    return this.request<OperatorModelTestOptions>(`/admin/model-tests/options?${query}`, 'GET', undefined, true, undefined, signal, 'no-store')
  }
  operatorModelTestSkillOptions(mode: OperatorConfiguredTestMode, stage?: string, signal?: AbortSignal) {
    const query = new URLSearchParams({ mode })
    if (stage) query.set('stage', stage)
    return this.request<OperatorModelTestSkillOptions>(`/admin/model-tests/skill-options?${query}`, 'GET', undefined, true, undefined, signal, 'no-store')
  }
  async operatorModelTestMedia(id: string, type: 'image' | 'video', signal?: AbortSignal) {
    const allowed = type === 'image' ? ['image/png', 'image/jpeg', 'image/webp', 'image/gif'] : ['video/mp4']
    const response = await this.send(`/admin/model-tests/${encodeURIComponent(id)}/content`, 'GET', undefined, true, undefined, allowed.join(', '), signal)
    const blob = await response.blob()
    if (!allowed.includes(blob.type) || !blob.size) throw new ApiError('服务器返回了无效的测试结果文件', response.status)
    return blob
  }

  refreshGeneration(id: string, signal?: AbortSignal) { return this.request<void>(`/generations/${encodeURIComponent(id)}/refresh`, 'POST', undefined, true, undefined, signal) }
  async generationImage(id: string, signal?: AbortSignal) {
    const allowed = ['image/png', 'image/jpeg', 'image/webp', 'image/gif']
    const response = await this.send(`/generations/${encodeURIComponent(id)}/content`, 'GET', undefined, true, undefined, allowed.join(', '), signal)
    const image = await response.blob()
    if (!allowed.includes(image.type) || !image.size) throw new ApiError('服务器返回了无法下载的图片', response.status)
    return image
  }
  async generationVideo(id: string, signal?: AbortSignal) {
    const response = await this.send(`/generations/${encodeURIComponent(id)}/content`, 'GET', undefined, true, undefined, 'video/mp4', signal)
    const video = await response.blob()
    if (video.type !== 'video/mp4' || !video.size) throw new ApiError('服务器返回了无法下载的视频', response.status)
    return video
  }
  adminOverview(days = 7, signal?: AbortSignal) {
    return this.request<AdminOverview>(`/admin/overview?${new URLSearchParams({ days: String(days) })}`, 'GET', undefined, true, undefined, signal)
  }
  adminOverviewLive(signal?: AbortSignal) {
    return this.request<AdminOverviewLive>('/admin/overview/live', 'GET', undefined, true, undefined, signal)
  }
  adminOverviewHistory(days = 7, signal?: AbortSignal) {
    return this.request<AdminOverviewHistory>(`/admin/overview/history?${new URLSearchParams({ days: String(days) })}`, 'GET', undefined, true, undefined, signal)
  }
  adminOverviewAiPressure(signal?: AbortSignal) {
    return this.request<AdminOverviewAiPressure>('/admin/overview/ai-pressure', 'GET', undefined, true, undefined, signal)
  }
  adminOverviewRecentTasks(status: AdminOverviewTaskFilter = 'all', signal?: AbortSignal) {
    return this.request<{ items: AdminOverviewTask[] }>(`/admin/overview/recent-tasks?${new URLSearchParams({ status })}`, 'GET', undefined, true, undefined, signal)
  }
  triggerAdminWorker() { return this.request<{ status: 'accepted'; action: 'run'; worker: NonNullable<AdminOverview['runtime']>['worker'] }>('/admin/overview/worker/run', 'POST', {}) }
  restartAdminWorker() { return this.request<{ status: 'accepted'; action: 'restart'; worker: NonNullable<AdminOverview['runtime']>['worker'] }>('/admin/overview/worker/restart', 'POST', {}) }
  adminGenerations(filters: AdminGenerationFilters = {}, cursor = '') {
    const q = new URLSearchParams({ limit: '20' })
    for (const [key, value] of Object.entries(filters)) {
      if (!value) continue
      // Preserve drill-down timestamps verbatim, including any precision beyond milliseconds.
      const text = String(value)
      q.set(key, (key === 'from' || key === 'to') && !/(?:Z|[+-]\d\d:\d\d)$/.test(text) ? businessFilterISO(text) : text)
    }
    if (cursor) q.set('cursor', cursor)
    return this.request<GenerationPage<AdminGeneration>>(`/admin/generations?${q}`, 'GET', undefined, true, undefined, undefined, 'no-store')
  }
  async adminMediaDetail(id: string, signal?: AbortSignal) {
    if (this.domain !== 'admin') throw new ApiError('资源不存在', 404)
    return this.request<AdminMediaDetail>(`/admin/generations/${encodeURIComponent(id)}`, 'GET', undefined, true, undefined, signal, 'no-store')
  }
  async manuallySettleGeneration(id: string, input: { request_id: string; consume_usd: string; refund_usd: string; reason: string }) {
    if (this.domain !== 'admin') throw new ApiError('资源不存在', 404)
    return this.request<{ status: 'succeeded' | 'settlement_pending' }>(`/admin/generations/${encodeURIComponent(id)}/manual-settlement`, 'POST', input)
  }
  refundGeneration(id: string, reason: string) {
    return this.request<GenerationRefund>(`/admin/generations/${encodeURIComponent(id)}/refund`, 'POST', { reason })
  }
  async closeGeneration(id: string, reason: string) {
    if (this.domain !== 'admin') throw new ApiError('资源不存在', 404)
    return this.request<AdminGenerationClose>(`/admin/generations/${encodeURIComponent(id)}/close`, 'POST', { reason })
  }
  modelReviewGaps() { return this.request<Page<ModelReviewGap>>('/admin/model-reviews/gaps?limit=20') }
  pendingModelSnapshots() { return this.request<Page<PendingModelSnapshot>>('/admin/model-reviews/pending-snapshots?limit=20') }
  upstreamModels() { return this.request<Page<UpstreamModelSnapshot> & { configured_exits?: string[]; has_primary?: boolean; imports_disabled?: boolean }>('/admin/upstream/models') }
  upstreamChannels() { return this.request<Page<import('./types').UpstreamChannel>>('/admin/upstream/channels') }
  addChannelModel(input: PriceDraftInput, channel: string) {
    const query = channel === 'aicost' ? '' : `?${new URLSearchParams({ exit: channel })}`
    return this.request<PriceDraftResult>(`/admin/upstream/models/offerings${query}`, 'POST', input)
  }
  addOperatorDeclaredModel(input: import('./types').ManualAICostModelInput, channel: string) {
    const query = channel === 'aicost' ? '' : `?${new URLSearchParams({ exit: channel })}`
    return this.request<PriceDraftResult>(`/admin/upstream/models/offerings/operator-declared${query}`, 'POST', input)
  }
  modelConfiguration(model: string) {
    return this.request<OperatorModelConfiguration>('/admin/model-configurations/' + encodeURIComponent(model))
  }
  saveModelConfiguration(model: string, input: UpdateOperatorModelInput) {
    return this.request<OperatorModelConfiguration>('/admin/model-configurations/' + encodeURIComponent(model), 'PUT', input)
  }
  createModelConfiguration(input: CreateOperatorModelInput, channel: string) {
    const query = channel === 'aicost' ? '' : `?${new URLSearchParams({ exit: channel })}`
    return this.request<CreateOperatorModelResult>(`/admin/upstream/models/configurations${query}`, 'POST', input)
  }
  upstreamModelCatalog(id: string) { return this.request<UpstreamCatalog>(`/admin/upstream/models/snapshots/${encodeURIComponent(id)}`) }
  upstreamMarkup() { return this.request<UpstreamMarkup>('/admin/upstream/models/markup') }
  saveUpstreamMarkup(markupPercent: string) {
    return this.request<UpstreamMarkup>('/admin/upstream/models/markup', 'PUT', { markup_percent: markupPercent })
  }
  upstreamModelChanges() { return this.request<UpstreamCatalogChanges>('/admin/upstream/models/changes') }
  acknowledgeModelChange(id: string) { return this.request<void>(`/admin/upstream/models/changes/${encodeURIComponent(id)}/acknowledge`, 'POST') }
  async upstreamModelStatistics(): Promise<UpstreamModelStatistics> {
    const fetcher = this.fetcher
    const response = await fetcher('https://www.aicost.me/api/public/model-stats/hourly', {
      credentials: 'omit', referrerPolicy: 'no-referrer', signal: AbortSignal.timeout(8000),
    })
    if (!response.ok) throw new Error(`HTTP ${response.status}`)
    const { success, data } = await response.json()
    if (success !== true || !Array.isArray(data?.models) || !Number.isFinite(data.window_minutes) || data.window_minutes <= 0) {
      throw new Error('统计接口返回的数据格式无效')
    }
    return data
  }
  upstreamModelVisibility(exit?: string) {
    const query = exit ? `?${new URLSearchParams({ exit })}` : ''
    return this.request<{ model_ids: string[] }>(`/admin/upstream/models/visibility${query}`)
  }
  capabilityPresets() { return this.request<{ schema_version: number; items: ModelCapability[] }>('/admin/model-capability-templates/presets') }
  capabilityDraft(model: string) { return this.request<CapabilityDraft>('/admin/model-capability-templates/' + encodeURIComponent(model)) }
  capabilitySuggestion(model: string, snapshotId: string) {
    return this.request<CapabilitySuggestion>(`/admin/model-capability-templates/${encodeURIComponent(model)}/suggestion?${new URLSearchParams({ snapshot_id: snapshotId })}`)
  }
  saveCapabilityDraft(model: string, expectedVersion: number, template: CapabilityTemplate, expectedStatus?: CapabilitySaveStatus, publicDescription?: string) {
    return this.request<CapabilityDraft>('/admin/model-capability-templates/' + encodeURIComponent(model), 'PUT', { expected_version: expectedVersion, expected_status: expectedStatus, template, public_description: publicDescription })
  }
  validateCapabilityDraft(model: string, template: CapabilityTemplate, values: CapabilityValues) {
    return this.request<CapabilityCheck>('/admin/model-capability-templates/' + encodeURIComponent(model) + '/validate', 'POST', { template, values })
  }
  upstreamOfferings() { return this.request<{ items: UpstreamOffering[] }>('/admin/upstream/models/offerings') }
  saveUpstreamPublicDescription(id: string, description: string) {
    return this.request<{ public_description: string }>(`/admin/upstream/models/offerings/${encodeURIComponent(id)}/public-description`, 'PUT', { public_description: description })
  }
  removeUpstreamDraft(id: string) { return this.request<void>(`/admin/upstream/models/offerings/${encodeURIComponent(id)}`, 'DELETE') }
  saveUpstreamPriceDraft(id: string, input: PriceDraftInput) {
    return this.request<PriceDraftResult>(`/admin/upstream/models/price-drafts/${encodeURIComponent(id)}`, 'PUT', input)
  }
  setUpstreamOfferingEnabled(id: string, enabled: boolean) {
    return this.request<unknown>(`/admin/upstream/models/offerings/${encodeURIComponent(id)}`, 'PATCH', { enabled })
  }
  modelPreflight(id: string) { return this.request<ModelReviewGap>(`/admin/model-reviews/offerings/${encodeURIComponent(id)}/preflight`) }
  draftModelProbePlan(id: string) {
    return this.request<DraftModelProbePlan>(`/admin/model-reviews/offerings/${encodeURIComponent(id)}/draft-probe`)
  }
  draftModelProbeReceipt(id: string, key: string) {
    return this.request<DraftModelProbeResult>(`/admin/model-reviews/offerings/${encodeURIComponent(id)}/draft-probe?${new URLSearchParams({ attempt_key: key })}`)
  }
  runDraftModelProbe(id: string, priceVersionId: string, idempotencyKey: string) {
    return this.request<DraftModelProbeResult>(`/admin/model-reviews/offerings/${encodeURIComponent(id)}/draft-probe`, 'POST', { price_version_id: priceVersionId, confirm: true }, true, idempotencyKey)
  }
  importModelTest(id: string, input: ModelTestImport) {
    return this.request<ModelTestEvidence>(`/admin/model-reviews/offerings/${encodeURIComponent(id)}/tests`, 'POST', input)
  }
  syncUpstreamModels(exit?: string) { return this.request<UpstreamSyncResult>(`/admin/upstream/models/sync${exit ? `?${new URLSearchParams({ exit })}` : ''}`, 'POST') }
}


export const ACCOUNT_REQUIREMENTS = '6–16 位英文字母、数字或下划线'
export function validAccount(value: string) { return value.length >= 6 && validExistingAccount(value) }
// Sign-in also accepts existing 4–5 character accounts.
export function validExistingAccount(value: string) { return value.length >= 4 && value.length <= 16 && !/[^a-zA-Z0-9_]/.test(value) }
export function validPassword(value: string) {
  const length = [...value].length
  return length >= 6 && length <= 16 && !/[\p{Cc}\p{Cs}]/u.test(value)
}
/** Difference for display only; avoid floating-point rounding of fixed-precision API values. */
export function refundablePoints(charged: string | null, refunded: string): string {
  function micros(value: string | null) {
    if (!value || !/^\d+(?:\.\d{1,6})?$/.test(value)) return 0n
    const [whole, fraction = ''] = value.split('.')
    return BigInt(whole + fraction.padEnd(6, '0'))
  }
  const remaining = micros(charged) - micros(refunded)
  return remaining > 0n ? canonicalPoints(`${remaining / 1000000n}.${String(remaining % 1000000n).padStart(6, '0')}`) : '0'
}

export function formatActualCharge(task: { actual_charged_points: string | null; status: string; settlement_status?: string }): string {
  if (task.actual_charged_points != null) return formatPoints(task.actual_charged_points)
  if (task.settlement_status === 'not_applicable' || task.settlement_status === 'not_charged') return '未扣费'
  return '—'
}

export function validPoints(value: string) { return /^(?=\d)(?:0|[1-9]\d*)(?:\.\d{1,6})?$/.test(value) && Number(value) > 0 }
