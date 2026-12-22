import assert from 'node:assert/strict'
import { test } from 'node:test'
import { medians, stats, turns } from './stats.mjs'

test('summarises samples and keeps the order they were taken in', () => {
  assert.deepEqual(stats([30, 10, 20]), { n: 3, median: 20, p95: 30, p99: 30, max: 30, each: [30, 10, 20] })
  assert.equal(stats([16.666]).median, 16.7)
  assert.throws(() => stats([]), /no samples/)
})

test('pairs the median of every figure both builds report', () => {
  const round = (open, next) => ({ viewer: { openMs: open, nextMs: stats([next, next]) } })
  const summary = medians({ a: [round(9, 3), round(7, 1), round(8, 2)], b: [round(4, 5), { viewer: { openMs: 6 } }] })
  assert.deepEqual(summary['viewer.openMs'], { a: 8, b: 6 })
  assert.deepEqual(summary['viewer.nextMs.median'], { a: 2, b: 5 })
  assert.ok(!Object.keys(summary).some((path) => path.includes('each') || path.endsWith('.n')))
  assert.deepEqual(medians({ a: [{ only: 1 }], b: [{ other: 1 }] }), {})
})

test('turns about which build goes first', () => {
  assert.deepEqual(turns(3), [['a', 'b'], ['b', 'a'], ['a', 'b']])
})
