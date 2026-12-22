type Gradient = {
  colorStops: { offset: number; color: string }[]
}

// Canvas cannot read CSS variables, including those nested in gradient stops.
export function chartColors(token: (name: string) => string) {
  function resolve<T>(paint: T): T
  function resolve(paint: unknown): unknown {
    if (typeof paint === 'string') {
      const variable = /^var\(--pro-([\w-]+)\)$/.exec(paint)
      return variable ? token(variable[1]) : paint
    }
    if (paint && typeof paint === 'object' && 'colorStops' in paint && Array.isArray(paint.colorStops)) {
      const gradient = paint as Gradient
      return { ...gradient, colorStops: gradient.colorStops.map(stop => ({ ...stop, color: resolve(stop.color) })) }
    }
    return paint
  }
  const style = (value?: Record<string, unknown>) => value && Object.fromEntries(
    Object.entries(value).map(([key, paint]) => [key, key === 'color' || key === 'borderColor' || key === 'shadowColor' ? resolve(paint) : paint]),
  )
  return { resolve, style }
}
