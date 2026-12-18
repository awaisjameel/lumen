// Exercises the large-day grid, viewer, selection and privacy in WebView2.
import { execFileSync } from 'node:child_process'
import { join } from 'node:path'
import { close, go, launch, lib, resize, usableGrid } from '../lib/app.mjs'
import { until } from '../lib/controls.mjs'
import { libraryCopy } from '../lib/fixtures.mjs'
import { bindingID } from '../lib/mutation-trace.mjs'
import { E2E, suite } from '../lib/suite.mjs'

const s = suite('timeline-pages')
const dataDir = await libraryCopy(join(s.run, 'data'))
const fixture = join(E2E, 'fixtures', 'timeline_pages.py')
const { day, count, newest, pageSize } = JSON.parse(
  execFileSync(process.env.PYTHON ?? 'python', [fixture, dataDir], { encoding: 'utf8' }),
)
const app = await launch({ exe: s.exe, dataDir, port: s.port })
const { page } = app
const before = newest - pageSize + 1
const after = before - 1
const pin = '760142'
const cell = (id) => `#cell-${id}`
const active = (id) => `.scroller[aria-activedescendant="cell-${id}"]`
const selected = (n) => `[role="toolbar"][aria-label="${n.toLocaleString('en-US')} selected"]`
const windowReads = new Map(['Days', 'TimelinePage'].map((name) => [bindingID('libraryservice', name), name]))
const requests = new Map()
let phase = 'setup'

s.watch(page, {
  context: () => phase,
  expected: (row) => row.kind === 'response' && row.status === 404 && row.url.includes(`/media/thumb/${after}/`),
})

// The grid can change its column count as the route settles. A single
// scroll based on the old layout can leave the target outside the virtual
// rows forever. Recalculate from the live grid until the tile is in view.
const scrollTo = (index) =>
  page.waitForFunction(
    (index, selector) => {
      const grid = document.querySelector('.scroller')
      const tile = grid.querySelector(selector)
      if (tile) {
        const bounds = grid.getBoundingClientRect()
        const rect = tile.getBoundingClientRect()
        if (rect.height && rect.top >= bounds.top && rect.bottom <= bounds.bottom) return true
      }
      const row = grid.querySelector('.row:has(.cells)')
      if (!row) return false
      const columns = row.querySelectorAll('.cell').length
      // The first day's heading leaves the target just below the top.
      const top = Math.floor(index / columns) * row.offsetHeight
      if (grid.scrollTop !== top) grid.scrollTop = top
      return false
    },
    {},
    index,
    cell(newest - index),
  )

try {
  await lib(page, 'SetPaused', true)
  await resize(page, 1440, 900)
  await usableGrid(page)
  const cdp = await page.createCDPSession()
  await cdp.send('Network.enable')
  await cdp.send('Emulation.setFocusEmulationEnabled', { enabled: true })
  cdp.on('Network.requestWillBeSent', ({ requestId, request }) => {
    if (new URL(request.url).pathname !== '/wails/runtime' || !request.postData) return
    const call = JSON.parse(request.postData).args
    const method = windowReads.get(call?.methodID)
    if (method) requests.set(requestId, { method, phase, args: call.args, bytes: 0 })
  })
  cdp.on('Network.dataReceived', ({ requestId, dataLength }) => {
    const row = requests.get(requestId)
    if (row) row.bytes += dataLength
  })

  await go(page, '/favourites', 0)
  await page.waitForFunction(() => document.querySelector('h1')?.textContent.trim() === 'Favourites')
  await page.waitForSelector('.scroller .cell img')
  phase = 'first page'
  await go(page, '/', 0)
  // The old Favourites grid can still have decoded thumbnails as the
  // Library route settles. Wait for a tile that belongs to the large day.
  await page.waitForSelector(cell(newest), { visible: true })
  await usableGrid(page)
  const first = [...requests.values()].filter((row) => row.phase === phase && row.bytes)
  s.must('the first large day reaches usable thumbnails through a bounded page',
    first.some((row) => row.method === 'TimelinePage' && row.args[0] === day && row.args[2] === 0) &&
    first.every((row) => row.bytes < 16_000), first)

  phase = 'grid anchor'
  await scrollTo(pageSize - 1)
  await page.click(cell(before))
  await page.waitForSelector(active(before))

  phase = 'grid next page'
  await page.focus('.scroller')
  await page.keyboard.press('ArrowRight')
  await page.waitForSelector(active(after))
  phase = 'grid keyboard range'
  await page.keyboard.down('Shift')
  try {
    await page.keyboard.press('ArrowLeft')
  } finally {
    await page.keyboard.up('Shift')
  }
  await page.waitForSelector(selected(2))
  s.check('keyboard range selection crosses a page boundary in exact order',
    await page.$eval(cell(before), (node) => node.getAttribute('aria-selected')) === 'true' &&
    await page.$eval(cell(after), (node) => node.getAttribute('aria-selected')) === 'true')

  phase = 'viewer navigation'
  await page.focus('.scroller')
  await page.keyboard.press('Enter')
  await page.waitForSelector('.viewer .image-surface .original')
  const position = () => page.$eval('.viewer .position', (node) => node.textContent.trim())
  const previous = await position()
  await page.keyboard.press('ArrowRight')
  await until(async () => await position() !== previous, 'the viewer did not advance to the next page')
  s.check('the viewer reports its absolute position across pages',
    Number.parseInt(await position(), 10) === Number.parseInt(previous, 10) + 1)
  await page.keyboard.press('Escape')
  await page.waitForSelector('.viewer', { hidden: true })
  await page.waitForSelector(active(after))
  s.check('the viewer returns to the same selection and grid position', await page.$(selected(2)))

  phase = 'file context menu'
  const target = await page.waitForSelector(cell(after))
  await target.click({ button: 'right' })
  await page.waitForSelector('[role="menuitem"]::-p-text(File tools)')
  await page.keyboard.press('Escape')
  await page.waitForSelector('[role="menuitem"]', { hidden: true })
  s.check('the file context menu retains the existing multi-selection', await page.$(selected(2)))

  phase = 'last page'
  await scrollTo(count - 1)
  s.check('the end of the day loads its own bounded page',
    [...requests.values()].some((row) => row.phase === phase && row.method === 'TimelinePage' &&
      row.args[2] === Math.floor((count - 1) / pageSize) * pageSize && row.bytes > 0))

  phase = 'scrubber return'
  await page.locator('.scrubber .year::-p-text(2030)').click()
  await page.waitForSelector(cell(newest))
  s.check('the scrubber returns to the cached first page',
    ![...requests.values()].some((row) => row.phase === phase && row.method === 'TimelinePage' && row.args[2] === 0))
  const header = await page.waitForSelector('.day-header [role="checkbox"]')
  await header.click()
  await page.waitForSelector(selected(count))
  s.check('selecting the day includes all visible IDs, including unvisited pages',
    await header.evaluate((node) => node.getAttribute('aria-checked')) === 'true')
  await header.click()
  await page.waitForSelector(selected(count), { hidden: true })

  phase = 'block while scrolling'
  await lib(page, 'CreateBlockPIN', pin)
  await scrollTo(pageSize)
  await page.waitForSelector(`${cell(after)} img`)
  const motion = page.$eval('.scroller', (grid) => new Promise((resolve) => {
    const top = grid.scrollTop
    const until = performance.now() + 300
    const frame = (now) => {
      grid.scrollTop = top + (now % 25)
      if (now < until) requestAnimationFrame(frame)
      else resolve()
    }
    requestAnimationFrame(frame)
  }))
  await lib(page, 'SetBlock', 'asset', after, '', 'photos')
  await motion
  await page.waitForSelector(cell(after), { hidden: true })
  await page.waitForSelector(cell(after - 1))
  const status = await page.evaluate(async (id) =>
    (await fetch(`/media/thumb/${id}/256?v=timeline-privacy-probe`, { cache: 'no-store' })).status, after)
  s.check('blocking during scroll removes the photo and revokes its thumbnail URL', status === 404, status)
  s.check('grid reads never include the entire large day',
    [...requests.values()].every((row) => row.bytes < 16_000), [...requests.values()].map((row) => row.bytes))
  await s.settleErrors()
  s.check('the native timeline reported no unexpected errors', !s.appErrors().length, s.appErrors())
} catch (error) {
  s.check('large-day timeline acceptance reaches the end', false, {
    phase, error: String(error), cause: error instanceof Error && error.cause ? String(error.cause) : undefined,
  })
  await page.screenshot({ path: join(s.out, 'failure.png') }).catch(() => undefined)
} finally {
  await close(app)
  s.finish({ requests: [...requests.values()] })
}
