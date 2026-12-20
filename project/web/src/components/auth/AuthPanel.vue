<script setup lang="ts">
import { ACCOUNT_REQUIREMENTS } from '../../api'
import type { WorkspaceState } from '../../workspace/use-workspace'
const props = defineProps<{ state: WorkspaceState }>()
const browserFixture = import.meta.env.VITE_API_MODE === 'mock' && import.meta.env.VITE_BROWSER_FLOW === '1'
async function enterFixture() {
  if (!browserFixture || !props.state.mockMode || props.state.busy) return
  await props.state.run(async () => {
    const result = await props.state.api.login('browser_fixture', 'synthetic-only')
    props.state.api.setToken(result.access_token, result.refresh_token, result.expires_in)
    props.state.profile = await props.state.api.me()
  })
}
</script>

<template>
  <section class="auth-wrap">
    <div class="auth-intro">
      <a-typography-text class="auth-eyebrow">禹创工坊 · {{ state.admin ? '运营后台' : '用户后台' }}</a-typography-text>
      <h1>{{ state.admin ? '运营工作台' : '开启你的创作空间' }}</h1>
      <p>{{ state.admin ? '使用受控创建的管理员账户登录。此处不提供公开注册或密码找回。' : '一个账户连接网页后台与 Wails 客户端。仅首次注册时可以绑定邀请码。' }}</p>
      <div class="auth-benefits"><div><span>01</span><strong>账户安全</strong><small>服务端会话与身份隔离</small></div><div><span>02</span><strong>创作管理</strong><small>钱包、模型与任务记录</small></div><div><span>03</span><strong>运营效率</strong><small>审核边界清晰可追溯</small></div></div>
    </div>
    <a-card class="auth-card" :bordered="false">
      <template #title><div class="auth-card-heading"><div><strong>{{ state.mode === 'register' ? '创建用户账户' : '欢迎回来' }}</strong><small>{{ state.mode === 'register' ? '注册后即可登录工作空间' : '登录以继续访问工作空间' }}</small></div></div></template>
      <a-alert v-if="browserFixture" type="warning" show-icon message="隔离浏览器验收 · 使用模拟积分，不发起真实调用" />
      <a-button v-if="browserFixture" type="primary" block :loading="state.busy" @click="enterFixture">进入模拟验收</a-button>
      <a-form v-else layout="vertical" @submit.prevent="state.authenticate">
        <a-form-item label="账号"><a-input v-model:value="state.account" autocomplete="username" :placeholder="state.mode === 'register' ? ACCOUNT_REQUIREMENTS : '请输入账号'" size="large" /></a-form-item>
        <a-form-item label="密码"><a-input-password v-model:value="state.password" :autocomplete="state.mode === 'register' ? 'new-password' : 'current-password'" placeholder="6–16 个字符" size="large" @press-enter="state.authenticate" /></a-form-item>
        <template v-if="state.mode === 'register'">
          <a-form-item label="确认密码"><a-input-password v-model:value="state.confirmPassword" autocomplete="new-password" size="large" /></a-form-item>
          <a-form-item label="邀请码（可选）"><a-input v-model:value="state.inviteCode" autocomplete="off" placeholder="6 位字母或数字，也支持旧版邀请码" size="large" /></a-form-item>
        </template>
        <a-button type="primary" html-type="submit" :loading="state.busy" block size="large">{{ state.mode === 'register' ? '注册并登录' : '登录工作空间' }}</a-button>
      </a-form>
      <a-button v-if="!browserFixture && !state.admin" type="link" block @click="state.mode = state.mode === 'login' ? 'register' : 'login'; state.clearMessages()">{{ state.mode === 'login' ? '没有账户？立即注册' : '已有账户？返回登录' }}</a-button>
    </a-card>
  </section>
</template>
