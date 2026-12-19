<script setup lang="ts">
import { CalendarOutlined, ClockCircleOutlined, KeyOutlined, SafetyCertificateOutlined, TagsOutlined } from '@ant-design/icons-vue'
import type { WorkspaceState } from '../../workspace/use-workspace'

defineProps<{ state: WorkspaceState }>()
const durations: Record<string, string> = { '1d': '1 天', '7d': '7 天', '1mo': '1 个月', '1y': '1 年' }
</script>
<template>
  <div class="membership-overview">
    <a-card class="membership-status" :aria-busy="state.busy && !state.membership">
      <section aria-labelledby="membership-status-heading">
        <div class="membership-caption">
          <SafetyCertificateOutlined aria-hidden="true" />
          <h2 id="membership-status-heading">会员状态</h2>
        </div>
        <a-skeleton v-if="state.busy && !state.membership" active :title="false" :paragraph="{ rows: 3 }" />
        <template v-else-if="state.membership">
          <div class="membership-state">
            <span class="membership-badge" :class="{ 'is-active': state.membership.active }">
              {{ state.membership.active ? '会员有效' : (state.membership.redeemed_count ? '会员已过期' : '尚未激活') }}
            </span>
            <p>{{ state.membership.active ? '可在当前会员有效期结束前兑换新码，延长有效期。' : '兑换激活码后即可开始新的会员有效期。' }}</p>
          </div>
          <dl class="membership-metrics">
            <div>
              <dt><CalendarOutlined aria-hidden="true" /> 连续有效截止</dt>
              <dd><time v-if="state.membership.expires_at" :datetime="state.membership.expires_at">{{ state.formatTime(state.membership.expires_at) }}</time><span v-else>—</span></dd>
            </div>
            <div>
              <dt><TagsOutlined aria-hidden="true" /> 已兑换码数</dt>
              <dd>{{ state.membership.redeemed_count }} <span class="metric-unit">个</span></dd>
            </div>
          </dl>
        </template>
        <p v-else class="membership-unavailable">暂未获取到会员状态。</p>
      </section>
    </a-card>

    <a-card class="membership-redeem">
      <section aria-labelledby="membership-redeem-heading">
        <div class="membership-caption">
          <KeyOutlined aria-hidden="true" />
          <h2 id="membership-redeem-heading">兑换激活码</h2>
        </div>
        <a-form layout="vertical" @submit.prevent="state.redeem">
          <a-form-item label="激活码" html-for="membership-activation-code">
            <a-input id="membership-activation-code" v-model:value="state.activationCode" size="large" autocomplete="off" autocapitalize="off" :spellcheck="false" placeholder="请输入完整激活码" />
          </a-form-item>
          <a-button type="primary" html-type="submit" :loading="state.busy" size="large" block>立即兑换</a-button>
        </a-form>
        <div class="redemption-guide">
          <ClockCircleOutlined aria-hidden="true" />
          <p><strong>生效规则</strong><br />未激活或已过期时，兑换后立即生效；会员仍有效时，新期限从当前连续有效期结束后开始。</p>
        </div>
      </section>
    </a-card>
  </div>

  <a-card class="membership-history">
    <template #title><h2>我的激活记录</h2></template>
    <template #extra><span v-if="state.redemptions.length" class="history-count" role="status">已加载 {{ state.redemptions.length }} 条</span></template>
    <a-table v-if="state.redemptions.length" :data-source="state.redemptions" :pagination="false" row-key="ID" :scroll="{ x: 720 }">
      <a-table-column key="CodePrefix" data-index="CodePrefix" title="码前缀"><template #default="{ text }"><code class="redemption-prefix">{{ text }}</code></template></a-table-column>
      <a-table-column key="Duration" data-index="Duration" title="期限"><template #default="{ text }">{{ durations[text] ?? text }}</template></a-table-column>
      <a-table-column key="RedeemedAt" title="兑换时间"><template #default="{ record }"><time :datetime="record.RedeemedAt">{{ state.formatTime(record.RedeemedAt) }}</time></template></a-table-column>
      <a-table-column key="EffectiveAt" title="生效时间"><template #default="{ record }"><time :datetime="record.EffectiveAt">{{ state.formatTime(record.EffectiveAt) }}</time></template></a-table-column>
      <a-table-column key="ExpiresAt" title="到期时间"><template #default="{ record }"><time :datetime="record.ExpiresAt">{{ state.formatTime(record.ExpiresAt) }}</time></template></a-table-column>
    </a-table>
    <a-skeleton v-else-if="state.busy" active :title="false" :paragraph="{ rows: 2 }" />
    <a-empty v-else description="暂无兑换记录，成功兑换后将在此显示。" />
    <a-button v-if="state.redemptionHasMore" class="more" :loading="state.busy" :disabled="state.busy" @click="state.moreRedemptions">加载更多激活记录</a-button>
  </a-card>
</template>

<style scoped>
.membership-overview { display: grid; grid-template-columns: minmax(0, 1.25fr) minmax(0, 1fr); gap: 16px; }
.membership-overview :deep(.ant-card-body) { padding: 22px; }
.membership-status.ant-card { color: var(--pro-on-hero); border-color: var(--pro-hero-line); background: var(--pro-hero-bg); }
.membership-status :deep(.ant-skeleton-paragraph > li) { background: var(--pro-hero-line); }
.membership-caption { display: flex; align-items: center; gap: 10px; }
.membership-caption h2, .membership-history h2 { margin: 0; color: var(--pro-text); font-size: 14px; font-weight: 650; }
.membership-caption .anticon { display: grid; flex: 0 0 34px; place-items: center; width: 34px; height: 34px; border-radius: 9px; color: var(--pro-primary); background: var(--pro-tint); font-size: 16px; }
.membership-status h2 { color: var(--pro-on-hero); }
.membership-status .membership-caption .anticon { color: var(--pro-on-hero); background: var(--pro-hero-panel); }
.membership-state { margin-top: 16px; }
.membership-badge { display: inline-flex; align-items: center; gap: 7px; padding: 3px 10px; border: 1px solid var(--pro-hero-line); border-radius: 999px; color: var(--pro-on-hero); background: var(--pro-hero-panel); font-size: 12px; font-weight: 650; }
.membership-badge::before { width: 6px; height: 6px; border-radius: 50%; background: currentColor; content: ''; }
.membership-badge.is-active { color: var(--pro-hero-highlight); }
.membership-state p, .membership-status .membership-unavailable { margin: 7px 0 0; color: var(--pro-on-hero-muted); }
.membership-metrics { display: grid; grid-template-columns: minmax(0, 1.5fr) minmax(0, 1fr); gap: 12px; margin: 16px 0 0; }
.membership-metrics > div { padding: 12px; border: 1px solid var(--pro-hero-line); border-radius: 9px; background: var(--pro-hero-panel); }
.membership-metrics dt { color: var(--pro-on-hero-muted); font-size: 12px; }
.membership-metrics dd { margin: 5px 0 0; color: var(--pro-on-hero); font-size: 17px; font-weight: 650; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.metric-unit { font-size: 12px; font-weight: 400; }
.membership-redeem form { margin-top: 12px; }
.redemption-guide { display: flex; align-items: baseline; gap: 8px; margin-top: 14px; padding: 9px 12px; border: 1px solid var(--pro-line); border-radius: 8px; background: var(--pro-subtle); }
.redemption-guide .anticon { color: var(--pro-primary); }
.redemption-guide p { margin: 0; font-size: 12px; }
.redemption-guide strong { color: var(--pro-text); }
.history-count { color: var(--pro-muted); font-size: 12px; }
.redemption-prefix { padding: 3px 7px; border-radius: 5px; color: var(--pro-primary); background: var(--pro-tint); }
.membership-history time { font-variant-numeric: tabular-nums; }

@media (max-width: 1100px) {
  .membership-overview { grid-template-columns: minmax(0, 1fr); }
}
@media (max-width: 480px) {
  .membership-overview :deep(.ant-card-body) { padding: 16px; }
  .membership-metrics { grid-template-columns: minmax(0, 1fr); gap: 8px; }
}
</style>
