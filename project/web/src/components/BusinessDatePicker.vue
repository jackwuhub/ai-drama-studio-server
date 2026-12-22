<script lang="ts">
import dayjs from 'dayjs'
import type { Dayjs } from 'dayjs'
import utc from 'dayjs/plugin/utc'
import generatePicker from 'ant-design-vue/es/date-picker/generatePicker'
import dayjsConfig from 'ant-design-vue/es/vc-picker/generate/dayjs'
import { toBusinessWallTime } from '../shared/business-time.ts'

dayjs.extend(utc)
const valueFormat = 'YYYY-MM-DDTHH:mm:ss'
const parse = (item: string | Dayjs, format: string) => dayjs.isDayjs(item) ? item : dayjs.utc(item, format, true)
// Use UTC-mode objects as wall-clock fields so calendar operations never inherit local DST.
const { DatePicker } = generatePicker<Dayjs>({
  ...dayjsConfig,
  getNow: () => dayjs.utc(toBusinessWallTime(Date.now())),
  getFixedDate: value => dayjs.utc(value, 'YYYY-M-DD'),
  toDate: (input, format) => Array.isArray(input) ? input.map(item => parse(item, format)) : parse(input, format),
  locale: {
    ...dayjsConfig.locale,
    parse: (_locale, text, formats) => {
      for (const format of formats) {
        const date = parse(text, format)
        if (date.isValid()) return date
      }
      return null as unknown as Dayjs // The stock Day.js adapter also returns null for invalid input.
    },
  },
})
</script>

<script setup lang="ts">
import { h, mergeProps, type InputHTMLAttributes } from 'vue'

const value = defineModel<string>('value', { default: '' })

// With show-time enabled, Ant only commits a parsed date or a click on its
// clear icon. An empty typed value must also clear the bound filter.
function clearEmptyInput(event: Event) {
  const input = event.target
  if (input instanceof HTMLInputElement && !input.value.trim()) value.value = ''
}
function renderInput(props: InputHTMLAttributes) {
  return h('input', mergeProps({ ...props }, { onInput: clearEmptyInput }))
}
</script>

<template>
  <DatePicker :value="value" :value-format="valueFormat" :input-render="renderInput" @update:value="value = typeof $event === 'string' ? $event : ''" />
</template>
