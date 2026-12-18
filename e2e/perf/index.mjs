// Measures a fresh production library. The same run leaves it ready for compare.mjs.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync, statSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { close, launch, lib, memoryMB, sleep, unthrottle, usableGrid } from '../lib/app.mjs'
import { fixture, PHOTOS } from '../lib/fixtures.mjs'
import { E2E, PERF_PORT } from '../lib/suite.mjs'

const [exe, data, source, count] = process.argv.slice(2)
const ocr = process.env.LUMEN_PERF_OCR ?? 'off'
const timeout = Number(process.env.LUMEN_PERF_TIMEOUT_MS ?? 86_400_000)
const expected = source ? Number(count) : PHOTOS
assert(
  exe && data && Number.isSafeInteger(expected) && expected >= 8,
  'usage: node perf/index.mjs <exe> <new-data-dir> [<corpus-dir> <distinct-assets>]',
)
assert(['off', 'on', 'after'].includes(ocr), 'LUMEN_PERF_OCR must be off, on or after')
assert(Number.isSafeInteger(timeout) && timeout > 0, 'LUMEN_PERF_TIMEOUT_MS must be a positive integer')
const dataDir = resolve(data)
assert(!existsSync(dataDir), 'use a new directory for each indexing measurement')
const corpus = source ? resolve(source) : fixture('library')
assert(statSync(corpus).isDirectory(), 'the corpus must be a directory')

const app = await launch({ exe: resolve(exe), dataDir, port: PERF_PORT })
const { page } = app
const logFile = join(dataDir, 'lumen.log')
const scans = () => readFileSync(logFile, 'utf8').split(/\r?\n/).filter((line) => line.includes('msg="scan done"'))
const elapsed = (start) => Math.round(performance.now() - start)
const report = { exe: resolve(exe), corpus, expected, ocr }

async function waitUntil(read, done, limit = timeout) {
  const start = performance.now()
  for (;;) {
    const value = await read()
    if (done(value)) return value
    if (elapsed(start) >= limit) throw new Error(`indexing measurement timed out: ${JSON.stringify(value)}`)
    await sleep(500)
  }
}

function drained(p) {
  assert(p.total <= expected, `found ${p.total} assets, expected ${expected}`)
  return (
    !p.scanning && p.total === expected && !p.ocrQueueRetry &&
    [p.metadata, p.thumbnail, p.embedding, p.faces, p.videos, p.ocr].every((n) => n === 0)
  )
}

function sampleMemory() {
  if (process.env.LUMEN_PERF_MEMORY === '0') return
  const { workingSetMB, privateMB } = memoryMB(app.proc.pid)
  report.peakWorkingSetMiB = Math.max(report.peakWorkingSetMiB ?? 0, workingSetMB)
  report.peakPrivateMiB = Math.max(report.peakPrivateMiB ?? 0, privateMB)
}

try {
  await unthrottle(page)
  await lib(page, 'SetPauseFullScreen', false)
  if (source) await lib(page, 'SetVideos', true)
  if (ocr === 'on') await lib(page, 'SetOCR', true)
  await page.evaluateOnNewDocument(() => {
    // Bounded even when a slow disk or CPU needs many hours to finish.
    const bins = new Uint32Array(1001)
    let gaps = 0
    let over50 = 0
    let maxMs = 0
    let previous
    const frame = (now) => {
      if (previous !== undefined) {
        const gap = now - previous
        bins[Math.min(1000, Math.ceil(gap))]++
        gaps++
        over50 += Number(gap > 50)
        maxMs = Math.max(maxMs, gap)
      }
      previous = now
      requestAnimationFrame(frame)
    }
    window.indexFrameGaps = () => {
      const target = Math.ceil(gaps * 0.95)
      let cumulative = 0
      const p95 = bins.findIndex((n) => (cumulative += n) >= target)
      return { gaps, over50, maxMs, p95Ms: p95 === 1000 ? null : p95 }
    }
    requestAnimationFrame(frame)
  })
  const start = performance.now()
  const earlier = scans().length
  await lib(page, 'AddSources', [corpus])
  // Leave Welcome and measure decoded thumbnails in the normal library grid.
  await page.reload({ waitUntil: 'domcontentloaded' })
  const first = usableGrid(page, Math.min(timeout, 600_000)).then(
    () => {
      report.firstUsableThumbnailsMs = elapsed(start)
    },
    (err) => {
      report.thumbnailError = err.cause ? `${err} (${err.cause})` : String(err)
    },
  )
  let nextMemory = 0
  let nextLog = 60_000
  report.importProgress = await waitUntil(async () => {
    const progress = await lib(page, 'Progress')
    const ms = elapsed(start)
    if (ms >= nextMemory) {
      sampleMemory()
      nextMemory = elapsed(start) + 10_000
    }
    if (ms >= nextLog) {
      console.error(`${Math.floor(ms / 1000)}s ${JSON.stringify(progress)}`)
      nextLog = ms + 60_000
    }
    return progress
  }, drained)
  report.importMs = elapsed(start)
  report.assetsPerSecond = expected / (report.importMs / 1000)
  report.frameGaps = await page.evaluate(() => window.indexFrameGaps())
  await first
  const complete = await waitUntil(scans, (lines) => lines.length > earlier, Math.min(timeout, 60_000))
  report.importScan = complete.at(-1)

  const rescan = performance.now()
  await lib(page, 'Rescan')
  const rescanned = await waitUntil(scans, (lines) => lines.length > complete.length)
  report.rescanObservedMs = elapsed(rescan)
  report.noChangeScan = rescanned.at(-1)
  assert(report.noChangeScan.includes('changed=0 new=0 removed=0'), report.noChangeScan)
  if (ocr === 'after') {
    const enable = performance.now()
    await lib(page, 'SetOCR', true)
    report.enableOcrMs = elapsed(enable)
    report.ocrProgress = await waitUntil(() => lib(page, 'Progress'), drained)
    report.drainOcrMs = elapsed(enable)
  }
  report.failures = await lib(page, 'Failures')
} finally {
  await close(app)
  // Keep evidence on failure too, including the most recent durable log.
  writeFileSync(join(dataDir, 'index-report.json'), JSON.stringify(report, null, 2))
}

report.jobs = JSON.parse(
  execFileSync(process.env.PYTHON ?? 'python', [join(E2E, 'lib', 'index_jobs.py'), dataDir], { encoding: 'utf8' }),
)
writeFileSync(join(dataDir, 'index-report.json'), JSON.stringify(report, null, 2))
// A failed thumbnail check still leaves frame, rescan and job evidence.
assert(!report.thumbnailError, report.thumbnailError)
assert(report.jobs.every(({ status }) => status !== 'pending' && status !== 'waiting'), 'durable jobs did not drain')
console.log(JSON.stringify(report, null, 2))
