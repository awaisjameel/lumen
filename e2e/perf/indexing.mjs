import assert from 'node:assert/strict'
import { lib, unthrottle } from '../lib/app.mjs'

export async function prepareImport(page, { videos = false, ocr = false } = {}) {
  await unthrottle(page)
  await lib(page, 'SetAIOnBattery', true)
  await lib(page, 'SetPauseFullScreen', false)
  if (videos) await lib(page, 'SetVideos', true)
  if (ocr) await lib(page, 'SetOCR', true)
}

export function drained(p, expected) {
  assert(p.total <= expected, `found ${p.total} assets, expected ${expected}`)
  return (
    !p.scanning && p.total === expected && !p.ocrQueueRetry &&
    [p.metadata, p.thumbnail, p.embedding, p.faces, p.videos, p.ocr].every((n) => n === 0)
  )
}
