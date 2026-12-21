import assert from 'node:assert/strict'
import test from 'node:test'
import { frameWindow } from './stalls-metrics.mjs'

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
})

test('An empty window has no measurable latency.', () => {
  assert.equal(frameWindow([100], 0, 10_000).max, null)
})
