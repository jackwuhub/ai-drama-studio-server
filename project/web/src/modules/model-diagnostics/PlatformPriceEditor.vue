<script setup lang="ts">
import { computed, ref } from 'vue'
import type { PricingRule, UpstreamModelType } from '../../api/types'
import type { ModelCapability } from '../../api/model-templates'
import { markedPrice } from './statement-price'

const props = defineProps<{ modelType: UpstreamModelType; rule: PricingRule;
  disabled: boolean; capabilities: ModelCapability[]; markupPercent: string; active?: boolean; showErrors?: boolean }>()
const emit = defineEmits<{ 'update:rule': [value: PricingRule]; suggest: [value: PricingRule] }>()
const units = computed(() => props.modelType === 'text' ? [{ value: 'token', label: '按 Token' }, { value: 'request', label: '按次' }]
  : props.modelType === 'video' ? [{ value: 'second', label: '按秒' }, { value: 'request', label: '按次' }]
  : [{ value: 'request', label: '按次' }])
const fields = computed(() => props.rule.unit === 'token'
  ? (props.rule.per_1000_uncached_input !== undefined
    ? ['per_1000_uncached_input', 'per_1000_output', 'per_1000_cache_read', 'per_1000_cache_write'] as const
    : ['per_1000000_input', 'per_1000000_output'] as const)
  : props.rule.unit === 'second' ? ['per_second'] as const : props.rule.unit === 'image' ? ['per_image'] as const : ['per_request'] as const)
const labels: Record<string, string> = { per_request: '每次', per_image: '每张', per_second: '每秒',
  per_1000000_input: '每百万输入 Token', per_1000000_output: '每百万输出 Token',
  per_1000_uncached_input: '每千未缓存输入 Token', per_1000_output: '每千输出 Token',
  per_1000_cache_read: '每千缓存读取 Token', per_1000_cache_write: '每千缓存写入 Token' }
const tokenCache = computed(() => props.rule.per_1000_uncached_input !== undefined)
const conversionError = ref('')
const tokenRows = computed(() => fields.value.map(field => ({
  field, label: labels[field].replace(/^每(?:百万|千)/, '').replace(/ Token$/, ''),
  rate: props.rule[field] ?? '',
  fallback: field === 'per_1000_cache_read' || field === 'per_1000_cache_write'
    ? props.rule.per_1000_uncached_input ?? '' : '',
})))
const tokenColumns = computed(() => [
  { title: '计费项目', key: 'label', width: 140 },
  { title: '上游参考价（元' + (tokenCache.value ? ' / 千 Token）' : ' / 百万 Token）'), key: 'rate', width: 230 },
  { title: '平台售价（积分）', key: 'sale', width: 180 },
])
function saleRate(rate?: string, precision = 6) {
  return markedPrice(rate, props.markupPercent.trim(), precision) ?? '—'
}
const saleSummary = computed(() => {
  const precision = tokenCache.value ? 6 : props.rule.unit === 'token' ? 14 : 6
  const scale = 10n ** 14n
  function amount(rate?: string): bigint | undefined {
    const marked = markedPrice(rate, props.markupPercent.trim(), precision)
    if (marked === undefined) return
    const [whole, fraction = ''] = marked.split('.')
    return BigInt(whole!) * scale + BigInt(fraction.padEnd(14, '0'))
  }
  function format(n: bigint) {
    const fraction = (n % scale).toString().padStart(14, '0').replace(/0+$/, '')
    return (n / scale).toString() + (fraction ? '.' + fraction : '')
  }
  const unit = props.rule.unit === 'token' ? (tokenCache.value ? '千 Token' : '百万 Token') : unitLabel.value
  function range(low: bigint, high: bigint) {
    return `${format(low)}${low === high ? '' : '–' + format(high)} 积分 / ${unit}`
  }
  const missing = '填写价格后显示汇总'
  if (props.rule.unit === 'token') {
    const values = tokenRows.value.map(row => amount(row.rate || row.fallback))
    if (!values.length || values.some(v => v === undefined)) return missing
    const valid = values as bigint[]
    return range(valid.reduce((a, b) => a < b ? a : b), valid.reduce((a, b) => a > b ? a : b))
  }
  if (props.rule.media_prices?.rows.length) {
    const values = props.rule.media_prices.rows.map(row => amount(row.rate))
    if (values.some(v => v === undefined)) return missing
    const valid = values as bigint[]
    return range(valid.reduce((a, b) => a < b ? a : b), valid.reduce((a, b) => a > b ? a : b))
  }
  const field = props.rule.unit === 'second' ? 'per_second' : props.rule.unit === 'image' ? 'per_image' : 'per_request'
  const base = amount(props.rule[field])
  if (base === undefined) return missing
  let low = base, high = base
  for (const dimension of additions.value) {
    if (dimension.field === 'reference_video_seconds') {
      const rate = amount(dimension.rate)
      if (rate === undefined) return missing
      high += rate * 120n
    } else {
      const values = Object.values(dimension.rates ?? {}).map(rate => amount(rate))
      if (!values.length || values.some(v => v === undefined)) return missing
      const valid = values as bigint[]
      low += valid.reduce((a, b) => a < b ? a : b)
      high += valid.reduce((a, b) => a > b ? a : b)
    }
  }
  return range(low, high)
})

function convertTokenRate(value: string, scale: number, precision: number): string {
  if (!/^(0|[1-9][0-9]*)(\.[0-9]+)?$/.test(value)) return ''
  const [whole, fraction = ''] = value.split('.')
  if (fraction.length > 20) return ''
  const digits = BigInt(whole + fraction)
  const shift = scale + precision - fraction.length
  const divisor = shift < 0 ? 10n ** BigInt(-shift) : 1n
  if (digits % divisor !== 0n) return ''
  const scaled = digits / divisor * (shift > 0 ? 10n ** BigInt(shift) : 1n)
  const padded = scaled.toString().padStart(precision + 1, '0')
  return (padded.slice(0, -precision) + '.' + padded.slice(-precision)).replace(/\.?0+$/, '') || '0'
}
const dimensions = [{ value: 'resolution', label: '分辨率' }, { value: 'size', label: '尺寸' },
  { value: 'aspect_ratio', label: '比例' }, { value: 'quality', label: '质量' },
  { value: 'first_frame', label: '首帧' }, { value: 'last_frame', label: '尾帧' },
  { value: 'reference_image', label: '参考图片' }, { value: 'reference_audio', label: '参考音频' },
  { value: 'reference_video', label: '参考视频' }]
function materialDimension(name: string) {
  if (['image', 'start_frame', 'input_reference', 'first_frame_image', 'image_url'].includes(name)) return 'first_frame'
  if (name === 'end_frame') return 'last_frame'
  if (['images', 'reference_images', 'image_urls', 'reference_image_urls', 'style_references', 'element_references', 'image_reference'].includes(name)) return 'reference_image'
  if (['audios', 'audio_reference', 'audio_url', 'audio_urls', 'reference_audio_urls', 'reference_audios', 'audio_references'].includes(name)) return 'reference_audio'
  return ''
}
const presenceDimension = (field: string) => ['first_frame', 'last_frame', 'reference_image', 'reference_audio'].includes(field)
const configuredOptions = computed<Record<string, string[]>>(() => {
  const result: Record<string, string[]> = {}
  for (const capability of props.capabilities) {
    for (const field of capability.parameters) {
      if (!dimensions.some(d => d.value === field.name)) continue
      let values = field.options?.length ? field.options.map(String) : field.allowed_values?.map(String) ?? []
      if (!values.length && field.name === 'duration_seconds' && Number.isInteger(field.minimum) && Number.isInteger(field.maximum)) {
        const min = field.minimum!, max = field.maximum!, step = field.step ?? 1
        if (step > 0 && max >= min && (max - min) / step < 120)
          values = Array.from({ length: Math.floor((max - min) / step) + 1 }, (_, i) => String(min + i * step))
      }
      if (!values.length && field.default != null) values = [String(field.default)]
      result[field.name] = [...new Set([...(result[field.name] ?? []), ...values])]
    }
    if (props.modelType === 'video') {
      for (const input of capability.inputs) {
        const field = materialDimension(input.name)
        if (field) result[field] = ['false', 'true']
      }
    }
    if (props.modelType === 'video' && capability.inputs.some(input =>
      ['reference_videos', 'videos', 'video', 'video_url', 'input_video', 'video_urls', 'reference_video_urls', 'video_references'].includes(input.name)))
      result.reference_video = ['false', 'true']
  }
  return result
})
const selectedFields = computed(() => props.rule.media_prices?.fields ?? [])
function displayValue(field: string, value: string) {
  return field === 'reference_video' ? (value === 'true' ? '有参考视频' : '无参考视频')
    : field === 'duration_seconds' ? value + ' 秒' : value
}
type AdditiveDimension = NonNullable<PricingRule['additive_prices']>['dimensions'][number]
const additions = computed(() => props.rule.additive_prices?.dimensions ?? [])
const additionOptions = computed(() => [
  ...dimensions.filter(d => d.value !== 'reference_video' && configuredOptions.value[d.value]?.length),
  ...(configuredOptions.value.reference_video ? [{ value: 'reference_video_seconds', label: '参考视频时长' }] : []),
])
const displayedAdditions = computed<AdditiveDimension[]>(() => {
  const defaults = additionOptions.value.map(({ value: field }) => field === 'reference_video_seconds'
    ? { field, unit: 'second' as const, rate: '0' }
    : { field, unit: props.rule.unit, rates: Object.fromEntries(configuredOptions.value[field].map(value => [value, '0'])) })
  return [
    ...defaults.map(d => {
      const saved = additions.value.find(item => item.field === d.field)
      return saved ? { ...d, ...saved, ...(d.rates ? { rates: { ...d.rates, ...saved.rates } } : {}) } : d
    }),
    ...additions.value.filter(d => d.field !== 'duration_seconds' && !defaults.some(item => item.field === d.field)),
  ]
})
const unitLabel = computed(() => props.rule.unit === 'second' ? '秒' : props.rule.unit === 'image' ? '张' : '次')
const additionColumns = computed(() => [
  { title: '选项', key: 'value', width: 130 },
  { title: '附加参考价', key: 'rate', width: 180 },
  { title: '加价后积分', key: 'sale', width: 150 },
])
function saveAdditions(items: AdditiveDimension[]) {
  emit('update:rule', { ...props.rule, additive_prices: items.length ? { dimensions: items } : undefined })
}
function changeAddition(field: string, value: string, rate: string) {
  const updated = displayedAdditions.value.map(d => d.field !== field ? d : d.field === 'reference_video_seconds'
    ? { ...d, rate } : { ...d, rates: { ...d.rates, [presenceDimension(field) ? 'true' : value]: rate } })
  // Zero surcharges need no executable rule or reference-video download.
  const isZero = (s?: string) => s !== undefined && /^0(?:\.0+)?$/.test(s)
  saveAdditions([...updated.filter(d => d.field === 'reference_video_seconds'
    ? !isZero(d.rate) : !Object.values(d.rates ?? {}).every(isZero)),
    ...additions.value.filter(d => d.field === 'duration_seconds')])
}
function startAdditive() {
  const field = props.rule.unit === 'second' ? 'per_second' : props.rule.unit === 'image' ? 'per_image' : 'per_request'
  emit('update:rule', { unit: props.rule.unit, [field]: '' })
}
const additionRange = computed(() => {
  const baseField = props.rule.unit === 'second' ? 'per_second' : props.rule.unit === 'image' ? 'per_image' : 'per_request'
  const parse = (s?: string) => s !== undefined && /^(0|[1-9]\d*)(\.\d{1,6})?$/.test(s) && Number.isFinite(Number(s)) ? Number(s) : undefined
  const base = parse(props.rule[baseField])
  if (base === undefined) return
  let min = base, max = base
  for (const d of additions.value) {
    if (d.field === 'reference_video_seconds') {
      const rate = parse(d.rate)
      if (rate === undefined) return
      max += rate * 120
    } else {
      const rates = Object.values(d.rates ?? {}).map(parse)
      if (!rates.length || rates.some(v => v === undefined)) return
      min += Math.min(...rates as number[])
      max += Math.max(...rates as number[])
    }
  }
  const format = (n: number) => new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 6 }).format(n)
  return { min: format(min), max: format(max) }
})
const footerSummary = computed(() => {
  if (props.rule.unit === 'token') {
    const rows = tokenRows.value.map(row => {
      const rate = row.rate || row.fallback
      return `${row.label} ${rate ? rate : '—'}`
    })
    return `元 / ${tokenCache.value ? '千' : '百万'} Token · ${rows.join('，')}`
  }
  const media = props.rule.media_prices?.rows
  if (media?.length) {
    const rates = media.map(row => row.rate)
    if (rates.some(rate => rate === '—' || !rate || !Number.isFinite(Number(rate)))) return '填写价格后显示汇总'
    const numbers = rates.map(Number)
    const format = (n: number) => new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 6 }).format(n)
    return `${format(Math.min(...numbers))}–${format(Math.max(...numbers))} 元 / ${unitLabel.value}`
  }
  const range = additionRange.value
  if (!range) return '填写价格后显示汇总'
  return `${range.min === range.max ? range.min : `${range.min}–${range.max}`} 元 / ${unitLabel.value}` +
    (additions.value.some(d => d.field === 'reference_video_seconds') ? '（参考视频按 0–120 秒估算）' : '')
})
defineExpose({ footerSummary, saleSummary })
const priceColumns = computed(() => [
  ...selectedFields.value.map(field => ({ title: dimensions.find(d => d.value === field)?.label ?? field, key: field, width: 130 })),
  { title: '上游参考单价（元）', key: 'rate', width: 180 },
])
const tableRows = computed(() => (props.rule.media_prices?.rows ?? []).map((row, index) => ({ ...row, index })))
function updateUnit(unit: PricingRule['unit']) {
  emit('update:rule', unit === 'token' ? { unit, per_1000000_input: '', per_1000000_output: '' }
    : unit === 'second' ? { unit, per_second: '' } : unit === 'image' ? { unit, per_image: '' } : { unit: 'request', per_request: '' })
}
function setCachePricing(enabled: boolean) {
  conversionError.value = ''
  if (enabled) {
    const input = convertTokenRate(props.rule.per_1000000_input ?? '', -3, 6)
    const output = convertTokenRate(props.rule.per_1000000_output ?? '', -3, 6)
    if ((props.rule.per_1000000_input && !input) || (props.rule.per_1000000_output && !output)) {
      conversionError.value = '当前价格无法精确转换为每千 Token，请先调整输入和输出价格。'
      return
    }
    emit('update:rule', { unit: 'token',
      per_1000_uncached_input: input, per_1000_output: output,
      per_1000_cache_read: '', per_1000_cache_write: '' })
  } else {
    const input = convertTokenRate(props.rule.per_1000_uncached_input ?? '', 3, 14)
    const output = convertTokenRate(props.rule.per_1000_output ?? '', 3, 14)
    if ((props.rule.per_1000_uncached_input && !input) || (props.rule.per_1000_output && !output) ||
      [input, output].some(value => value.split('.')[0].length > 14)) {
      conversionError.value = '当前价格无法精确转换为每百万 Token，请先调整输入和输出价格。'
      return
    }
    emit('update:rule', { unit: 'token',
      per_1000000_input: input, per_1000000_output: output })
  }
}
function setRate(field: Exclude<keyof PricingRule, 'unit' | 'media_prices' | 'additive_prices'>, value: string) {
  emit('update:rule', { ...props.rule, [field]: value })
}
function updateRate(index: number, rate: string) {
  const media = props.rule.media_prices
  if (!media) return
  const rows = media.rows.map((row, i) => i === index ? { ...row, rate } : row)
  const rates = rows.map(row => row.rate).filter(value => /^\d+(\.\d{1,6})?$/.test(value))
  const ceiling = rates.reduce((a, b) => Number(a) >= Number(b) ? a : b, '0')
  const field = props.rule.unit === 'second' ? 'per_second' : props.rule.unit === 'image' ? 'per_image' : 'per_request'
  emit('update:rule', { ...props.rule, [field]: ceiling, media_prices: { ...media, rows } })
}
function rateInvalid(value: string, token = false, perMillion = false) {
  if (!props.showErrors) return false
  const valid = perMillion ? /^(0|[1-9][0-9]{0,13})(\.[0-9]{1,14})?$/.test(value)
    : /^(0|[1-9][0-9]*)(\.[0-9]{1,6})?$/.test(value)
  return !valid
}
const invalidTokenLabels = computed(() => tokenRows.value
  .filter(row => rateInvalid(row.rate || row.fallback, true, !tokenCache.value))
  .map(row => row.label))
const invalidMediaRates = computed(() => props.rule.media_prices?.rows.some(row => rateInvalid(row.rate, true)) ?? false)
</script>

<template>
  <div class="price-editor">
    <a-form layout="vertical" :disabled="disabled" class="price-form">
      <div class="price-settings">
        <a-form-item label="计费单位" html-for="platform-price-unit">
          <span v-if="modelType === 'image'">{{ rule.unit === 'image' ? '按张（原多张规则）' : '按次' }}</span>
          <a-select v-else id="platform-price-unit" :value="rule.unit" :options="units" @update:value="updateUnit" />
        </a-form-item>
      </div>
      <section v-if="rule.media_prices" class="dimension-section">
        <strong>已保存的组合价格</strong>
        <a-table :columns="priceColumns" :data-source="tableRows" row-key="index" :pagination="false"
          :scroll="{ x: Math.max(440, priceColumns.length * 130) }">
          <template #bodyCell="{ column, record }">
            <a-input v-if="column.key === 'rate'" :value="record.rate" inputmode="decimal" :disabled="disabled"
              :status="rateInvalid(record.rate, true) ? 'error' : undefined"
              :aria-label="`第 ${record.index + 1} 行单价`" @update:value="updateRate(record.index, $event)" />
            <span v-else>{{ displayValue(column.key, record.values[column.key] ?? '') }}</span>
          </template>
        </a-table>
        <p v-if="invalidMediaRates" class="field-error" role="status">请填写每行的有效单价。</p>
        <p class="muted">改用累计计价会清空当前组合价，请重新填写基础价和附加价。</p>
        <a-button :disabled="disabled" @click="startAdditive">重新配置累计价</a-button>
      </section>
      <section v-if="rule.unit === 'token'" class="token-prices" aria-label="Token 价格">
        <div class="token-heading">
          <strong>{{ tokenCache ? '每千 Token' : '每百万 Token' }}</strong>
          <a-checkbox :checked="tokenCache" :disabled="disabled" @update:checked="setCachePricing">单独配置缓存价格</a-checkbox>
        </div>
        <p v-if="conversionError" class="field-error" role="status">{{ conversionError }}</p>
        <a-table :columns="tokenColumns" :data-source="tokenRows" row-key="field" :pagination="false">
          <template #bodyCell="{ column, record }">
            <a-input v-if="column.key === 'rate'" :value="record.rate" inputmode="decimal" :disabled="disabled"
              :status="rateInvalid(record.rate || record.fallback, true, !tokenCache) ? 'error' : undefined"
              :aria-invalid="rateInvalid(record.rate || record.fallback, true, !tokenCache)"
              :aria-label="'上游参考价（元） · ' + labels[record.field]"
              :placeholder="record.fallback ? '同输入价' : '填写价格'" @update:value="setRate(record.field, $event)" />
            <span v-else-if="column.key === 'sale'">{{ saleRate(record.rate || record.fallback, tokenCache ? 6 : 14) }}</span>
            <span v-else>{{ record.label }}</span>
          </template>
        </a-table>
        <p v-if="invalidTokenLabels.length" class="field-error" role="status">请填写有效价格 · {{ invalidTokenLabels.join('、') }}</p>
      </section>
      <div v-else-if="!rule.media_prices" class="price-rates">
        <div v-for="field in fields" :key="field" class="price-rate">
          <a-form-item :html-for="'platform-price-' + field" :label="'上游参考价（元） · ' + labels[field]">
            <a-input :id="'platform-price-' + field" :value="rule[field]" inputmode="decimal"
              :status="rateInvalid(rule[field] ?? '', true) ? 'error' : undefined" placeholder="填写价格" @update:value="setRate(field, $event)" />
            <span v-if="rateInvalid(rule[field] ?? '', true)" class="field-error">请输入有效单价</span>
            <span class="muted">平台售价 {{ saleRate(rule[field]) }} 积分 / {{ unitLabel }}</span>
          </a-form-item>
        </div>
      </div>
      <section v-if="modelType !== 'text' && !rule.media_prices && (displayedAdditions.length || additions.length)" class="dimension-section">
        <strong>附加计费规则</strong>
        <p v-if="modelType === 'video' && rule.unit === 'second'" class="muted">成片时长按上方每秒价格累计。</p>
        <details v-if="additions.some(d => d.field === 'duration_seconds')">
          <summary>已有成片时长分档（保留生效）</summary>
          <p v-for="d in additions.filter(item => item.field === 'duration_seconds')" :key="d.field" class="muted">
            <span v-for="(rate, seconds) in d.rates" :key="seconds"> {{ seconds }} 秒：{{ rate }} </span>
          </p>
        </details>
        <details v-for="dimension in displayedAdditions" :key="dimension.field" class="addition-details">
          <summary>{{ dimension.field === 'reference_video_seconds' ? '参考视频时长' : dimensions.find(d => d.value === dimension.field)?.label }}</summary>
          <div class="addition-block">
          <template v-if="presenceDimension(dimension.field)">
            <a-form-item label="附加价格" :html-for="'material-rate-' + dimension.field">
              <a-input :id="'material-rate-' + dimension.field" :value="dimension.rates?.true ?? '0'" inputmode="decimal" :disabled="disabled"
                :status="rateInvalid(dimension.rates?.true ?? '0', true) ? 'error' : undefined"
                @update:value="changeAddition(dimension.field, 'true', $event)" />
            </a-form-item>
          </template>
          <template v-else-if="dimension.field === 'reference_video_seconds'">
            <a-form-item label="每秒附加价格" html-for="reference-second-rate">
              <a-input id="reference-second-rate" :value="dimension.rate" inputmode="decimal" :disabled="disabled"
                :status="rateInvalid(dimension.rate ?? '', true) ? 'error' : undefined" placeholder="填写每秒价格"
                @update:value="changeAddition(dimension.field, '', $event)" />
            </a-form-item>
            <p class="muted">按参考视频实际时长累计，每段向上取整到秒，合计最多 120 秒。</p>
          </template>
          <a-table v-else class="addition-table" :columns="additionColumns" table-layout="fixed"
            :data-source="Object.entries(dimension.rates ?? {}).map(([value, rate]) => ({ value, rate }))"
            row-key="value" :pagination="false">
            <template #bodyCell="{ column, record }">
              <a-input v-if="column.key === 'rate'" class="addition-rate-input" :value="record.rate" inputmode="decimal" :disabled="disabled"
                :aria-label="dimension.field + ' ' + record.value + ' 附加价格'"
                :status="rateInvalid(record.rate, true) ? 'error' : undefined" placeholder="填写附加价"
                @update:value="changeAddition(dimension.field, record.value, $event)" />
              <span v-else-if="column.key === 'sale'">{{ saleRate(record.rate) }}</span>
              <span v-else>{{ record.value }} </span>
            </template>
          </a-table>
          </div>
        </details>
      </section>
    </a-form>
  </div>
</template>

<style scoped>
.price-editor, .price-form, .price-rows { display:grid; gap:14px; min-width:0 }
.price-settings, .price-rates { display:grid; grid-template-columns:repeat(auto-fit, minmax(min(240px, 100%), 1fr)); gap:12px 16px; align-items:start }
.price-settings, .token-prices, .price-rates { width:100%; max-width:820px }
.price-settings:first-child { grid-template-columns:minmax(260px, 1.5fr) repeat(2, minmax(130px, 1fr)) }
.price-form :deep(.ant-form-item) { margin:0; min-width:0 }
.price-form :deep(.ant-input) { max-width:180px }
.price-form :deep(.ant-input-affix-wrapper) { max-width:180px }
.price-form :deep(.addition-rate-input) { max-width:140px }
.dimension-section, .selected-dimensions { display:grid; gap:14px; min-width:0 }
.addition-details > summary { cursor:pointer; color:var(--pro-text) }
.addition-details[open] > summary { margin-bottom:14px }
.dimension-actions { display:flex; flex-wrap:wrap; align-items:center; gap:8px 12px }
.addition-block, .addition-summary { display:grid; gap:14px; min-width:0 }
.addition-rate-input { width:140px; max-width:100% }
.addition-summary { gap:4px; padding:14px; background:var(--pro-subtle); border-radius:var(--pro-radius, 8px) }
.token-prices { display:grid; gap:14px; min-width:0 }
.token-heading { display:flex; flex-wrap:wrap; align-items:center; gap:8px 16px }
.price-number { font-variant-numeric:tabular-nums }
.field-error { color:var(--pro-danger); overflow-wrap:anywhere }
.token-prices p, .dimension-section p { margin:0 }
.price-rate { display:grid; gap:4px; min-width:0 }
.price-rate-note { overflow-wrap:anywhere }
@media (max-width:680px) {
  .price-settings:first-child { grid-template-columns:minmax(0, 1fr) }
}
</style>
