<script setup lang="ts">
import CredentialValue from '../../components/CredentialValue.vue'
import { formatBusinessNumber } from '../../shared/business-number.ts'
import type { WorkspaceState } from '../../workspace/use-workspace'
defineProps<{ state: WorkspaceState }>()
</script>
<template>
  <a-row :gutter="16" class="invite-create-row">
    <a-col :xs="24" :xl="9">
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
    </a-col>
    <a-col :xs="24" :xl="15">
      <a-card title="我的邀请码">
        <a-table v-if="state.inviteCodes.length" :data-source="state.inviteCodes" :pagination="false" row-key="id" :scroll="{ x: 640 }">
          <a-table-column key="credential" title="邀请码" :width="220">
            <template #default="{ record }">
              <CredentialValue v-if="state.freshInvite?.id === record.id && state.freshInvite?.secret" :value="state.freshInvite.secret" label="完整邀请码" />
              <span v-else class="muted">原文不可找回</span>
            </template>
          </a-table-column>
          <a-table-column key="note" data-index="note" title="备注" />
          <a-table-column key="invited_count" title="受邀人数"><template #default="{ record }">{{ formatBusinessNumber(record.invited_count) }}</template></a-table-column>
          <a-table-column key="created_at" title="创建时间"><template #default="{ record }">{{ state.formatTime(record.created_at) }}</template></a-table-column>
          <a-table-column key="status" title="状态"><template #default="{ record }"><a-tag :color="record.status === 'active' ? 'green' : 'default'">{{ record.status }}</a-tag></template></a-table-column>
        </a-table>
        <a-empty v-else description="暂无邀请码" />
        <a-button v-if="state.inviteCursor" class="more" :disabled="state.busy" @click="state.nextInvites">加载更多邀请码</a-button>
      </a-card>
    </a-col>
  </a-row>
  <a-card title="直属下游">
    <template #extra><a-typography-text type="secondary">仅显示注册绑定的直属用户，不含间接下游或分佣</a-typography-text></template>
    <a-table v-if="state.referrals.length" :data-source="state.referrals" :pagination="false" row-key="user_id">
      <a-table-column key="account" data-index="account" title="账号" />
      <a-table-column key="bound_at" title="绑定时间"><template #default="{ record }">{{ state.formatTime(record.bound_at) }}</template></a-table-column>
    </a-table>
    <a-empty v-else description="暂无直属下游" />
    <a-button v-if="state.referralCursor" class="more" :disabled="state.busy" @click="state.nextReferrals">加载更多</a-button>
  </a-card>
</template>

<style scoped>
.invite-result { margin-top: 12px; }
</style>
