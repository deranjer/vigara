type Dot = { cx?: number; cy?: number; index?: number; stroke?: string }

/** Draw a marker when a sample is surrounded by gaps and cannot form a line segment. */
export function isolatedMetricDot(data: Record<string, number | null>[], metric: string) {
  return ({ cx, cy, index, stroke }: Dot) => {
    if (index === undefined || cx === undefined || cy === undefined || data[index]?.[metric] == null ||
        data[index - 1]?.[metric] != null || data[index + 1]?.[metric] != null) return <></>
    return <circle cx={cx} cy={cy} r={2.5} fill={stroke} />
  }
}
