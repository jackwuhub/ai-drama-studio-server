<script setup lang="ts">
import { computed, onBeforeUnmount, reactive, watch } from 'vue'
import BusinessDatePicker from '../../components/BusinessDatePicker.vue'
import type { WorkspaceState } from '../../workspace/use-workspace'
import ReferralMap from './ReferralMap.vue'
import { createReferralMap, mergeReferralEdges } from './referral-map'
import { readReferralTreePage, type ReferralTreeNode } from './referral-tree'

const props = defineProps<{ state: WorkspaceState }>()
const graph = reactive(createReferralMap())
const completeGraph = computed(() => !props.state.adminReferralCursor && !props.state.submittedReferralFilters.upstream_username)
let treeRequest = new AbortController()
let readOffset = 0

function resetTree() {
  treeRequest.abort()
  treeRequest = new AbortController()
  graph.nodes.clear()
  graph.parents.clear()
  readOffset = 0
}

watch([() => props.state.adminReferralQueryRevision, () => props.state.adminReferrals.length], ([revision, length], old) => {
  if (!old || revision !== old[0] || length < readOffset) resetTree()
  if (length === readOffset) return
  const newParents = mergeReferralEdges(graph, props.state.adminReferrals.slice(readOffset))
  readOffset = length
  for (const id of newParents) {
    const node = graph.nodes.get(id)!
    if (!graph.parents.has(id) && !node.loaded && !node.loading && !node.error) node.expanded = true
  }
}, { immediate: true })
onBeforeUnmount(() => treeRequest.abort())

function readTreePage(node: ReferralTreeNode) {
  return readReferralTreePage(node, props.state.readAdminReferralBranch, treeRequest.signal, props.state.explain,
    items => mergeReferralEdges(graph, items))
}

function toggleBranch(node: ReferralTreeNode) {
  node.expanded = !node.expanded
  if (node.expanded && !completeGraph.value && !node.loaded && !node.children.length) void readTreePage(node)
}

async function readRechargedPoints(id: string, signal: AbortSignal) {
  try {
    const user = await props.state.api.adminUser(id, signal)
    const points = user.total_recharged_points
    return user.id === id && points != null ? props.state.formatPoints(points) : undefined
  } catch (error) {
    if (!signal.aborted) throw new Error(props.state.explain(error))
  }
}
</script>

<template>
  <section class="referral-panel" aria-label="邀请关系">
    <a-card class="referral-filters" title="邀请关系筛选" data-workspace-reveal="surface">
      <a-form layout="vertical" class="filter-form" @submit.prevent="state.queryAdminReferrals">
        <a-row :gutter="12" align="bottom">
          <a-col :xs="24" :sm="24" :xl="7">
            <a-form-item label="上游用户名" html-for="referral-username">
              <a-input id="referral-username" v-model:value="state.adminReferralFilters.upstream_username" placeholder="留空查看全部" allow-clear />
            </a-form-item>
          </a-col>
          <a-col :xs="24" :sm="10" :xl="7">
            <a-form-item label="绑定开始时间" html-for="referral-from">
              <BusinessDatePicker id="referral-from" v-model:value="state.adminReferralFilters.from" show-time format="YYYY-MM-DD HH:mm" value-format="YYYY-MM-DDTHH:mm:ss" placeholder="不限开始时间" />
            </a-form-item>
          </a-col>
          <a-col :xs="24" :sm="10" :xl="7">
            <a-form-item label="绑定结束时间" html-for="referral-to">
              <BusinessDatePicker id="referral-to" v-model:value="state.adminReferralFilters.to" show-time format="YYYY-MM-DD HH:mm" value-format="YYYY-MM-DDTHH:mm:ss" placeholder="不限结束时间" />
            </a-form-item>
          </a-col>
          <a-col :xs="24" :sm="4" :xl="3">
            <a-form-item><a-button class="referral-query" type="primary" html-type="submit" :loading="state.busy">查询</a-button></a-form-item>
          </a-col>
        </a-row>
      </a-form>
    </a-card>

    <div class="referral-map-surface" data-workspace-reveal="surface" :data-workspace-surface-pending="state.busy ? '' : undefined">
      <ReferralMap :key="state.adminReferralQueryRevision" :graph="graph" :busy="state.busy" :error="!!state.alert"
        :has-more="!!state.adminReferralCursor" :complete="completeGraph" :format-time="state.formatTime" :read-recharged-points="readRechargedPoints"
        @toggle="toggleBranch" @read-page="readTreePage" @open-user="state.openReferralUser" @load-more="state.nextAdminReferrals" />
    </div>
  </section>
</template>

<style scoped>
.referral-panel {
  container: referral-panel / inline-size;
  display: grid;
  grid-template-rows: auto minmax(280px, 1fr);
  gap: var(--pro-section-gap);
  padding-block: var(--workspace-content-top);
  padding-inline: var(--workspace-content-inline);
  min-width: 0;
  min-height: 0;
}
.referral-filters { min-width: 0; }
.referral-filters :deep(.filter-form) { margin: 0; }
.referral-map-surface { display: grid; grid-template: minmax(0, 1fr) / minmax(0, 1fr); }
</style>
