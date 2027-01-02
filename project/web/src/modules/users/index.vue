<script setup lang="ts">
import TableAction from '../../components/TableAction.vue'
import CredentialValue from '../../components/CredentialValue.vue'
import { formatBusinessNumber } from '../../shared/business-number.ts'
import type { WorkspaceState } from '../../workspace/use-workspace'
import AdminUserKeys from './AdminUserKeys.vue'
defineProps<{ state: WorkspaceState }>()
</script>
<template>
  <a-card title="用户列表">
    <a-form layout="vertical" class="filter-form" @submit.prevent="state.loadTab">
      <a-row :gutter="12" align="bottom"><a-col :xs="24" :sm="16" :lg="10"><a-form-item label="用户名搜索"><a-input v-model:value="state.userSearch" placeholder="留空查看全部" /></a-form-item></a-col>
      <a-col :xs="24" :sm="8" :lg="4"><a-form-item><a-button type="primary" html-type="submit" :loading="state.busy">查询</a-button></a-form-item></a-col></a-row>
    </a-form>
    <a-table :data-source="state.users" :loading="state.busy && !state.users.length" :pagination="false" row-key="id" :scroll="state.users.length ? { x: 700 } : undefined" table-layout="fixed">
      <template #emptyText>{{ state.busy ? '正在读取…' : '暂无匹配用户' }}</template>
      <a-table-column key="created_at" title="注册时间" :width="166"><template #default="{ record }">{{ state.formatTime(record.created_at) }}</template></a-table-column>
      <a-table-column key="username" data-index="username" title="用户名"  ellipsis />
      <a-table-column key="available_points" title="可用积分" :width="96"><template #default="{ record }">{{ state.formatPoints(record.available_points) }}</template></a-table-column>
      <a-table-column key="remaining_effective_keys" title="有效 Key 剩余 / 10" :width="128"><template #default="{ record }">{{ formatBusinessNumber(record.remaining_effective_keys) }}</template></a-table-column>
      <a-table-column key="redeemed_activation_codes" title="已用激活码" :width="96"><template #default="{ record }">{{ formatBusinessNumber(record.redeemed_activation_codes) }}</template></a-table-column>
       <a-table-column key="actions" title="操作" fixed="right" :width="72"><template #default="{ record }"><TableAction label="查看用户详情" text="详情" tone="view" :disabled="state.busy" @click="state.viewUser(record)" /></template></a-table-column>
    </a-table>
    <a-button v-if="state.userCursor" class="more" :disabled="state.busy" @click="state.nextUsers">加载更多</a-button>
  </a-card>
  <a-drawer :open="!!state.selectedUser" :title="`用户详情 · ${state.selectedUser?.username || ''}`" width="min(720px, 100vw)" @close="state.closeUser">
    <template #extra><a-button type="primary" :disabled="state.busy" @click="state.openRecharge">手动充值</a-button></template>
    <template v-if="state.selectedUser">
      <a-descriptions bordered :column="{ xs: 1, sm: 2 }">
        <a-descriptions-item label="可用 / 预占积分">{{ state.formatPoints(state.selectedUser.available_points) }} / {{ state.formatPoints(state.selectedUser.reserved_points) }}</a-descriptions-item>
        <a-descriptions-item label="总充值积分（净额）">{{ state.selectedUser.total_recharged_points == null ? '—' : state.formatPoints(state.selectedUser.total_recharged_points) }}</a-descriptions-item>
        <a-descriptions-item label="剩余有效 Key 名额">{{ formatBusinessNumber(state.selectedUser.remaining_effective_keys) }} / 10</a-descriptions-item>
        <a-descriptions-item label="已用激活码">{{ formatBusinessNumber(state.selectedUser.redeemed_activation_codes) }} 张</a-descriptions-item>
        <a-descriptions-item label="注册时间">{{ state.formatTime(state.selectedUser.created_at) }}</a-descriptions-item>
      </a-descriptions>
      <AdminUserKeys v-if="state.profile?.id" :api="state.api" :operator-id="state.profile.id" :user-id="state.selectedUser.id" />
      <a-divider>充值记录</a-divider>
      <a-alert v-if="state.userRechargeError" :message="state.userRechargeError" type="error" show-icon class="wallet-note">
        <template #action><a-button size="small" :disabled="state.busy" @click="state.refreshUserRecharges">重新加载</a-button></template>
      </a-alert>
      <a-table :data-source="state.userRecharges" :loading="state.busy" :pagination="false" row-key="id" :scroll="{ x: 728 }" size="small" :locale="{ emptyText: state.userRechargeError ? '充值记录暂不可用' : '暂无充值记录' }" table-layout="fixed">
        <a-table-column key="created_at" title="时间" :width="166"><template #default="{ record }">{{ state.formatTime(record.created_at) }}</template></a-table-column>
        <a-table-column key="points" title="积分" :width="96"><template #default="{ record }">{{ state.formatPoints(record.points) }}</template></a-table-column>
        <a-table-column key="source" title="来源" :width="88"><template #default="{ record }">{{ record.source === 'manual_recharge' ? '人工充值' : record.source === 'point_code_recharge' ? '充值码兑换' : record.source }}</template></a-table-column>
        <a-table-column key="reason" title="备注" ellipsis><template #default="{ record }"><span class="recharge-note">{{ record.reason || '—' }}</span></template></a-table-column>
        <a-table-column key="reversal" title="冲正" :width="200"><template #default="{ record }"><span v-if="record.reversal">已扣回 {{ state.formatPoints(record.reversal.recovered_points) }}，未追回 {{ state.formatPoints(record.reversal.unrecovered_points) }}</span><span v-else>—</span></template></a-table-column>
      </a-table>
      <a-button v-if="state.userRechargeCursor" class="more" :disabled="state.busy" @click="state.moreUserRecharges">加载更多充值记录</a-button>
      <a-divider>用户激活码</a-divider>
      <p class="muted">完整激活码保存在运营库存；有效会员续期按顺序排队。</p>
      <a-form layout="vertical" @submit.prevent="state.bindUserActivation">
        <a-row :gutter="12" align="bottom"><a-col :xs="24" :sm="12"><a-form-item label="期限"><a-select :dropdown-match-select-width="false" v-model:value="state.userActivationDuration"><a-select-option value="1d">1 天</a-select-option><a-select-option value="7d">7 天</a-select-option><a-select-option value="1mo">1 个月</a-select-option><a-select-option value="1y">1 年</a-select-option></a-select></a-form-item></a-col>
        <a-col :xs="24" :sm="12"><a-form-item><a-button type="primary" html-type="submit" :loading="state.busy">生成并绑定</a-button></a-form-item></a-col></a-row>
      </a-form>
      <a-alert v-if="state.boundActivationCode" type="success" show-icon class="fresh-secret"><template #message>完整激活码已保存至运营库存，请安全保管</template><template #description><CredentialValue :value="state.boundActivationCode" label="完整激活码" /></template></a-alert>
      <h3 class="user-activation-heading">该用户激活记录</h3>
      <a-table :data-source="state.userActivations" :loading="state.busy && !state.userActivations.length" :pagination="false" row-key="ID" :scroll="state.userActivations.length ? { x: 714 } : undefined" table-layout="fixed">
        <template #emptyText>{{ state.busy ? '正在读取…' : '暂无激活记录' }}</template>
        <a-table-column key="RedeemedAt" title="兑换时间" :width="166"><template #default="{ record }">{{ state.formatTime(record.RedeemedAt) }}</template></a-table-column>
        <a-table-column key="CodePrefix" data-index="CodePrefix" title="码前缀"  ellipsis />
        <a-table-column key="Duration" data-index="Duration" title="期限" :width="76" />
        <a-table-column key="EffectiveAt" title="生效时间" :width="166"><template #default="{ record }">{{ state.formatTime(record.EffectiveAt) }}</template></a-table-column>
        <a-table-column key="ExpiresAt" title="到期时间" :width="166"><template #default="{ record }">{{ state.formatTime(record.ExpiresAt) }}</template></a-table-column>
      </a-table>
      <a-button v-if="state.userActivationHasMore" class="more" :disabled="state.busy" @click="state.moreUserActivations">加载更多激活记录</a-button>
    </template>
  </a-drawer>
  <a-modal :open="state.rechargeOpen" title="手动充值" :closable="!state.busy" :mask-closable="!state.busy" :keyboard="!state.busy" @cancel="state.closeRecharge">
    <p>充值账户：<strong>{{ state.selectedUser?.username }}</strong></p>
    <p class="muted">人工积分充值不代表实际付款。</p>
    <a-form id="user-recharge" layout="vertical" @submit.prevent="state.recharge">
      <a-form-item label="充值积分" required><a-input v-model:value="state.rechargePoints" inputmode="decimal" :disabled="state.busy" /></a-form-item>
      <a-form-item label="备注" required><a-textarea v-model:value="state.rechargeReason" :rows="3" :disabled="state.busy" /></a-form-item>
    </a-form>
    <template #footer><a-button type="primary" html-type="submit" form="user-recharge" :loading="state.busy">确认充值</a-button></template>
  </a-modal>
</template>

<style scoped>
.user-activation-heading { margin: 16px 0 12px; font-size: 14px; font-weight: 600; }
.recharge-note { white-space: pre-wrap; overflow-wrap: anywhere; }
</style>
