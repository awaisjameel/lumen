// The workflows perf.mjs and compare.mjs measure, each written once so one
// build and a pair of builds report the same figures. A build is
// { exe, dataDir }: its executable, with its runtime files beside it, and an
// indexed scratch library of its own.
import { close, launch, lib, memoryMB, sleep, usableGrid } from '../lib/app.mjs'
import { bindingID, mutationTrace } from '../lib/mutation-trace.mjs'
import { PERF_PORT } from '../lib/suite.mjs'
import { stats } from './stats.mjs'

const ALBUM = 'Performance: everything'

/** Starts a build, waits for a usable grid, runs fn and always closes it. */
async function withGrid(build, fn) {
  const app = await launch({ ...build, port: PERF_PORT })
  try {
    await usableGrid(app.page)
    return await fn(app, Date.now() - app.started)
  } finally {
    await close(app)
  }
}

/** Cold start to a usable grid, in milliseconds. */
export const coldStart = (build) => withGrid(build, (_, ms) => ms)

/** Memory of a fresh start left alone on the grid, with no model loaded. */
export const idleMemory = (build, restMs = 60_000) =>
  withGrid(build, async ({ proc }) => {
    await sleep(restMs)
    return memoryMB(proc.pid)
  })

/** Frontend boot alone: reloads to a usable grid, and what the page loads. */
async function reloads(page) {
  const boots = []
  for (let i = 0; i < 8; i++) {
    await page.reload({ waitUntil: 'domcontentloaded' })
    await usableGrid(page)
    boots.push(
      await page.evaluate(() => {
        const res = performance.getEntriesByType('resource')
        const kb = (ext) =>
          Math.round(res.filter((r) => r.name.endsWith(ext)).reduce((a, r) => a + r.decodedBodySize, 0) / 1024)
        return { usable: Math.round(performance.now()), jsKB: kb('.js'), cssKB: kb('.css') }
      }),
    )
    await sleep(300)
  }
  return { ...stats(boots.map((b) => b.usable)), jsKB: boots[0].jsKB, cssKB: boots[0].cssKB }
}

/** Wheel-like steps down the timeline for 10 s, recording frame gaps. */
async function scroll(page) {
  const { gaps, scrolledPx } = await page.evaluate(async () => {
    const el = document.querySelector('.scroller')
    const gaps = []
    let last = performance.now()
    let run = true
    const frame = (now) => {
      gaps.push(now - last)
      last = now
      if (run) requestAnimationFrame(frame)
    }
    requestAnimationFrame(frame)
    const end = performance.now() + 10000
    while (performance.now() < end) {
      el.scrollTop += 180
      await new Promise((r) => requestAnimationFrame(r))
    }
    run = false
    return { gaps: gaps.slice(1), scrolledPx: Math.round(el.scrollTop) }
  })
  await page.evaluate(() => (document.querySelector('.scroller').scrollTop = 0))
  await sleep(1000)
  // Hundreds of gaps: their distribution is the result, not each of them.
  const { each: _, ...summary } = stats(gaps)
  return { ...summary, over33: gaps.filter((g) => g > 33.4).length, scrolledPx }
}

async function search(page, q) {
  const input = await page.waitForSelector('.search input')
  await input.focus()
  await page.keyboard.down('Control')
  await page.keyboard.press('a')
  await page.keyboard.up('Control')
  await input.type(q)
  const t = Date.now()
  await page.keyboard.press('Enter')
  await page.waitForFunction(
    (q) =>
      location.pathname === '/search' &&
      new URLSearchParams(location.search).get('q') === q &&
      document.querySelectorAll('.scroller .cell').length > 0,
    { timeout: 120000, polling: 16 },
    q,
  )
  return Date.now() - t
}

/** Opens the first photo, then steps forward ten times. */
async function viewer(page) {
  await page.goto(new URL('/', page.url()).href)
  await usableGrid(page)
  await page.focus('.scroller')
  await page.keyboard.press('ArrowRight')
  await sleep(300)
  const press = async (key) => {
    const before = await page.evaluate(
      () => document.querySelector('.viewer .image-surface .original')?.currentSrc ?? '',
    )
    const t = Date.now()
    await page.keyboard.press(key)
    await page.waitForFunction(
      (before) => {
        const img = document.querySelector('.viewer .image-surface .original')
        return img && img.currentSrc !== before && img.complete && img.naturalWidth > 0
      },
      { timeout: 15000, polling: 16 },
      before,
    )
    return Date.now() - t
  }
  const openMs = await press('Enter')
  const steps = []
  for (let i = 0; i < 10; i++) steps.push(await press('ArrowRight'))
  await page.keyboard.press('Escape')
  return { openMs, nextMs: stats(steps) }
}

/**
 * A smart album of the whole library, unfiltered and showing only its photos:
 * time to a usable grid and the timeline reads it took. The trace intercepts
 * requests for the rest of the page's life, so this comes last in a session.
 */
async function album(page) {
  const rule = { kind: '', favourites: false, from: '', to: '', tag: 0, person: 0 }
  const id =
    (await lib(page, 'Albums')).find((a) => a.name === ALBUM)?.id ??
    (await lib(page, 'CreateAlbum', ALBUM, 'smart', rule, []))
  const reads = ['Timeline', 'Days', 'TimelinePage']
  const trace = await mutationTrace(page, undefined, new Map(reads.map((n) => [bindingID('libraryservice', n), n])))
  const open = async (query) => {
    trace.reset()
    const t = performance.now()
    await page.goto(new URL(`/albums/${id}${query}`, page.url()).href, { waitUntil: 'domcontentloaded' })
    await usableGrid(page, 45_000)
    const usableMs = Math.round(performance.now() - t)
    // One read can lead to the next: settled is when none has followed.
    for (let seen = -1; seen !== trace.calls.length; await sleep(500)) {
      seen = trace.calls.length
      await trace.idle()
    }
    const calls = trace.calls.filter((call) => reads.includes(call.name))
    const failed = calls.filter((call) => (call.status !== 200 && !call.cancelled) || call.responseError)
    if (failed.length) throw new Error(`album reads failed: ${JSON.stringify(failed)}`)
    return {
      usableMs,
      dayReads: calls.filter((call) => call.name !== 'Timeline').length,
      bytes: calls.reduce((n, call) => n + call.responseBytes, 0),
    }
  }
  const out = { all: [], photos: [] }
  for (let i = 0; i < 3; i++) {
    // Turn about, so neither view always follows the other's warm caches.
    for (const name of i % 2 ? ['photos', 'all'] : ['all', 'photos'])
      out[name].push(await open(name === 'photos' ? '?media=photos' : ''))
  }
  const summary = (opens) => ({
    usableMs: stats(opens.map((o) => o.usableMs)),
    dayReads: stats(opens.map((o) => o.dayReads)),
    bytes: stats(opens.map((o) => o.bytes)),
  })
  return { all: summary(out.all), photos: summary(out.photos) }
}

/**
 * One session through the rest: reloads, scrolling, search, the viewer,
 * memory after them, and an album. Figures land in out as they are taken, so
 * a caller that keeps it has those before a failure.
 */
export const session = (build, out = {}) =>
  withGrid(build, async ({ page, proc }) => {
    await sleep(3000)
    out.reloadMs = await reloads(page)
    out.scrollMs = await scroll(page)
    // The first search loads the text model, so it is recorded apart.
    out.firstSearchMs = await search(page, 'red circle')
    const warm = []
    for (const q of ['blue square', 'green', 'orange shapes', 'purple circle', 'yellow rectangle'])
      warm.push(await search(page, q))
    out.warmSearchMs = stats(warm)
    out.viewer = await viewer(page)
    await sleep(5000)
    out.usedMemory = memoryMB(proc.pid)
    out.album = await album(page)
    return out
  })
