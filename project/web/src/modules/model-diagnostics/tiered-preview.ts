import type { UpstreamCatalogModel } from '../../api/types.ts'

const referenceTokens = 1_000_000

export function tieredPriceGroups(model: UpstreamCatalogModel) {
  const declared = Array.isArray(model.upstream_spec.enable_groups)
    ? model.upstream_spec.enable_groups.filter((value): value is string => typeof value === 'string') : []
  const rates = model.upstream_spec.group_ratios
  const known = typeof rates === 'object' && rates && !Array.isArray(rates) ? rates as Record<string, unknown> : {}
  const grouped = new Map((model.channel_prices ?? []).map(item => [item.group, item.group_ratio]))
  const names = declared.length ? [...new Set(declared)] : [...new Set([...Object.keys(known), ...grouped.keys()])]
  return names.filter(name => name !== 'auto').map(name => {
    const raw = grouped.get(name) ?? known[name]
    const ratio = typeof raw === 'number' || (typeof raw === 'string' && /^(?:0|[1-9]\d*)(?:\.\d+)?$/.test(raw)) ? Number(raw) : NaN
    return { name, ratio, known: Number.isFinite(ratio) && ratio > 0 }
  })
}

export interface TieredPreviewRates {
  label: string
  input: number
  output: number
  cacheRead: number
  cacheWrite: number
}

type Branch = 'lower' | 'upper'

export interface TieredPreview {
  threshold: number
  comparison: '<' | '<='
  referenceTokens: number
  serviceTier: string
  serviceMultiplier: number
  serviceTiers: ReadonlyArray<{ value: string; multiplier: number }>
  example: {
    branch: Branch
    length: number
    inputTokens: number
    outputTokens: number
    cacheReadTokens: number
    cacheWriteTokens: number
    repetitions: number
    totalTokens: number
  }
  rows: ReadonlyArray<{
    group: string
    ratio: number
    lower: TieredPreviewRates
    upper: TieredPreviewRates
    example: { perRequest: number; total: number }
  }>
}

const unsupported = Symbol('Unsupported AICost preview expression')
const whitespace = /^[ \t\r\n]*/

// Only the catalog's observed GPT grammar: a parenthesized len ternary, two
// labeled linear rates, and optional multiplicative service_tier ternaries.
// Match an entire expression, never execute it. New variables, operations,
// services, escape syntax, and parameter names fail closed.
function parse(expression: string) {
  let remaining = expression
  function take(pattern: RegExp): string {
    remaining = remaining.replace(whitespace, '')
    const match = pattern.exec(remaining)
    if (!match) throw unsupported
    remaining = remaining.slice(match[0].length)
    return match[0]
  }
  function decimal(): number {
    // Bounded plain decimals, without exponent, sign or numeric separators.
    return Number(take(/^(?:0|[1-9][0-9]{0,11})(?:\.[0-9]{1,12})?/))
  }
  function rate(variable: RegExp) {
    take(variable)
    take(/^\*/)
    return decimal()
  }
  function tier(): TieredPreviewRates {
    take(/^tier/)
    take(/^\(/)
    const label = take(/^"[\p{L}\p{N}_-]{1,48}"/u).slice(1, -1)
    take(/^,/)
    const input = rate(/^p/)
    take(/^\+/)
    const output = rate(/^c/)
    take(/^\+/)
    const cacheRead = rate(/^cr/)
    take(/^\+/)
    const cacheWrite = rate(/^cc/)
    take(/^\)/)
    return { label, input, output, cacheRead, cacheWrite }
  }
  take(/^\(/)
  take(/^len/)
  const comparison = take(/^<=?/) === '<' ? '<' : '<='
  const threshold = Number(take(/^[1-9][0-9]{0,11}/))
  take(/^\?/)
  const lower = tier()
  take(/^:/)
  const upper = tier()
  take(/^\)/)

  const multipliers = new Map<string, number>()
  while (remaining.replace(whitespace, '')) {
    take(/^\*/)
    take(/^\(/)
    take(/^param/)
    take(/^\(/)
    take(/^"service_tier"/)
    take(/^\)/)
    take(/^==/)
    // The observed U+200B prefix is part of the literal, not whitespace.
    const service = take(/^"(?:priority|\u200bpriority|fast|ultrafast)"/).slice(1, -1)
    take(/^\?/)
    const multiplier = decimal()
    if (multiplier <= 0) throw unsupported
    take(/^:/)
    take(/^1/)
    take(/^\)/)
    // Repeated predicates in the source are separate multiplicative terms.
    const product = (multipliers.get(service) ?? 1) * multiplier
    if (!Number.isFinite(product) || product <= 0) throw unsupported
    multipliers.set(service, product)
  }
  return { comparison, threshold, lower, upper, multipliers } as const
}

function exampleFor(
  comparison: TieredPreview['comparison'], threshold: number, branch: Branch,
): TieredPreview['example'] | null {
  // Use an 8:2 input/output mix with no cache tokens. For the sample, assume
  // len equals its uncached input count. Choose whole requests that total 1M:
  // normally 80k + 20k × 10, or 400k + 100k × 2 for long context.
  const repetitions = (branch === 'lower' ? [10, 20, 100, 1_000, 200_000] : [2, 1]).find(count => {
    const length = (referenceTokens / 5 / count) * 4
    const isLower = comparison === '<' ? length < threshold : length <= threshold
    return isLower === (branch === 'lower')
  })
  if (repetitions === undefined) return null
  const outputTokens = referenceTokens / 5 / repetitions
  const inputTokens = outputTokens * 4
  return {
    branch, length: inputTokens, inputTokens, outputTokens, repetitions,
    cacheReadTokens: 0, cacheWriteTokens: 0, totalTokens: referenceTokens,
  }
}

/**
 * An approximate, read-only comparison. Assume coefficients are normalized per
 * million tokens and scale them by the catalog group and exact service tier.
 * AICost expression reference amounts are in yuan, not FX-converted or quoted prices.
 * The independent million-token rates do not determine the request's len tier.
 * No markups, settlement rounding or ledger data are part of the preview.
 */
export function buildTieredPreview(
  expression: string,
  groups: ReadonlyArray<{ name: string; ratio: number }>,
  serviceTier = '',
  exampleBranch: Branch = 'lower',
): TieredPreview | null {
  if (typeof expression !== 'string' || expression.length > 2048 || groups.length === 0) return null
  try {
    const { comparison, threshold, lower, upper, multipliers } = parse(expression)
    const serviceMultiplier = multipliers.get(serviceTier) ?? 1
    const example = exampleFor(comparison, threshold, exampleBranch)
    if (!example) return null
    const names = new Set<string>()
    const rows = groups.map(({ name, ratio }) => {
      if (!name || names.has(name) || !Number.isFinite(ratio) || ratio <= 0) throw unsupported
      names.add(name)
      const factor = ratio * serviceMultiplier
      if (!Number.isFinite(factor) || factor <= 0) throw unsupported
      const scale = (rate: number) => {
        const scaled = rate * factor
        if (!Number.isFinite(scaled) || (rate > 0 && scaled <= 0)) throw unsupported
        return scaled
      }
      const rates = (value: TieredPreviewRates): TieredPreviewRates => ({
        label: value.label,
        input: scale(value.input),
        output: scale(value.output),
        cacheRead: scale(value.cacheRead),
        cacheWrite: scale(value.cacheWrite),
      })
      const lowerRates = rates(lower)
      const upperRates = rates(upper)
      const selected = example.branch === 'lower' ? lowerRates : upperRates
      const perRequest = (example.inputTokens / referenceTokens) * selected.input
        + (example.outputTokens / referenceTokens) * selected.output
      const total = perRequest * example.repetitions
      if (!Number.isFinite(total) || ((selected.input > 0 || selected.output > 0) && total <= 0)) throw unsupported
      return { group: name, ratio, lower: lowerRates, upper: upperRates, example: { perRequest, total } }
    })
    return {
      comparison, threshold, referenceTokens, serviceTier, serviceMultiplier, example, rows,
      serviceTiers: Array.from(multipliers, ([value, multiplier]) => ({ value, multiplier })),
    }
  } catch (error) {
    if (error === unsupported) return null
    throw error
  }
}
