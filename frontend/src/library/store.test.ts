import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick, watch } from 'vue'
import {
  DAY_PAGE_SIZE,
  Device,
  engine,
  ErrorCode,
  FaceClarity,
  Filter,
  Kind,
  onLibraryChanged,
  onProgress,
  SearchBreadth,
  SourceAvailability,
  startMedia,
  WaitReason,
} from '../bridge'
import type * as Bridge from '../bridge'
import type * as Errors from '../shared/errors'
import type { Changes, DayBucket, DayItems, DayPage, GridItem, Progress, SearchResults, Selection } from '../bridge'
import { destination } from '../shared/navigation/contract'
import { scopeOf } from './navigation'
import { affects, scopeKey, useLibrary } from './store'
import { reportError } from '../shared/errors'
import { useFavouriteWrites } from '../shared/favouriteWrites'
import { recordNotifications, undo } from '../shared/testing'
import { undoOutcomes } from '../shared/undo'

vi.mock('../shared/errors', async (importOriginal) => ({
  ...(await importOriginal<typeof Errors>()),
  reportError: vi.fn(),
}))

vi.mock('../bridge', async (importOriginal) => ({
  ...(await importOriginal<typeof Bridge>()),
  engine: {
    timeline: vi.fn(),
    days: vi.fn(),
    timelinePage: vi.fn(),
    selectionDay: vi.fn(),
    search: vi.fn(),
    searchHits: vi.fn(),
    sources: vi.fn(),
    settings: vi.fn(),
    progress: vi.fn(),
    setFavourite: vi.fn(),
    applyBatch: vi.fn(),
    setPaused: vi.fn(),
    counts: vi.fn(),
    selection: vi.fn(),
    selectionRange: vi.fn(),
    validateSelection: vi.fn(),
  },
  onLibraryChanged: vi.fn(),
  onProgress: vi.fn(),
  startMedia: vi.fn(),
}))

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((done) => {
    resolve = done
  })
  return { promise, resolve }
}

const day = '2026-09-01'
const buckets: DayBucket[] = [{ day, count: 1 }]
const all = { kind: 'timeline', view: { filter: Filter.FilterAll } } as const
const favourites = { kind: 'timeline', view: { filter: Filter.FilterFavourites } } as const
const result = (id: number): DayItems[] => [{ day, items: [{ id, w: 100, h: 100, t: 1 }] }]
/** Search hits as the engine has them now. */
const hits = (...ids: number[]): GridItem[] => ids.map((id) => ({ id, w: 100, h: 100, t: 1 }))
const progress: Progress = {
  scanning: false,
  scanPath: '',
  scanSeen: 0,
  total: 0,
  metadata: 0,
  thumbnail: 0,
  embedding: 0,
  faces: 0,
  videos: 0,
  ocr: 0,
  working: { metadata: false, thumbnail: false, embedding: false, faces: false, videos: false, ocr: false },
  errors: 0,
  skipped: 0,
  paused: false,
  onBattery: false,
  waiting: WaitReason.WaitNone,
  ai: { device: Device.DeviceCPU, error: '', facesError: '' },
}

/** The library store with a grid showing it, as LibraryView does. */
function shownLibrary() {
  const lib = useLibrary()
  lib.attach()
  return lib
}

beforeEach(() => {
  setActivePinia(createPinia())
  vi.mocked(engine.timeline).mockReset().mockResolvedValue(buckets)
  vi.mocked(engine.days).mockReset()
  vi.mocked(engine.timelinePage).mockReset()
  vi.mocked(engine.selectionDay).mockReset()
  vi.mocked(engine.search).mockReset()
  vi.mocked(engine.searchHits).mockReset()
  vi.mocked(engine.sources).mockReset().mockResolvedValue([])
  vi.mocked(engine.settings).mockReset().mockResolvedValue({
    videos: false,
    aiOnBattery: false,
    tagConfidence: 0.052,
    eventGapHours: 12,
    personMinPhotos: 3,
    faceMatch: 65,
    faceClarity: FaceClarity.FaceClarityBalanced,
    searchBreadth: SearchBreadth.SearchBalanced,
    useGPU: true,
    thumbCacheMB: 2048,
    ocr: false,
    xmp: false,
    cpuThreads: 10,
    maxCPUThreads: 20,
    defaultCPUThreads: 10,
    pauseFullScreen: true,
    pauseBusy: true,
    idleOnly: false,
    excludedFormats: [],
  })
  vi.mocked(engine.progress).mockReset().mockResolvedValue(progress)
  vi.mocked(startMedia).mockReset().mockResolvedValue(undefined)
  vi.mocked(onProgress).mockReset().mockReturnValue(vi.fn())
  vi.mocked(onLibraryChanged).mockReset().mockReturnValue(vi.fn())
  vi.mocked(engine.setFavourite).mockReset().mockResolvedValue(undefined)
  vi.mocked(engine.setPaused).mockReset().mockResolvedValue(undefined)
  vi.mocked(engine.counts).mockReset().mockResolvedValue({ photos: 0, videos: 0, favourites: 0, people: 0, trash: 0 })
  vi.mocked(reportError).mockClear()
})

it('selects a partial day completely and then clears just that day', async () => {
  const lib = shownLibrary()
  vi.mocked(engine.days).mockResolvedValue([{ day, items: hits(1, 2, 3) }])
  await lib.setScope(all)
  await lib.selectItems({ day, id: 1 }, false, false)
  await lib.selectDay(day)
  expect([...lib.selectedIDs]).toEqual([1, 2, 3])
  await lib.selectDay(day)
  expect(lib.selectedIDs.size).toBe(0)
  expect(lib.selected).toBeNull()
})

it('does not apply a pending day selection after the scope changes', async () => {
  const lib = shownLibrary()
  const pending = deferred<DayItems[]>()
  vi.mocked(engine.days).mockReturnValue(pending.promise)
  await lib.setScope(all)
  const selecting = lib.selectDay(day)
  await lib.setScope(favourites)
  pending.resolve([{ day, items: hits(1, 2) }])
  await selecting
  expect(lib.selectedIDs.size).toBe(0)
})

describe('large timeline days', () => {
  const count = 10_000
  const page = (start: number): DayPage => ({
    start,
    items: hits(...Array.from({ length: Math.min(DAY_PAGE_SIZE, count - start) }, (_, index) => start + index + 1)),
    ...(start === 0 ? { place: 'Lahore' } : {}),
  })

  async function largeLibrary() {
    vi.mocked(engine.timeline).mockResolvedValue([{ day, count }])
    vi.mocked(engine.timelinePage).mockImplementation((_day, _view, start) => Promise.resolve(page(start)))
    const lib = shownLibrary()
    await lib.setScope(all)
    return lib
  }

  it('loads the intersecting pages and keeps nearby pages for a return visit', async () => {
    const lib = await largeLibrary()
    const newer = '2026-09-02'
    const older = '2026-08-31'
    vi.mocked(engine.timeline).mockResolvedValue([
      { day: newer, count: 1 },
      { day, count },
      { day: older, count: 1 },
    ])
    vi.mocked(engine.days).mockResolvedValue([])
    await lib.refresh()
    await lib.ensureViewport([newer, day, older], [{ day, start: DAY_PAGE_SIZE - 1, end: DAY_PAGE_SIZE + 1 }])
    expect(vi.mocked(engine.days).mock.calls.map(([from, to]) => [from, to])).toEqual([
      [newer, newer],
      [older, older],
    ])
    expect(vi.mocked(engine.timelinePage).mock.calls.map(([, , start]) => start)).toEqual([0, DAY_PAGE_SIZE])
    expect(lib.gridItemAt(day, DAY_PAGE_SIZE)?.id).toBe(DAY_PAGE_SIZE + 1)
    expect(lib.dayPlaces.get(day)).toBe('Lahore')
    await lib.ensureViewport([day], [{ day, start: 520, end: 540 }])
    await lib.ensureViewport([day], [{ day, start: 0, end: 16 }])
    expect(engine.timelinePage).toHaveBeenCalledTimes(3)
    expect(lib.gridItemAt(day, 0)?.id).toBe(1)
  })

  it('coalesces a fling to its latest window and shares a read with the keyboard', async () => {
    const lib = await largeLibrary()
    const first = deferred<DayPage>()
    vi.mocked(engine.timelinePage).mockReturnValueOnce(first.promise)
    const reading = lib.ensureViewport([day], [{ day, start: 0, end: 12 }])
    const key = lib.ensurePosition(day, 12)
    void lib.ensureViewport([day], [{ day, start: 131, end: 148 }])
    const last = lib.ensureViewport([day], [{ day, start: 9000, end: 9010 }])
    expect(engine.timelinePage).toHaveBeenCalledTimes(1)
    first.resolve(page(0))
    await Promise.all([reading, key, last])
    expect(vi.mocked(engine.timelinePage).mock.calls.map(([, , start]) => start)).toEqual([0, 8960])
    expect(lib.gridItemAt(day, 9000)?.id).toBe(9001)
  })

  it('keeps a failed page retryable when the other page in the same viewport succeeds', async () => {
    const logged = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    try {
      const lib = await largeLibrary()
      vi.mocked(engine.timelinePage).mockRejectedValueOnce(new Error('disk busy'))
      const windows = [{ day, start: DAY_PAGE_SIZE - 1, end: DAY_PAGE_SIZE + 1 }]
      await lib.ensureViewport([day], windows)
      expect(lib.daysError).toContain('disk busy')
      expect(lib.gridItemAt(day, DAY_PAGE_SIZE)?.id).toBe(DAY_PAGE_SIZE + 1)
      await lib.ensureViewport([day], windows)
      expect(engine.timelinePage).toHaveBeenCalledTimes(2)
      lib.retryDays()
      await lib.ensureViewport([day], windows)
      expect(lib.daysError).toBe('')
      expect(lib.gridItemAt(day, DAY_PAGE_SIZE - 1)?.id).toBe(DAY_PAGE_SIZE)
    } finally {
      logged.mockRestore()
    }
  })

  it('retires old pages when the cache fills and keeps the selected and viewed pages', async () => {
    const lib = await largeLibrary()
    for (let index = 0; index < count; index += DAY_PAGE_SIZE) {
      await lib.ensureViewport([day], [{ day, start: index, end: index + 1 }])
      if (index === 0) lib.selected = lib.selAt(day, index)
      if (index === DAY_PAGE_SIZE) lib.viewer = lib.selAt(day, index)
    }
    expect(lib.selectedItem?.id).toBe(1)
    expect(lib.viewerItem?.id).toBe(DAY_PAGE_SIZE + 1)
    expect(lib.gridItemAt(day, DAY_PAGE_SIZE * 2)).toBeNull()
    expect(lib.gridItemAt(day, count - 1)?.id).toBe(count)
    expect(Array.from({ length: count }, (_, i) => lib.gridItemAt(day, i)).filter(Boolean).length).toBeLessThanOrEqual(
      8192,
    )
  })

  it('steps between pages and selects every visible ID of a day without loading its full grid', async () => {
    const lib = await largeLibrary()
    await lib.ensurePosition(day, DAY_PAGE_SIZE - 1)
    const last = lib.selAt(day, DAY_PAGE_SIZE - 1)
    if (!last) throw new Error('the first page did not load')
    expect(await lib.neighbour(last, 1)).toEqual({ day, id: DAY_PAGE_SIZE + 1 })
    await lib.selectItems(last, false, false)
    vi.mocked(engine.selectionDay).mockResolvedValue({
      ids: Array.from({ length: count }, (_, i) => i + 1),
      revision: 2,
    })
    await lib.selectDay(day)
    expect(lib.selectedIDs.size).toBe(count)
    expect(lib.selectedDayCount(day)).toBe(count)
    await lib.selectDay(day)
    expect(lib.selectedIDs.size).toBe(0)
    expect(engine.days).not.toHaveBeenCalled()
    expect(engine.selectionDay).toHaveBeenCalledOnce()
  })

  it('relocates an open viewer by ID when changes move its photo to another page', async () => {
    const lib = await largeLibrary()
    await lib.ensurePosition(day, DAY_PAGE_SIZE)
    lib.viewer = lib.selAt(day, DAY_PAGE_SIZE)
    const anchor = DAY_PAGE_SIZE + 1
    const shifted = { ...page(0), items: [...page(0).items.slice(0, -1), ...hits(anchor)] }
    vi.mocked(engine.timelinePage).mockResolvedValueOnce(shifted)
    await lib.refresh()
    expect(engine.timelinePage).toHaveBeenLastCalledWith(day, all.view, 0, anchor, expect.anything())
    expect(lib.viewer).toEqual({ day, id: anchor })
    expect(lib.indexOf({ day, id: anchor })).toBe(DAY_PAGE_SIZE - 1)
    expect(lib.gridItemAt(day, DAY_PAGE_SIZE)).toBeNull()
  })

  it('clears pages immediately on a block and discards a late response from before it', async () => {
    const lib = await largeLibrary()
    await lib.ensurePosition(day, 0)
    const old = deferred<DayPage>()
    vi.mocked(engine.timelinePage).mockReturnValueOnce(old.promise)
    const stale = lib.ensurePosition(day, DAY_PAGE_SIZE)
    const blocked = lib.refreshVisibility()
    expect(lib.gridItemAt(day, 0)).toBeNull()
    expect(vi.mocked(engine.timelinePage).mock.calls[1]?.[4]?.aborted).toBe(true)
    await blocked
    await lib.ensurePosition(day, 0)
    old.resolve(page(DAY_PAGE_SIZE))
    await stale
    expect(lib.gridItemAt(day, DAY_PAGE_SIZE)).toBeNull()
    expect(lib.gridItemAt(day, 0)?.id).toBe(1)
  })
})

it.each([
  { filter: Filter.FilterFavourites, kind: Kind.KindPhoto },
  { filter: Filter.FilterAll, album: 5, kind: Kind.KindVideo },
])('uses the same filtered collection for buckets, visible days and selection (%o)', async (view) => {
  const lib = shownLibrary()
  vi.mocked(engine.timeline).mockResolvedValue([
    { day, count: 1 },
    { day: '2026-08-31', count: 2 },
  ])
  vi.mocked(engine.days).mockResolvedValue(result(1))
  vi.mocked(engine.selection).mockResolvedValue({ ids: [1, 2, 3], revision: 5 })
  await lib.setScope({ kind: 'timeline', view })
  expect(engine.timeline).toHaveBeenCalledWith(view, expect.anything())
  expect(engine.days).not.toHaveBeenCalled()
  expect(lib.total).toBe(3)
  await lib.ensureDays([day])
  expect(engine.days).toHaveBeenCalledExactlyOnceWith(day, day, view, expect.anything())
  expect(lib.days.get(day)?.map((item) => item.id)).toEqual([1])
  await lib.selectAllResults()
  expect(engine.selection).toHaveBeenCalledWith(view, [], false)
  expect([...lib.selectedIDs]).toEqual([1, 2, 3])
})

it('translates the existing collection media routes into store filters', () => {
  expect(scopeOf(destination({ name: 'album', params: { id: 5 }, query: { media: 'photos' } }))).toMatchObject({
    view: { filter: Filter.FilterAll, album: 5, kind: Kind.KindPhoto },
  })
  expect(scopeOf(destination({ name: 'favourites', query: { media: 'videos' } }))).toMatchObject({
    view: { filter: Filter.FilterFavourites, kind: Kind.KindVideo },
  })
})

it('refines search hits by media and favourites while preserving relevance', async () => {
  const lib = shownLibrary()
  vi.mocked(engine.search).mockResolvedValue({
    items: [
      { id: 3, w: 1, h: 1, t: 1, f: true },
      { id: 2, w: 1, h: 1, t: 1, v: true, f: true },
      { id: 1, w: 1, h: 1, t: 1, f: false },
      { id: 4, w: 1, h: 1, t: 1, f: true },
    ],
    complete: true,
    noAI: false,
    pending: 0,
    people: [],
    unassigned: [],
    description: '',
    blocked: false,
  })
  await lib.setScope({ kind: 'search', query: 'sea', media: Filter.FilterPhotos, favourites: true })
  expect(lib.days.get('best')?.map((item) => item.id)).toEqual([3, 4])
  expect(lib.total).toBe(2)
})

it('leads search results with the four best matches, then the rest, best first', async () => {
  const lib = shownLibrary()
  vi.mocked(engine.search).mockResolvedValue({
    items: [6, 5, 4, 3, 2, 1].map((id) => ({ id, w: 1, h: 1, t: 1 })),
    complete: true,
    noAI: false,
    pending: 0,
    people: [],
    unassigned: [],
    description: 'sea',
    blocked: false,
  })
  await lib.setScope({ kind: 'search', query: 'sea' })
  expect(lib.buckets).toEqual([
    { day: 'best', count: 4 },
    { day: 'results', count: 2 },
  ])
  expect(lib.days.get('best')?.map((item) => item.id)).toEqual([6, 5, 4, 3])
  expect(lib.days.get('results')?.map((item) => item.id)).toEqual([2, 1])
  await lib.selectAllResults()
  expect(engine.selection).toHaveBeenLastCalledWith({ filter: Filter.FilterAll }, [6, 5, 4, 3, 2, 1], true)
})

it('leaves first-use search empty without loading the text model', async () => {
  const lib = shownLibrary()
  await lib.setScope({ kind: 'search', query: '' })
  expect(engine.search).not.toHaveBeenCalled()
  expect(lib.total).toBe(0)
})

it('keeps existing results during a repeated search and ignores its answer after cancellation', async () => {
  const lib = shownLibrary()
  const answer: SearchResults = {
    items: hits(1, 2),
    complete: true,
    noAI: false,
    pending: 0,
    people: [],
    unassigned: [],
    description: '',
    blocked: false,
  }
  vi.mocked(engine.search).mockResolvedValueOnce(answer)
  await lib.setScope({ kind: 'search', query: 'sea', media: Filter.FilterAll })
  const pending = deferred<SearchResults>()
  vi.mocked(engine.search).mockReturnValueOnce(pending.promise)
  const refreshing = lib.setScope({ kind: 'search', query: 'sea' })
  expect(lib.searchLoading).toBe(true)
  expect(lib.total).toBe(2)
  lib.cancelSearch()
  expect(lib.searchLoading).toBe(false)
  pending.resolve({ ...answer, items: hits(3) })
  await refreshing
  expect(lib.days.get('best')?.map((item) => item.id)).toEqual([1, 2])
})

it('drops stale selected IDs before binding an additive range to a newer snapshot', async () => {
  const lib = useLibrary()
  await lib.selectItems({ day, id: 1 }, false, false)
  await lib.selectItems({ day, id: 2 }, true, false)
  vi.mocked(engine.selection).mockResolvedValueOnce({ ids: [2, 3, 4], revision: 10 })
  await lib.selectItems({ day, id: 4 }, true, true)
  expect([...lib.selectedIDs]).toEqual([2, 3, 4])
  expect(lib.selectionSnapshot).toEqual({ ids: [2, 3, 4], revision: 10 })
})

it('reads every id of the view once, then asks only whether membership changed', async () => {
  const lib = useLibrary()
  vi.mocked(engine.selection)
    .mockReset()
    .mockResolvedValue({ ids: [1, 2, 3, 4], revision: 7 })
  vi.mocked(engine.validateSelection).mockReset().mockResolvedValue(undefined)
  await lib.selectAllResults()
  await lib.selectAllResults()
  expect(engine.selection).toHaveBeenCalledTimes(1)
  expect(engine.validateSelection).toHaveBeenCalledExactlyOnceWith({ ids: [1, 2, 3, 4], revision: 7 })
  expect([...lib.selectedIDs]).toEqual([1, 2, 3, 4])

  // A photo left the view. Select all resolves current membership.
  vi.mocked(engine.validateSelection).mockRejectedValueOnce(
    new Error('changed', { cause: { code: ErrorCode.SelectionChanged } }),
  )
  vi.mocked(engine.selection).mockResolvedValueOnce({ ids: [1, 3, 4], revision: 8 })
  await lib.selectAllResults()
  expect(engine.selection).toHaveBeenCalledTimes(2)
  expect([...lib.selectedIDs]).toEqual([1, 3, 4])
  expect(lib.selectionSnapshot).toEqual({ ids: [1, 3, 4], revision: 8 })

  // Any other failure of the check is reported, and nothing is selected by guesswork.
  vi.mocked(engine.validateSelection).mockRejectedValueOnce(new Error('the database could not be read'))
  await lib.selectAllResults()
  expect(engine.selection).toHaveBeenCalledTimes(2)
  expect(reportError).toHaveBeenCalledOnce()
  expect([...lib.selectedIDs]).toEqual([1, 3, 4])
})

it('resolves only the Shift range in the timeline and ignores a superseded range', async () => {
  const lib = useLibrary()
  const pending = deferred<Selection>()
  vi.mocked(engine.selection).mockClear()
  vi.mocked(engine.selectionRange)
    .mockReset()
    .mockReturnValueOnce(pending.promise)
    .mockResolvedValueOnce({ ids: [3, 2, 1], revision: 8 })
  await lib.selectItems({ day, id: 1 }, false, false)
  const older = lib.selectItems({ day, id: 4 }, false, true)
  await lib.selectItems({ day, id: 3 }, false, true)
  pending.resolve({ ids: [4, 3, 2, 1], revision: 7 })
  await older
  expect(engine.selectionRange).toHaveBeenLastCalledWith({ filter: Filter.FilterAll }, 1, 3)
  expect(engine.selection).not.toHaveBeenCalled()
  expect([...lib.selectedIDs]).toEqual([3, 2, 1])
  expect(lib.selectionSnapshot).toEqual({ ids: [3, 2, 1], revision: 8 })
})

it('keeps the visible selection when an older select-all request finishes', async () => {
  const lib = useLibrary()
  const pending = deferred<Selection>()
  vi.mocked(engine.selection).mockReturnValueOnce(pending.promise)
  const selecting = lib.selectAllResults()
  lib.selectVisible([2])
  pending.resolve({ ids: [1, 2, 3], revision: 7 })
  await selecting
  expect([...lib.selectedIDs]).toEqual([2])
  expect(lib.selectionSnapshot).toBeNull()
})

it('does not publish a selection after the library store is disposed', async () => {
  const lib = useLibrary()
  const pending = deferred<Selection>()
  vi.mocked(engine.selection).mockReturnValueOnce(pending.promise)
  const selecting = lib.selectAllResults()
  lib.$dispose()
  pending.resolve({ ids: [1, 2, 3], revision: 7 })
  await selecting
  expect([...lib.selectedIDs]).toEqual([])
  expect(lib.selectionSnapshot).toBeNull()
})

describe('library lifetime', () => {
  it('subscribes once across initialisation retries and releases both listeners on disposal', async () => {
    const stopProgress = vi.fn()
    const stopChanges = vi.fn()
    vi.mocked(onProgress).mockReturnValue(stopProgress)
    vi.mocked(onLibraryChanged).mockReturnValue(stopChanges)
    vi.mocked(engine.sources).mockRejectedValueOnce(new Error('not ready'))
    const lib = useLibrary()
    await expect(lib.init()).rejects.toThrow('not ready')
    await lib.init()
    await lib.init()
    expect(lib.ready).toBe(true)
    expect(onProgress).toHaveBeenCalledTimes(1)
    expect(onLibraryChanged).toHaveBeenCalledTimes(1)
    lib.$dispose()
    expect(stopProgress).toHaveBeenCalledTimes(1)
    expect(stopChanges).toHaveBeenCalledTimes(1)
  })

  it('cancels day reads and discards initialisation that finishes after disposal', async () => {
    const lib = shownLibrary()
    await lib.setScope(all)
    const pendingDay = deferred<DayItems[]>()
    vi.mocked(engine.days).mockReturnValueOnce(pendingDay.promise)
    const dayLoad = lib.ensureDays([day])
    const signal = vi.mocked(engine.days).mock.calls[0]?.[3]
    const pendingSources = deferred<Bridge.Source[]>()
    vi.mocked(engine.sources).mockReturnValueOnce(pendingSources.promise)
    const initialising = lib.init()
    lib.$dispose()
    expect(signal?.aborted).toBe(true)
    pendingSources.resolve([])
    pendingDay.resolve(result(1))
    await Promise.all([initialising, dayLoad])
    expect(lib.ready).toBe(false)
    expect(lib.days.size).toBe(0)
  })
})

it('keeps where each loaded day was taken for its heading, and forgets it with the day', async () => {
  const lib = shownLibrary()
  await lib.setScope(all)
  vi.mocked(engine.days).mockResolvedValueOnce(result(1).map((d) => ({ ...d, place: 'Lahore' })))
  await lib.ensureDays([day])
  expect(lib.dayPlaces.get(day)).toBe('Lahore')
  await lib.refresh({ assets: true, thumbs: false, tags: false, people: false })
  vi.mocked(engine.days).mockResolvedValueOnce(result(1))
  await lib.ensureDays([day])
  expect(lib.dayPlaces.has(day)).toBe(false)
})

describe('optimistic actions', () => {
  it('does not undo a single favourite after a later explicit confirmation of the same value', async () => {
    const notices = recordNotifications()
    try {
      const lib = shownLibrary()
      await lib.setScope(all)
      vi.mocked(engine.days).mockResolvedValueOnce(result(1))
      await lib.ensureDays([day])
      await lib.toggleFavourite({ day, id: 1 })
      await useFavouriteWrites().write([1], () => engine.setFavourite(1, true))
      vi.mocked(engine.setFavourite).mockClear()
      const job = await undo(notices)
      expect(job.counts).toMatchObject({ superseded: 1, done: 0, failed: 0 })
      expect(engine.setFavourite).not.toHaveBeenCalled()
    } finally {
      for (const notice of notices.shown) notice.closed?.()
      notices.stop()
      undoOutcomes.value = null
    }
  })

  it('retains a refused single favourite inverse for retry after navigation', async () => {
    const notices = recordNotifications()
    try {
      const lib = shownLibrary()
      await lib.setScope(all)
      vi.mocked(engine.days).mockResolvedValueOnce(result(1))
      await lib.ensureDays([day])
      await lib.toggleFavourite({ day, id: 1 })
      vi.mocked(engine.searchHits).mockResolvedValue([{ id: 1, f: true, w: 100, h: 100, t: 1 }])
      vi.mocked(engine.applyBatch)
        .mockReset()
        .mockResolvedValueOnce([{ id: 1, code: ErrorCode.NotFound, error: 'Unavailable' }])
        .mockResolvedValueOnce([{ id: 1, code: '', error: '' }])
      const job = await undo(notices)
      expect(job.counts).toMatchObject({ done: 0, failed: 1 })
      lib.detach()
      lib.selected = { day: 'another view', id: 99 }
      await job.retry()
      expect(job.counts).toMatchObject({ done: 1, failed: 0 })
      expect(engine.applyBatch).toHaveBeenCalledTimes(2)
      expect(engine.applyBatch).toHaveBeenLastCalledWith([1], 'unfavourite', 0)
      expect(lib.selected.id).toBe(99)
    } finally {
      for (const notice of notices.shown) notice.closed?.()
      notices.stop()
      undoOutcomes.value = null
    }
  })

  it('does not let a coalesced older click run after a newer batch edit', async () => {
    const lib = shownLibrary()
    await lib.setScope(all)
    vi.mocked(engine.days).mockResolvedValueOnce(result(1))
    await lib.ensureDays([day])
    const firstWrite = deferred<undefined>()
    let persisted = false
    vi.mocked(engine.setFavourite).mockImplementation(async (_id, value) => {
      if (vi.mocked(engine.setFavourite).mock.calls.length === 1) await firstWrite.promise
      persisted = value
    })
    const selected = { day, id: 1 }
    const first = lib.toggleFavourite(selected)
    const second = lib.toggleFavourite(selected)
    const batch = useFavouriteWrites().write([1], () => engine.setFavourite(1, true))
    firstWrite.resolve(undefined)
    await Promise.all([first, second, batch])
    expect(persisted).toBe(true)
    expect(engine.setFavourite).not.toHaveBeenCalledWith(1, false)
  })

  it('keeps the newest favourite visible when an older Undo day read finishes after its save', async () => {
    const lib = shownLibrary()
    await lib.setScope(all)
    vi.mocked(engine.days).mockResolvedValueOnce(result(1))
    await lib.ensureDays([day])
    const staleRead = deferred<DayItems[]>()
    await lib.reconcileChanges()
    vi.mocked(engine.days).mockReturnValueOnce(staleRead.promise)
    const reading = lib.ensureDays([day])
    const selected = { day, id: 1 }
    await lib.toggleFavourite(selected)
    staleRead.resolve(result(1))
    await reading
    expect(lib.itemAt(selected)?.f).toBe(true)
    vi.mocked(engine.days).mockResolvedValueOnce([{ day, items: [{ id: 1, w: 100, h: 100, t: 1, f: true }] }])
    await lib.ensureDays([day])
    expect(lib.itemAt(selected)?.f).toBe(true)
  })

  it('restores the persisted favourite when two queued toggles both fail', async () => {
    vi.mocked(engine.searchHits).mockResolvedValue(hits(1))
    const lib = shownLibrary()
    await lib.setScope(all)
    vi.mocked(engine.days).mockResolvedValueOnce(result(1))
    await lib.ensureDays([day])
    let fail: (error: Error) => void = () => {
      throw new Error('the pending save has not started')
    }
    vi.mocked(engine.setFavourite)
      .mockReturnValueOnce(
        new Promise((_resolve, reject) => {
          fail = reject
        }),
      )
      .mockRejectedValueOnce(new Error('latest favourite failed'))
    const selected = { day, id: 1 }
    const first = lib.toggleFavourite(selected)
    const second = lib.toggleFavourite(selected)
    await nextTick()
    expect(engine.setFavourite).toHaveBeenCalledExactlyOnceWith(1, true)
    fail(new Error('older favourite failed'))
    await Promise.all([first, second])
    expect(engine.setFavourite).toHaveBeenLastCalledWith(1, false)
    expect(lib.itemAt(selected)?.f).toBe(false)
    expect(reportError).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ message: 'latest favourite failed' }))
  })

  it('serializes pause changes and restores the persisted state when both fail', async () => {
    const lib = useLibrary()
    lib.progress = progress
    let fail: (error: Error) => void = () => {
      throw new Error('the pending save has not started')
    }
    vi.mocked(engine.setPaused)
      .mockReturnValueOnce(
        new Promise((_resolve, reject) => {
          fail = reject
        }),
      )
      .mockRejectedValueOnce(new Error('latest pause failed'))
    const first = lib.setPaused(true)
    const second = lib.setPaused(false)
    expect(engine.setPaused).toHaveBeenCalledExactlyOnceWith(true)
    fail(new Error('older pause failed'))
    await Promise.all([first, second])
    expect(engine.setPaused).toHaveBeenLastCalledWith(false)
    expect(lib.progress.paused).toBe(false)
    expect(reportError).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ message: 'latest pause failed' }))
  })
})

describe('library requests', () => {
  it('keeps a pre-change search answer out of the grid until visibility is confirmed', async () => {
    const lib = shownLibrary()
    const search = deferred<SearchResults>()
    const visibility = deferred<GridItem[]>()
    vi.mocked(engine.search).mockReturnValueOnce(search.promise)
    vi.mocked(engine.searchHits).mockResolvedValueOnce([]).mockReturnValueOnce(visibility.promise)
    const loading = lib.setScope({ kind: 'search', query: 'beach' })
    await lib.refresh({ assets: true, thumbs: false, tags: false, people: false })
    search.resolve({
      items: result(1)[0]?.items ?? [],
      people: [],
      unassigned: [],
      description: '',
      pending: 0,
      complete: true,
      noAI: false,
      blocked: false,
    })
    await nextTick()
    expect(engine.searchHits).toHaveBeenLastCalledWith([1], expect.any(AbortSignal))
    expect(lib.days.size).toBe(0)
    expect(lib.total).toBe(0)
    visibility.resolve([])
    await loading
    expect(lib.days.size).toBe(0)
    expect(lib.timelineLoaded).toBe(true)
  })

  it('checks a pending search again when visibility changes during its check', async () => {
    const lib = shownLibrary()
    const search = deferred<SearchResults>()
    const visibility = deferred<GridItem[]>()
    vi.mocked(engine.search).mockReturnValueOnce(search.promise)
    vi.mocked(engine.searchHits).mockResolvedValueOnce([]).mockReturnValueOnce(visibility.promise).mockResolvedValue([])
    const loading = lib.setScope({ kind: 'search', query: 'beach' })
    await lib.refresh({ assets: true, thumbs: false, tags: false, people: false })
    search.resolve({
      items: result(1)[0]?.items ?? [],
      people: [],
      unassigned: [],
      description: '',
      pending: 0,
      complete: true,
      noAI: false,
      blocked: false,
    })
    await nextTick()
    await lib.refresh({ assets: true, thumbs: false, tags: false, people: false })
    visibility.resolve(hits(1))
    await loading
    expect(engine.searchHits).toHaveBeenCalledTimes(4)
    expect(lib.days.size).toBe(0)
  })

  it('does not let a prune of previous results clear a newly verified search', async () => {
    const lib = shownLibrary()
    const search = deferred<SearchResults>()
    const oldPrune = deferred<GridItem[]>()
    vi.mocked(engine.search).mockReturnValueOnce(search.promise)
    vi.mocked(engine.searchHits).mockReturnValueOnce(oldPrune.promise).mockResolvedValueOnce(hits(1))
    const loading = lib.setScope({ kind: 'search', query: 'beach' })
    const refreshing = lib.refresh({ assets: true, thumbs: false, tags: false, people: false })
    search.resolve({
      items: result(1)[0]?.items ?? [],
      people: [],
      unassigned: [],
      description: '',
      pending: 0,
      complete: true,
      noAI: false,
      blocked: false,
    })
    await loading
    expect(lib.days.get('best')?.[0]?.id).toBe(1)
    oldPrune.resolve([])
    await refreshing
    expect(lib.days.get('best')?.[0]?.id).toBe(1)
  })

  it('runs a queued timeline refresh even when the older read fails', async () => {
    const lib = shownLibrary()
    await lib.setScope(all)
    let fail: (error: Error) => void = () => {
      throw new Error('the pending read has not started')
    }
    vi.mocked(engine.timeline)
      .mockReturnValueOnce(
        new Promise((_resolve, reject) => {
          fail = reject
        }),
      )
      .mockResolvedValueOnce([{ day, count: 2 }])
    const first = lib.refresh()
    const second = lib.refresh()
    fail(new Error('older read failed'))
    await Promise.all([first, second])
    expect(lib.total).toBe(2)
    expect(lib.loadError).toBe('')
    expect(engine.timeline).toHaveBeenCalledTimes(3)
  })

  it('prunes hidden search hits without changing order or rerunning the search', async () => {
    const lib = shownLibrary()
    vi.mocked(engine.search).mockResolvedValueOnce({
      items: [3, 1, 2].map((id) => ({ id, w: 100, h: 100, t: 1 })),
      people: [{ text: 'Ali', people: [7], ambiguous: false }],
      unassigned: [],
      description: '',
      pending: 5,
      complete: false,
      noAI: false,
      blocked: false,
    })
    await lib.setScope({ kind: 'search', query: 'Ali' })
    lib.selected = { day: 'best', id: 1 }
    lib.viewer = { day: 'best', id: 1 }
    vi.mocked(engine.searchHits).mockResolvedValueOnce(hits(3, 2))
    await lib.refresh({ assets: true, thumbs: false, tags: false, people: false })
    expect(lib.days.get('best')?.map((item) => item.id)).toEqual([3, 2])
    expect(lib.total).toBe(2)
    expect(lib.buckets).toEqual([{ day: 'best', count: 2 }])
    expect(lib.searchInfo).toEqual({
      people: [{ text: 'Ali', people: [7], ambiguous: false }],
      unassigned: [],
      description: '',
      pending: 5,
      complete: false,
      noAI: false,
      blocked: false,
    })
    expect(lib.selected).toBeNull()
    expect(lib.viewer).toBeNull()
    expect(engine.search).toHaveBeenCalledTimes(1)
  })

  it('shows a search hit’s new thumbnail in place, keeping its moment and the order', async () => {
    const lib = shownLibrary()
    vi.mocked(engine.search).mockResolvedValueOnce({
      items: [
        { id: 2, w: 100, h: 100, t: 0, v: true, at: 4000 },
        { id: 1, w: 100, h: 100, t: 1 },
      ],
      people: [],
      unassigned: [],
      description: '',
      pending: 0,
      complete: true,
      noAI: false,
      blocked: false,
    })
    await lib.setScope({ kind: 'search', query: 'beach' })
    vi.mocked(engine.searchHits).mockResolvedValueOnce([{ id: 2, w: 100, h: 100, t: 3, v: true }, ...hits(1)])
    await lib.refresh({ assets: false, thumbs: true, tags: false, people: false })
    expect(engine.searchHits).toHaveBeenCalledWith([2, 1], expect.any(AbortSignal))
    expect(lib.days.get('best')).toEqual([{ id: 2, w: 100, h: 100, t: 3, v: true, at: 4000 }, ...hits(1)])
    expect(engine.search).toHaveBeenCalledTimes(1)
    await lib.refresh({ assets: false, thumbs: false, tags: true, people: true })
    expect(engine.searchHits).toHaveBeenCalledOnce()
  })

  it('ignores a superseded refresh of search hits even if its response arrives last', async () => {
    const lib = shownLibrary()
    vi.mocked(engine.search).mockResolvedValueOnce({
      items: [1, 2, 3].map((id) => ({ id, w: 100, h: 100, t: 1 })),
      people: [],
      unassigned: [],
      description: '',
      pending: 0,
      complete: true,
      noAI: false,
      blocked: false,
    })
    await lib.setScope({ kind: 'search', query: 'beach' })
    const old = deferred<GridItem[]>()
    vi.mocked(engine.searchHits).mockReturnValueOnce(old.promise).mockResolvedValueOnce(hits(2, 3))
    const first = lib.refresh({ assets: true, thumbs: false, tags: false, people: false })
    const signal = vi.mocked(engine.searchHits).mock.calls[0]?.[1]
    await lib.refresh({ assets: true, thumbs: false, tags: false, people: false })
    expect(signal?.aborted).toBe(true)
    old.resolve(hits(1))
    await first
    expect(lib.days.get('best')?.map((item) => item.id)).toEqual([2, 3])
  })

  it('clears the search bucket when no current hits remain visible', async () => {
    const lib = shownLibrary()
    vi.mocked(engine.search).mockResolvedValueOnce({
      items: result(1)[0]?.items ?? [],
      people: [],
      unassigned: [],
      description: '',
      pending: 0,
      complete: true,
      noAI: false,
      blocked: false,
    })
    await lib.setScope({ kind: 'search', query: 'beach' })
    vi.mocked(engine.searchHits).mockResolvedValueOnce([])
    await lib.refresh({ assets: true, thumbs: false, tags: false, people: false })
    expect(lib.days.size).toBe(0)
    expect(lib.buckets).toEqual([])
    expect(lib.total).toBe(0)
  })

  it('marks a detached search stale without reading visibility until shown again', async () => {
    const lib = shownLibrary()
    vi.mocked(engine.search).mockResolvedValue({
      items: [],
      people: [],
      unassigned: [],
      description: '',
      pending: 0,
      complete: true,
      noAI: false,
      blocked: false,
    })
    await lib.setScope({ kind: 'search', query: 'beach' })
    lib.detach()
    await lib.refresh({ assets: true, thumbs: false, tags: false, people: false })
    expect(engine.searchHits).not.toHaveBeenCalled()
    lib.attach()
    await lib.setScope({ kind: 'search', query: 'beach' })
    expect(engine.search).toHaveBeenCalledTimes(2)
  })

  it('prunes a pre-change search response that was still loading', async () => {
    const lib = shownLibrary()
    const pending = deferred<SearchResults>()
    vi.mocked(engine.search).mockReturnValueOnce(pending.promise)
    vi.mocked(engine.searchHits).mockResolvedValue([])
    const loading = lib.setScope({ kind: 'search', query: 'beach' })
    await lib.refresh({ assets: true, thumbs: false, tags: false, people: false })
    pending.resolve({
      items: result(1)[0]?.items ?? [],
      people: [],
      unassigned: [],
      description: '',
      pending: 0,
      complete: true,
      noAI: false,
      blocked: false,
    })
    await loading
    expect(lib.days.size).toBe(0)
    expect(lib.total).toBe(0)
    expect(engine.search).toHaveBeenCalledTimes(1)
  })

  it('loads a day again when a thumbs-only refresh cancels its pending read', async () => {
    const { CancelError } = await vi.importActual<{ CancelError: new (message: string) => Error }>('@wailsio/runtime')
    const lib = shownLibrary()
    await lib.setScope(all)
    let calls = 0
    vi.mocked(engine.days).mockImplementation(
      (_from, _to, _view, signal) =>
        new Promise((resolve, reject) => {
          calls++
          if (calls === 1) signal?.addEventListener('abort', () => reject(new CancelError('stale')))
          else resolve(result(calls))
        }),
    )
    const stop = watch(
      () => lib.days,
      () => void lib.ensureDays([day]),
      { flush: 'post' },
    )
    try {
      void lib.ensureDays([day])
      await nextTick()
      await lib.refresh({ assets: false, thumbs: true, tags: false, people: false })
      for (let i = 0; i < 20; i++) await new Promise((resolve) => setTimeout(resolve, 0))
      expect(calls).toBeGreaterThan(1)
      expect(lib.days.get(day)?.[0]?.id).toBeGreaterThan(1)
    } finally {
      stop()
    }
  })

  it('says why a day did not load, and asks again for it only when told to', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const lib = shownLibrary()
    await lib.setScope(all)
    vi.mocked(engine.days).mockRejectedValueOnce(new Error('disk busy')).mockResolvedValueOnce(result(1))
    // As the grid does: it asks for the days it shows whenever they change.
    const stop = watch(
      () => lib.days,
      () => void lib.ensureDays([day]),
      { flush: 'post' },
    )
    try {
      await lib.ensureDays([day])
      await nextTick()
      expect(lib.daysError).toBe('Something went wrong: disk busy')
      expect(engine.days).toHaveBeenCalledOnce()
      lib.retryDays()
      expect(lib.daysError).toBe('')
      await vi.waitFor(() => expect(lib.days.get(day)?.[0]?.id).toBe(1))
      expect(engine.days).toHaveBeenCalledTimes(2)
      expect(lib.daysError).toBe('')
    } finally {
      stop()
    }
  })
  it('cancels a superseded timeline read in the engine, without reporting it', async () => {
    // What the runtime rejects a cancelled call with (the bridge alone imports the runtime).
    const { CancelError } = await vi.importActual<{ CancelError: new (message: string) => Error }>('@wailsio/runtime')
    const lib = shownLibrary()
    const signals: (AbortSignal | undefined)[] = []
    vi.mocked(engine.timeline).mockImplementation(
      (_view, signal) =>
        new Promise((resolve, reject) => {
          signals.push(signal)
          signal?.addEventListener('abort', () => reject(new CancelError('superseded')))
          if (signals.length > 1) resolve(buckets)
        }),
    )
    const first = lib.setScope(all)
    await lib.setScope(favourites)
    await first
    expect(signals[0]?.aborted).toBe(true)
    expect(signals[1]?.aborted).toBe(false)
    expect(lib.loadError).toBe('')
    expect(lib.buckets).toEqual(buckets)
  })
  it('keeps place and event timelines in separate request scopes', () => {
    const place = scopeKey({ kind: 'timeline', view: { filter: Filter.FilterAll, place: 12 } })
    const event = scopeKey({ kind: 'timeline', view: { filter: Filter.FilterAll, event: 12 } })
    expect(place).not.toBe(event)
    expect(place).not.toBe(scopeKey(all))
  })
  it('does not let a previous view block or overwrite the same day in a new view', async () => {
    const lib = shownLibrary()
    await lib.setScope(all)
    const old = deferred<DayItems[]>()
    vi.mocked(engine.days).mockReturnValueOnce(old.promise).mockResolvedValueOnce(result(2))
    const pending = lib.ensureDays([day])
    await lib.setScope(favourites)
    await lib.ensureDays([day])
    expect(lib.days.get(day)?.[0]?.id).toBe(2)
    old.resolve(result(1))
    await pending
    expect(lib.days.get(day)?.[0]?.id).toBe(2)
  })

  it('discards an old response after navigating away and back', async () => {
    const lib = shownLibrary()
    await lib.setScope(all)
    const old = deferred<DayItems[]>()
    vi.mocked(engine.days).mockReturnValueOnce(old.promise).mockResolvedValueOnce(result(3))
    const pending = lib.ensureDays([day])
    await lib.setScope(favourites)
    await lib.setScope(all)
    await lib.ensureDays([day])
    old.resolve(result(1))
    await pending
    expect(lib.days.get(day)?.[0]?.id).toBe(3)
  })

  it('invalidates an in-flight day when the library changes', async () => {
    const lib = shownLibrary()
    await lib.setScope(all)
    const old = deferred<DayItems[]>()
    vi.mocked(engine.days).mockReturnValueOnce(old.promise).mockResolvedValueOnce(result(2))
    const pending = lib.ensureDays([day])
    await lib.refresh()
    old.resolve(result(1))
    await pending
    await lib.ensureDays([day])
    expect(lib.days.get(day)?.[0]?.id).toBe(2)
  })

  it('keeps the newest repeated search when responses arrive out of order', async () => {
    const lib = shownLibrary()
    const old = deferred<SearchResults>()
    vi.mocked(engine.search)
      .mockReturnValueOnce(old.promise)
      .mockResolvedValueOnce({
        items: result(2)[0]?.items ?? [],
        people: [],
        unassigned: [],
        description: '',
        pending: 0,
        complete: true,
        noAI: false,
        blocked: false,
      })
    const scope = { kind: 'search', query: 'beach' } as const
    const pending = lib.setScope(scope)
    await lib.setScope(scope)
    old.resolve({
      items: result(1)[0]?.items ?? [],
      people: [],
      unassigned: [],
      description: '',
      pending: 0,
      complete: true,
      noAI: false,
      blocked: false,
    })
    await pending
    expect(lib.days.get('best')?.[0]?.id).toBe(2)
  })

  it('removes blocked search hits immediately after a visibility change', async () => {
    const lib = shownLibrary()
    vi.mocked(engine.search)
      .mockResolvedValueOnce({
        items: result(1)[0]?.items ?? [],
        people: [],
        unassigned: [],
        description: '',
        pending: 0,
        complete: true,
        noAI: false,
        blocked: false,
      })
      .mockResolvedValueOnce({
        items: [],
        people: [],
        unassigned: [],
        description: '',
        pending: 0,
        complete: true,
        noAI: false,
        blocked: true,
      })
    await lib.setScope({ kind: 'search', query: 'Ali' })
    expect(lib.days.get('best')?.[0]?.id).toBe(1)
    await lib.refreshVisibility()
    expect(lib.days.get('best')).toBeUndefined()
    expect(lib.searchInfo?.blocked).toBe(true)
  })

  it('exposes failed searches instead of leaving only an indefinite loading indicator', async () => {
    const lib = shownLibrary()
    vi.mocked(engine.search).mockRejectedValueOnce(new Error('model unavailable'))
    await expect(lib.setScope({ kind: 'search', query: 'beach' })).rejects.toThrow('model unavailable')
    expect(lib.loadError).toContain('model unavailable')
  })

  it('clears rendered timeline media before a visibility reload finishes', async () => {
    const lib = shownLibrary()
    await lib.setScope(all)
    vi.mocked(engine.days).mockResolvedValueOnce(result(1))
    await lib.ensureDays([day])
    lib.selected = { day, id: 1 }
    lib.viewer = { day, id: 1 }
    const pending = deferred<DayBucket[]>()
    vi.mocked(engine.timeline).mockReturnValueOnce(pending.promise)
    const refresh = lib.refreshVisibility()
    expect(lib.days.size).toBe(0)
    expect(lib.selected).toBeNull()
    expect(lib.viewer).toBeNull()
    pending.resolve(buckets)
    await refresh
  })

  it('discards pre-block day requests even while the grid is detached', async () => {
    const lib = shownLibrary()
    await lib.setScope(all)
    const old = deferred<DayItems[]>()
    vi.mocked(engine.days).mockReturnValueOnce(old.promise).mockResolvedValueOnce(result(2))
    const pending = lib.ensureDays([day])
    lib.detach()
    await lib.refreshVisibility()
    old.resolve(result(1))
    await pending
    expect(lib.days.size).toBe(0)
    lib.attach()
    await lib.setScope(all)
    await lib.ensureDays([day])
    expect(lib.days.get(day)?.[0]?.id).toBe(2)
  })

  it('does not drop a change received while refreshing', async () => {
    const lib = shownLibrary()
    await lib.setScope(all)
    const old = deferred<DayBucket[]>()
    vi.mocked(engine.timeline)
      .mockReturnValueOnce(old.promise)
      .mockResolvedValueOnce([{ day, count: 2 }])
    const first = lib.refresh()
    const second = lib.refresh()
    old.resolve(buckets)
    await Promise.all([first, second])
    expect(lib.total).toBe(2)
  })

  it('clears a removed selection and viewer even when their day still contains other items', async () => {
    const lib = shownLibrary()
    await lib.setScope(favourites)
    vi.mocked(engine.days).mockResolvedValueOnce(result(1)).mockResolvedValueOnce(result(2))
    await lib.ensureDays([day])
    lib.selected = { day, id: 1 }
    lib.viewer = { day, id: 1 }
    await lib.refresh()
    await lib.ensureDays([day])
    expect(lib.selected).toBeNull()
    expect(lib.viewer).toBeNull()
  })

  it('clears the cached day and selection when a filtered day disappears', async () => {
    const lib = shownLibrary()
    await lib.setScope(favourites)
    vi.mocked(engine.days).mockResolvedValueOnce(result(1))
    await lib.ensureDays([day])
    lib.selected = { day, id: 1 }
    lib.viewer = { day, id: 1 }
    vi.mocked(engine.timeline).mockResolvedValueOnce([])
    await lib.refresh()
    expect(lib.days.has(day)).toBe(false)
    expect(lib.selected).toBeNull()
    expect(lib.viewer).toBeNull()
  })

  it('waits for a day already loading instead of giving up on it', async () => {
    const lib = shownLibrary()
    await lib.setScope(all)
    const old = deferred<DayItems[]>()
    vi.mocked(engine.days).mockReturnValueOnce(old.promise)
    const first = lib.ensureDays([day])
    const second = lib.ensureDays([day]) // e.g. the viewer's next photo while the grid loads it
    old.resolve(result(1))
    await second
    expect(lib.days.get(day)?.[0]?.id).toBe(1)
    await first
    expect(engine.days).toHaveBeenCalledTimes(1)
  })

  it('asks again for the days shown, not the timeline, when only thumbnails changed', async () => {
    const lib = shownLibrary()
    await lib.setScope(all)
    vi.mocked(engine.days).mockResolvedValue(result(1))
    await lib.ensureDays([day])
    // The grid asks for what it shows whenever days changes (LibraryView's
    // watcher, a getter: it hears of a new Map, not of triggerRef).
    watch([() => lib.days], () => void lib.ensureDays([day]), { flush: 'post' })
    await lib.refresh({ assets: false, thumbs: true, tags: false, people: false })
    for (let i = 0; i < 5; i++) await nextTick()
    expect(engine.timeline).toHaveBeenCalledTimes(1)
    expect(engine.days).toHaveBeenCalledTimes(2)
  })

  it('reloads a scope that changed while no grid showed it, when shown again', async () => {
    const lib = shownLibrary()
    await lib.setScope(all)
    lib.detach()
    vi.mocked(engine.timeline).mockResolvedValueOnce([{ day, count: 5 }])
    await lib.refresh()
    expect(lib.total).toBe(1) // nothing loaded while hidden
    lib.attach()
    await lib.setScope(all)
    expect(lib.total).toBe(5)
  })
})

describe('what a change affects', () => {
  const none = { assets: false, thumbs: false, tags: false, people: false }
  it('reloads the timeline only for changes it shows', () => {
    expect(affects(all.view, { ...none, tags: true })).toBe(false)
    expect(affects(all.view, { ...none, assets: true })).toBe(true)
    expect(affects(all.view, { ...none, thumbs: true })).toBe(false) // the days on screen reload instead
    expect(affects({ filter: Filter.FilterAll, tag: 3 }, { ...none, tags: true })).toBe(true)
    expect(affects({ filter: Filter.FilterAll, person: 3 }, { ...none, tags: true })).toBe(false)
    expect(affects({ filter: Filter.FilterAll, album: 3 }, { ...none, people: true })).toBe(true)
  })
})

describe('the Trash count', () => {
  it('is read at start and again when the library changes its assets', async () => {
    let changed!: (c: Changes) => void
    vi.mocked(onLibraryChanged).mockImplementation((callback) => {
      changed = callback
      return vi.fn()
    })
    vi.mocked(engine.counts).mockResolvedValue({ photos: 10, videos: 2, favourites: 3, people: 1, trash: 3 })
    const lib = useLibrary()
    await lib.init()
    await vi.waitFor(() => expect(lib.trashCount).toBe(3))
    vi.mocked(engine.counts).mockResolvedValue({ photos: 12, videos: 3, favourites: 4, people: 2, trash: 5 })
    changed({ assets: false, thumbs: true, tags: false, people: false })
    changed({ assets: true, thumbs: false, tags: false, people: false })
    await vi.waitFor(() => expect(lib.trashCount).toBe(5))
  })
})

describe('the folders', () => {
  it('are read again when the engine says one became reachable or not', async () => {
    let changed!: (c: Changes) => void
    vi.mocked(onLibraryChanged).mockImplementation((callback) => {
      changed = callback
      return vi.fn()
    })
    const folder = { id: 1, path: 'E:\\Camera', enabled: true, availability: SourceAvailability.SourceAvailable }
    vi.mocked(engine.sources).mockResolvedValue([folder])
    const lib = useLibrary()
    await lib.init()
    vi.mocked(engine.sources).mockResolvedValue([{ ...folder, availability: SourceAvailability.SourceUnavailable }])
    changed({ assets: false, thumbs: false, tags: false, people: false, sources: true })
    await vi.waitFor(() => expect(lib.sources[0]?.availability).toBe(SourceAvailability.SourceUnavailable))
  })
})

it('reconciles metadata only after the current grid and selection settle, and releases disposed inspectors', async () => {
  const lib = shownLibrary()
  await lib.setScope(all)
  vi.mocked(engine.days).mockResolvedValueOnce(result(1))
  await lib.ensureDays([day])
  lib.selected = { day, id: 1 }
  const reading = deferred<DayBucket[]>()
  vi.mocked(engine.timeline).mockReturnValueOnce(reading.promise)
  const inspector = vi.fn(() => Promise.resolve(lib.selected?.id))
  const stop = lib.onReconcile(inspector)
  const pending = lib.reconcileChanges()
  await nextTick()
  expect(inspector).not.toHaveBeenCalled()
  reading.resolve([])
  await pending
  expect(await inspector.mock.results[0]?.value).toBeUndefined()
  expect(lib.selected).toBeNull()
  stop()
  await lib.reconcileChanges()
  expect(inspector).toHaveBeenCalledOnce()
})

it('retains a current inspector refresh failure independently of the grid and counts', async () => {
  const lib = shownLibrary()
  await lib.setScope(all)
  const failure = new Error('Current metadata unavailable')
  const inspector = vi.fn().mockRejectedValueOnce(failure).mockResolvedValue(undefined)
  lib.onReconcile(inspector)
  await expect(lib.reconcileChanges()).rejects.toBe(failure)
  await expect(lib.reconcileChanges()).resolves.toBeUndefined()
  expect(inspector).toHaveBeenCalledTimes(2)
  expect(engine.counts).toHaveBeenCalledTimes(2)
})

it('settles a selected item leaving a retained day before an inspector reads it', async () => {
  const lib = shownLibrary()
  vi.mocked(engine.timeline).mockResolvedValue([{ day, count: 2 }])
  await lib.setScope(all)
  vi.mocked(engine.days).mockResolvedValueOnce([{ day, items: hits(1, 2) }])
  await lib.ensureDays([day])
  lib.selected = { day, id: 1 }
  vi.mocked(engine.timeline).mockResolvedValueOnce([{ day, count: 1 }])
  const rows = deferred<DayItems[]>()
  vi.mocked(engine.days).mockReturnValueOnce(rows.promise)
  const read = vi.fn(() => Promise.resolve(lib.selected?.id))
  lib.onReconcile(read)
  const pending = lib.reconcileChanges()
  await nextTick()
  expect(read).not.toHaveBeenCalled()
  rows.resolve([{ day, items: hits(2) }])
  await pending
  expect(lib.selected).toBeNull()
  expect(await read.mock.results[0]?.value).toBeUndefined()
})
