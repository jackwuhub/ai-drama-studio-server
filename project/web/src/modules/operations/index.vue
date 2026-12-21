<script setup lang="ts">
import { onMounted, ref } from 'vue'
import type { OperationLog } from '../../api'
import type { WorkspaceState } from '../../workspace/use-workspace'
import { formatBusinessTime } from '../../shared/business-time.ts'

const props = defineProps<{ state: WorkspaceState }>()
const rows = ref<OperationLog[]>([])
const cursor = ref('')
const loading = ref(false)
const error = ref('')
const account = ref('')
const submittedAccount = ref('')

const actions: Record<string, string> = {
  'auth.registered': '注册账号', 'auth.login': '登录', 'auth.logout': '退出登录', 'auth.password_changed': '修改密码',
  'operator.renamed': '修改运营账号名称', 'operator.created': '创建运营账号', 'operator.disabled': '删除运营账号',
  'invite_code.created': '创建邀请码', 'activation.redeemed': '兑换激活码', 'activation.created': '创建激活码',
  'activation.bound': '为用户签发激活码', 'wallet.recharged': '人工充值', 'wallet.reversed': '充值冲正',
  'api_key.created': '创建 API Key', 'api_key.paused': '暂停 API Key', 'api_key.resumed': '恢复 API Key', 'api_key.revoked': '删除 API Key', 'api_key.deleted': '删除 API Key',
  'api_key.models_updated': '修改 API Key 模型授权', 'api_key.admin_revealed': '查看用户 API Key 原文',
  'generation.submitted': '提交生成任务', 'generation.validated': '提交模型验证',
  'skill.created': '创建 Skill', 'skill.updated': '编辑 Skill', 'skill.published': '发布 Skill', 'skill.unpublished': '下架 Skill', 'skill.deleted': '删除 Skill',
  'skill_manual.category_created': '创建手册分类', 'skill_manual.document_created': '创建手册文档', 'skill_manual.document_updated': '编辑手册文档',
  'skill_manual.override_saved': '保存手册修改', 'skill_manual.override_deleted': '删除手册修改',
  'model.markup_updated': '更新模型加价', 'model.price_draft_saved': '保存定价草稿', 'model.offering_updated': '更新模型供应项',
  'model.public_description_updated': '修改模型公开说明',
  'model.catalog_synced': '同步模型目录', 'model.catalog_change_acknowledged': '确认上游模型变更', 'model.test_imported': '导入模型测试',
}
const outcomes = { succeeded: '成功', failed: '失败', denied: '拒绝' }

async function load() {
  if (loading.value) return
  loading.value = true
  error.value = ''
  try {
    const page = await props.state.api.adminOperationLogs(cursor.value, submittedAccount.value)
    rows.value.push(...page.items)
    cursor.value = page.next_cursor ?? ''
  } catch (failure) {
    error.value = failure instanceof Error ? failure.message : '无法加载操作记录'
  } finally {
    loading.value = false
  }
}

function search() {
  if (loading.value) return
  submittedAccount.value = account.value.trim()
  rows.value = []
  cursor.value = ''
  void load()
}

onMounted(load)
</script>

<template>
  <a-card title="运营操作记录">
    <a-form layout="vertical" class="filter-form" @submit.prevent="search">
      <a-row :gutter="12" align="bottom">
        <a-col :xs="24" :sm="16" :lg="10">
          <a-form-item label="运营账号"><a-input v-model:value="account" allow-clear maxlength="32" placeholder="留空查看全部运营记录" /></a-form-item>
        </a-col>
        <a-col :xs="24" :sm="8" :lg="4">
          <a-form-item><a-button type="primary" html-type="submit" :loading="loading">查询</a-button></a-form-item>
        </a-col>
      </a-row>
    </a-form>
    <a-alert v-if="error" type="error" :message="error" show-icon>
      <template #action><a-button size="small" @click="load">重试</a-button></template>
    </a-alert>
    <a-table :data-source="rows" :loading="loading" row-key="id" :pagination="false" :scroll="{ x: 780 }">
      <template #emptyText>暂无操作记录</template>
      <a-table-column title="时间" key="occurred_at">
        <template #default="{ record }">{{ formatBusinessTime(record.occurred_at) }}</template>
      </a-table-column>
      <a-table-column title="运营账号" key="actor">
        <template #default="{ record }">{{ record.actor_account || record.actor_id || '—' }}</template>
      </a-table-column>
      <a-table-column title="操作" key="action">
        <template #default="{ record }">{{ actions[record.action] ?? record.action }}</template>
      </a-table-column>
      <a-table-column title="关联 ID" key="resource_id">
        <template #default="{ record }"><span class="muted">{{ record.resource_id || '—' }}</span></template>
      </a-table-column>
      <a-table-column title="结果" key="outcome">
        <template #default="{ record }">
          <a-tag :color="record.outcome === 'succeeded' ? 'green' : 'red'">{{ outcomes[record.outcome as keyof typeof outcomes] }}</a-tag>
        </template>
      </a-table-column>
    </a-table>
    <a-button v-if="cursor && !error" class="more" :loading="loading" @click="load">加载更多</a-button>
  </a-card>
</template>
