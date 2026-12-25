<script setup lang="ts">
import { computed, defineAsyncComponent, reactive, ref, watch, watchPostEffect } from 'vue'
import {
  AccountBookOutlined, AppstoreOutlined, CreditCardOutlined, DashboardOutlined, DownOutlined, DownloadOutlined,
  GiftOutlined, HistoryOutlined, KeyOutlined, LogoutOutlined, MenuFoldOutlined, MenuUnfoldOutlined,
  NodeIndexOutlined, SettingOutlined, ShareAltOutlined, ShoppingOutlined, TeamOutlined,
  ToolOutlined, UnorderedListOutlined, WalletOutlined,
} from '@ant-design/icons-vue'
import type { Domain } from '../api'
import { useWorkspace } from '../workspace/use-workspace'
import AuthPanel from '../components/auth/AuthPanel.vue'
import AppearanceControl from '../components/AppearanceControl.vue'
import { useWorkspaceNotifications } from '../components/feedback/notify'
import type { ThemePreference } from '../shared/theme'
import { observeWorkspaceReveal } from './workspace-motion'
import { useWorkspaceTableHeader } from './workspace-table-header'
const props = defineProps<{ domain: Domain; appearance: ThemePreference }>()
const emit = defineEmits<{ 'update:appearance': [value: ThemePreference] }>()
const state = reactive(useWorkspace(props.domain))
// Red and green encode displacement. Return to neutral at the outer edge so
// the lens doesn't pull pixels across the clipped backdrop and create a seam.
const glassLensMap = (axis: 'x' | 'y', rim: number) => {
  const horizontal = axis === 'x'
  const stops = [0, rim * 0.45, rim, 100 - rim, 100 - rim * 0.45, 100]
  const neutral = horizontal ? '#800000' : '#008000'
  const colors = [neutral, horizontal ? '#dc0000' : '#00dc00', neutral, neutral, horizontal ? '#240000' : '#002400', neutral]
  const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100" preserveAspectRatio="none"><defs><linearGradient id="rim" x2="${horizontal ? '100%' : '0%'}" y2="${horizontal ? '0%' : '100%'}">${stops.map((offset, index) => `<stop offset="${offset}%" stop-color="${colors[index]}"/>`).join('')}</linearGradient></defs><rect width="100" height="100" fill="url(#rim)"/></svg>`
  return `data:image/svg+xml,${encodeURIComponent(svg)}`
}
const headerLens = [glassLensMap('x', 3), glassLensMap('y', 24)]
const sidebarLens = [glassLensMap('x', 6), glassLensMap('y', 2)]
useWorkspaceNotifications(state)
const activePage = computed(() => state.currentTab)
const canvasPage = computed(() => state.admin && activePage.value === '邀请关系')
const pointsPurchase = defineAsyncComponent(() => import('../modules/wallet/PointsPurchase.vue'))
const userPages: Record<string, ReturnType<typeof defineAsyncComponent>> = {
  '概览': defineAsyncComponent(() => import('../modules/overview/index.vue')),
  '我的账户': defineAsyncComponent(() => import('../modules/account/index.vue')),
  '积分钱包': defineAsyncComponent(() => import('../modules/wallet/index.vue')),
  '购买积分': pointsPurchase,
  '我的充值记录': pointsPurchase,
  '邀请码': defineAsyncComponent(() => import('../modules/invites/index.vue')),
  '模型目录': defineAsyncComponent(() => import('../modules/public-models/index.vue')),
  'API Key': defineAsyncComponent(() => import('../modules/api-keys/index.vue')),
  '生成任务': defineAsyncComponent(() => import('../modules/user-generations/index.vue')),
}
const adminPages: Record<string, ReturnType<typeof defineAsyncComponent>> = {
  '概览': defineAsyncComponent(() => import('../modules/admin-overview/index.vue')),
  '我的账户': defineAsyncComponent(() => import('../modules/account/index.vue')),
  '用户管理': defineAsyncComponent(() => import('../modules/users/index.vue')),
  '充值记录': defineAsyncComponent(() => import('../modules/recharges/index.vue')),
  '积分套餐': defineAsyncComponent(() => import('../modules/recharges/Packages.vue')),
  '激活码': defineAsyncComponent(() => import('../modules/admin-activations/index.vue')),
  '邀请关系': defineAsyncComponent(() => import('../modules/admin-referrals/index.vue')),
  'Skill 工作台': defineAsyncComponent(() => import('../modules/skills/index.vue')),
  '生成任务': defineAsyncComponent(() => import('../modules/admin-generations/index.vue')),
  '模型配置': defineAsyncComponent(() => import('../modules/model-diagnostics/index.vue')),
  '客户端版本': defineAsyncComponent(() => import('../modules/client-releases/index.vue')),
}
const pages = state.admin ? adminPages : userPages
const mobileMenuOpen = ref(false)
const workspaceContent = ref<HTMLElement | null>(null)
const workspaceColumnHeader = ref<HTMLElement | null>(null)
const pageSections = ref<HTMLElement | null>(null)
const pagePending = ref(false)
const showPageSkeleton = ref(false)
useWorkspaceTableHeader(workspaceContent, workspaceColumnHeader)
watch([activePage, pagePending], ([, pending], _, onCleanup) => {
  showPageSkeleton.value = false
  if (!pending) return
  // Don't flash a placeholder for a page that loads in the next few frames.
  const timer = window.setTimeout(() => { showPageSkeleton.value = true }, 180)
  onCleanup(() => window.clearTimeout(timer))
})
watchPostEffect(onCleanup => {
  const stop = pageSections.value && observeWorkspaceReveal(pageSections.value)
  if (stop) onCleanup(stop)
})
// Reset before the new view mounts, so its own focus or scroll target still wins.
watch(activePage, () => {
  pagePending.value = false
  if (workspaceContent.value) window.scrollTo(0, 0)
}, { flush: 'sync' })
const sectionLabel = computed(() => state.admin ? '运营工作台' : '创作工作台')
const pageDescription = computed(() => {
  if (state.currentTab === '模型配置') return '查看渠道模型、上游价格和说明，配置平台售价及上下架。'
  if (state.currentTab === 'Skill 工作台') return '浏览 Skill 分类、适用功能与推荐使用场景，或查看实际调用与手册引用记录。'
  if (state.currentTab === '模型目录') return '按能力查看已上架模型、公开说明和参考积分售价。'
  if (state.currentTab === '积分钱包') return '查看可用余额、任务预占和积分消耗记录。'
  if (state.currentTab === '购买积分') return '选择固定积分包，查看应付金额并使用微信扫码付款。'
  if (state.currentTab === '我的充值记录') return '查看购买订单和人工充值记录；可继续未完成的付款。'
  if (state.currentTab === '积分套餐') return '编辑套餐售价、到账积分、展示顺序和上架状态。'
  if (state.currentTab === '充值记录') return state.paymentEnabled ? '查询支付订单及人工充值；在原订单内查单或申请原路退款。' : '查看人工充值及冲正记录。'
  if (!state.admin && state.currentTab === '生成任务') return '仅查看当前账户图片与视频任务的安全摘要；不展示提示词、内部引用或原始参数。'
  return state.admin ? '查看业务记录并处理当前工作事项。' : '查看账户信息与创作资源。'
})
const navigationIcons = {
  概览: DashboardOutlined,
  生成任务: UnorderedListOutlined,
  模型目录: AppstoreOutlined,
  'API Key': KeyOutlined,
  购买积分: CreditCardOutlined,
  我的充值记录: HistoryOutlined,
  积分钱包: WalletOutlined,
  邀请码: ShareAltOutlined,
  积分套餐: ShoppingOutlined,
  充值记录: AccountBookOutlined,
  用户管理: TeamOutlined,
  邀请关系: NodeIndexOutlined,
  激活码: GiftOutlined,
  模型配置: SettingOutlined,
  客户端版本: DownloadOutlined,
  'Skill 工作台': ToolOutlined,
}
type NavigationGroup = { title: string; items: (keyof typeof navigationIcons)[] }
const navigationGroups = computed<NavigationGroup[]>(() => state.admin
  ? [
      { title: '工作台', items: ['概览'] },
      { title: '财务与积分', items: ['积分套餐', '充值记录'] },
      { title: '用户与权限', items: ['用户管理', '邀请关系', '激活码'] },
      { title: '模型与执行', items: ['模型配置', 'Skill 工作台', '生成任务'] },
      { title: '产品管理', items: ['客户端版本'] },
    ]
  : [
      { title: '创作与开发', items: ['概览', '生成任务', '模型目录', 'API Key'] },
      { title: '钱包与积分', items: ['购买积分', '我的充值记录', '积分钱包'] },
      { title: '账户', items: ['邀请码'] },
    ])
function label(tab: string) {
  const labels: Record<string, string> = state.admin
    ? { 概览: '运营总览', 充值记录: '充值管理', 生成任务: '任务执行查看', 我的账户: '账户设置' }
    : { 概览: '工作台概览', 购买积分: '充值', 积分钱包: '积分明细', 我的充值记录: '充值记录', 邀请码: '分享关系', 'API Key': '平台 API Key', 模型目录: '可用模型目录', 我的账户: '账户设置' }
  return labels[tab] || tab
}
function selectTab(tab: string) {
  state.chooseTab(tab)
  mobileMenuOpen.value = false
}
</script>

<template>
  <a-config-provider :component-size="!state.profile || state.currentTab === '概览' ? undefined : 'small'">
  <div v-if="state.profile" class="pro-shell operator-glass" :class="{ 'menu-open': mobileMenuOpen }" @keydown.esc="mobileMenuOpen = false">
    <aside id="workspace-navigation" class="pro-sider">
      <a class="pro-brand" href="#" aria-label="禹创工坊概览" @click.prevent="selectTab('概览')"><img class="pro-logo" src="/brand/yuchuang.webp" width="36" height="36" alt="" /><span><strong>禹创工坊</strong><small>{{ sectionLabel }}</small></span></a>
      <nav class="pro-nav" :aria-label="sectionLabel">
        <section v-for="group in navigationGroups" :key="group.title" class="pro-nav-group">
          <div class="pro-sider-caption">{{ group.title }}</div>
          <a-menu class="pro-menu" mode="inline" :selected-keys="[state.currentTab]" @click="({ key }: { key: string | number }) => selectTab(String(key))">
            <a-menu-item v-for="tab in group.items" :key="tab" :disabled="state.busy" :aria-label="label(tab)">
              <template #icon>
                <component :is="navigationIcons[tab]" aria-hidden="true" />
              </template>{{ label(tab) }}
            </a-menu-item>
          </a-menu>
        </section>
      </nav>
    </aside>
    <div v-if="mobileMenuOpen" class="pro-scrim" @click="mobileMenuOpen = false"></div>
    <div class="pro-main">
      <header class="pro-header pro-header-glass">
        <svg class="pro-glass-filter" width="0" height="0" aria-hidden="true" focusable="false">
          <defs>
            <filter v-for="[id, lens] in [['operator-header-lens', headerLens], ['operator-sidebar-lens', sidebarLens]] as const" :key="id" :id="id" x="0" y="0" width="100%" height="100%" color-interpolation-filters="sRGB">
              <feImage :href="lens[0]" width="100%" height="100%" preserveAspectRatio="none" result="horizontal" />
              <feImage :href="lens[1]" width="100%" height="100%" preserveAspectRatio="none" result="vertical" />
              <feBlend in="horizontal" in2="vertical" mode="screen" result="refraction" />
              <feDisplacementMap in="SourceGraphic" in2="refraction" scale="10" xChannelSelector="R" yChannelSelector="G" />
            </filter>
          </defs>
        </svg>
          <div class="pro-header-left"><a-button class="pro-mobile-toggle" type="text" aria-label="切换导航" aria-controls="workspace-navigation" :aria-expanded="mobileMenuOpen" @click="mobileMenuOpen = !mobileMenuOpen"><MenuFoldOutlined v-if="mobileMenuOpen" /><MenuUnfoldOutlined v-else /></a-button><a-breadcrumb><a-breadcrumb-item>{{ canvasPage ? '禹创工坊' : sectionLabel }}</a-breadcrumb-item><a-breadcrumb-item>{{ label(state.currentTab) }}</a-breadcrumb-item></a-breadcrumb></div>
        <div class="pro-header-right"><AppearanceControl :value="appearance" @change="emit('update:appearance', $event)" /><a-dropdown>
          <a-button type="text" class="pro-user-menu"><a-avatar size="small" class="pro-user-avatar">{{ state.displayName.slice(0,1).toUpperCase() }}</a-avatar><span>{{ state.displayName }}</span><DownOutlined /></a-button>
           <template #overlay><a-menu><a-menu-item key="account" :disabled="state.busy" @click="selectTab('我的账户')">账户设置</a-menu-item><a-menu-item key="logout" :disabled="state.busy" @click="state.logout"><LogoutOutlined /> 退出登录</a-menu-item></a-menu></template>
        </a-dropdown></div>
        <div ref="workspaceColumnHeader" class="workspace-column-header" aria-hidden="true" inert></div>
      </header>
      <main ref="workspaceContent" class="pro-content" :class="{ 'workspace-canvas': canvasPage }">
        <div :key="activePage" class="workspace-page">
          <div v-if="activePage !== '概览' && !canvasPage" class="pro-page-heading"><div><div class="page-eyebrow">{{ state.admin ? 'CREATIVE OPERATIONS' : 'CREATOR CONSOLE' }}</div><h1>{{ label(activePage) }}</h1><p>{{ pageDescription }}</p></div></div>
          <a-alert v-if="!pages[activePage]" message="此模块尚未接通服务端，不显示模拟业务数据。" type="info" />
          <div v-else class="workspace-page-stage" :aria-busy="pagePending">
            <Suspense @pending="pagePending = true" @resolve="pagePending = false">
              <div ref="pageSections" class="pro-page-sections"><component :is="pages[activePage]" :state="state" /></div>
              <template #fallback><div aria-hidden="true" /></template>
            </Suspense>
            <Transition name="workspace-skeleton">
              <div v-if="pagePending && showPageSkeleton" class="workspace-page-skeleton" aria-hidden="true">
                <a-skeleton :paragraph="{ rows: 6 }" />
              </div>
            </Transition>
          </div>
        </div>
      </main>
      <footer v-if="!canvasPage" class="pro-footer">禹创工坊 <span>·</span> {{ sectionLabel }}</footer>
    </div>
  </div>
  <div v-else class="pro-auth-shell operator-glass">
    <header class="pro-auth-header"><a class="pro-brand" href="#"><img class="pro-logo" src="/brand/yuchuang.webp" width="36" height="36" alt="" /><span><strong>禹创工坊</strong><small>{{ sectionLabel }}</small></span></a><div class="pro-header-right"><AppearanceControl :value="appearance" @change="emit('update:appearance', $event)" /></div></header>
    <main class="pro-auth-content"><a-spin v-if="state.restoringSession" tip="正在恢复会话" /><AuthPanel v-else :state="state" /></main>
    <footer class="pro-auth-footer">禹创工坊 · {{ sectionLabel }}</footer>
  </div>
  </a-config-provider>
</template>

<style scoped>
.pro-content.workspace-canvas {
  max-width: none;
  padding: 0;
  height: calc(100dvh - var(--workspace-header-height));
  min-height: 420px;
  display: grid;
  grid-template-rows: minmax(0, 1fr);
}
.workspace-canvas :is(.workspace-page, .workspace-page-stage, .pro-page-sections) {
  display: grid;
  grid-template-rows: minmax(0, 1fr);
  min-height: 0;
  min-width: 0;
}
</style>
