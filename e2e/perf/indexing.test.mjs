import assert from 'node:assert/strict'
import test from 'node:test'
import { drained, prepareImport } from './indexing.mjs'

test('Scratch imports allow inference on battery without enabling unrequested stages.', async () => {
  const calls = new Map()
  const page = { evaluate: async (_, method, args) => calls.set(method.split('.').at(-1), args[0]) }
  await prepareImport(page)
  assert.equal(calls.get('SetAIOnBattery'), true)
  assert.equal(calls.get('SetPauseFullScreen'), false)
  assert.equal(calls.has('SetVideos'), false)
  assert.equal(calls.has('SetOCR'), false)
  await prepareImport(page, { videos: true, ocr: true })
  assert.equal(calls.get('SetVideos'), true)
  assert.equal(calls.get('SetOCR'), true)
})

test('The indexed control waits for the whole corpus and every stage including OCR recovery.', () => {
  const done = { total: 300, metadata: 0, thumbnail: 0, embedding: 0, faces: 0, videos: 0, ocr: 0 }
  assert.equal(drained(done, 300), true)
  for (const key of ['scanning', 'ocrQueueRetry', 'metadata', 'thumbnail', 'embedding', 'faces', 'videos', 'ocr']) {
    assert.equal(drained({ ...done, [key]: 1 }, 300), false, key)
  }
  assert.equal(drained(done, 301), false)
  assert.throws(() => drained(done, 299), /found 300/)
})
