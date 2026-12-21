<script setup lang="ts">
import { computed, defineAsyncComponent, reactive, ref } from 'vue'
import { MenuFoldOutlined, MenuUnfoldOutlined, DashboardOutlined, UserOutlined, WalletOutlined, TeamOutlined, KeyOutlined, GiftOutlined, FileTextOutlined, AppstoreOutlined, SettingOutlined, LogoutOutlined, SafetyCertificateOutlined, DownOutlined } from '@ant-design/icons-vue'
import type { Domain } from '../api'
import { useWorkspace } from '../workspace/use-workspace'
import AuthPanel from '../components/auth/AuthPanel.vue'
import AppearanceControl from '../components/AppearanceControl.vue'
import { useWorkspaceNotifications } from '../components/feedback/notify'
import type { ThemePreference } from '../shared/theme'
import { BUSINESS_TIME_LABEL } from '../shared/business-time.ts'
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
const userPages: Record<string, ReturnType<typeof defineAsyncComponent>> = {
  '概览': defineAsyncComponent(() => import('../modules/overview/index.vue')),
  '我的账户': defineAsyncComponent(() => import('../modules/account/index.vue')),
  '积分钱包': defineAsyncComponent(() => import('../modules/wallet/index.vue')),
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
  '激活码': defineAsyncComponent(() => import('../modules/admin-activations/index.vue')),
  '邀请关系': defineAsyncComponent(() => import('../modules/admin-referrals/index.vue')),
  'Skill 工作台': defineAsyncComponent(() => import('../modules/skills/index.vue')),
  '生成任务': defineAsyncComponent(() => import('../modules/admin-generations/index.vue')),
  '模型配置': defineAsyncComponent(() => import('../modules/model-diagnostics/index.vue')),
  '操作记录': defineAsyncComponent(() => import('../modules/operations/index.vue')),
}
const pages = state.admin ? adminPages : userPages
const mobileMenuOpen = ref(false)
const taskFilterTarget = ref<HTMLElement | null>(null)
const sectionLabel = computed(() => state.admin ? '运营工作台' : '创作工作台')
const pageDescription = computed(() => {
  if (state.currentTab === '模型配置') return '查看 AICost 模型、上游价格和说明，配置平台售价及上下架。'
  if (state.currentTab === 'Skill 工作台') return '浏览 Skill 分类、适用功能与推荐使用场景，或查看实际调用与手册引用记录。'
  if (state.currentTab === '模型目录') return '按能力查看已上架模型、公开说明和参考积分售价。'
  if (!state.admin && state.currentTab === '生成任务') return '仅查看当前账户图片与视频任务的安全摘要；不展示提示词、内部引用或原始参数。'
  return state.admin ? '查看业务记录并处理当前工作事项。' : '查看账户信息与创作资源。'
})
const navigationGroups = computed(() => state.admin
  ? [
      { title: 'WORKSPACE / 工作空间', items: ['概览', '用户管理', '充值记录', '邀请关系', '激活码', '操作记录', '我的账户'] },
      { title: '模型与执行', items: ['模型配置', 'Skill 工作台', '生成任务'] },
    ]
  : [
      { title: '工作空间', items: ['概览', '生成任务', '邀请码', '我的账户'] },
      { title: '开发者工具', items: ['模型目录', 'API Key', '积分钱包'] },
    ])
function label(tab: string) {
  const labels: Record<string, string> = state.admin
    ? { 概览: '运营总览', 生成任务: '任务执行查看', 我的账户: '我的' }
    : { 概览: '工作台概览', 积分钱包: '积分消耗记录', 邀请码: '分享关系', 'API Key': '平台 API Key', 模型目录: '可用模型目录', 我的账户: '账户设置' }
  return labels[tab] || tab
}
function selectTab(tab: string) {
  state.chooseTab(tab)
  mobileMenuOpen.value = false
}
</script>

<template>
  <a-config-provider :component-size="!state.profile || state.currentTab === '概览' ? undefined : 'small'">
  <div v-if="state.profile" class="pro-shell operator-glass" :class="{ 'menu-open': mobileMenuOpen }">
    <aside class="pro-sider">
      <a class="pro-brand" href="#" @click.prevent="selectTab('概览')"><img class="pro-logo" src="/brand/yuchuang.webp" width="36" height="36" alt="" /><span><strong>禹创工坊</strong><small>{{ sectionLabel }}</small></span></a>
      <nav class="pro-nav" :aria-label="sectionLabel">
        <section v-for="group in navigationGroups" :key="group.title" class="pro-nav-group">
          <div class="pro-sider-caption">{{ group.title }}</div>
          <a-menu class="pro-menu" mode="inline" :selected-keys="[state.currentTab]" @click="({ key }: { key: string | number }) => selectTab(String(key))">
            <a-menu-item v-for="tab in group.items" :key="tab" :disabled="state.busy">
              <template #icon>
                <DashboardOutlined v-if="tab === '概览'" />
                 <UserOutlined v-else-if="tab === '用户管理'" />
                <WalletOutlined v-else-if="tab === '积分钱包' || tab === '充值记录'" />
                <TeamOutlined v-else-if="tab === '邀请关系' || tab === '邀请码'" />
                <KeyOutlined v-else-if="tab === 'API Key'" />
                <GiftOutlined v-else-if="tab === '激活码'" />
                <FileTextOutlined v-else-if="tab === '生成任务' || tab === 'Skill 工作台' || tab === '操作记录'" />
                <AppstoreOutlined v-else-if="tab === '模型目录'" />
                <SafetyCertificateOutlined v-else-if="tab === '模型配置'" />
                <SettingOutlined v-else />
              </template>{{ label(tab) }}
            </a-menu-item>
          </a-menu>
        </section>
      </nav>
      <div v-if="state.mockMode" class="pro-sider-bottom"><span class="online-indicator"></span><span>{{ state.environmentLabel }}</span></div>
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
        <div class="pro-header-left"><a-button class="pro-mobile-toggle" type="text" aria-label="切换导航" :aria-expanded="mobileMenuOpen" @click="mobileMenuOpen = !mobileMenuOpen"><MenuFoldOutlined v-if="mobileMenuOpen" /><MenuUnfoldOutlined v-else /></a-button><a-breadcrumb><a-breadcrumb-item>{{ sectionLabel }}</a-breadcrumb-item><a-breadcrumb-item>{{ label(state.currentTab) }}</a-breadcrumb-item></a-breadcrumb></div>
        <div class="pro-header-right"><div v-if="state.admin && activePage === '生成任务'" ref="taskFilterTarget" class="task-filter-target"></div><AppearanceControl :value="appearance" @change="emit('update:appearance', $event)" /><a-tag v-if="state.mockMode" color="orange">{{ state.environmentLabel }}</a-tag><a-dropdown>
          <a-button type="text" class="pro-user-menu"><a-avatar size="small" class="pro-user-avatar">{{ state.displayName.slice(0,1).toUpperCase() }}</a-avatar><span>{{ state.displayName }}</span><DownOutlined /></a-button>
           <template #overlay><a-menu><a-menu-item key="account" :disabled="state.busy" @click="selectTab('我的账户')">账户设置</a-menu-item><a-menu-item key="logout" :disabled="state.busy" @click="state.logout"><LogoutOutlined /> 退出登录</a-menu-item></a-menu></template>
        </a-dropdown></div>
      </header>
      <main class="pro-content">
        <div v-if="state.currentTab !== '概览'" class="pro-page-heading"><div><div class="page-eyebrow">{{ state.admin ? 'CREATIVE OPERATIONS' : 'CREATOR CONSOLE' }}</div><h1>{{ label(state.currentTab) }}</h1><p>{{ pageDescription }}</p></div></div>
        <a-alert v-if="!pages[activePage]" message="此模块尚未接通服务端，不显示模拟业务数据。" type="info" />
        <div v-else class="pro-page-sections">
          <Suspense :key="activePage"><component :is="pages[activePage]" :state="state" v-bind="state.admin && activePage === '生成任务' ? { filterTarget: taskFilterTarget } : {}" /><template #fallback><a-skeleton active :paragraph="{ rows: 6 }" /></template></Suspense>
        </div>
      </main>
      <footer class="pro-footer">禹创工坊 <span>·</span> {{ sectionLabel }} <span>·</span> {{ BUSINESS_TIME_LABEL }}</footer>
    </div>
  </div>
  <div v-else class="pro-auth-shell operator-glass">
    <header class="pro-auth-header"><a class="pro-brand" href="#"><img class="pro-logo" src="/brand/yuchuang.webp" width="36" height="36" alt="" /><span><strong>禹创工坊</strong><small>{{ sectionLabel }}</small></span></a><div class="pro-header-right"><AppearanceControl :value="appearance" @change="emit('update:appearance', $event)" /><a-tag v-if="state.mockMode" color="orange">{{ state.environmentLabel }}</a-tag></div></header>
    <main class="pro-auth-content"><a-spin v-if="state.restoringSession" tip="正在恢复会话" /><AuthPanel v-else :state="state" /></main>
    <footer class="pro-auth-footer">禹创工坊 · {{ sectionLabel }}</footer>
  </div>
  </a-config-provider>
</template>
