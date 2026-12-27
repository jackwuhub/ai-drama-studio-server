<script setup lang="ts">
import { TagOutlined } from '@ant-design/icons-vue'
import CredentialValue from '../../components/CredentialValue.vue'
import { formatBusinessNumber } from '../../shared/business-number.ts'
import type { WorkspaceState } from '../../workspace/use-workspace'
defineProps<{ state: WorkspaceState }>()

function inviteStatus(status: string) {
  if (status === 'active') return '可用'
  if (status === 'disabled') return '已停用'
  return '未知'
}
</script>
<template>
  <div class="invite-layout">
    <div class="invite-create-row">
      <a-card title="创建邀请码" class="invite-create-card">
        <p>新邀请码为 6 位字母或数字，仅用于新用户首次注册。同一登录会话内切换菜单仍可复制最近创建的码；刷新、退出或再次创建前请先保存。</p>
        <a-form layout="vertical" @submit.prevent="state.makeInvite">
          <a-form-item label="备注（可选）"><a-input v-model:value="state.inviteNote" maxlength="120" placeholder="例如：邀请来源或用途" /></a-form-item>
          <a-button type="primary" html-type="submit" :loading="state.busy">创建邀请码</a-button>
        </a-form>
        <a-alert v-if="state.freshInvite?.secret" type="success" show-icon class="invite-result" message="邀请码已创建">
          <template #description>
            <CredentialValue :value="state.freshInvite.secret" label="完整邀请码" />
            <div>创建时间：{{ state.formatTime(state.freshInvite.created_at) }}</div>
          </template>
        </a-alert>
      </a-card>
      <a-card title="我的邀请码" class="invite-history">
        <a-table class="invite-table" :data-source="state.inviteCodes" :pagination="false" :loading="state.busy && !state.inviteCodes.length" row-key="id" table-layout="fixed">
          <template #emptyText><span class="invite-empty">{{ state.busy ? '正在读取…' : state.alert ? '暂时无法读取邀请码' : '暂无邀请码' }}</span></template>
          <a-table-column key="credential" title="邀请码">
            <template #default="{ record }">
              <div class="invite-record">
                <div v-if="record.note?.trim()" class="invite-note"><TagOutlined aria-hidden="true" /><strong>{{ record.note }}</strong></div>
                <CredentialValue v-if="state.freshInvite?.id === record.id && state.freshInvite?.secret" :value="state.freshInvite.secret" label="完整邀请码" />
                <span v-else class="invite-original">原文不可找回</span>
                <time class="invite-time" :datetime="record.created_at">创建于 {{ state.formatTime(record.created_at) }}</time>
              </div>
            </template>
          </a-table-column>
          <a-table-column key="invited_count" title="受邀人数" align="center" :width="78"><template #default="{ record }"><span class="invite-count">{{ formatBusinessNumber(record.invited_count) }}</span></template></a-table-column>
          <a-table-column key="status" title="状态" align="center" :width="72"><template #default="{ record }"><a-tag class="invite-status" :color="record.status === 'active' ? 'green' : 'default'">{{ inviteStatus(record.status) }}</a-tag></template></a-table-column>
        </a-table>
        <a-button v-if="state.inviteCursor" class="more" :disabled="state.busy" @click="state.nextInvites">加载更多邀请码</a-button>
      </a-card>
    </div>
  </div>
  <a-card title="直属下游">
    <template #extra><a-typography-text type="secondary">仅显示注册绑定的直属用户，不含间接下游或分佣</a-typography-text></template>
    <a-table :data-source="state.referrals" :pagination="false" :loading="state.busy && !state.referrals.length" row-key="user_id" table-layout="fixed" :scroll="{ x: 326 }">
      <template #emptyText><span class="invite-empty">{{ state.busy ? '正在读取…' : '暂无直属下游' }}</span></template>
      <a-table-column key="bound_at" title="绑定时间" :width="166"><template #default="{ record }">{{ state.formatTime(record.bound_at) }}</template></a-table-column>
      <a-table-column key="account" data-index="account" title="账号"  ellipsis />
    </a-table>
    <a-button v-if="state.referralCursor" class="more" :disabled="state.busy" @click="state.nextReferrals">加载更多</a-button>
  </a-card>
</template>

<style scoped>
.invite-result { margin-top: 14px; }
.invite-layout { container: invite-layout / inline-size; }
.invite-create-row { display: grid; grid-template-columns: minmax(0, 1fr); align-items: start; gap: 16px; }
@container invite-layout (min-width: 800px) {
  .invite-create-row { grid-template-columns: minmax(0, 3fr) minmax(0, 5fr); align-items: stretch; }
}
.invite-history, .invite-table { min-width: 0; }
.invite-record { display: grid; gap: 4px; min-width: 0; text-align: start; }
.invite-note { display: flex; align-items: baseline; gap: 6px; }
.invite-note :deep(.anticon) { flex: none; color: var(--pro-primary); }
.invite-note strong { min-width: 0; font-weight: 650; overflow-wrap: anywhere; }
.invite-original, .invite-time { color: var(--pro-muted); overflow-wrap: anywhere; }
.invite-time { font-size: 11px; font-variant-numeric: tabular-nums; }
.invite-count { font-weight: 650; font-variant-numeric: tabular-nums; }
.invite-status { margin-inline-end: 0; }
.invite-empty { display: block; padding: 8px 0; color: var(--pro-muted); text-align: center; }
</style>
