// A previous executable writes user state and durable work; the candidate
// opens that same scratch library, preserves the state and finishes the work.
// LUMEN_PREVIOUS_EXE must name a saved build from before a dependency change.
import { execFileSync } from 'node:child_process'
import { copyFileSync, existsSync, writeFileSync } from 'node:fs'
import { basename, delimiter, join, resolve } from 'node:path'
import { isDeepStrictEqual } from 'node:util'
import { close, go, launch, lib, search, sleep, unthrottle, waitIndexed } from '../lib/app.mjs'
import { E2E, ROOT, suite } from '../lib/suite.mjs'

const previous = process.env.LUMEN_PREVIOUS_EXE && resolve(process.env.LUMEN_PREVIOUS_EXE)
if (!previous || !existsSync(previous)) throw new Error('LUMEN_PREVIOUS_EXE must name the previous production build')
const previousRuntime = process.env.LUMEN_PREVIOUS_RUNTIME_DIR && resolve(process.env.LUMEN_PREVIOUS_RUNTIME_DIR)
const s = suite('upgrade')
const dataDir = join(s.run, 'data')
const corpus = join(s.run, 'photos')
const count = 24
const pin = '583129'
const blockedProbe = '/media/thumb/2/256?v=1&upgrade-privacy-probe'
let app

function ocrJobs() {
  return JSON.parse(
    execFileSync(process.env.PYTHON ?? 'python', [join(E2E, 'lib', 'upgrade_jobs.py'), dataDir], {
      encoding: 'utf8',
    }),
  )
}

async function snapshot(page) {
  const asset = await lib(page, 'Asset', 1)
  return {
    sources: await lib(page, 'Sources'),
    albums: await lib(page, 'Albums'),
    membership: await lib(page, 'AssetAlbums', 1),
    asset: {
      favourite: asset.favourite,
      takenAt: asset.takenAt,
      dateFrom: asset.dateFrom,
      originalDate: asset.originalDate,
      originalLocation: asset.originalLocation,
      lat: asset.lat,
      lon: asset.lon,
      paths: asset.paths,
    },
    tags: await search(page, 'AssetTags', 1),
    blocks: await lib(page, 'Blocks'),
    preferences: await lib(page, 'Preferences'),
    settings: await lib(page, 'Settings'),
  }
}

try {
  execFileSync(process.env.PYTHON ?? 'python', [join(E2E, 'fixtures', 'build.py'), 'library', corpus, String(count)], {
    stdio: 'inherit',
  })
  app = await launch({
    exe: previous,
    dataDir,
    port: s.port,
    env: previousRuntime
      ? {
          LUMEN_RUNTIME_DIR: previousRuntime,
          PATH: `${previousRuntime}${delimiter}${process.env.PATH ?? process.env.Path ?? ''}`,
        }
      : {},
  })
  s.watch(app.page, { context: () => 'previous release' })
  await unthrottle(app.page)
  await lib(app.page, 'AddSources', [corpus])
  await app.page.waitForNetworkIdle()
  await app.page.reload()
  await waitIndexed(app.page, { ai: true, atLeast: count, log: console.log })
  // Add the date fixtures after the existing selection has its IDs.
  const calendars = ['calendar.jpg', 'calendar.png']
  for (const name of calendars)
    copyFileSync(join(ROOT, 'internal', 'media', 'testdata', name), join(corpus, name))
  await lib(app.page, 'Rescan')
  await waitIndexed(app.page, { ai: true, atLeast: count + calendars.length, log: console.log })
  const selection = await lib(app.page, 'Selection', { filter: '' }, [], false)
  const oldAssets = await Promise.all(selection.ids.map((id) => lib(app.page, 'Asset', id)))
  const [plain, corrected] = calendars.map((name) => oldAssets.find((a) => basename(a.paths[0]) === name))
  s.must('the previous build indexed both date fixtures', !!plain && !!corrected, [plain?.takenAt, corrected?.takenAt])
  const chosen = Date.UTC(2025, 6, 12) / 1000
  await lib(app.page, 'SetTakenAt', [corrected.id], chosen)
  await lib(app.page, 'SetFavourite', 1, true)
  const rule = { kind: '', favourites: false, from: '', to: '', tag: 0, person: 0 }
  await lib(app.page, 'CreateAlbum', 'Café 2 — manual', 'manual', rule, [1, 2, 3])
  await lib(app.page, 'CreateAlbum', 'Favourites 10', 'smart', { ...rule, favourites: true }, [])
  await search(app.page, 'TagAsset', 1, 'Manual café 2')
  await search(app.page, 'TagAsset', 1, 'Screenshots')
  await search(app.page, 'TagAsset', 2, 'Screenshots')
  await lib(app.page, 'SetTakenAt', [1], 1704067200)
  await lib(app.page, 'SetLocation', [1], 31.52, 74.36)
  const preferences = await lib(app.page, 'Preferences')
  await lib(app.page, 'SetPreferences', { ...preferences, theme: 'dark', startView: 'albums', motion: 'reduced' })
  await lib(app.page, 'SetTagConfidence', 0.03) // chosen, so a new default must leave it alone
  await lib(app.page, 'CreateBlockPIN', pin)
  await lib(app.page, 'UnlockBlocks', pin)
  await lib(app.page, 'SetBlock', 'asset', 2, '', 'photos')
  await lib(app.page, 'SetPaused', true)
  await lib(app.page, 'SetOCR', true)
  const pending = await lib(app.page, 'Progress')
  s.must('the previous build leaves durable OCR work queued', pending.ocr > 0, pending)
  const before = await snapshot(app.page)
  s.must(
    'the previous build writes the intended user state',
    before.sources.length === 1 &&
      before.albums.length === 2 &&
      before.membership.length === 1 &&
      before.asset.favourite === true &&
      before.asset.takenAt === 1704067200 &&
      before.asset.lat === 31.52 &&
      before.asset.lon === 74.36 &&
      before.tags.some((tag) => tag.name === 'Manual café 2') &&
      before.blocks.length === 1 &&
      before.preferences.theme === 'dark' &&
      before.settings.ocr === true,
    before,
  )
  writeFileSync(join(s.out, 'before.json'), JSON.stringify({ state: before, progress: pending }, null, 2))
  await close(app)
  app = undefined
  const queued = ocrJobs()
  const unfinished = queued.filter((job) => job.status === 'pending' || job.status === 'waiting')
  s.must(
    'OCR jobs for visible and blocked photos remain on disk after the previous build closes',
    [1, 2].every((id) => unfinished.some((job) => job.asset_id === id)),
    queued,
  )
  writeFileSync(join(s.out, 'queued-jobs.json'), JSON.stringify(queued, null, 2))

  app = await launch({ exe: s.exe, dataDir, port: s.port })
  s.watch(app.page, {
    context: () => 'candidate after upgrade',
    expected: (row) => (row.kind === 'console' || (row.kind === 'response' && row.status === 404)) &&
      row.url === `http://wails.localhost${blockedProbe}`,
  })
  // The visible photo is the control: a refusal alone could mean a bad URL.
  const [visibleStatus, blockedStatus] = await app.page.evaluate(async (blocked) =>
    Promise.all(['/media/thumb/1/256?v=1', blocked].map(async (url) => (await fetch(url)).status)),
    blockedProbe,
  )
  s.must(
    'blocked media remains inaccessible after the upgrade while visible media is served',
    visibleStatus === 200 && blockedStatus === 404,
    { visibleStatus, blockedStatus },
  )
  s.must('the block PIN survives the upgrade', await lib(app.page, 'BlockPINConfigured'))
  // Startup closes the previous PIN session before mounting the shell.
  await app.page.waitForSelector('aside a[href="/settings"]', { visible: true })
  await go(app.page, '/settings/blocked', 0)
  await app.page.locator('input[type="password"]').fill(pin)
  await app.page.keyboard.press('Enter')
  await app.page.waitForSelector('[data-blocked="unblock"]', { visible: true })
  const after = await snapshot(app.page)
  // Settings the previous build did not have start at their defaults.
  after.settings = Object.fromEntries(Object.keys(before.settings).map((key) => [key, after.settings[key]]))
  writeFileSync(join(s.out, 'after.json'), JSON.stringify(after, null, 2))
  for (const key of Object.keys(before))
    s.check(`${key} survive opening the library with the candidate`, isDeepStrictEqual(before[key], after[key]), {
      before: before[key],
      after: after[key],
    })
  await unthrottle(app.page)
  await waitIndexed(app.page, { atLeast: pending.total, timeout: 300_000, log: console.log })
  const leapDay = Date.UTC(2024, 1, 29, 23, 59, 59) / 1000
  const reread = await lib(app.page, 'Asset', plain.id)
  const correction = await lib(app.page, 'Asset', corrected.id)
  s.check('upgraded metadata shows the valid leap-day capture date', reread.dateFrom === 'exif' && reread.takenAt === leapDay,
    { previous: plain.takenAt, current: reread.takenAt })
  s.check('upgraded metadata retains the chosen date and repairs the original underneath it',
    correction.dateFrom === 'user' && correction.takenAt === chosen &&
    correction.originalDate?.from === 'exif' && correction.originalDate.takenAt === leapDay, correction.originalDate)
  let progress
  let completedJobs
  const deadline = Date.now() + 300_000
  do {
    progress = await lib(app.page, 'Progress')
    completedJobs = ocrJobs()
    if (completedJobs.every((job) => job.status === 'done') && progress.ocr === 0 && !progress.working.ocr) break
    await sleep(500)
  } while (Date.now() < deadline)
  s.check(
    'the candidate completes the queued OCR work without losing assets',
    progress.ocr === 0 && progress.total === pending.total && progress.errors === 0,
    progress,
  )
  writeFileSync(join(s.out, 'completed.json'), JSON.stringify(progress, null, 2))
  s.check(
    'every queued job is saved as done, including blocked photos',
    unfinished.every((queued) =>
      completedJobs.some(
        (job) => job.asset_id === queued.asset_id && job.status === 'done' && job.model_version && !job.error,
      ),
    ),
    completedJobs,
  )
  writeFileSync(join(s.out, 'completed-jobs.json'), JSON.stringify(completedJobs, null, 2))
  await s.settleErrors()
  s.check('no uncaught frontend errors in either build', s.appErrors().length === 0, s.appErrors())
} catch (error) {
  s.check('the upgrade workflow completed', false, String(error))
} finally {
  if (app) await close(app)
  s.finish()
}
