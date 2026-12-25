export const chartColor = (name: string) => `var(--pro-chart-${name})`
export const chartCyan = chartColor('cyan')
export const chartBlue = chartColor('blue')
export const chartViolet = chartColor('violet')
export const chartAmber = chartColor('amber')
export const chartRankTones = [chartCyan, chartViolet, chartAmber, chartBlue, ...[5, 2, 6, 8, 10, 9].map(index => `var(--pro-data-${index})`)]
const depths = new Map([
  [chartCyan, chartColor('cyan-depth')], [chartBlue, chartColor('blue-depth')],
  [chartViolet, chartColor('violet-depth')], [chartAmber, chartColor('amber-depth')],
  ['var(--pro-data-other)', 'var(--pro-data-other)'],
])
export const chartDepth = (tone: string) => depths.get(tone) ?? chartColor('blue-depth')
export const chartGradient = (from: string, to: string, x2: number, y2: number) => ({
  type: 'linear' as const, x: 0, y: 0, x2, y2,
  colorStops: [{ offset: 0, color: from }, { offset: 1, color: to }],
})
export const chartFill = (tone: string, x2: number, y2: number) => chartGradient(tone, chartDepth(tone), x2, y2)
export const chartSwatch = (tone: string) => `linear-gradient(135deg, ${tone}, ${chartDepth(tone)})`
