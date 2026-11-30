import { renderToStaticMarkup } from 'react-dom/server'
import { expect, it } from 'vitest'
import { isolatedMetricDot } from './metric-chart-dots'

it('draws a zero-valued sample surrounded by gaps and leaves connected points to the line', () => {
  const dot = isolatedMetricDot([{ cpu: 0 }, { cpu: null }, { cpu: 24 }, { cpu: 30 }], 'cpu')
  const props = { cx: 10, cy: 20, stroke: 'blue' }
  expect(renderToStaticMarkup(dot({ ...props, index: 0 }))).toContain('<circle')
  expect(renderToStaticMarkup(dot({ ...props, index: 1 }))).toBe('')
  expect(renderToStaticMarkup(dot({ ...props, index: 2 }))).toBe('')
})
