// Compare the actual model's clusters with the London Set's participant IDs.
// No face, embedding or person is supplied to the engine by the fixture.
import { basename, join } from 'node:path'
import { close, go, launch, lib, people, unthrottle, waitIndexed } from '../lib/app.mjs'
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

  // A face that is not theirs waits in People for a name, from one photo.
  const wrong = (await people(page, 'PersonFaceReview', id)).faces[0].id
  await page.locator(`[data-face="${wrong}"] .face-tile`).click()
  await page.locator('[data-action="reject"]').click()
  let stranger
  await until(async () => {
    stranger = (await people(page, 'People')).find((person) => !person.name && person.count === 1)
    return stranger
  }, 'the face taken out did not become someone to name')
  s.check('a face taken out of someone comes back as an unnamed person holding that face alone',
    (await people(page, 'PersonFaceReview', stranger.id)).faces.map((face) => face.id).join() === String(wrong), stranger)
  await go(page, '/people')
  await until(() => page.evaluate((href) => document.querySelector('.unnamed-grid a')?.getAttribute('href') === href, `/people/${stranger.id}`),
    'the face taken out was not the first of the people to be named')
  s.check('that person is the first of the people to be named', true)

  // The minimum of photos is the user's: above every group's size it leaves
  // only the people they named or corrected.
  const minimum = async (n) => {
    await go(page, '/settings?section=search')
    const input = await page.waitForSelector('.person-min input', { visible: true })
    await input.click({ count: 3 })
    await page.keyboard.type(String(n))
    await page.keyboard.press('Tab')
    await until(async () => (await lib(page, 'Settings')).personMinPhotos === n, 'the minimum of photos was not saved')
  }
  const listed = async () => (await people(page, 'People')).map((person) => person.id).sort((a, b) => a - b)
  const everyone = await listed()
  const theirs = [id, stranger.id, ...needsNaming.map((subject) => observed.get(subject))].sort((a, b) => a - b)
  await minimum(poses + 1)
  s.check('a higher minimum hides the other groups, not the people the user named or corrected', (await listed()).join() === theirs.join(), await listed())
  await minimum(3)
  s.check('lowering the minimum brings them back', (await listed()).join() === everyone.join(), await listed())

  // A stricter match groups the AI's own people afresh, under new identities,
  // and leaves those the user named or corrected as they are.
  await go(page, '/settings?section=search')
  await page.waitForSelector('#face-match [role="slider"]', { visible: true })
  s.check('face matching starts at 65', (await page.$eval('#face-match [role="slider"]', (el) => el.getAttribute('aria-valuenow'))) === '65')
  await page.focus('#face-match [role="slider"]')
  await page.keyboard.press('End')
  await until(async () => (await lib(page, 'Settings')).faceMatch === 100, 'the face matching was not saved')
  const mine = new Set(theirs)
  const others = everyone.filter((person) => !mine.has(person))
  await until(async () => {
    const now = await listed()
    return now.length === everyone.length && !now.some((person) => others.includes(person))
  }, 'the other people were not grouped afresh')
  const regrouped = await listed()
  s.check('a stricter match keeps the people the user named or corrected', theirs.every((person) => regrouped.includes(person)), regrouped)
  const mixed = []
  for (const person of regrouped) {
    const { faces } = await people(page, 'PersonFaceReview', person)
    if (person !== stranger.id && new Set(faces.map((face) => subjectOf.get(face.assetId))).size !== 1) mixed.push(person)
  }
  s.check('everyone grouped afresh is one participant', mixed.length === 0, mixed)

  // Naming the face puts it back with its person, on the user's word.
  await people(page, 'NameFaces', [wrong], label)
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
