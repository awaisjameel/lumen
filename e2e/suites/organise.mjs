// Organise on disk, from the Settings screen: preview the moves of one folder,
// confirm them, then Undo, checking the files themselves each time. The
// folder contains only the suite's own files, which share a destination name.
//   node suites/organise.mjs
import { copyFileSync, existsSync, mkdirSync, readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { basename, dirname, join } from 'node:path'
import { close, go, launch, lib, resize, sleep, waitIndexed } from '../lib/app.mjs'
import { fixture, libraryCopy } from '../lib/fixtures.mjs'
import { suite } from '../lib/suite.mjs'

const s = suite('organise')
const { must } = s
const same = (path) => path.toLowerCase().replaceAll('\\', '/')

// Three photos of the library fixture, copied into a folder of their own.
const files = join(s.run, 'files')
mkdirSync(files)
const corpus = fixture('library')
const wanted = ['IMG_00400.jpg', 'IMG_00401.jpg', 'IMG_00402.jpg']
for (const entry of readdirSync(corpus, { recursive: true })) {
  const name = wanted.find((w) => entry.endsWith(w))
  if (name) copyFileSync(join(corpus, entry), join(files, name))
}

const scheme = 'Organised/snapshot'
const target = join(files, 'Organised')
mkdirSync(target)
const foreign = join(target, 'snapshot.jpg.xmp')
writeFileSync(foreign, 'foreign sidecar')
const originals = new Map(wanted.map((name) => [name, readFileSync(join(files, name))]))
const withSidecar = wanted[0]
writeFileSync(join(files, withSidecar + '.xmp'), 'original sidecar')

const report = {}
const app = await launch({ exe: s.exe, dataDir: await libraryCopy(join(s.run, 'data')), port: s.port })
const { page } = app
s.watch(page)
async function clickText(selector, text) {
  const handle = await page.waitForFunction(
    (selector, text) => [...document.querySelectorAll(selector)].find((e) => e.textContent.trim() === text),
    { timeout: 15000 },
    selector,
    text,
  )
  const element = handle.asElement()
  if (!element) throw new Error(`missing ${text}`)
  await element.click()
  await handle.dispose()
}
try {
  await resize(page, 1440, 900)
  const sources = await lib(page, 'AddSources', [files])
  const source = sources.find((x) => same(x.path) === same(files))
  if (!source) throw new Error('the isolated source was not added')
  await waitIndexed(page, { timeout: 120000 })
  // The base library already shows the grid. Reloading here can abort its
  // outstanding thumbnail reads while the new source is being reconciled.
  await page.waitForSelector('.scroller')
  let preflight
  for (let attempt = 0; attempt < 50; attempt++) {
    preflight = await lib(page, 'PlanOrganise', scheme, source.id)
    if (preflight.moves.length === wanted.length) break
    await sleep(200)
  }
  report.preflight = preflight
  must(
    'the engine plans exactly the three isolated files',
    preflight.moves.length === wanted.length,
    `${preflight.moves.length} moves`,
  )

  const named = new Set()
  const eventName = 'Organise preview event'
  for (const move of preflight.moves) {
    const event = await lib(page, 'Event', move.assetId)
    if (named.has(event.id)) continue
    await lib(page, 'SetEventName', event.id, eventName)
    named.add(event.id)
  }
  const eventPlan = await lib(page, 'PlanOrganise', '{Year}/{Month}/{Event}/{Name}', source.id)
  must(
    'the default scheme uses the names shown in Events for exactly the selected files',
    eventPlan.moves.length === wanted.length &&
      eventPlan.moves.every((move, i) =>
        same(move.from) === same(preflight.moves[i].from) &&
        basename(dirname(move.to)) === eventName &&
        basename(move.to) === basename(move.from),
      ),
    eventPlan.moves,
  )
  report.eventPlan = eventPlan

  await go(page, '/settings/organise', 0)
  await page.waitForSelector('#organise-source')
  await page.click('#organise-source')
  await clickText('[role="option"]', source.path)
  await sleep(350)
  await page.focus('#organise-scheme')
  await page.keyboard.down('Control')
  await page.keyboard.press('a')
  await page.keyboard.up('Control')
  await page.keyboard.type(scheme)
  await clickText('button', 'Preview the moves')
  await page.waitForFunction(
    (count) => document.querySelectorAll('.move').length === count,
    { timeout: 30000 },
    wanted.length,
  )
  const moves = await page.evaluate(() =>
    [...document.querySelectorAll('.move')].map((row) => [...row.querySelectorAll('.path')].map((p) => p.title)),
  )
  const own = (path) => same(path).startsWith(same(files) + '/')
  must(
    'the preview lists exactly the three isolated copies',
    moves.length === wanted.length && moves.every(([from, to]) => own(from) && own(to)),
    moves,
  )
  must(
    'the preview reserves successive names beyond the foreign sidecar',
    moves.every(([, to], i) => same(to) === same(join(target, `snapshot (${i + 2}).jpg`))),
    moves,
  )
  report.moves = moves
  await page.screenshot({ path: join(s.out, 'preview.png') })

  await clickText('button', 'Move 3 files…')
  await clickText('[role="dialog"] button', 'Move 3 files')
  await page.waitForFunction(
    () => document.querySelector('[data-organise-finished] h2')?.textContent.includes('Your files are in their new folders.'),
    { timeout: 30000, polling: 16 },
  )
  must(
    'the confirmed action moves each file on disk',
    moves.every(([from, to]) => !existsSync(from) && readFileSync(to).equals(originals.get(basename(from)))),
  )

  const [sideFrom, sideTo] = moves.find(([from]) => basename(from) === withSidecar)
  must(
    'the original sidecar moves and the foreign sidecar stays',
    !existsSync(sideFrom + '.xmp') &&
      readFileSync(sideTo + '.xmp', 'utf8') === 'original sidecar' &&
      readFileSync(foreign, 'utf8') === 'foreign sidecar',
  )

  await page.waitForFunction(() => !document.querySelector('[role="dialog"]'), { timeout: 5000 })
  await clickText('[data-organise-run] button', 'Undo…')
  await page.waitForFunction(
    () => document.querySelector('[data-confirm="ok"]')?.textContent.trim() === 'Put files back',
    { timeout: 5000 },
  )
  await clickText('[role="dialog"] button', 'Put files back')
  await page.waitForFunction(
    () => document.querySelector('.finished')?.textContent.includes('Every file is back where it was.'),
    { timeout: 30000, polling: 16 },
  )
  must(
    'Undo puts each file back where it was',
    moves.every(([from, to]) => !existsSync(to) && readFileSync(from).equals(originals.get(basename(from)))),
  )
  must(
    'Undo restores the original sidecar and keeps the foreign one',
    !existsSync(sideTo + '.xmp') &&
      readFileSync(sideFrom + '.xmp', 'utf8') === 'original sidecar' &&
      readFileSync(foreign, 'utf8') === 'foreign sidecar',
  )
  must('the screen reports no failure', !(await page.$('[data-organise-error]')))
  const runs = await lib(page, 'OrganiseRuns')
  must('the engine and the screen agree the run is undone', runs[0]?.state === 'undone', runs[0]?.state)
  report.runs = runs
  await page.screenshot({ path: join(s.out, 'undone.png') })
  await s.settleErrors()
  s.check('no uncaught frontend errors', s.appErrors().length === 0, s.appErrors().join(' || '))
} catch (e) {
  s.check('organise ran to the end', false, String(e))
  report.screen = await page.evaluate(() => document.body.innerText.slice(-1500)).catch(() => 'page unavailable')
  await page.screenshot({ path: join(s.out, 'failure.png') }).catch(() => {})
} finally {
  await close(app)
  s.finish(report)
}
