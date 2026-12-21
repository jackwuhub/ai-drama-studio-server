<script setup lang="ts">
import BusinessDatePicker from '../../components/BusinessDatePicker.vue'
import { formatBusinessNumber } from '../../shared/business-number.ts'
import type { WorkspaceState } from '../../workspace/use-workspace'
defineProps<{ state: WorkspaceState }>()
</script>
<template>
  <a-card title="直属邀请关系">
    <a-form layout="vertical" class="filter-form" @submit.prevent="state.queryAdminReferrals">
      <a-row :gutter="12" align="bottom">
        <a-col :xs="24" :lg="8"><a-form-item label="上游用户名"><a-input v-model:value="state.adminReferralFilters.upstream_username" placeholder="留空查看全部" /></a-form-item></a-col>
        <a-col :xs="24" :lg="6"><a-form-item label="绑定开始时间（UTC+8，含）"><BusinessDatePicker v-model:value="state.adminReferralFilters.from" show-time format="YYYY-MM-DD HH:mm" value-format="YYYY-MM-DDTHH:mm:ss" style="width:100%" /></a-form-item></a-col>
        <a-col :xs="24" :lg="6"><a-form-item label="绑定结束时间（UTC+8，不含）"><BusinessDatePicker v-model:value="state.adminReferralFilters.to" show-time format="YYYY-MM-DD HH:mm" value-format="YYYY-MM-DDTHH:mm:ss" style="width:100%" /></a-form-item></a-col>
        <a-col :xs="24" :lg="4"><a-form-item><a-button type="primary" html-type="submit" :loading="state.busy">查询</a-button></a-form-item></a-col>
      </a-row>
    </a-form>
    <a-empty v-if="!state.adminReferrals.length && !state.busy" description="暂无匹配记录" />
    <p v-if="state.adminReferrals.length" class="muted">本次已加载 {{ formatBusinessNumber(state.adminReferrals.length) }} 条{{ state.adminReferralCursor ? '，仍有更多可加载' : '，当前筛选结果已无更多可加载' }}</p>
    <a-collapse :active-key="Array.from(state.expandedReferralUpstreams)" class="referral-groups" @update:active-key="(keys: string | number | Array<string | number>) => state.expandedReferralUpstreams = new Set(Array.isArray(keys) ? keys.map(String) : keys == null ? [] : [String(keys)])">
      <a-collapse-panel v-for="group in state.groupedAdminReferrals" :key="group.upstream_user_id" :header="`${group.upstream_account} · 本次已加载 ${formatBusinessNumber(group.downstream.length)} 条直属下游`">
        <a-table :data-source="group.downstream" :pagination="false" row-key="downstream_user_id"><a-table-column key="downstream_account" data-index="downstream_account" title="下游账号" /><a-table-column key="bound_at" title="绑定时间"><template #default="{ record }">{{ state.formatTime(record.bound_at) }}</template></a-table-column></a-table>
      </a-collapse-panel>
    </a-collapse>
    <a-button v-if="state.adminReferralCursor" class="more" :disabled="state.busy" @click="state.nextAdminReferrals">加载更多</a-button>
  </a-card>
</template>
