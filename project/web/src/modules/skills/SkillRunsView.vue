<script setup lang="ts">
import { computed } from 'vue'
import { SKILL_RUN_PAGE_SIZE, type SkillRun } from '../../api/types'
import { formatBusinessNumber } from '../../shared/business-number.ts'
import type { WorkspaceState } from '../../workspace/use-workspace'
import SkillRunThumbnail from './SkillRunThumbnail.vue'
import { recordedSkillOptions, skillOptionIndex } from './run-options.ts'

const props = defineProps<{ state: WorkspaceState }>()

const stageLabels = new Map([
  ['outline', '大纲'], ['entities', '实体提取'], ['script', '剧本'], ['storyboard', '分镜'],
  ['derivatives', '衍生资产'], ['asset_prompt', '资产图提示词'], ['video_prompt', '视频提示词精修'],
])
const stageOptions = [{ value: '', label: '全部阶段' }, ...Array.from(stageLabels, ([value, label]) => ({ value, label }))]
const assetLabels = new Map([
  ['character', '角色'], ['scene', '场景'], ['prop', '道具'],
  ['character_derivative', '衍生角色'], ['scene_derivative', '衍生场景'], ['prop_derivative', '衍生道具'],
])
const sourceLabels = new Map([['builtin', '内置'], ['override', '覆盖'], ['uploaded', '上传']])
const pageNumber = computed(() => props.state.skillRunOffset / SKILL_RUN_PAGE_SIZE + 1)
const changeStage = (value: unknown) => props.state.loadSkillRuns(String(value))
const optionIndex = computed(() => skillOptionIndex(props.state.skillCatalog))
const skillOptions = (record: SkillRun) => recordedSkillOptions(record, optionIndex.value)
</script>

<template>
  <section aria-label="Skill 调用记录">
    <a-alert
      class="skill-run-note"
      message="记录表示 Skill 已解析成功且生成任务已提交，不代表模型最终生成成功。此处不展示输入正文或手册正文。"
      type="info"
      show-icon
    />
    <div class="skill-run-toolbar" data-workspace-reveal="filters">
      <label for="skill-run-stage">调用阶段</label>
      <a-select
        id="skill-run-stage"
        class="skill-run-stage"
        :value="state.skillRunStage"
        :options="stageOptions"
        :disabled="state.busy"
        @change="changeStage"
      />
    </div>
    <a-table
      :data-source="state.skillRunPage?.items ?? []"
      :loading="state.busy"
      :locale="{ emptyText: state.alert && !state.skillRunPage ? '记录加载失败，请刷新数据重试' : '暂无符合条件的调用记录' }"
      :pagination="false"
      size="small"
      :scroll="{ x: 826 }"
      row-key="job_id"
     table-layout="fixed">
      <a-table-column key="created_at" title="提交时间" :width="166">
        <template #default="{ record }">{{ state.formatTime(record.created_at) }}</template>
      </a-table-column>
      <a-table-column key="stage" title="阶段 / 资产类型" :width="120">
        <template #default="{ record }">
          <div>{{ stageLabels.get(record.stage) ?? record.stage }}</div>
          <div v-if="record.asset_kind" class="skill-run-meta">{{ assetLabels.get(record.asset_kind) ?? record.asset_kind }}</div>
        </template>
      </a-table-column>
      <a-table-column key="details" title="调用的 Skill">
        <template #default="{ record }">
          <ul v-if="record.option_ids?.length" class="run-options">
            <li v-for="option in skillOptions(record)" :key="option.id" :title="option.id">
              <SkillRunThumbnail :preview="option.preview" :api="state.api" />
              <span>{{ option.label }}</span>
            </li>
          </ul>
          <details v-if="record.manuals?.length" class="run-details" :open="!record.option_ids?.length || undefined">
            <summary>引用手册（{{ formatBusinessNumber(record.manuals.length) }}）</summary>
            <ul class="skill-run-manuals">
              <li v-for="(manual, index) in record.manuals" :key="index">
                <code class="skill-run-code">{{ manual.path }}</code>
                <div class="skill-run-meta">{{ sourceLabels.get(manual.source) ?? manual.source }} · 版本 {{ manual.revision }}<span v-if="manual.part"> · {{ manual.part }}</span></div>
              </li>
            </ul>
          </details>
          <span v-else-if="!record.option_ids?.length">—</span>
        </template>
      </a-table-column>
      <a-table-column key="job_id" title="任务编号" :width="260">
        <template #default="{ record }"><code class="skill-run-code">{{ record.job_id }}</code></template>
      </a-table-column>
    </a-table>
    <nav v-if="state.skillRunPage && (state.skillRunOffset || state.skillRunPage.has_more)" class="skill-run-pagination" aria-label="调用记录分页">
      <a-button :disabled="state.busy || !state.skillRunOffset" @click="state.turnSkillRunPage(-1)">上一页</a-button>
      <span aria-live="polite">第 {{ formatBusinessNumber(pageNumber) }} 页</span>
      <a-button :disabled="state.busy || !state.skillRunPage.has_more" @click="state.turnSkillRunPage(1)">下一页</a-button>
    </nav>
  </section>
</template>

<style scoped>
.skill-run-note { margin-bottom: 16px; }
.skill-run-toolbar { display: flex; align-items: center; flex-wrap: wrap; gap: 12px; margin-bottom: 16px; }
.skill-run-stage { width: 180px; max-width: 100%; }
.skill-run-pagination { display: flex; flex-wrap: wrap; align-items: center; justify-content: flex-end; gap: 12px; margin-top: 16px; }
.skill-run-code { overflow-wrap: anywhere; }
.run-options { display: flex; flex-wrap: wrap; gap: 6px; list-style: none; padding: 0; margin: 0; }
.run-options li { display: grid; justify-items: center; align-content: start; gap: 4px; inline-size: 90px; max-inline-size: 100%; min-inline-size: 0; padding: 5px; border: 1px solid var(--pro-line); border-radius: 6px; text-align: center; white-space: normal; overflow-wrap: anywhere; }
.run-options + .run-details { margin-top: 6px; }
.run-details summary { cursor: pointer; color: var(--pro-primary); }
.skill-run-meta { margin-top: 2px; color: var(--pro-muted); font-size: 12px; }
.skill-run-manuals { margin: 6px 0 0; padding: 0; list-style: none; }
.skill-run-manuals li + li { margin-top: 6px; }
</style>
