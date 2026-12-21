import assert from 'node:assert/strict'
import test from 'node:test'
import { frameWindow, gapContext, keyTimings, rendererSlices } from './stalls-metrics.mjs'

test('A gap crossing the first input belongs to exactly one window.', () => {
  const frames = [0, 10, 50, 100, 200, 201]
  assert.equal(frameWindow(frames, 0, 100).count, 2)
  assert.equal(frameWindow(frames, 100, 100).count, 1)
  assert.deepEqual(frameWindow(frames, 200, 100).long, [{ end: 200, ms: 100 }])
})

test('Strict thresholds count gaps per minute over the whole observation time.', () => {
  const result = frameWindow([0, 50, 150, 400, 651], 0, 10_000)
  assert.deepEqual(result.perMinute, [18, 12, 6])
  assert.equal(result.max, 251)
  assert.equal(result.p95, 251)
  assert.equal(result.p99, 251)
  assert.equal(frameWindow([14.4, 64.4], 0, 1000).long.length, 0)
})

test('An empty window has no measurable latency.', () => {
  assert.equal(frameWindow([100], 0, 10_000).max, null)
})

test('Short keys retain their rank without claiming zero latency.', () => {
  const events = { keys: [10, 20, 30, 40, 50], paints: [[20, 24], [50, 112]] }
  assert.deepEqual(keyTimings(events), { reported: 2, count: 5, median: '<16', p95: 112, max: 112 })
})

test('Only the part of renderer work inside this gap and on this document thread counts.', () => {
  const trace = [
    ['lumen-start', 2000000, null, 2, 3],
    ['lumen-start', 1000000, null, 1, 1],
    ['Paint', 2000000, 20000, 1, 1],
    ['Paint', 2000000, 20000, 2, 4],
    ['Layout', 2000000, 20000, 2, 3],
    ['Layout', 2050000, 30000, 2, 3],
    ['Paint', 2070000, 20000, 2, 3],
  ]
  const events = { mark: 10, tasks: [[0, 55]], refresh: [19, 80] }
  const slices = rendererSlices(trace, events, 1)
  assert.deepEqual(gapContext({ ms: 60, end: 80 }, events, slices), { longTask: true, resized: false, Layout: 30 })
})
