<script setup lang="ts">
import type { Domain } from './api'
import { computed, h, onMounted, onScopeDispose } from 'vue'
import { theme } from 'ant-design-vue'
import type { ThemeConfig } from 'ant-design-vue/es/config-provider/context'
import zhCN from 'ant-design-vue/es/locale/zh_CN'
import renderEmpty from 'ant-design-vue/es/config-provider/renderEmpty'
import WorkspaceLayout from './layouts/WorkspaceLayout.vue'
import { observeWorkspaceDataMotion } from './layouts/workspace-data-motion'
import { useAppearance } from './shared/theme'
defineProps<{ domain: Domain }>()
const { preference, resolved, select, dispose } = useAppearance()
onScopeDispose(dispose)
let stopDataMotion: (() => void) | undefined
onMounted(() => { stopDataMotion = observeWorkspaceDataMotion(document.body) })
onScopeDispose(() => stopDataMotion?.())
const workspaceEmpty = (name?: string) => name === 'Table' ? h('span', { class: 'workspace-table-empty' }, '暂无数据') : renderEmpty(name)
const antTheme = computed<ThemeConfig>(() => {
  const dark = resolved.value === 'dark'
  // Ant Design derives palettes from concrete colors; CSS custom property
  // strings cannot be passed to its color parser or alpha calculations.
  const css = getComputedStyle(document.documentElement)
  const color = (name: string) => css.getPropertyValue(`--pro-${name}`).trim()
  return {
    algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm,
    token: {
      colorPrimary: color('accent-fill'), colorPrimaryHover: color('accent-hover'), colorPrimaryActive: color('accent-active'),
      colorPrimaryText: color('primary'), colorPrimaryTextHover: color('primary'), colorPrimaryTextActive: color('primary'),
      colorPrimaryBg: color('tint'), colorPrimaryBgHover: color('raised'), colorPrimaryBorder: color('accent-line'),
      colorInfo: color('info-text'), colorInfoBg: color('info-bg'), colorInfoBorder: color('info-line'),
      colorSuccess: color('good'), colorSuccessBg: color('notice-success'),
      colorWarning: color('warning-text'), colorWarningBg: color('warning-bg'), colorWarningBorder: color('warning-line'),
      colorError: color('danger'), colorErrorBg: color('notice-error'), colorErrorBorder: color('notice-error-line'),
      colorLink: color('primary'), colorLinkHover: color('primary'), colorLinkActive: color('primary'),
      colorTextBase: color('text'), colorText: color('text'), colorTextSecondary: color('muted'),
      colorTextTertiary: color('muted'), colorTextPlaceholder: color('muted'), colorTextLightSolid: color('on-accent'),
      colorBgBase: color('surface'), colorBgLayout: color('page'), colorBgContainer: color('surface'),
      colorBgElevated: color('elevated'), colorBorder: color('control-line'), colorBorderSecondary: color('line'),
      borderRadius: 10, fontSize: 13, controlHeight: 34,
    },
    components: {
      Button: { colorError: color('danger-fill'), colorErrorHover: color('danger-fill'), colorErrorActive: color('danger-fill') },
      Tabs: { colorPrimary: color('primary'), colorPrimaryHover: color('primary'), colorPrimaryActive: color('primary') },
      Menu: { colorPrimary: color('primary') },
      Pagination: { colorPrimary: color('primary'), colorPrimaryHover: color('primary') },
    },
  }
})
</script>
<template>
  <a-config-provider :locale="zhCN" :theme="antTheme" :render-empty="workspaceEmpty">
    <WorkspaceLayout :domain="domain" :appearance="preference" @update:appearance="select" />
  </a-config-provider>
</template>
