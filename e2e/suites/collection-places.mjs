// Current place metadata across corrections, privacy and collection lifetimes.
import { execFileSync } from 'node:child_process'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { close, launch, lib, reload, resize, search, unthrottle, waitIndexed } from '../lib/app.mjs'
import { button, diagnostic, dismissNotices, selectPhoto, undoNotice, until } from '../lib/controls.mjs'
import { copyLibrary } from '../lib/fixtures.mjs'
import { bindingID, mutationTrace } from '../lib/mutation-trace.mjs'
import { E2E, suite } from '../lib/suite.mjs'

const s = suite('collection-places')
const seed = join(s.run, 'seed')
const photos = join(s.run, 'photos')
const fixture = join(E2E, 'fixtures', 'collection_places.py')
const readMethods = new Map([[bindingID('libraryservice', 'TopPlaces'), 'TopPlaces']])
const emptyRule = { kind: '', favourites: false, from: '', to: '', tag: 0, person: 0 }
const PIN = '612435'
const external = []
const diagnostics = []
const consoleReads = []
const pageErrors = []
const observations = []
let app
let trace
let dataDir = seed
let faultActive = false
let phase = 'fixture'
let action = 'fixture'
let failure
let first
let second
let origin
let corrected
let manual
let smart
let other
let tag
let collections

function step(value) {
  action = value
  console.log(`collection-places: ${phase}: ${value}`)
}

function fault(action) {
  execFileSync(process.env.PYTHON ?? 'python', [fixture, action, join(dataDir, 'library.db')], { stdio: 'inherit' })
  faultActive = action === 'refuse'
}
function watch(page) {
  s.watch(page, { context: () => phase, expected: row => row.context === 'privacy clearing and failed-read recovery' && /^no such column: (?:p\.)?name$/.test(row.message ?? '') &&
    (row.kind === 'console' || (row.kind === 'response' && ['TopPlaces', 'Days', 'Timeline', 'Asset', 'Places'].includes(row.method))) })
  page.on('pageerror', (error) => pageErrors.push({ phase, error: String(error) }))
  page.on('console', (message) => {
    if (message.type() !== 'error') return
    const current = { phase, fault: faultActive }
    consoleReads.push(Promise.all(message.args().map((value) => value.evaluate((value) =>
      value && typeof value.message === 'string' ? value.message : String(value)).catch(() => message.text()))).then((parts) =>
      diagnostics.push({ ...current, error: parts.join(' ') || message.text() })))
  })
  page.on('request', (request) => {
    const url = new URL(request.url())
    if (/^https?:$/.test(url.protocol) && !['wails.localhost', 'localhost', '127.0.0.1'].includes(url.hostname)) external.push(url.href)
  })
}
async function start(label, baseline) {
  dataDir = copyLibrary(seed, join(s.run, label))
  app = await launch({ exe: s.exe, dataDir, port: s.port })
  watch(app.page)
  await unthrottle(app.page)
  await waitIndexed(app.page, { ai: true, atLeast: 2, timeout: 120_000, log: console.log })
  await lib(app.page, 'SetPaused', true)
  // Backend readiness alone precedes Vue's first render. Finish that render
  // before intercepting requests, then reload both frontends under the trace.
  step(`wait for ${label}'s first rendered grid`)
  await app.page.waitForSelector('.scroller .cell', { visible: true })
  trace = await mutationTrace(app.page, baseline, readMethods)
  // Grid rendering need not await preferences or sidebar counts. Retire no
  // startup request when replacing either frontend under the observer.
  await app.page.waitForNetworkIdle()
  step(`reload ${label} under the installed observer`)
  await reload(app.page)
  await app.page.waitForSelector('.scroller .cell', { visible: true })
  await app.page.bringToFront()
  await resize(app.page, 1440, 1000)
}
async function stop() {
  if (faultActive) fault('restore')
  if (app) await close(app)
  app = undefined
}
async function openCollection(page, collection) {
  step(`open collection list ${collection.list}`)
  await page.locator(`aside a[href="${collection.list}"]`).click()
  step(`open collection ${collection.path}`)
  await page.locator(`a[href="${collection.path}"]`).click()
  step(`wait for collection ${collection.path}`)
  await page.waitForSelector('.collection-hero .meta')
  await until(() => page.evaluate((path) => location.pathname === path, collection.path), 'the collection did not open')
}
async function header(page, city) {
  step(`wait for current metadata ${city.name}`)
  let snapshot
  await until(async () => {
    // Caption and destinations must describe the same DOM instant. A later
    // admitted library revision may clear them again for a trailing read.
    snapshot = await page.evaluate(() => ({
      caption: document.querySelector('.collection-hero .meta')?.textContent ?? '',
      places: [...document.querySelectorAll('[data-collection-place]')].map(link => ({
        name: link.textContent.trim(), href: link.getAttribute('href'),
      })),
      observedAt: performance.now(),
    }))
    return snapshot.caption.includes(city.name) && snapshot.places.length === 1 &&
      snapshot.places[0].name === city.name && snapshot.places[0].href === `/places/${city.id}`
  }, `the current header did not link to ${city.name}`)
  return snapshot
}
async function correctPlace(page, city, captureUndo = true) {
  await selectPhoto(page, first, step)
  step('open the location correction')
  await page.locator('[data-edit-place]').click()
  step('fill Latitude')
  await page.locator('input[aria-label="Latitude"]').fill(String(city.lat))
  step('fill Longitude')
  await page.locator('input[aria-label="Longitude"]').fill(String(city.lon))
  step('save the location correction')
  await button(page, 'Save place', '[role="dialog"]')
  step('wait for the correction to close')
  await page.waitForSelector('#correct-place', { hidden: true })
  // The base comparison observes the committed correction, not its inverse.
  // Main predates the bounded Undo notification identity used by candidates.
  if (captureUndo) return undoNotice(page)
}
async function membership(page, collection) {
  const selection = await lib(page, 'Selection', collection.view, [], false)
  return selection.ids.length === 1 && selection.ids[0] === first
}
try {
  execFileSync(process.env.PYTHON ?? 'python', [join(E2E, 'fixtures', 'build.py'), 'library', photos, '2'], { stdio: 'inherit' })
  app = await launch({ exe: s.exe, dataDir: seed, port: s.port })
  watch(app.page)
  await unthrottle(app.page)
  await lib(app.page, 'AddSources', [photos])
  await waitIndexed(app.page, { ai: true, atLeast: 2, timeout: 120_000, log: console.log })
  await lib(app.page, 'SetPaused', true)
  const ids = (await lib(app.page, 'Selection', { filter: '' }, [], false)).ids.sort((a, b) => a - b)
  s.must('two generated photos are indexed', ids.length === 2, ids)
  ;[first, second] = ids
  origin = (await lib(app.page, 'FindCities', 'Karachi', 5))[0]
  corrected = (await lib(app.page, 'FindCities', 'Lahore', 5))[0]
  s.must('the bundled atlas supplies two different cities', origin && corrected && origin.id !== corrected.id, { origin, corrected })
  await lib(app.page, 'SetTakenAt', [first], Date.UTC(2001, 0, 1) / 1000)
  await lib(app.page, 'SetTakenAt', [second], Date.UTC(2010, 0, 1) / 1000)
  await lib(app.page, 'SetLocation', ids, origin.lat, origin.lon)
  await search(app.page, 'TagAsset', first, 'Native locality')
  tag = (await search(app.page, 'Things')).find((thing) => thing.name === 'Native locality').id
  manual = await lib(app.page, 'CreateAlbum', 'Place metadata manual', 'manual', emptyRule, [first])
  smart = await lib(app.page, 'CreateAlbum', 'Place metadata smart', 'smart', { ...emptyRule, tag }, [])
  other = await lib(app.page, 'CreateAlbum', 'Other place album', 'manual', emptyRule, [second])
  await lib(app.page, 'CreateBlockPIN', PIN)
  collections = [
    { name: 'manual album', list: '/albums', path: `/albums/${manual}`, view: { filter: '', album: manual } },
    { name: 'smart album', list: '/albums', path: `/albums/${smart}`, view: { filter: '', album: smart } },
    { name: 'Thing', list: '/things', path: `/things/${tag}`, view: { filter: '', tag } },
    { name: 'event', list: '/events', path: `/events/${first}`, view: { filter: '', event: first } },
  ]
  await stop()

  if (process.env.LUMEN_BASELINE_FRONTEND) {
    phase = 'built parent reproduction'
    // Later children inherit this repair. The header's public revision prop
    // identifies the live contract before we measure its correction outcome.
    const liveHeader = /\brevision:\s*number\b/.test(readFileSync(join(process.env.LUMEN_BASELINE_FRONTEND,
      '..', 'src', 'library', 'CollectionHead.vue'), 'utf8'))
    await start('baseline', process.env.LUMEN_BASELINE_FRONTEND)
    const page = app.page
    await openCollection(page, collections[0])
    await until(() => page.$eval('.collection-hero .meta', (node, name) => node.textContent.includes(name), origin.name),
      'the parent did not show the original city')
    await correctPlace(page, corrected, false)
    await until(() => page.$eval('.inspector-body', (node, name) => node.textContent.includes(name), corrected.name),
      'the corrected inspector did not refresh')
    let parentHeader
    if (liveHeader) {
      // Await one atomic current caption/destination snapshot under the normal
      // interaction deadline. Later reads must not mix another DOM revision.
      await trace.idle()
      parentHeader = await header(page, corrected)
    } else {
      // Give the legacy parent's event path its full window before observing
      // the reproduced stale metadata, without granting it a repaired contract.
      const started = await page.evaluate(() => performance.now())
      await page.waitForFunction((started) => performance.now() - started > 3500, {}, started)
    }
    const caption = parentHeader?.caption ?? await page.$eval('.collection-hero .meta', (node) => node.textContent)
    const stored = await lib(page, 'TopPlaces', collections[0].view)
    const observation = { contract: liveHeader ? 'live-metadata' : 'identity-count-only', caption, stored,
      header: parentHeader, sameMembership: await membership(page, collections[0]) }
    observations.push({ phase, ...observation })
    const correctHeader = liveHeader
      ? caption.includes(corrected.name) && !caption.includes(origin.name) &&
        parentHeader.places.length === 1 && parentHeader.places[0].href === `/places/${corrected.id}`
      : caption.includes(origin.name) && !caption.includes(corrected.name)
    s.check(liveHeader ? 'the built parent retains live same-count metadata and destinations'
      : 'the built parent retains the old city after a completed same-count correction',
      correctHeader && stored.length === 1 &&
      stored[0].id === corrected.id && observation.sameMembership, observation)
    await page.screenshot({ path: join(s.out, 'parent-stale-place.png') })
    s.check('parent tracing has no errors', trace.errors.length === 0, trace.errors)
    await stop()
  }

  phase = 'candidate correction and Undo'
  await start('candidate')
  const page = app.page
  for (const collection of collections) {
    phase = `${collection.name} correction and Undo`
    await openCollection(page, collection)
    await header(page, origin)
    await trace.idle()
    trace.reset()
    const inverse = await correctPlace(page, corrected)
    await header(page, corrected)
    s.check(`${collection.name}: current city and destination update without changing membership`,
      await membership(page, collection) && (await lib(page, 'Asset', first)).placeId === corrected.id)
    await button(page, 'Undo', `[data-notification="${inverse}"]`)
    await header(page, origin)
    await page.locator('[data-collection-place]').click()
    await until(() => page.evaluate((id) => location.pathname === `/places/${id}`, origin.id), 'the current city link did not navigate')
    await page.goBack()
    await header(page, origin)
    await page.goForward()
    await until(() => page.evaluate((id) => location.pathname === `/places/${id}`, origin.id), 'forward navigation lost the city identity')
    await page.goBack()
    await header(page, origin)
    await trace.idle()
    s.check(`${collection.name}: Undo and back/forward preserve the current metadata and collection`,
      await membership(page, collection) && await page.evaluate((path) => location.pathname === path, collection.path))
    observations.push({ phase, calls: trace.calls.filter((row) => row.name === 'TopPlaces') })
    await dismissNotices(page)
  }

  phase = 'bounded background corrections'
  await openCollection(page, collections[0])
  await header(page, origin)
  await trace.idle()
  trace.reset()
  const started = performance.now()
  for (let i = 0; i < 10; i++) {
    const city = i % 2 ? corrected : origin
    await lib(page, 'SetLocation', [first], city.lat, city.lon)
  }
  const writeMilliseconds = performance.now() - started
  await header(page, corrected)
  await trace.idle()
  const background = trace.calls.filter((row) => row.name === 'TopPlaces')
  // Slow writes can span several refresh windows. Allow one final read after
  // the last write, and check that the reads really are spaced out.
  const windowMilliseconds = 3000
  const limit = Math.max(2, Math.ceil(writeMilliseconds / windowMilliseconds) + 1)
  const spaced = background.slice(1).every((row, index) => row.start - background[index].start >= windowMilliseconds - 100)
  const burst = { writeMilliseconds, limit, calls: background }
  observations.push({ phase, ...burst })
  s.check('ten same-count background corrections share bounded current metadata reads',
    background.length > 0 && background.length <= limit && spaced && await membership(page, collections[0]), burst)

  phase = 'privacy clearing and failed-read recovery'
  const privacyCollection = collections[1]
  await openCollection(page, privacyCollection)
  await header(page, corrected)
  await trace.idle()
  await selectPhoto(page, first)
  trace.holdNext((row) => row.name === 'TopPlaces')
  await button(page, 'Block this place', '.inspector-body')
  await page.locator('label::-p-text(Hide the name only)').click()
  await page.locator('[data-block="save"]').click()
  const blockUndo = '[data-notification="block.undo"]'
  // Keep Undo available while the test deliberately holds and faults the read.
  await page.locator(blockUndo).hover()
  await until(() => trace.held, 'the privacy refresh did not reach its current metadata read')
  s.check('blocking clears the old place before its replacement read completes', !(await page.$('[data-collection-place]')))
  fault('refuse')
  await trace.release()
  await page.waitForSelector('[data-collection-places-error]', { visible: true })
  s.check('a failed privacy refresh cannot restore the protected city or link', !(await page.$('[data-collection-place]')))
  await trace.idle()
  const failedReads = trace.calls.filter((row) => row.name === 'TopPlaces' && row.status >= 400)
  s.check('the native backend actually refuses the injected metadata read', failedReads.length > 0, failedReads)
  observations.push({ phase, refused: failedReads })
  await page.screenshot({ path: join(s.out, 'private-place-read-failure.png') })
  fault('restore')
  trace.reset()
  const retry = await page.waitForSelector('[data-collection-places-error] button', { visible: true })
  try {
    await retry.press('Enter')
  } finally {
    await retry.dispose()
  }
  await page.waitForSelector('[data-collection-places-error]', { hidden: true })
  await trace.idle()
  const covered = await lib(page, 'Asset', first)
  s.check('retry reads the current blocked state without replaying a correction',
    !(await page.$('[data-collection-place]')) && covered.placeId === 0 && covered.lat === corrected.lat &&
    covered.lon === corrected.lon &&
    !trace.calls.some((row) => row.write))
  await button(page, 'Undo', blockUndo)
  await header(page, corrected)
  s.check('normal block Undo restores the current city in place',
    await membership(page, privacyCollection) && (await lib(page, 'Asset', first)).placeId === corrected.id &&
    await page.evaluate((path) => location.pathname === path, privacyCollection.path))
  await dismissNotices(page)

  phase = 'old read after navigation'
  trace.holdNext((row) => row.name === 'TopPlaces')
  await lib(page, 'SetLocation', [first], corrected.lat, corrected.lon)
  await until(() => trace.held, 'the older collection metadata did not reach its read')
  await openCollection(page, { list: '/albums', path: `/albums/${other}` })
  await header(page, origin)
  await trace.release()
  await trace.idle()
  s.check('a late abandoned collection read cannot replace the new header',
    await page.evaluate((id) => location.pathname === `/albums/${id}`, other) &&
    (await page.$$eval('[data-collection-place]', (nodes) => nodes.map((node) => node.getAttribute('href')))).join() === `/places/${origin.id}`)
  await page.screenshot({ path: join(s.out, 'current-place-after-navigation.png') })
  s.check('candidate bridge instrumentation has no errors', trace.errors.length === 0, trace.errors)
  s.check('no external requests', external.length === 0, external)
  await Promise.all(consoleReads)
  // The scratch column fault also refuses the grid's unqualified place-name
  // read. Only these exact injected failures are expected; uncaught promise
  // failures and every other error still fail acceptance.
  await s.settleErrors()
  s.check('only the identified injected failures are logged, with no uncaught errors', s.appErrors().length === 0, s.appErrors())
} catch (error) {
  failure = { phase, action, stack: error.stack ?? String(error) }
  s.check(`collection metadata completed (${phase})`, false, String(error))
  if (app) {
    failure.page = { url: app.page.url(), closed: app.page.isClosed(), exit: app.proc.exitCode }
    failure.dom = await diagnostic(app.page.evaluate(() => ({
      ready: document.readyState, visibility: document.visibilityState, focus: document.hasFocus(),
      width: innerWidth, height: innerHeight, body: document.body?.innerText.slice(0, 12000),
      active: document.activeElement?.getAttribute('aria-label'),
    })))
    failure.screenshot = await diagnostic(app.page.screenshot({ path: join(s.out, 'failure.png') }).then(() => 'captured'))
  }
} finally {
  await trace?.release().catch(() => {})
  await stop()
  await Promise.allSettled(consoleReads)
  s.finish({ failure, observations, diagnostics, pageErrors, reads: failure ? trace?.calls.filter((row) => row.name === 'TopPlaces') : undefined })
}
