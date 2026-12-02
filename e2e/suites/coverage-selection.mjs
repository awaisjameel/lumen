import { join } from 'node:path'
import { close, go, launch, lib, resize, search } from '../lib/app.mjs'
import { button, dismissNotices, until } from '../lib/controls.mjs'
import { fixture, libraryCopy } from '../lib/fixtures.mjs'
import { bindingID, mutationTrace } from '../lib/mutation-trace.mjs'
import { suite } from '../lib/suite.mjs'

const s = suite('coverage-selection')
const pin = '624815'
const pageSize = 128
const all = { filter: '' }
const more = '[data-covered="more"]'
const input = 'input[inputmode="numeric"]'
const readers = new Map(['Selection', 'SelectionRange', 'BlockedItemsPage'].map((name) =>
  [bindingID('libraryservice', name), name]))
const app = await launch({ exe: s.exe, dataDir: await libraryCopy(join(s.run, 'data')), port: s.port })
const { page } = app
let step = ''
s.watch(page, { context: () => step, expected: (row) =>
  (row.context === 'stale page' && row.kind === 'response' && row.method === 'BlockedItemsPage' &&
    row.status === 422 && row.code === 'selection_changed') ||
  (row.kind === 'response' && row.url.endsWith('?v=coverage-gate-probe') && row.status === 404),
})
// Intercepting requests while the app is still loading can lose one of them,
// and the window then stays blank: the first grid comes before the observer.
await page.waitForSelector('.scroller .cell[id]')
await page.waitForNetworkIdle()
const trace = await mutationTrace(page, undefined, readers)
const equals = (actual, expected) => JSON.stringify(actual) === JSON.stringify(expected)
const counts = () => lib(page, 'Counts')
const thumbnail = (id) => page.evaluate(async (id) =>
  (await fetch(`/media/thumb/${id}/256?v=coverage-gate-probe`, { cache: 'no-store' })).status, id)

try {
  await lib(page, 'SetPaused', true)
  await resize(page, 1200, 750)
  await go(page, '/')
  await page.waitForSelector('.scroller .cell[id]')
  await page.waitForNetworkIdle()

  await s.guard('range', async () => {
    step = 'range'
    const initial = await lib(page, 'Selection', all, [], false)
    const visible = await page.$$eval('.scroller .cell[id]', (cells) =>
      cells.filter((cell) => {
        const visible = cell.closest('.scroller').getBoundingClientRect()
        const rect = cell.getBoundingClientRect()
        return rect.top >= visible.top && rect.bottom <= visible.bottom
      }).map((cell) => Number(cell.id.slice(5))))
    const [anchor, , , end] = visible
    s.must('the window contains four selectable timeline photos', !!anchor && !!end, visible)
    const a = initial.ids.indexOf(anchor)
    const b = initial.ids.indexOf(end)
    const expected = initial.ids.slice(a, b + 1)
    s.must('the visible endpoints are in timeline order', a >= 0 && expected.length === 4, expected)
    const before = await counts()
    const prior = (await lib(page, 'Selection', { filter: 'favourites' }, [], false)).ids
    const changed = expected.filter((id) => !prior.includes(id))
    s.must('the range includes photos whose favourite state will change', changed.length > 0, changed)
    trace.reset()
    await page.locator(`#cell-${anchor}`).click()
    await page.keyboard.down('Shift')
    try {
      await page.locator(`#cell-${end}`).click()
    } finally { await page.keyboard.up('Shift') }
    await page.waitForSelector('[role="toolbar"][aria-label="4 selected"]')
    await page.locator('[data-command="library.favouriteSelection"]').click()
    await until(async () => (await counts()).favourites === before.favourites + changed.length, 'range action did not finish')
    await trace.idle()
    const bounded = trace.calls.filter((row) => row.name === 'SelectionRange')
    s.check('Shift asks the engine only for its endpoints', bounded.length === 1 &&
      equals(bounded[0].parameters.slice(1), [anchor, end]) &&
      !trace.calls.some((row) => row.name === 'Selection'), bounded)
    const writes = trace.calls.filter((row) => row.name === 'ApplyBatch')
    s.check('favourite acts on the four range IDs in timeline order', equals(writes.flatMap((row) => row.ids), expected), writes)
    await button(page, 'Undo', '[data-notification^="undo."]')
    await until(async () => (await counts()).favourites === before.favourites, 'range Undo did not finish')
    const restored = (await lib(page, 'Selection', { filter: 'favourites' }, [], false)).ids
    s.check('Undo restores the original favourites', equals(restored, prior), restored)
    await dismissNotices(page)
  })

  await s.guard('coverage', async () => {
    step = 'block folder'
    const before = await counts()
    const initial = await lib(page, 'Selection', all, [], false)
    const victim = initial.ids[0]
    if (!(await lib(page, 'BlockPINConfigured'))) await lib(page, 'CreateBlockPIN', pin)
    const { id } = await lib(page, 'SetBlock', 'folder', 0, fixture('library'), 'photos')
    const hidden = await counts()
    s.check('the folder block hides the photos in counts, search and thumbnails',
      hidden.photos === 0 && (await search(page, 'Hits', [victim]) ?? []).length === 0 &&
      await thumbnail(victim) === 404, hidden)
    await go(page, '/settings/blocked')
    await page.locator(input).fill(pin)
    await page.keyboard.press('Enter')
    const cover = `[data-block-row="${id}"] [data-block-cover] img`
    await page.waitForSelector(cover)
    s.check('the unlocked folder card shows a covered photo', await page.$eval(cover, (img) => img.src.includes('/media/')))
    await page.locator(`[data-block-id="${id}"]`).click()
    await page.waitForSelector(more)
    s.check('the first coverage page has a continuation and unlocked thumbnails',
      await thumbnail(victim) === 200)

    step = 'stale page'
    const overlap = await lib(page, 'SetBlock', 'asset', victim, '', 'photos')
    await page.locator(more).click()
    await page.waitForSelector('[data-covered-error]')
    await s.settleErrors()
    s.check('the browser refuses the stale cursor', s.errors.some((row) =>
      row.expected && row.method === 'BlockedItemsPage' && row.code === 'selection_changed'))
    step = 'refresh coverage'
    await button(page, 'Try again', '[data-covered-error]')
    await page.waitForSelector(more)
    await page.waitForSelector('.also')
    s.check('refresh shows the overlapping photo rule', await page.$eval('.also', (el) =>
      el.textContent.includes('Also hidden by')))
    await trace.idle()
    trace.reset()
    await page.locator(more).click()
    await until(() => trace.calls.some((row) => row.name === 'BlockedItemsPage' && row.status === 200), 'no continuation arrived')
    await trace.idle()
    const [continued] = trace.calls.filter((row) => row.name === 'BlockedItemsPage')
    s.check('Load more uses the newest-first keyset cursor',
      continued?.parameters[1]?.id === initial.ids[pageSize - 1], continued)

    step = 'relock'
    await button(page, 'Lock now')
    await page.waitForSelector(input)
    s.check('relocking forgets the loaded pages and revokes thumbnail access',
      !(await page.$(more)) && !(await page.$('[data-covered-preview]')) && await thumbnail(victim) === 404)
    await page.locator(input).fill(pin)
    await page.keyboard.press('Enter')
    await page.waitForSelector(`[data-block-id="${id}"]`)

    step = 'remove blocks'
    await lib(page, 'RemoveBlock', id)
    const partial = await counts()
    s.check('removing the folder restores all except the overlapping photo',
      partial.photos === before.photos - 1 && (await search(page, 'Hits', [victim]) ?? []).length === 0, partial)
    await lib(page, 'RemoveBlock', overlap.id)
    s.check('removing the last rule restores counts, search and media',
      (await counts()).photos === before.photos && (await search(page, 'Hits', [victim]))?.[0]?.id === victim &&
      await thumbnail(victim) === 200)
  })
  await s.settleErrors()
  s.check('the Windows app reported only the expected refusals', !s.appErrors().length, s.appErrors())
} catch (error) {
  const state = await page.evaluate(() => ({
    route: location.pathname, text: document.body.innerText.slice(0, 450), grid: !!document.querySelector('.scroller'),
  }))
  s.check('the Windows fixture reached the library', false, { error: String(error), state, counts: await counts() })
} finally {
  await close(app)
  s.finish()
}
