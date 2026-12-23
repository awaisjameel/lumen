// Files that change while Lumen watches them, and a Lumen that dies in the
// middle of indexing them. Every change is made on disk, as Explorer, a camera
// import or a sync program would, to the suite's own copies.
//   node suites/live-files.mjs
import { execFileSync, spawn } from 'node:child_process'
import { closeSync, copyFileSync, mkdirSync, openSync, readFileSync, readdirSync, renameSync, rmSync, writeFileSync, writeSync } from 'node:fs'
import { join } from 'node:path'
import { close, launch, lib, reload, resize, sleep, unthrottle, waitIndexed } from '../lib/app.mjs'
import { fixture } from '../lib/fixtures.mjs'
import { suite } from '../lib/suite.mjs'

const s = suite('live-files')
const corpus = fixture('library')
const photos = readdirSync(corpus, { recursive: true }).filter((name) => /\.jpg$/i.test(name)).sort().map((name) => join(corpus, name))
const tiff = readdirSync(fixture('media'), { recursive: true }).find((name) => /\.tiff?$/i.test(name))
const files = join(s.run, 'files')
const data = join(s.run, 'data')
const at = (name) => join(files, name)
mkdirSync(at('a'), { recursive: true })
photos.slice(0, 12).forEach((photo, i) => copyFileSync(photo, at(`a/p${i}.jpg`)))

let app
let page
// A photo whose file goes between being listed and being asked for is refused:
// its thumbnail in the grid, or its details here. The grid reads its days again.
const expected = (row) =>
  row.kind === 'response' &&
  ((row.status === 404 && /\/media\//.test(row.url ?? '')) ||
    (row.status === 422 && row.method === 'Asset' && row.code === 'not_found'))
async function start() {
  app = await launch({ exe: s.exe, dataDir: data, port: s.port })
  page = app.page
  s.watch(page, { expected })
  await page.waitForFunction(() => document.body.innerText.trim().length > 0)
}
/** Dies as in a power cut: nothing is flushed or handed over. */
async function kill() {
  await app.browser.disconnect()
  execFileSync('taskkill', ['/PID', String(app.proc.pid), '/T', '/F'], { stdio: 'ignore' })
  await sleep(1500)
}
/** What the library shows now, by path below the folder. */
async function shown() {
  const days = await lib(page, 'Days', '0001-01-01', '9999-12-31', { filter: '' })
  const found = new Map()
  for (const item of days.flatMap((day) => day.items)) {
    const asset = await lib(page, 'Asset', item.id).catch((e) => {
      if (String(e).includes('not_found')) return undefined
      throw e
    })
    for (const path of asset?.paths ?? []) found.set(path.slice(files.length + 1).replaceAll('\\', '/'), { id: item.id, thumb: item.t, width: asset.width, height: asset.height })
  }
  return found
}
async function becomes(label, test, timeout = 60_000) {
  const started = Date.now()
  for (;;) {
    const now = await shown()
    const value = await test(now)
    if (value) {
      s.check(label, true, `${Date.now() - started} ms`)
      return value
    }
    if (Date.now() - started > timeout) {
      s.check(label, false, [...now.keys()])
      return undefined
    }
    await sleep(400)
  }
}
const decodes = (id, thumb) =>
  page.evaluate(
    async (id, thumb) => {
      const response = await fetch(`/media/thumb/${id}/256?v=${thumb}`, { cache: 'no-store' })
      return response.ok && (await createImageBitmap(await response.blob()).then(() => true, () => false))
    },
    id,
    thumb,
  )
const indexed = () => waitIndexed(page, { timeout: 300_000 })

try {
  await start()
  await resize(page, 1200, 800)
  await unthrottle(page)
  await lib(page, 'AddSources', [files])
  await reload(page)
  await page.waitForSelector('.scroller .cell')
  await indexed()
  const first = await shown()
  s.must('the folder is indexed', first.size === 12, [...first.keys()])
  const favourite = first.get('a/p0.jpg').id
  await lib(page, 'SetFavourite', favourite, true)

  await s.guard('renames', async () => {
    renameSync(at('a/p0.jpg'), at('a/renamed été.jpg'))
    await becomes('a renamed file is the same photo', (now) => now.get('a/renamed été.jpg')?.id === favourite)
    s.check('it is still a favourite', (await lib(page, 'Asset', favourite)).favourite)
    renameSync(at('a/p1.jpg'), at('a/P1.JPG'))
    await becomes('a file renamed only in case shows its new name', (now) => now.get('a/P1.JPG')?.id === first.get('a/p1.jpg').id)
    const moved = first.get('a/p2.jpg').id
    mkdirSync(at('b.dir/deep'), { recursive: true })
    renameSync(at('a/p2.jpg'), at('b.dir/deep/p2.jpg'))
    await becomes('a moved file is the same photo', (now) => now.get('b.dir/deep/p2.jpg')?.id === moved)
    renameSync(at('b.dir'), at('c.dir'))
    await becomes('a renamed folder keeps its photos', (now) => now.get('c.dir/deep/p2.jpg')?.id === moved)
    renameSync(at('c.dir'), at('C.dir'))
    await becomes('a folder renamed only in case shows its new name', (now) => now.get('C.dir/deep/p2.jpg')?.id === moved)
    rmSync(at('C.dir'), { recursive: true })
    await becomes('a deleted folder leaves', (now) => ![...now.keys()].some((name) => name.startsWith('C.dir')))
  })

  await s.guard('content', async () => {
    copyFileSync(at('a/p3.jpg'), at('a/p3 - Copy.jpg'))
    await becomes('an exact copy joins its photo', (now) => now.get('a/p3 - Copy.jpg')?.id === first.get('a/p3.jpg').id)
    copyFileSync(photos[60], at('a/p4.jpg'))
    await becomes('a file with new content is a new photo', (now) => now.get('a/p4.jpg')?.thumb && now.get('a/p4.jpg').id !== first.get('a/p4.jpg').id)
    mkdirSync(at('h'))
    copyFileSync(photos[70], at('h/x.jpg'))
    await becomes('a new folder appears', (now) => now.has('h/x.jpg'))
    execFileSync('attrib', ['+h', at('h')])
    await becomes('a folder that is hidden leaves', (now) => !now.has('h/x.jpg'))
    execFileSync('attrib', ['-h', at('h')])
    await becomes('and returns when it is shown', (now) => now.has('h/x.jpg'))
    copyFileSync(photos[71], at('a/misnamed.heic'))
    await becomes('a JPEG named .heic is read as what it is', (now) => now.get('a/misnamed.heic')?.thumb && now.get('a/misnamed.heic').width > 0)
  })

  await s.guard('arriving', async () => {
    const bytes = readFileSync(photos[72])
    const slow = openSync(at('a/slow.jpg'), 'w')
    for (let i = 0; i < 5; i++) {
      writeSync(slow, bytes.subarray(Math.floor((i * bytes.length) / 5), Math.floor(((i + 1) * bytes.length) / 5)))
      await sleep(1200)
    }
    closeSync(slow)
    await becomes('a file copied in slowly ends whole', async (now) => {
      const file = now.get('a/slow.jpg')
      return file?.thumb && decodes(file.id, file.thumb)
    })
    const script = `$b=[IO.File]::ReadAllBytes('${photos[73]}'); $f=[IO.File]::Open('${at('a/locked.jpg')}','Create','ReadWrite','None'); $f.Write($b,0,$b.Length); $f.Flush(); Start-Sleep 6; $f.Close()`
    const writer = spawn('powershell', ['-NoProfile', '-Command', script], { stdio: 'ignore' })
    await becomes('a file its program held locked appears once released', (now) => now.has('a/locked.jpg'))
    writer.kill()
    await indexed()
    s.check('nothing is left as failed', !(await lib(page, 'Failures'))?.length, await lib(page, 'Failures'))
    writeFileSync(at('a/broken.jpg'), bytes.subarray(0, 300))
    for (let i = 0; i < 100 && !(await lib(page, 'Failures'))?.length; i++) await sleep(300)
    s.check('a damaged file is listed as failed', (await lib(page, 'Failures'))?.length > 0)
    copyFileSync(photos[74], at('a/broken.jpg'))
    await becomes('repairing it indexes it', (now) => now.get('a/broken.jpg')?.thumb)
    await indexed()
    s.check('and it is no longer listed', !(await lib(page, 'Failures'))?.length, await lib(page, 'Failures'))
  })

  await s.guard('source', async () => {
    const before = (await shown()).size
    renameSync(files, `${files}-away`)
    const availability = async () => (await lib(page, 'Sources'))[0].availability
    for (let i = 0; i < 120 && (await availability()) === 'available'; i++) await sleep(500)
    s.check('a folder that is gone is said to be unavailable', (await availability()) !== 'available', await availability())
    s.check('its photos are kept meanwhile', (await shown()).size === before)
    renameSync(`${files}-away`, files)
    for (let i = 0; i < 120 && (await availability()) !== 'available'; i++) await sleep(500)
    s.check('it is available again', (await availability()) === 'available')
    copyFileSync(photos[75], at('a/after.jpg'))
    await becomes('and watched again', (now) => now.has('a/after.jpg'))
  })

  await s.guard('viewing', async () => {
    copyFileSync(join(fixture('media'), tiff), at('a/shown.tif'))
    const tif = await becomes('a TIFF is indexed', (now) => now.get('a/shown.tif')?.thumb && now.get('a/shown.tif'))
    await reload(page)
    await page.waitForSelector(`#cell-${tif.id}`)
    await page.evaluate((id) => document.getElementById(`cell-${id}`).scrollIntoView({ block: 'center' }), tif.id)
    await page.locator(`#cell-${tif.id}`).click({ count: 2 })
    const copy = '.viewer .image-surface .original'
    await page.waitForFunction((copy) => document.querySelector(copy)?.naturalWidth > 0 && getComputedStyle(document.querySelector(copy)).display !== 'none', {}, copy)
    // Whatever indexing does around it, the picture being looked at must not
    // fall back to its thumbnail and be made again.
    await page.evaluate((copy) => {
      const shown = document.querySelector(copy)
      window.lumenLost = 0
      const look = () => {
        if (document.querySelector(copy) !== shown || getComputedStyle(shown).display === 'none') window.lumenLost++
        window.lumenLook = requestAnimationFrame(look)
      }
      look()
    }, copy)
    photos.slice(80, 110).forEach((photo, i) => copyFileSync(photo, at(`a/v${i}.jpg`)))
    await becomes('photos are indexed behind the viewer', (now) => now.has('a/v29.jpg'))
    await indexed()
    await sleep(2000)
    const lost = await page.evaluate(() => {
      cancelAnimationFrame(window.lumenLook)
      return window.lumenLost
    })
    s.check('the picture shown stays while the library changes', lost === 0, { frames: lost })
    await page.keyboard.press('Escape')
  })

  await s.guard('crashes', async () => {
    for (let round = 0; round < 3; round++) {
      photos.slice(120 + round * 60, 180 + round * 60).forEach((photo, i) => copyFileSync(photo, at(`a/k${round}-${i}.jpg`)))
      await sleep(2500 + round * 1000)
      await kill()
      await start()
    }
    await page.waitForSelector('.scroller .cell')
    await indexed()
    const now = await shown()
    const names = readdirSync(files, { recursive: true, withFileTypes: true }).filter((entry) => entry.isFile())
    s.check('every file is there after dying three times', now.size === names.length, [now.size, names.length])
    let bad = 0
    for (const file of now.values()) if (!(await decodes(file.id, file.thumb))) bad++
    s.check('every thumbnail decodes', bad === 0, bad)
    s.check('nothing failed', !(await lib(page, 'Failures'))?.length, await lib(page, 'Failures'))
    const counts = await lib(page, 'Counts')
    s.check('the counts agree with what is shown', counts.photos === new Set([...now.values()].map((file) => file.id)).size, counts)
    s.check('the favourite survived', counts.favourites === 1 && (await lib(page, 'Asset', favourite)).favourite, counts)
  })
  await s.settleErrors()
  s.check('no uncaught errors', s.appErrors().length === 0, s.appErrors())
} catch (error) {
  s.check('live files ran to the end', false, String(error.stack ?? error))
} finally {
  await close(app)
  s.finish()
}
