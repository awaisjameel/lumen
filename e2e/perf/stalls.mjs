// Fixed windows for comparing production builds. See e2e/README.md.
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { createInterface } from 'node:readline'
import { existsSync, statSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { close, foreground, launch, lib, processTree, sleep, usableGrid } from '../lib/app.mjs'
import { PERF_PORT } from '../lib/suite.mjs'
import { drained, prepareImport } from './indexing.mjs'
import { frameWindow, gapContext, keyTimings, rendererSlices } from './stalls-metrics.mjs'

const [exe, data, source, count, mode] = process.argv.slice(2)
const expected = Number(count)
assert(exe && data && source && Number.isSafeInteger(expected) && expected >= 8 && ['scan', 'browse', 'import'].includes(mode),
  'usage: node perf/stalls.mjs <exe> <new-data-dir> <corpus> <distinct-assets> scan|browse|import')
const dataDir = resolve(data)
assert(!existsSync(dataDir) && statSync(source).isDirectory(), 'use a fresh library and an existing corpus')
const trace = process.env.LUMEN_PERF_TRACE !== '0'
const windowMs = 10_000
const app = await launch({ exe: resolve(exe), dataDir, port: PERF_PORT, emulateFocus: false })
const { page } = app
const report = { exe, source, expected, mode, trace, windowMs, progress: [] }
const save = () => writeFileSync(join(dataDir, 'stalls.json'), JSON.stringify(report, null, 2))

// Use the document clock for all renderer events. Event Timing measures
// through the next paint, whereas a frame callback precedes painting.
function observe(trace) {
  const data = { origin: performance.timeOrigin, frames: [], keys: [], paints: [], tasks: [], refresh: [], lost: [] }
  window.stalls = data
  if (!PerformanceObserver.supportedEntryTypes.includes('event')) throw new Error('Event Timing unavailable')
  const tick = (now) => {
    data.frames.push(now)
    requestAnimationFrame(tick)
  }
  requestAnimationFrame(tick)
  for (const type of ['blur', 'visibilitychange']) {
    window.addEventListener(type, () => data.lost.push([type, performance.now()]))
  }
  window.addEventListener('keydown', (e) => data.keys.push(e.timeStamp), true)
  new PerformanceObserver((list) => {
    for (const e of list.getEntriesByName('keydown')) data.paints.push([e.startTime, e.duration])
  }).observe({ type: 'event', durationThreshold: 16 })
  if (!trace) return
  data.mark = performance.mark('lumen-start').startTime
  new PerformanceObserver((list) => {
    for (const e of list.getEntries()) data.tasks.push([e.startTime, e.duration])
  }).observe({ type: 'longtask' })
  // The virtual grid's total height changes as new days arrive.
  new MutationObserver((records) => {
    if (records.some((r) => r.target.matches('.scroller .rows'))) {
      data.refresh.push(performance.now())
    }
  }).observe(document, { attributes: true, attributeFilter: ['style'], subtree: true })
}

async function interact() {
  await page.focus('.scroller')
  const before = await page.$eval('.scroller', (el) => el.scrollTop)
  for (let i = 0; i < 16; i++) {
    await page.keyboard.press(i < 8 ? 'PageDown' : 'PageUp')
    await sleep(300)
    if (i === 7) assert(await page.$eval('.scroller', (el) => el.scrollTop) > before, 'grid did not scroll')
  }
  await page.keyboard.press('ArrowRight')
  await sleep(300)
  const start = Date.now()
  await page.keyboard.press('Enter')
  await page.waitForFunction(() => {
    const img = document.querySelector('.viewer .image-surface .original')
    return img?.complete && img.naturalWidth > 0
  }, { timeout: 4000 })
  const viewerMs = Date.now() - start
  await sleep(500)
  await page.keyboard.press('Escape')
  await page.waitForSelector('.viewer', { hidden: true, timeout: 3000 })
  return viewerMs
}

async function progress() {
  const p = await lib(page, 'Progress')
  report.progress.push({ at: Date.now(), p })
  assert(!p.errors && !p.skipped && !p.paused && !p.onBattery, JSON.stringify(p))
  return p
}

async function observeLibrary(name) {
  const scan = mode === 'scan'
  const start = name === 'fresh' ? report.start : Date.now()
  await page.reload({ waitUntil: 'domcontentloaded' })
  const result = {}
  report[name] = result
  const origin = await page.evaluate(() => performance.timeOrigin)
  const first = usableGrid(page, windowMs).then(() => Date.now() - start, (e) => {
    if (e.name !== 'TimeoutError' || !scan) throw e
    return null
  })
  const until = async (ms) => {
    while (Date.now() < origin + ms) {
      await progress()
      await sleep(Math.min(500, Math.max(0, origin + ms - Date.now())))
    }
  }
  const [, firstMs] = await Promise.all([until(windowMs), first])
  result.firstMs = firstMs
  if (!scan) {
    const [, viewer] = await Promise.all([until(windowMs * 2), interact()])
    result.viewerMs = viewer
  }
  await sleep(300)
  const observed = await page.evaluate(() => ({
    ...window.stalls, focused: document.hasFocus() && !document.hidden, size: [innerWidth, innerHeight],
  }))
  const { frames, ...events } = observed
  result.events = events
  result.passive = frameWindow(frames, 0, windowMs)
  if (!scan) {
    result.active = frameWindow(frames, windowMs, windowMs)
    result.keyMs = keyTimings(events)
  }
  assert(events.focused && !events.lost.length, 'window lost focus or visibility')
  assert(frames.at(-1) >= (scan ? 1 : 2) * windowMs, 'incomplete window')
  assert(result.passive.count && (scan || result.active.count), 'no frames in a window')
  if (!scan) {
    assert(events.keys.length === 19 && events.keys[0] >= windowMs && events.keys.at(-1) < 2 * windowMs, 'incomplete script')
  }
  save()
}

// Keep sampling out of the input driver. Take the process tree after
// WebView2 starts, so another developer's running copy cannot be counted.
async function sampleHost() {
  const script = String.raw`
$ErrorActionPreference = 'Stop'
${processTree(app.proc.pid)}
$root = Get-Process -Id ${app.proc.pid}
$counters = '\Processor(_Total)\% Processor Time', '\PhysicalDisk(_Total)\Current Disk Queue Length'
if (Get-Counter -ListSet 'GPU Engine' -ErrorAction SilentlyContinue) {
  $counters += '\GPU Engine(*)\Utilization Percentage'
}
# GPU instances can disappear between samples as processes exit.
Get-Counter -Counter $counters -Continuous -ErrorAction SilentlyContinue | ForEach-Object {
  if ($root.HasExited) { exit }
  $samples = $_.CounterSamples | Where-Object Status -le 1
  $gpu = ($samples | Where-Object InstanceName -like 'pid_*' | Measure-Object CookedValue -Maximum).Maximum
  $private = (Get-Process -Id $ids.ToArray() -ErrorAction SilentlyContinue | Measure-Object PrivateMemorySize64 -Sum).Sum
  [pscustomobject]@{
    at = [DateTimeOffset]::Now.ToUnixTimeMilliseconds()
    cpu = ($samples | Where-Object Path -like '*processor(_total)*').CookedValue
    disk = ($samples | Where-Object Path -like '*physicaldisk(_total)*').CookedValue
    gpu = $gpu
    privateMiB = $private / 1MB
  } | ConvertTo-Json -Compress
}`
  const sampler = spawn('powershell.exe', ['-NoProfile', '-NonInteractive', '-Command', script], {
    windowsHide: true, stdio: ['ignore', 'pipe', 'inherit'],
  })
  report.host = []
  const lines = createInterface({ input: sampler.stdout })
  lines.on('line', (line) => report.host.push(JSON.parse(line)))
  await new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('host counters timed out')), 30_000)
    const ready = () => {
      clearTimeout(timer)
      resolve()
    }
    lines.once('line', ready)
    lines.once('close', ready)
    sampler.once('error', reject)
  })
  assert(report.host.length, 'host counters unavailable')
}

try {
  await prepareImport(page, { videos: true, ocr: true })
  if (trace) await sampleHost()
  foreground(app)
  report.browser = await app.browser.version()
  await page.evaluateOnNewDocument(observe, trace)
  const cdp = await page.createCDPSession()
  const timeline = []
  if (trace) {
    cdp.on('Tracing.dataCollected', ({ value }) => {
      for (const e of value) {
        if (['lumen-start', 'Layout', 'Paint', 'UpdateLayoutTree'].includes(e.name)) {
          timeline.push([e.name, e.ts, e.dur, e.pid, e.tid])
        }
      }
    })
    await cdp.send('Tracing.start', { categories: 'devtools.timeline,blink.user_timing', transferMode: 'ReportEvents' })
  }
  report.start = Date.now()
  await lib(page, 'AddSources', [resolve(source)])
  await observeLibrary('fresh')
  if (mode === 'scan') {
    const last = report.progress.at(-1)
    assert(last.p.scanning, 'scan finished inside the observation window')
    report.assetsPerSecond = last.p.total * 1000 / (last.at - report.start)
  } else if (mode === 'import') {
    while (!drained(await progress(), expected)) {
      assert(Date.now() - report.start < 900_000, 'import timed out')
      await sleep(500)
    }
    report.importMs = Date.now() - report.start
    report.assetsPerSecond = expected * 1000 / report.importMs
    foreground(app)
    await observeLibrary('indexed')
    assert(drained(await progress(), expected), 'control was still indexing')
  }
  if (trace) {
    const finished = new Promise((resolve) => cdp.once('Tracing.tracingComplete', resolve))
    await cdp.send('Tracing.end')
    await finished
    writeFileSync(join(dataDir, 'timeline.json'), JSON.stringify(timeline))
    assert(timeline.filter(([name]) => name === 'lumen-start').length === (report.indexed ? 2 : 1), 'missing trace marker')
    assert(report.host.at(-1).at >= Date.now() - 5000, 'host sampling stopped')
    for (const [i, result] of [report.fresh, report.indexed].entries()) {
      if (!result) continue
      const slices = rendererSlices(timeline, result.events, i)
      for (const gap of [...result.passive.long, ...(result.active?.long ?? [])]) {
        gap.context = gapContext(gap, result.events, slices)
      }
    }
  }
  report.complete = true
} finally {
  await close(app)
  save()
}
