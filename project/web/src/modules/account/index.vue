<script setup lang="ts">
import { ref } from 'vue'
import type { WorkspaceState } from '../../workspace/use-workspace'
const props = defineProps<{ state: WorkspaceState }>()
const renameOpen = ref(false)
const passwordOpen = ref(false)

async function submitRename() {
  if (props.state.busy) return
  await props.state.rename()
  if (props.state.success === '用户名已更新') renameOpen.value = false
}
function closeRename() {
  if (props.state.busy) return
  renameOpen.value = false
  props.state.newAccount = ''
}
function closePassword() {
  if (props.state.busy) return
  passwordOpen.value = false
  props.state.currentPassword = ''
  props.state.newPassword = ''
  props.state.newPasswordAgain = ''
}
</script>
<template>
  <a-row :gutter="16" class="account-overview">
    <a-col :xs="24" :md="12" :xl="6"><a-card><a-statistic title="当前账号" :value="state.displayName" /></a-card></a-col>
    <a-col :xs="24" :md="12" :xl="6"><a-card><a-statistic title="账户状态" :value="state.profile?.status || '—'" /></a-card></a-col>
    <a-col :xs="24" :md="12" :xl="6"><a-card><a-statistic title="账户 ID" :value="state.profile?.id || '—'" /></a-card></a-col>
    <a-col :xs="24" :md="12" :xl="6"><a-card><a-statistic title="账户创建时间" :value="state.formatTime(state.profile?.created_at)" /></a-card></a-col>
  </a-row>
  <a-card title="账户资料" class="profile-card">
    <template #extra>
      <a-space>
        <a-button v-if="state.admin" :disabled="state.busy" @click="renameOpen = true">修改用户名</a-button>
        <a-button :disabled="state.busy" @click="passwordOpen = true">修改密码</a-button>
      </a-space>
    </template>
    <a-descriptions :column="{ xs: 1, sm: 2 }"><a-descriptions-item label="账号">{{ state.displayName }}</a-descriptions-item><a-descriptions-item label="账户 ID">{{ state.profile?.id || '—' }}</a-descriptions-item><a-descriptions-item label="状态"><a-tag color="green">{{ state.profile?.status || '—' }}</a-tag></a-descriptions-item><a-descriptions-item label="创建时间">{{ state.formatTime(state.profile?.created_at) }}</a-descriptions-item></a-descriptions>
    <p v-if="!state.admin" class="muted">用户端只能修改密码，不能修改昵称或用户名。</p>
    <p class="muted">浏览器会自动保持登录；连续 30 天未成功续期、退出登录、修改密码或账号停用后，需要重新登录。</p>
  </a-card>
  <a-modal v-if="state.admin" :open="renameOpen" title="修改用户名" :footer="null" :mask-closable="!state.busy" :closable="!state.busy" @cancel="closeRename">
    <p class="muted">仅修改当前管理员的用户名。</p>
    <a-form layout="vertical" @submit.prevent="submitRename">
      <a-form-item label="新用户名"><a-input v-model:value="state.newAccount" maxlength="32" autocomplete="off" /></a-form-item>
      <a-button type="primary" html-type="submit" :loading="state.busy">保存用户名</a-button>
    </a-form>
  </a-modal>
  <a-modal :open="passwordOpen" title="修改密码" :footer="null" :mask-closable="!state.busy" :closable="!state.busy" @cancel="closePassword">
    <p class="muted">需验证当前密码；修改成功后请重新登录。</p>
    <a-form layout="vertical" @submit.prevent="state.changePassword">
      <a-form-item label="当前密码"><a-input-password v-model:value="state.currentPassword" autocomplete="current-password" /></a-form-item>
      <a-form-item label="新密码"><a-input-password v-model:value="state.newPassword" autocomplete="new-password" placeholder="12–128 个字符" /></a-form-item>
      <a-form-item label="确认新密码"><a-input-password v-model:value="state.newPasswordAgain" autocomplete="new-password" /></a-form-item>
      <a-button type="primary" html-type="submit" :loading="state.busy">{{ state.busy ? '提交中…' : '修改密码' }}</a-button>
    </a-form>
  </a-modal>
</template>
