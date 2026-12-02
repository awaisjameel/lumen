// Compare the actual model's clusters with the London Set's participant IDs.
// No face, embedding or person is supplied to the engine by the fixture.
import { basename, join } from 'node:path'
import { close, launch, lib, people, unthrottle, waitIndexed } from '../lib/app.mjs'
import { until } from '../lib/controls.mjs'
import { E2E, suite } from '../lib/suite.mjs'

const s = suite('real-faces')
const dataDir = join(s.run, 'data')
const corpus = join(E2E, 'fixtures', 'faces')
const subjects = 12
const poses = 6
const size = subjects * poses
// In the pinned 640px corpus these two people each have only two photos
// passing the shipped sharpness and yaw rules. A new group needs three.
const needsNaming = ['010', '012']
const label = 'London participant 001'
let app
let failure

async function start() {
  app = await launch({ exe: s.exe, dataDir, port: s.port })
  s.watch(app.page)
  await unthrottle(app.page)
}

try {
  await start()
  const page = app.page
  await lib(page, 'AddSources', [corpus])
  const done = await waitIndexed(page, { ai: true, atLeast: size, timeout: 300_000, log: console.log })
  s.must('all portrait files finish indexing without an error', done.total === size && done.errors === 0, done)
  const ids = (await lib(page, 'Selection', { filter: '' }, [], false)).ids
  const subjectOf = new Map()
  const faceIds = new Map()
  let singleFaces = 0
  for (const id of ids) {
    const file = basename((await lib(page, 'Asset', id)).paths[0])
    const subject = file.split('_')[0]
    subjectOf.set(id, subject)
    const faces = await people(page, 'AssetFaces', id)
    if (faces?.length === 1) {
      singleFaces++
      const previous = faceIds.get(subject) ?? []
      previous.push(faces[0].id)
      faceIds.set(subject, previous)
    }
  }
  s.must('each labelled portrait has one detected face', singleFaces === size, { singleFaces, size })

  let groups
  await until(async () => {
    groups = (await people(page, 'People')) ?? []
    return groups.reduce((sum, group) => sum + group.count, 0) === (subjects - needsNaming.length) * poses
  }, 'clustering did not assign the qualifying portraits', 120_000)
  const observed = new Map()
  for (const group of groups) {
    const review = await people(page, 'PersonFaceReview', group.id)
    const subjectsInGroup = new Set(review.faces.map((face) => subjectOf.get(face.assetId)))
    s.must('a cluster contains distinct photographs of exactly one participant',
      group.count === poses && review.faces.length === poses && subjectsInGroup.size === 1 &&
      new Set(review.faces.map((face) => face.assetId)).size === poses, { group: group.id, count: group.count, subjects: [...subjectsInGroup] })
    observed.set(subjectsInGroup.values().next().value, group.id)
  }
  s.must('all eligible participants have separate groups and the two below the clarity minimum remain unplaced',
    observed.size === subjects - needsNaming.length && faceIds.size === subjects &&
    [...faceIds.keys()].every((subject) => observed.has(subject) !== needsNaming.includes(subject)), [...observed.keys()])
  for (const subject of needsNaming) {
    const faceGroup = faceIds.get(subject)
    const id = await people(page, 'NameFaces', faceGroup, `London participant ${subject}`)
    const review = await people(page, 'PersonFaceReview', id)
    s.must('manual naming places all six ungrouped faces with their correct participant',
      review.faces.length === poses && review.faces.every((f) => f.byUser && subjectOf.get(f.assetId) === subject), subject)
    observed.set(subject, id)
  }
  const id = observed.get('001')
  // The library was added through the service while Welcome was open.
  // Let the shell read it before following the People links.
  await page.waitForNetworkIdle()
  await page.reload()
  await page.locator('aside a[href="/people"]').click()
  const groupLink = `a[href="/people/${id}"]`
  await page.waitForSelector('.unnamed-grid a')
  if (!(await page.$(groupLink))) await page.locator('section[aria-label="Who are these?"] button::-p-text(Show)').click()
  await page.locator(groupLink).click()
  await page.locator('[data-action="rename"]').click()
  await page.locator('[data-person-editor] input').fill(label)
  await page.locator('[data-person-editor] button[type="submit"]').click()
  await until(async () => (await people(page, 'PersonByName', label)) === id, 'the name did not persist')
  await page.locator(`a[href="/people/${id}/faces"]`).click()
  await page.waitForFunction((count) => {
    const thumbs = [...document.querySelectorAll('[data-face] .face-tile img')]
    return thumbs.length === count && thumbs.every((img) => img.complete && img.naturalWidth > 0)
  }, { timeout: 30_000 }, poses)
  s.check('the named person opens with all six face thumbnails decoded', true)
  await s.settleErrors()
  await close(app)
  app = undefined
  await start()
  const restored = await people(app.page, 'PersonFaceReview', id)
  s.check('the name and the same six participant photos survive restart',
    restored.person.name === label && restored.faces.length === poses && restored.faces.every((face) => subjectOf.get(face.assetId) === '001'))
  for (const subject of needsNaming) {
    const review = await people(app.page, 'PersonFaceReview', observed.get(subject))
    s.check('a user-confirmed group survives restart with the same photos',
      review.faces.length === poses && review.faces.every((f) => f.byUser && subjectOf.get(f.assetId) === subject), subject)
  }
  await s.settleErrors()
  s.check('the face workflow has no unexpected frontend errors', s.appErrors().length === 0, s.appErrors())
} catch (error) {
  failure = String(error.stack ?? error)
  s.check('the real-face workflow completed', false, failure)
} finally {
  if (app) await close(app)
  s.finish({ failure })
}
