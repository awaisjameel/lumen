import { destination } from '../shared/navigation/contract'
import { mountInApp, recordNotifications } from '../shared/testing'
import { blockRequest, showBlocksChanged } from '../shared/block'
import { BlockKind } from '../bridge'
import { createTestNavigation } from '../shared/navigation/testing'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises } from '@vue/test-utils'
import { engine, ErrorCode, onLibraryChanged, Relation } from '../bridge'
import type * as Bridge from '../bridge'
import type { Changes, Face, FaceReview, Person } from '../bridge'
import PersonFaces from './PersonFaces.vue'

let navigation = createTestNavigation()
vi.mock('../bridge', async (importOriginal) => ({
  ...(await importOriginal<typeof Bridge>()),
  onLibraryChanged: vi.fn(() => () => undefined),
  engine: {
    person: vi.fn(),
    personFaceReview: vi.fn(),
    personFacePage: vi.fn(),
    rejectFaces: vi.fn(),
    people: vi.fn(),
    timeline: vi.fn().mockResolvedValue([]),
    personFacts: vi.fn().mockResolvedValue({ faces: 0, companions: [] }),
    topPlaces: vi.fn().mockResolvedValue([]),
    setPersonCover: vi.fn().mockResolvedValue(undefined),
  },
}))

const face: Face = {
  id: 11,
  assetId: 2,
  thumb: 0,
  assetW: 400,
  assetH: 300,
  video: false,
  frame: 0,
  x: 0,
  y: 0,
  w: 0.1,
  h: 0.1,
  person: 1,
  name: 'Ali',
  byUser: false,
}
const person: Person = {
  id: 1,
  name: 'Ali',
  count: 1,
  cover: face,
  me: false,
  relation: Relation.RelationNone,
  relationLabel: '',
}
let wrapper: ReturnType<typeof mountInApp> | undefined

function review(faces: Face[], shown = faces.length, revision = 1): FaceReview {
  return { person, faces: faces.slice(0, shown), ids: faces.map((f) => f.id), revision }
}

beforeEach(() => {
  setActivePinia(createPinia())
  vi.mocked(engine.person).mockReset().mockResolvedValue(person)
  vi.mocked(engine.personFaceReview)
    .mockReset()
    .mockResolvedValue(review([face]))
  vi.mocked(engine.personFacePage).mockReset()
  vi.mocked(engine.rejectFaces).mockReset().mockResolvedValue(undefined)
  vi.mocked(engine.people).mockResolvedValue([])
})
afterEach(() => {
  wrapper?.unmount()
  blockRequest.value?.answer(false)
  blockRequest.value = null
  vi.useRealTimers()
})

it('keeps the dock absent without a selection and explains why two faces cannot be a picture', async () => {
  vi.mocked(engine.personFaceReview).mockResolvedValue(review([face, { ...face, id: 12 }]))
  wrapper = mountInApp(PersonFaces, { plugins: [await testRouter()] })
  await flushPromises()
  expect(wrapper.find('[role="toolbar"][aria-label="0 selected"]').exists()).toBe(false)
  expect(wrapper.find('[data-action="reject"]').exists()).toBe(false)
  await wrapper.get('[data-face="11"] [data-tile-check]').trigger('click')
  await wrapper.get('[data-face="12"] [data-tile-check]').trigger('click')
  expect(wrapper.find('[role="toolbar"][aria-label="2 selected"]').exists()).toBe(true)
  expect(wrapper.get('[title="Select one face to use as their picture."]').attributes('disabled')).toBeDefined()
  await wrapper.get('[aria-label="Clear selection"]').trigger('click')
  expect(wrapper.find('[data-action="reject"]').exists()).toBe(false)
})

it('keeps a failed correction selected and prevents changes while the correction is saving', async () => {
  let fail: ((reason: Error) => void) | undefined
  vi.mocked(engine.rejectFaces).mockImplementation(
    () =>
      new Promise((_resolve, reject) => {
        fail = reject
      }),
  )
  const w = await mounted()
  await w.get('[data-action="reject"]').trigger('click')
  expect(w.get('[aria-label="Face 1"]').attributes('disabled')).toBeDefined()
  await w.get('[aria-label="Face 1"]').trigger('click')
  expect(w.get('[aria-label="Face 1"]').attributes('aria-pressed')).toBe('true')
  fail?.(new Error('library busy'))
  await flushPromises()
  expect(w.get('[aria-label="Face 1"]').attributes('aria-pressed')).toBe('true')
  expect(w.get('[role="alert"]').text()).toContain('library busy')
})

it('opens the shared face block flow from a quick action without changing the selection', async () => {
  const w = await mounted()
  await w.get('[aria-label="Block face 1"]').trigger('click')
  expect(blockRequest.value?.kind).toBe(BlockKind.BlockFace)
  expect(blockRequest.value?.targetID).toBe(11)
  expect(w.get('[aria-label="Face 1"]').attributes('aria-pressed')).toBe('true')
})

it('restores the previous representative face through the quiet picture notification', async () => {
  const notices = recordNotifications()
  try {
    vi.mocked(engine.personFaceReview).mockResolvedValue({
      ...review([face]),
      person: { ...person, cover: { ...face, id: 9 } },
    })
    const w = await mounted()
    await w.get('[title="Use as their picture"]').trigger('click')
    await flushPromises()
    expect(engine.setPersonCover).toHaveBeenCalledWith(1, 11)
    notices.find('faces.picture')?.actions?.[0]?.run()
    await flushPromises()
    expect(engine.setPersonCover).toHaveBeenLastCalledWith(1, 9)
  } finally {
    notices.stop()
  }
})

async function mounted() {
  wrapper = mountInApp(PersonFaces, { plugins: [await testRouter()] })
  await flushPromises()
  await wrapper.get('[aria-label="Face 1"]').trigger('click')
  return wrapper
}

it('shows a failed reload after a correction without treating it as a missing person', async () => {
  const w = await mounted()
  const replace = vi.spyOn(navigation, 'replace')
  vi.mocked(engine.personFaceReview).mockRejectedValue(new Error('disk full'))
  await w.get('[data-action="reject"]').trigger('click')
  await flushPromises()
  expect(engine.rejectFaces).toHaveBeenCalledWith(1, [11])
  expect(replace).not.toHaveBeenCalled()
  expect(w.get('[role="alert"]').text()).toContain('disk full')
})

it('leaves face review when a correction removes the person', async () => {
  const w = await mounted()
  const replace = vi.spyOn(navigation, 'replace')
  vi.mocked(engine.personFaceReview).mockRejectedValue(new Error('gone', { cause: { code: ErrorCode.NotFound } }))
  await w.get('[data-action="reject"]').trigger('click')
  await flushPromises()
  expect(replace).toHaveBeenCalledWith(destination({ name: 'people' }))
  expect(w.find('[role="alert"]').exists()).toBe(false)
})

it('updates memoised faces and prunes the selection when a reload replaces the list', async () => {
  vi.useFakeTimers()
  const listeners = new Set<(c: Changes) => void>()
  vi.mocked(onLibraryChanged).mockImplementation((cb) => {
    listeners.add(cb)
    return () => {
      listeners.delete(cb)
    }
  })
  const w = await mounted()
  expect(w.get('[aria-label="Face 1"]').attributes('aria-pressed')).toBe('true')
  await w.get('[aria-label="Face 1"]').trigger('click')
  expect(w.get('[aria-label="Face 1"]').attributes('aria-pressed')).toBe('false')
  await w.get('[aria-label="Face 1"]').trigger('click')
  vi.mocked(engine.personFaceReview).mockResolvedValue(review([{ ...face, id: 12, byUser: true }]))
  for (const changed of listeners) changed({ assets: false, thumbs: false, tags: false, people: true })
  await vi.advanceTimersByTimeAsync(3000)
  await flushPromises()
  expect(w.get('[data-face="12"] button[aria-pressed]').attributes('aria-label')).toContain('placed by you')
  expect(w.get('[data-face="12"] button[aria-pressed]').attributes('aria-pressed')).toBe('false')
  expect(w.text()).not.toContain('1 selected')
})

it('loads only the next face tiles and can correct a selection across pages', async () => {
  const all = Array.from({ length: 75 }, (_, i) => ({ ...face, id: 11 + i }))
  vi.mocked(engine.personFaceReview).mockResolvedValue(review(all, 24, 6))
  vi.mocked(engine.personFacePage).mockResolvedValueOnce({ faces: all.slice(24, 72), stale: false })
  const w = await mounted()
  expect(w.findAll('[data-face]')).toHaveLength(24)
  expect(w.text()).toContain('75 faces')
  expect(engine.personFacePage).not.toHaveBeenCalled()
  const more = w.findAll('button').find((button) => button.text().includes('Show 48 more'))
  expect(more).toBeDefined()
  await more?.trigger('click')
  await flushPromises()
  expect(engine.personFacePage).toHaveBeenCalledWith(
    1,
    6,
    all.slice(24, 72).map((f) => f.id),
  )
  expect(w.findAll('[data-face]')).toHaveLength(72)
  await w.get('[aria-label="Face 25"]').trigger('click')
  vi.mocked(engine.personFaceReview).mockResolvedValueOnce(review([face], 1, 7))
  await w.get('[data-action="reject"]').trigger('click')
  await flushPromises()
  expect(engine.rejectFaces).toHaveBeenCalledWith(1, [11, 35])
})

it('keeps select all across unloaded pages and replaces a stale ranking', async () => {
  const all = Array.from({ length: 28 }, (_, i) => ({ ...face, id: 11 + i }))
  vi.mocked(engine.personFaceReview)
    .mockResolvedValueOnce(review(all, 24, 6))
    .mockResolvedValueOnce(review(all.slice(1), 24, 7))
  vi.mocked(engine.personFacePage)
    .mockResolvedValueOnce({ faces: [], stale: true })
    .mockResolvedValueOnce({ faces: all.slice(25), stale: false })
  wrapper = mountInApp(PersonFaces, { plugins: [await testRouter()] })
  await flushPromises()
  const allButton = wrapper.findAll('button').find((button) => button.text().includes('Select all'))
  await allButton?.trigger('click')
  expect(wrapper.text()).toContain('28 selected')
  const more = wrapper.findAll('button').find((button) => button.text().includes('Show 4 more'))
  await more?.trigger('click')
  await flushPromises()
  expect(wrapper.find('[data-face="11"]').exists()).toBe(false)
  expect(wrapper.findAll('[data-face]')).toHaveLength(27)
  expect(wrapper.text()).toContain('27 selected')
})

it('keeps as many faces shown when the ranking changes while they are read again', async () => {
  const all = Array.from({ length: 80 }, (_, i) => ({ ...face, id: 11 + i }))
  vi.mocked(engine.personFaceReview)
    .mockResolvedValueOnce(review(all, 24, 6))
    .mockResolvedValueOnce(review(all, 24, 7))
    .mockResolvedValueOnce(review(all, 24, 8))
  vi.mocked(engine.personFacePage)
    .mockResolvedValueOnce({ faces: all.slice(24, 72), stale: false })
    .mockResolvedValueOnce({ faces: [], stale: true })
    .mockResolvedValueOnce({ faces: all.slice(24, 72), stale: false })
  const w = await mounted()
  await w
    .findAll('button')
    .find((button) => button.text().includes('Show 48 more'))
    ?.trigger('click')
  await flushPromises()
  expect(w.findAll('[data-face]')).toHaveLength(72)
  await w.get('[aria-label="Refresh person"]').trigger('click')
  await flushPromises()
  expect(w.findAll('[data-face]')).toHaveLength(72)
})

it('discards an in-flight page when blocking clears the review', async () => {
  const all = Array.from({ length: 27 }, (_, i) => ({ ...face, id: 11 + i }))
  vi.mocked(engine.personFaceReview)
    .mockResolvedValueOnce(review(all, 24, 6))
    .mockResolvedValueOnce(review(all.slice(0, 23), 23, 7))
  let finishPage: (() => void) | undefined
  vi.mocked(engine.personFacePage).mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        finishPage = () => resolve({ faces: all.slice(24), stale: false })
      }),
  )
  const w = await mounted()
  const more = w.findAll('button').find((button) => button.text().includes('Show 3 more'))
  await more?.trigger('click')
  expect(engine.personFacePage).toHaveBeenCalledOnce()
  await showBlocksChanged()
  finishPage?.()
  await flushPromises()
  expect(w.findAll('[data-face]')).toHaveLength(23)
  expect(w.find('[data-face="35"]').exists()).toBe(false)
  expect(w.text()).not.toContain('1 selected')
})

async function testRouter() {
  navigation = createTestNavigation()
  await navigation.push(destination({ name: 'personFaces', params: { id: 1 } }))
  return navigation
}
