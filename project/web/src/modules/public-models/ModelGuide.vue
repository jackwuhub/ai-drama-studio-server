<script setup lang="ts">
import { computed, ref } from 'vue'
import { BookOutlined } from '@ant-design/icons-vue'
import type { PublicModel } from '../../api/types'
import { guideCategories, guideGateway, guideModel, guideRequestParams } from './guide-examples'
import { supplierCopy } from './presentation'

const props = defineProps<{ model?: PublicModel; publicId?: string }>()
const open = ref(false)
const gateway = guideGateway(import.meta.env.VITE_MODEL_GATEWAY_URL, typeof window === 'undefined' || import.meta.env.VITE_API_MODE === 'mock' ? undefined : window.location.origin)
const detail = computed(() => props.model ? guideModel(props.model, text =>
  supplierCopy.test(text) || /https?:\/\/|\bbearer\b|ads_sk_|\bsk-/i.test(text) ? '' : text.slice(0, 80)) : undefined)
const hasAsync = computed(() => detail.value?.routes.some(route => route.async))
</script>

<template>
  <template v-if="!model">
    <a-button @click="open = true"><BookOutlined aria-hidden="true" /> API 使用文档</a-button>
    <a-modal v-model:open="open" title="API 使用文档" :footer="null" width="min(880px, calc(100vw - 32px))">
      <div class="guide-content guide-document">
       <div class="guide-intro">
        <p>确认会员有效、积分充足；在「API Key」创建平台凭证，并把要用的模型加入白名单。用平台 Key（<code>Authorization: Bearer</code>）请求 <code>GET /v1/models</code>，确认可访问的模型 ID，不要用展示名称。</p>
        <dl class="guide-address">
          <dt>网关根地址 · Claude / Gemini SDK</dt><dd><code>{{ gateway.root }}</code></dd>
          <dt>OpenAI 兼容 Base URL</dt><dd><code>{{ gateway.root }}/v1</code></dd>
        </dl>
        <p v-if="gateway.placeholder" role="note" class="guide-warning"><strong>百度域名仅为占位，不能调用。</strong>请先换成真实网关地址，切勿向占位地址发送真实 Key。</p>
        <p>手写 HTTP：用网关根地址拼完整路径，避免重复 <code>/v1</code>。</p>
        <p>这里是通用接入方式。不同模型的协议、参数、素材和数量并不相同；提交前请查看该模型的「支持的功能与字段」。</p>
      </div>
      <ul class="guide-categories">
        <li v-for="category in guideCategories" :key="category.label">
          <strong>{{ category.label }}</strong>
          <p><b>请求：</b>{{ category.request }}</p>
          <p v-if="category.label === '文字'">常见协议：<code>/v1/chat/completions</code>、<code>/v1/responses</code>、<code>/v1/messages</code> 或 Gemini 的 <code>/v1beta/models/{id}:generateContent</code>。协议和认证方式以模型详情为准。</p>
          <p v-if="category.label === '图片'">文生图用 JSON；OpenAI 兼容图片编辑用 multipart 上传原图；Gemini 图片使用原生 JSON。</p>
          <p v-if="category.label === '视频'"><code>POST /v1/videos</code> 支持 JSON 或 multipart。用本地文件时让客户端生成 boundary；单文件 20 MiB、整表单 24 MiB。收到任务 ID 后，用同一把 Key 查询 <code>GET /v1/videos/{id}</code>，就绪后加 <code>/content</code> 下载。</p>
          <dl class="guide-fields" :aria-label="`${category.label}常用请求参数`">
            <div v-for="field in guideRequestParams[category.label]" :key="field.key">
              <dt><code>{{ field.key }}</code><small>例：<code>{{ field.example }}</code></small></dt>
              <dd>{{ field.purpose }} <small v-if="field.condition">{{ field.condition }}</small></dd>
            </div>
          </dl>
        </li>
      </ul>
      </div>
    </a-modal>
  </template>
  <section v-else-if="detail" class="model-guide guide-content">
        <h3>支持的功能与字段</h3>
        <p v-if="publicId">请求模型：<code>{{ publicId }}</code></p>
        <div>
          <strong>{{ detail.category?.label ? `${detail.category.label}怎么请求` : '怎么请求' }}</strong>
          <ul v-if="detail.routes.length" class="guide-routes">
            <li v-for="route in detail.routes" :key="`${route.label}:${route.endpoint}`">
              <div><strong>{{ route.label }}</strong> <code>POST {{ route.endpoint }}</code></div>
              <p>{{ route.body }} <template v-if="route.auth">认证头：<code>{{ route.auth }}</code>。</template></p>
               <p v-if="route.streaming || route.async || (route.media && !route.fields.length)">
                <template v-if="route.streaming">支持流式（SSE）。</template>
                <template v-if="route.async">异步任务。</template>
                 <template v-if="route.media && !route.fields.length">素材：{{ route.media }}。</template>
               </p>
              <template v-if="route.fields.length">
                <dl class="guide-fields" aria-label="视频 JSON 参数">
                  <div v-for="field in route.fields" :key="field.key">
                    <dt><code>{{ field.key }}</code><small>例：<code>{{ field.example }}</code></small></dt>
                    <dd>{{ field.purpose }} <small v-if="field.condition">{{ field.condition }}</small></dd>
                  </div>
                </dl>
                <p v-if="route.fields.some(field => field.key === 'start_frame' || field.key === 'end_frame')">使用首帧／尾帧时，不要同时传其他图片、视频或音频素材。</p>
              </template>
            </li>
          </ul>
          <p v-else>该模型暂未公布接口，不建议猜测请求路径。</p>
        </div>
        <div>
          <strong>已公布参数与规格</strong>
          <dl v-if="detail.parameters.length" class="guide-parameters">
            <template v-for="parameter in detail.parameters" :key="parameter.key">
              <dt>{{ parameter.label }}</dt><dd>{{ parameter.value }}</dd>
            </template>
          </dl>
          <p v-else>该模型暂未公布额外参数。</p>
          <p v-if="hasAsync">保存平台返回的任务 ID，用同一把 Key 查询并获取结果；超时先查任务，不要重复提交。</p>
        </div>
  </section>
</template>

<style scoped>
.guide-fields { display: grid; gap: 0; margin: 10px 0; }
.guide-fields > div { display: grid; grid-template-columns: minmax(130px, 1fr) minmax(0, 2fr); gap: 8px; border-top: 1px solid var(--pro-line); padding: 8px 0; }
.guide-fields dt, .guide-fields dd { margin: 0; overflow-wrap: anywhere; }
.guide-fields small { display: block; margin-top: 3px; color: var(--pro-muted); }
@media (max-width: 540px) { .guide-fields > div { grid-template-columns: 1fr; gap: 3px; } }
</style>

<style scoped>
.model-guide { background: var(--pro-subtle); border: 1px solid var(--pro-line); border-radius: 12px; color: var(--pro-text); }
.model-guide h3 { margin: 0; }
.guide-document { max-height: min(70vh, 720px); overflow: auto; }
.guide-content { display: grid; gap: 12px; padding: 12px 15px; overflow-wrap: anywhere; }
.guide-content p { margin: 4px 0 0; color: var(--pro-muted); }
.guide-content .guide-warning { color: var(--pro-text); }
.guide-address, .guide-parameters { display: grid; grid-template-columns: minmax(0, max-content) minmax(0, 1fr); gap: 3px 12px; margin: 6px 0; }
.guide-address dd, .guide-parameters dd { margin: 0; }
.guide-address code { user-select: all; }
.guide-categories, .guide-routes { display: grid; gap: 8px; list-style: none; padding: 0; margin: 0; }
.guide-categories li, .guide-routes li { border-inline-start: 2px solid var(--pro-line); padding-inline: 10px; }
.guide-categories li > strong { color: var(--pro-primary); }
</style>
