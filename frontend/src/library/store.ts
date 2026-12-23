import { defineStore } from 'pinia'
import { computed, nextTick, onScopeDispose, ref, shallowRef } from 'vue'
import {
  DAY_PAGE_SIZE,
  engine,
  ErrorCode,
  errorCode,
  EVENT_GAP_DEFAULT,
  FACE_MATCH_DEFAULT,
  FaceClarity,
  PERSON_MIN_PHOTOS_DEFAULT,
  THUMB_CACHE_DEFAULT_MB,
  Filter,
  isCancelled,
  onLibraryChanged,
  onProgress,
  PrefCategory,
  SearchBreadth,
  startMedia,
  TAG_CONFIDENCE_DEFAULT,
} from '../bridge'
import type {
  Changes,
  DayBucket,
  Family,
  GridItem,
  LibraryCounts,
  Progress,
  SearchResults,
  Selection,
  Settings,
  Source,
  View,
} from '../bridge'
import { onBlocksChanged } from '../shared/block'
import { errorText, logError, reportError } from '../shared/errors'
import { coalescedLoad, refreshAll } from '../shared/listStore'
import { latestSave } from '../shared/latestSave'
import { useFavouriteWrites } from '../shared/favouriteWrites'
import { offerFavouriteUndo } from './favouriteBatch'
import type { LatestSave } from '../shared/latestSave'
import { deleteFromDisk } from '../trash/actions'
import { showTrashUndo } from '../trash/undo'
import { usePreferences } from '../shared/preferences'
import { turns } from '../shared/turns'
import { PREFETCH_ITEMS_PER_SIDE } from './layout'

/** The item indices needed to paint a set of rows in one day. */
export interface DayWindow {
  day: string
  start: number
  end: number
}

interface DayRead {
  day: string
  start: number | null
}
const keyOf = ({ day, start }: DayRead) => (start === null ? day : `${day}:${start}`)
const pageStart = (index: number) => Math.floor(index / DAY_PAGE_SIZE) * DAY_PAGE_SIZE
const GRID_CACHE_ITEMS = 8192

/** The settings sections whose reset changes engine settings (core.PrefCategory), which are then read again. */
const ENGINE_CATEGORIES: readonly PrefCategory[] = [
  PrefCategory.PrefIndexing,
  PrefCategory.PrefSearch,
  PrefCategory.PrefFiles,
]

/**
 * The groups search results live in, as they have no days: the few best
 * matches lead, then the rest, both best first.
 */
export const BEST = 'best'
export const RESULTS = 'results'
/** How many results lead as the best match. */
export const BEST_MATCHES = 4

/** Whether a group is one of a search's, not a day. */
export function isResults(group: string): boolean {
  return group === BEST || group === RESULTS
}

/** Search results, best first, as their groups. */
function resultGroups(items: GridItem[]): { buckets: DayBucket[]; days: Map<string, GridItem[]> } {
  const groups = [
    [BEST, items.slice(0, BEST_MATCHES)],
    [RESULTS, items.slice(BEST_MATCHES)],
  ] as const
  const kept = groups.filter(([, part]) => part.length)
  return {
    buckets: kept.map(([day, part]) => ({ day, count: part.length })),
    days: new Map(kept),
  }
}

/** What the grid shows: part of the timeline, or search results (best first). */
export type Scope =
  | { kind: 'timeline'; view: View }
  | { kind: 'search'; query: string; media?: Filter; favourites?: boolean; from?: string; to?: string; place?: number }

export function scopeKey(s: Scope): string {
  if (s.kind === 'search')
    return `search:${s.query}:${s.media ?? Filter.FilterAll}:${s.favourites ?? false}:${s.from ?? ''}:${s.to ?? ''}:${s.place ?? 0}`
  const view = s.view
  return `view:${view.filter}:${view.tag ?? 0}:${view.person ?? 0}:${view.album ?? 0}:${view.place ?? 0}:${view.event ?? 0}:${view.kind ?? ''}`
}

/** Whether a change in the library can change which days and assets a timeline view shows. */
export function affects(view: View, c: Changes): boolean {
  const album = !!view.album // a smart album can select by anything
  return c.assets || (c.tags && (!!view.tag || album)) || (c.people && (!!view.person || album))
}

/** A position in the library: which day, which asset. Survives items shifting. */
export interface Sel {
  day: string
  id: number
}

/** What a search found beyond its items. */
export type SearchInfo = Omit<SearchResults, 'items'>

/**
 * Library state: the groups (days, or one group of search results) for the
 * current scope, a cache of loaded items, selection, and indexing progress.
 * Days load lazily as they scroll into view; a library change marks them
 * stale and they reload in place. While no grid is shown (attach/detach),
 * changes only mark the scope stale, and it reloads when shown again.
 */
export const useLibrary = defineStore('library', () => {
  const ready = ref(false)
  const sources = ref<Source[]>([])
  const settings = ref<Settings>({
    videos: false,
    aiOnBattery: false,
    tagConfidence: TAG_CONFIDENCE_DEFAULT,
    eventGapHours: EVENT_GAP_DEFAULT,
    personMinPhotos: PERSON_MIN_PHOTOS_DEFAULT,
    faceMatch: FACE_MATCH_DEFAULT,
    faceClarity: FaceClarity.FaceClarityBalanced,
    searchBreadth: SearchBreadth.SearchBalanced,
    useGPU: true,
    thumbCacheMB: THUMB_CACHE_DEFAULT_MB,
    ocr: false,
    xmp: false,
    // The machine's threads come with the settings; none until they load.
    cpuThreads: 0,
    maxCPUThreads: 0,
    defaultCPUThreads: 0,
    pauseFullScreen: true,
    pauseBusy: true,
    idleOnly: false,
    excludedFormats: [],
  })
  /** Why a page action in Settings failed (adding a folder, exporting sidecars). */
  const settingsError = ref('')
  /** Why the newest save of a setting failed, by setting; cleared by its next change. */
  const settingErrors = ref<Partial<Record<keyof Settings, string>>>({})
  let confidenceSave: LatestSave<number> | null = null
  const settingFailed = (key: keyof Settings) => (e: unknown) => (settingErrors.value[key] = errorText(e))
  // Each setting's save queue remembers the last value saved, to roll back
  // to: reloadSettings forgets them all once the library holds other values.
  const settingQueues: { forget: () => void; flush: () => Promise<void> }[] = []
  // A reset has the settings to itself: a change made meanwhile waits and
  // is applied to what the reset left.
  const resets = turns()

  /**
   * A save for one setting: it shows the new value at once, saves the newest
   * one asked for (see latestSave), and on failure puts back the last saved
   * and says why. saved runs after a save that is still the newest.
   */
  function settingSave<K extends keyof Settings>(
    key: K,
    save: (value: Settings[K]) => Promise<void>,
    saved?: () => unknown,
  ): (value: Settings[K]) => Promise<void> {
    let queue: LatestSave<Settings[K]> | null = null
    settingQueues.push({ forget: () => (queue = null), flush: () => queue?.flush() ?? Promise.resolve() })
    return async (value) => {
      while (resets.pending) await resets.pending
      queue ??= latestSave(save, settings.value[key], {
        saved,
        rollback: (last) => (settings.value[key] = last),
        failed: settingFailed(key),
      })
      settings.value[key] = value
      settingErrors.value[key] = ''
      return queue(value)
    }
  }

  const saveVideos = settingSave('videos', engine.setVideos)
  const saveAIOnBattery = settingSave('aiOnBattery', engine.setAIOnBattery)
  const savePauseFullScreen = settingSave('pauseFullScreen', engine.setPauseFullScreen)
  const savePauseBusy = settingSave('pauseBusy', engine.setPauseBusy)
  const saveIdleOnly = settingSave('idleOnly', engine.setIdleOnly)
  const saveOCR = settingSave('ocr', engine.setOCR)
  const saveXMP = settingSave('xmp', engine.setXMP)
  const saveEventGap = settingSave('eventGapHours', engine.setEventGapHours, () => refresh())
  const savePersonMinPhotos = settingSave('personMinPhotos', engine.setPersonMinPhotos)
  const saveFaceMatch = settingSave('faceMatch', engine.setFaceMatch)
  const saveFaceClarity = settingSave('faceClarity', engine.setFaceClarity)
  const saveSearchBreadth = settingSave('searchBreadth', engine.setSearchBreadth)
  const saveUseGPU = settingSave('useGPU', engine.setUseGPU)
  const saveThumbCacheMB = settingSave('thumbCacheMB', engine.setThumbCacheMB)
  const saveCPUThreads = settingSave('cpuThreads', engine.setCPUThreads)

  function confidenceQueue() {
    confidenceSave ??= latestSave(engine.setTagConfidence, settings.value.tagConfidence, {
      saved: () => refresh(),
      rollback: (value) => (settings.value.tagConfidence = value),
      failed: settingFailed('tagConfidence'),
    })
    return confidenceSave
  }

  function intendTagConfidence(value: number) {
    confidenceQueue().touch()
    settings.value.tagConfidence = value
    settingErrors.value.tagConfidence = ''
  }

  async function saveTagConfidence(value: number) {
    while (resets.pending) await resets.pending
    return confidenceQueue()(value)
  }

  // Each format's exclusion is saved in turn, so two changed quickly end as
  // the user left them. The formats are separate choices: one that fails is
  // said even when a later one is saved, and the newest to finish shows what
  // the library holds.
  let formatSaves = Promise.resolve()
  let storedFormats: Family[] | null = null
  let formatRevision = 0
  /** Makes indexing leave a photo format out, or take it in again. */
  async function saveFormatExcluded(family: Family, excluded: boolean): Promise<void> {
    while (resets.pending) await resets.pending
    storedFormats ??= [...settings.value.excludedFormats]
    const revision = ++formatRevision
    settingErrors.value.excludedFormats = ''
    const others = settings.value.excludedFormats.filter((f) => f !== family)
    settings.value.excludedFormats = excluded ? [...others, family] : others
    formatSaves = formatSaves.then(async () => {
      try {
        await engine.setFormatExcluded(family, excluded)
        const others = (storedFormats ?? []).filter((f) => f !== family)
        storedFormats = excluded ? [...others, family] : others
      } catch (e) {
        settingFailed('excludedFormats')(e)
      }
      if (revision === formatRevision) settings.value.excludedFormats = [...(storedFormats ?? [])]
    })
    return formatSaves
  }

  /** Reads the settings again as the library holds them (after a reset changed them there). */
  async function reloadSettings(): Promise<void> {
    const set = await engine.settings()
    for (const queue of settingQueues) queue.forget()
    confidenceSave = null
    storedFormats = null
    settingErrors.value = {}
    settings.value = set
    await refresh() // the tag confidence and the event gap decide what the views hold
  }

  /** A reset follows pending saves; later edits wait for the reset and its refreshed values. */
  function resetPreferences(categories: readonly PrefCategory[]): Promise<void> {
    return resets.take(async () => {
      await Promise.all([...settingQueues.map((queue) => queue.flush()), confidenceSave?.flush(), formatSaves])
      try {
        await usePreferences().reset(categories)
      } finally {
        // Also after a refusal: a reset may have changed part of what it names.
        if (categories.some((category) => ENGINE_CATEGORIES.includes(category))) await reloadSettings()
      }
    })
  }
  const progress = shallowRef<Progress | null>(null) // replaced whole by each event

  const scope = ref<Scope>({ kind: 'timeline', view: { filter: Filter.FilterAll } })
  const buckets = shallowRef<DayBucket[]>([]) // replaced whole: thousands of days
  const timelineLoaded = ref(false)
  const loadError = ref('')
  /** Why the newest load of days failed: their cells wait until retryDays, a scroll or a library change. */
  const daysError = ref('')
  const searchInfo = ref<SearchInfo | null>(null)
  const searchLoading = ref(false)

  // One item map for complete days, large-day pages and search results.
  // notifyDays tells consumers when cached items or pages have changed.
  const days = shallowRef(new Map<string, GridItem[]>())
  // day -> where most of its items were taken, for its heading; set with days.
  const dayPlaces = shallowRef(new Map<string, string>())
  /**
   * Tells the views days changed (or its items did, in place). A new Map, not
   * triggerRef: a watcher of () => days skips its callback when the value is
   * the same object, and the grid's (LibraryView) is how stale days are asked
   * for again.
   */
  function notifyDays() {
    days.value = new Map(days.value)
  }
  const fresh = new Set<string>() // windows loaded since the last change
  const inflight = new Map<string, Promise<void>>() // window -> the load under way
  const failedWindows = new Map<string, string>()
  // One recency budget for whole ordinary days and the pages of large ones.
  // Results are already bounded by search and are outside the timeline cache.
  const retained = new Map<string, { read: DayRead; weight: number }>()
  let retainedWeight = 0
  let gridKeys = new Set<string>()
  const daySummary = shallowRef<{ day: string; ids: number[] } | null>(null)
  let summaryRequest: { day: string; revision: number; result: Promise<number[]> } | null = null
  const bucketCounts = computed(() => new Map(buckets.value.map(({ day, count }) => [day, count])))
  const isPaged = (day: string) => !isResults(day) && (bucketCounts.value.get(day) ?? 0) > PREFETCH_ITEMS_PER_SIDE
  const wholeBands = computed(() => {
    let band = 0
    const bands = new Map<string, number>()
    for (const { day } of buckets.value) {
      if (isPaged(day)) band++
      else bands.set(day, band)
    }
    return bands
  })
  let generation = 0 // changes even when returning to a previously visited scope
  let loadRequest = 0
  let dayRevision = 0
  // Cancel reads whose answers would be dropped: the scope's groups when it
  // loads again, the days' when they go stale (dayRevision).
  let loadAbort = new AbortController()
  let daysAbort = new AbortController()
  let resultsAbort = new AbortController()
  let resultsRequest = 0
  let resultsRevision = 0 // search hits may have changed (hidden, or a new thumbnail)
  let shown = 0 // grids showing the scope (see attach)
  let stale = false // the library changed while no grid showed it

  const selected = ref<Sel | null>(null)
  const selectedIDs = shallowRef(new Set<number>())
  const selectionSnapshot = shallowRef<Selection | null>(null)
  let selectionRequest = 0
  let selectionAnchor: Sel | null = null

  // Select all and Control+Shift reuse the last complete timeline resolution
  // while its membership revision is still current.
  let timelineIDs: { scope: Scope; result: Selection } | null = null

  async function resultSelection() {
    const current = scope.value
    if (current.kind === 'search') {
      const ids = resultItems().map((item) => item.id)
      return engine.selection({ filter: Filter.FilterAll }, ids, true)
    }
    const kept = timelineIDs?.scope === current ? timelineIDs.result : null
    if (kept) {
      try {
        await engine.validateSelection(kept)
        return kept
      } catch (e) {
        if (errorCode(e) !== ErrorCode.SelectionChanged) throw e
      }
    }
    const result = await engine.selection(current.view, [], false)
    timelineIDs = { scope: current, result }
    return result
  }

  async function selectItems(sel: Sel, control: boolean, shift: boolean) {
    const mine = ++selectionRequest
    const anchor = selectionAnchor ?? selected.value
    selected.value = sel
    if (shift && anchor) {
      try {
        const current = scope.value
        if (!control && current.kind === 'timeline') {
          const range = await engine.selectionRange(current.view, anchor.id, sel.id)
          if (mine !== selectionRequest || !range.ids.length) return
          selectedIDs.value = new Set(range.ids)
          selectionSnapshot.value = range
          return
        }
        const result = await resultSelection()
        if (mine !== selectionRequest) return
        const ids = result.ids
        const from = ids.indexOf(anchor.id),
          to = ids.indexOf(sel.id)
        if (from < 0 || to < 0) return
        const range = ids.slice(Math.min(from, to), Math.max(from, to) + 1)
        if (control) {
          const present = new Set(ids)
          selectedIDs.value = new Set([...selectedIDs.value].filter((id) => present.has(id)).concat(range))
        } else selectedIDs.value = new Set(range)
        selectionSnapshot.value = { ...result, ids: [...selectedIDs.value] }
      } catch (e) {
        if (mine === selectionRequest) reportError(e)
      }
    } else {
      selectionAnchor = sel
      const ids = control ? new Set(selectedIDs.value) : new Set<number>()
      if (control && ids.has(sel.id)) ids.delete(sel.id)
      else ids.add(sel.id)
      selectedIDs.value = ids
      selectionSnapshot.value = null
      if (!ids.size) selected.value = null
    }
  }

  async function selectAllResults() {
    const mine = ++selectionRequest
    try {
      const result = await resultSelection()
      if (mine !== selectionRequest) return
      selectedIDs.value = new Set(result.ids)
      selectionSnapshot.value = result
    } catch (e) {
      if (mine === selectionRequest) reportError(e)
    }
  }

  /** Toggle a whole day without discarding selections made in other days. */
  async function selectDay(day: string) {
    const mine = ++selectionRequest
    const current = generation
    const revision = dayRevision
    let items: number[]
    try {
      if (isPaged(day)) items = await readDaySelection(day)
      else {
        await ensureDays([day])
        items = fresh.has(day) ? (days.value.get(day) ?? []).map((item) => item.id) : []
      }
    } catch (e) {
      if (mine === selectionRequest && current === generation && !isCancelled(e)) reportError(e)
      return
    }
    if (mine !== selectionRequest || current !== generation || revision !== dayRevision || !items.length) return
    const ids = new Set(selectedIDs.value)
    const all = items.every((id) => ids.has(id))
    for (const id of items) {
      if (all) ids.delete(id)
      else ids.add(id)
    }
    selectedIDs.value = ids
    selectionSnapshot.value = null
    if (!selected.value || !ids.has(selected.value.id)) {
      const first = items[0]
      selected.value = first !== undefined && !all ? { day, id: first } : findLoaded((item) => ids.has(item.id))
      if (selected.value && !itemAt(selected.value)) await refreshFocus(selected.value)
    }
  }

  function readDaySelection(day: string): Promise<number[]> {
    const { value: s } = scope
    if (s.kind !== 'timeline') return Promise.resolve([])
    if (daySummary.value?.day === day) return Promise.resolve(daySummary.value.ids)
    const current = generation
    const revision = dayRevision
    if (summaryRequest?.day === day && summaryRequest.revision === revision) return summaryRequest.result
    const result = engine
      .selectionDay(s.view, day, daysAbort.signal)
      .then(({ ids }) => {
        if (current === generation && revision === dayRevision) {
          daySummary.value = { day, ids }
          return ids
        }
        return []
      })
      .finally(() => {
        if (summaryRequest?.result === result) summaryRequest = null
      })
    summaryRequest = { day, revision, result }
    return result
  }

  function selectedDayCount(day: string): number {
    const ids = selectedIDs.value
    if (!ids.size) return 0
    const summary = daySummary.value
    if (summary?.day === day) return summary.ids.reduce((count, id) => count + Number(ids.has(id)), 0)
    let count = 0
    for (const items of loadedDayParts(day)) {
      for (const item of items) if (ids.has(item.id)) count++
    }
    return count
  }

  function clearSelection() {
    selectionAnchor = null
    selectionRequest++
    selectedIDs.value = new Set()
    selectionSnapshot.value = null
  }

  function selectVisible(ids: number[]) {
    clearSelection()
    selectedIDs.value = new Set(ids)
  }
  const viewer = ref<Sel | null>(null)
  const showDetails = ref(false)

  const total = computed(() => buckets.value.reduce((n, b) => n + b.count, 0))
  const selectedItem = computed(() => itemAt(selected.value))
  /**
   * The selected items whose days are loaded, in the grid's order: what the
   * details panel steps through when several are selected. A selection of
   * every result can hold more than is loaded; those are left out.
   */
  const selectedLoaded = computed<Sel[]>(() => {
    const ids = selectedIDs.value
    if (ids.size < 2) return []
    const out: Sel[] = []
    for (const { day } of buckets.value) {
      for (const items of loadedDayParts(day)) {
        for (const item of items) if (ids.has(item.id)) out.push({ day, id: item.id })
      }
    }
    return out
  })
  const viewerItem = computed(() => itemAt(viewer.value))
  const isSearch = computed(() => scope.value.kind === 'search')
  const inTrash = computed(() => scope.value.kind === 'timeline' && scope.value.view.filter === Filter.FilterTrash)
  const counts = shallowRef<LibraryCounts>({ photos: 0, videos: 0, favourites: 0, people: 0, trash: 0 })
  const countsLoaded = ref(false)
  const trashCount = computed(() => counts.value.trash)

  function* loadedDayParts(day: string): Iterable<GridItem[]> {
    const whole = days.value.get(day)
    if (whole) yield whole
    else if (isPaged(day)) {
      // Read in grid order for the details panel's selected items.
      const starts: number[] = []
      for (const { read } of retained.values()) {
        if (read.day === day && read.start !== null) starts.push(read.start)
      }
      for (const start of starts.sort((a, b) => a - b)) {
        const items = days.value.get(keyOf({ day, start }))
        if (items) yield items
      }
    }
  }

  function findLoaded(matches: (item: GridItem) => boolean): Sel | null {
    for (const [key, items] of days.value) {
      const item = items.find(matches)
      if (item) return { day: retained.get(key)?.read.day ?? key, id: item.id }
    }
    return null
  }

  function gridItemAt(day: string, index: number): GridItem | null {
    if (index < 0) return null
    const list = days.value.get(day)
    if (list) return list[index] ?? null
    const start = pageStart(index)
    return days.value.get(keyOf({ day, start }))?.[index - start] ?? null
  }

  function itemAt(p: Sel | null): GridItem | null {
    if (!p) return null
    return gridItemAt(p.day, indexOf(p))
  }

  function indexOf(p: Sel): number {
    const whole = days.value.get(p.day)
    if (whole) return whole.findIndex((x) => x.id === p.id)
    for (const [key, { read }] of retained) {
      if (read.day !== p.day || read.start === null) continue
      const index = days.value.get(key)?.findIndex((item) => item.id === p.id) ?? -1
      if (index >= 0) return read.start + index
    }
    return -1
  }

  // Assets being taken out of the view (trashed, restored, deleted) -> where
  // the viewer and selection go once they are gone. A reload that lands before
  // the engine answers drops the asset from the grid; it must advance, not close.
  const advancing = new Map<number, Sel | null>()
  function movedOn(p: Sel): Sel | null {
    return advancing.get(p.id) ?? null
  }

  /** The asset at index i of a day, as a selection (if that day is loaded). */
  function selAt(day: string, i: number): Sel | null {
    const it = gridItemAt(day, i)
    return it ? { day, id: it.id } : null
  }

  let stopProgress: (() => void) | null = null
  let stopChanges: (() => void) | null = null
  let disposed = false
  const initialise = coalescedLoad(
    async () => {
      const [s, set, p] = await Promise.all([engine.sources(), engine.settings(), engine.progress(), startMedia()])
      return { s, set, p }
    },
    ({ s, set, p }) => {
      if (disposed) return
      sources.value = s
      settings.value = set
      progress.value ??= p // an event is newer than the snapshot
      ready.value = true
    },
  )
  /**
   * Load the initial state. Throws if the engine can't be reached. Events
   * are followed first, so none sent while this loads is missed.
   */
  async function init() {
    if (ready.value || disposed) return
    stopProgress ??= onProgress((p) => (progress.value = p))
    stopChanges ??= onLibraryChanged((c) => {
      void refresh(c).catch(logError)
      if (c.assets || c.people) void loadCounts()
      // A folder became reachable or not (or the list changed): the
      // Library's notice follows.
      if (c.sources) void reloadSources().catch(logError)
    })
    await initialise()
    void loadCounts()
  }
  const stopBlocks = onBlocksChanged(() => refreshVisibility())
  onScopeDispose(() => {
    stopBlocks()
    disposed = true
    clearSelection()
    timelineIDs = null
    stopProgress?.()
    stopChanges?.()
    generation++
    loadRequest++
    resultsRequest++
    loadAbort.abort()
    daysAbort.abort()
    resultsAbort.abort()
  })

  /** Load the current scope's groups (and, for a search, its results). */
  async function load() {
    const s = scope.value
    const current = generation
    const request = ++loadRequest
    let revision = resultsRevision
    resultsAbort.abort()
    resultsRequest++
    loadAbort.abort()
    loadAbort = new AbortController()
    const { signal } = loadAbort
    loadError.value = ''
    searchLoading.value = s.kind === 'search'
    stale = false
    try {
      if (s.kind === 'search') {
        const r = s.query
          ? await engine.search(s.query, signal)
          : {
              items: [],
              people: [],
              unassigned: [],
              description: '',
              pending: 0,
              complete: true,
              noAI: false,
              blocked: false,
            }
        if (current !== generation || request !== loadRequest) return
        let items = r.items
        // A pre-change answer must be read again before any of its hits
        // reach the grid. Repeat if another change arrived during the read.
        while (revision !== resultsRevision) {
          revision = resultsRevision
          items = await currentHits(items, signal)
          if (current !== generation || request !== loadRequest) return
        }
        if (s.media || s.favourites || s.from || s.to || s.place) {
          items = await refineHits(items, s, signal)
          if (current !== generation || request !== loadRequest) return
          while (revision !== resultsRevision) {
            revision = resultsRevision
            items = await refineHits(await currentHits(items, signal), s, signal)
            if (current !== generation || request !== loadRequest) return
          }
        }
        // A refresh of the previous results must not replace these hits.
        resultsAbort.abort()
        resultsRequest++
        searchInfo.value = {
          pending: r.pending,
          complete: r.complete,
          people: r.people,
          unassigned: r.unassigned,
          description: r.description,
          noAI: r.noAI,
          blocked: r.blocked,
        }
        showResults(items)
      } else {
        const b = await engine.timeline(s.view, signal)
        if (current !== generation || request !== loadRequest) return
        const focused = [selected, viewer].flatMap((target) =>
          target.value ? [{ target, position: target.value, paged: isPaged(target.value.day) }] : [],
        )
        buckets.value = b
        for (const [key, { read }] of retained) {
          const { day, start } = read
          if (!bucketCounts.value.has(day) || (start !== null) !== isPaged(day) || (start !== null && !fresh.has(key)))
            forgetWindow(key)
        }
        await Promise.all(
          focused.map(async ({ target, position, paged }) => {
            if (!bucketCounts.value.has(position.day)) target.value = movedOn(position)
            else if (paged || isPaged(position.day)) await refreshFocus(position)
          }),
        )
        if (current !== generation || request !== loadRequest) return
        notifyDays()
      }
      timelineLoaded.value = true
    } catch (e) {
      if (current !== generation || request !== loadRequest || isCancelled(e)) return
      loadError.value = errorText(e)
      throw e
    } finally {
      if (request === loadRequest) searchLoading.value = false
    }
  }

  /** A search's results, best first. */
  function resultItems(): GridItem[] {
    return [...(days.value.get(BEST) ?? []), ...(days.value.get(RESULTS) ?? [])]
  }

  function showResults(items: GridItem[]) {
    const groups = resultGroups(items)
    buckets.value = groups.buckets
    days.value = groups.days
    for (const { day } of groups.buckets) fresh.add(day)
  }

  /** Stop a search while keeping any already visible, revalidated results. */
  function cancelSearch() {
    loadAbort.abort()
    loadRequest++
    searchLoading.value = false
    timelineLoaded.value = true
  }

  /** Every loaded day is stale: reads of them under way are cancelled. */
  function staleDays() {
    dayRevision++
    daysAbort.abort()
    daysAbort = new AbortController()
    daySummary.value = null
    clearWindowErrors() // the grid asks for its days again
  }

  /** Search hits as they are now (see engine.searchHits), each keeping the moment it was found at. */
  async function currentHits(items: GridItem[], signal: AbortSignal): Promise<GridItem[]> {
    const moments = new Map(items.map((item) => [item.id, item.at]))
    const hits = await engine.searchHits(
      items.map((item) => item.id),
      signal,
    )
    return hits.map((item) => {
      const at = moments.get(item.id)
      return at ? { ...item, at } : item
    })
  }

  /** Refine only the engine's visible hits, preserving their relevance order. */
  async function refineHits(items: GridItem[], s: Extract<Scope, { kind: 'search' }>, signal: AbortSignal) {
    let result = items.filter(
      (item) =>
        (!s.favourites || item.f) &&
        (s.media === Filter.FilterPhotos ? !item.v : s.media === Filter.FilterVideos ? !!item.v : true),
    )
    if (s.from || s.to || s.place) {
      const view = { filter: Filter.FilterAll, place: s.place ?? 0 }
      const buckets = (await engine.timeline(view, signal)).filter(
        (bucket) => (!s.from || bucket.day >= s.from) && (!s.to || bucket.day <= s.to),
      )
      const allowed = new Set<number>()
      const wanted = new Set(result.map((item) => item.id))
      for (const bucket of buckets) {
        const rows = await engine.days(bucket.day, bucket.day, view, signal)
        for (const row of rows) for (const item of row.items) if (wanted.has(item.id)) allowed.add(item.id)
      }
      result = result.filter((item) => allowed.has(item.id))
    }
    return result
  }

  async function refreshResults() {
    const current = generation
    const load = loadRequest
    const request = ++resultsRequest
    resultsAbort.abort()
    resultsAbort = new AbortController()
    const items = resultItems()
    try {
      const updated = await currentHits(items, resultsAbort.signal)
      const kept = scope.value.kind === 'search' ? await refineHits(updated, scope.value, resultsAbort.signal) : updated
      if (current !== generation || load !== loadRequest || request !== resultsRequest) return
      showResults(kept)
      if (selected.value && !itemAt(selected.value)) selected.value = movedOn(selected.value)
      if (viewer.value && !itemAt(viewer.value)) viewer.value = movedOn(viewer.value)
      stale = false
    } catch (e) {
      if (current !== generation || request !== resultsRequest || isCancelled(e)) return
      throw e
    }
  }

  /**
   * Reload after the engine reports changes (all, if c is not given): counts,
   * then visible days on demand. Search results are read again in place: they
   * lose hidden hits and show new thumbnails; searching again picks up new
   * photos without reshuffling a live search.
   */
  let refreshing: Promise<void> | null = null
  // Metadata can change while the scope's count and day buckets stay the same.
  const contentRevision = ref(0)
  async function refresh(c?: Changes) {
    const s = scope.value
    if (s.kind === 'search') {
      if (c && !c.assets && !c.thumbs) return
      resultsRevision++
      if (!shown) {
        resultsAbort.abort()
        resultsRequest++
        stale = true
        return
      }
      return refreshResults()
    }
    if (c && !affects(s.view, c) && !c.thumbs) return
    if (!shown) {
      stale = true // loaded when a grid shows it again
      return
    }
    staleDays()
    fresh.clear()
    if (c && !affects(s.view, c)) {
      // Only thumbnails changed: the days and counts stand, and the view
      // asks again for the days it shows.
      notifyDays()
      return
    }
    contentRevision.value++
    if (refreshing) return refreshing
    refreshing = (async () => {
      try {
        for (;;) {
          const revision = contentRevision.value
          try {
            await load()
          } catch (e) {
            if (revision === contentRevision.value || isSearch.value || disposed) throw e
            // A failed older read must not discard a newer library change.
            continue
          }
          if (revision === contentRevision.value || isSearch.value || disposed) break
        }
      } finally {
        refreshing = null
      }
    })()
    return refreshing
  }

  /** A privacy change must remove covered search hits immediately. */
  async function refreshVisibility() {
    clearSelection()
    void loadCounts()
    if (scope.value.kind === 'search') {
      timelineLoaded.value = false
      days.value = new Map()
      dayPlaces.value = new Map()
      buckets.value = []
      await setScope(scope.value)
    } else {
      generation++
      staleDays()
      inflight.clear()
      fresh.clear()
      clearGrid()
      selected.value = null
      viewer.value = null
      await refresh({ assets: true, thumbs: false, tags: true, people: true })
    }
  }

  /** Whether any of the days is neither loaded nor on its way. */
  function needsDays(want: string[]): boolean {
    return !isSearch.value && want.some((day) => !isPaged(day) && needsWindow(day))
  }

  const needsWindow = (key: string) => !fresh.has(key) && !inflight.has(key)

  function clearGrid() {
    retained.clear()
    retainedWeight = 0
    gridKeys.clear()
    gridReads = []
    days.value = new Map()
    dayPlaces.value = new Map()
  }

  function placeForDay(day: string, place?: string) {
    const current = dayPlaces.value
    if (current.get(day) === place || (!place && !current.has(day))) return
    const next = new Map(current)
    if (place) next.set(day, place)
    else next.delete(day)
    dayPlaces.value = next
  }

  function forgetWindow(key: string) {
    const entry = retained.get(key)
    if (!entry) return
    const { read, weight } = entry
    retainedWeight -= weight
    retained.delete(key)
    fresh.delete(key)
    days.value.delete(key)
    if (!read.start) placeForDay(read.day)
  }

  function keepWindow(read: DayRead, items: GridItem[], place?: string) {
    const key = keyOf(read)
    const previous = retained.get(key)
    if (previous) retainedWeight -= previous.weight
    retained.delete(key)
    const weight = Math.max(1, items.length)
    retained.set(key, { read, weight })
    retainedWeight += weight
    if (items.length) days.value.set(key, items)
    else days.value.delete(key)
    if (!read.start) placeForDay(read.day, place)
    fresh.add(key)
  }

  function trimWindows(protectedKeys: readonly string[]) {
    if (retainedWeight <= GRID_CACHE_ITEMS) return
    const keep = new Set([...gridKeys, ...protectedKeys])
    for (const position of [selected.value, viewer.value]) {
      if (position) {
        const index = indexOf(position)
        if (index >= 0) keep.add(keyOf(readFor(position.day, index)))
      }
    }
    for (const key of retained.keys()) {
      if (!keep.has(key)) forgetWindow(key)
      if (retainedWeight <= GRID_CACHE_ITEMS) break
    }
  }

  function readFor(day: string, index: number): DayRead {
    return { day, start: isPaged(day) ? pageStart(index) : null }
  }

  function publishWindows(protectedKeys: readonly string[]) {
    trimWindows(protectedKeys)
    for (const key of protectedKeys) failedWindows.delete(key)
    daysError.value = failedWindows.values().next().value ?? ''
    notifyDays()
  }

  function clearWindowErrors() {
    failedWindows.clear()
    daysError.value = ''
  }

  /**
   * Keep one viewport read at a time. A fling queues the latest window, and
   * the cache still shares any ready pages with keyboard and viewer reads.
   */
  let gridReads: DayRead[] = []
  const readViewport = coalescedLoad(
    () => ensureWindows(gridReads.filter((read) => !failedWindows.has(keyOf(read)))),
    () => undefined,
  )

  function ensureViewport(want: string[], windows: DayWindow[]) {
    const reads = new Map<string, DayRead>()
    for (const day of want) {
      if (!isPaged(day)) reads.set(day, readFor(day, 0))
    }
    for (const { day, start, end } of windows) {
      if (!isPaged(day)) {
        reads.set(day, readFor(day, 0))
        continue
      }
      for (let i = pageStart(start); i < end; i += DAY_PAGE_SIZE) {
        const read = { day, start: i }
        reads.set(keyOf(read), read)
      }
    }
    for (const key of gridKeys) {
      if (!reads.has(key)) failedWindows.delete(key)
    }
    daysError.value = failedWindows.values().next().value ?? ''
    gridKeys = new Set(reads.keys())
    gridReads = [...reads.values()]
    if ([...gridKeys].some((key) => needsWindow(key) && !failedWindows.has(key))) return readViewport()
    touchWindows(gridKeys)
    return Promise.resolve()
  }

  function ensureDays(want: string[]) {
    return ensureWindows(want.map((day) => readFor(day, 0)))
  }

  function ensurePosition(day: string, index: number) {
    return ensureWindows([readFor(day, index)])
  }

  function touchWindows(keys: Iterable<string>) {
    for (const key of keys) {
      const entry = retained.get(key)
      if (!entry) continue
      retained.delete(key)
      retained.set(key, entry)
    }
  }

  async function ensureWindows(reads: DayRead[]) {
    const s = scope.value
    if (s.kind !== 'timeline') return
    const wanted = new Map(reads.map((read) => [keyOf(read), read]))
    touchWindows(wanted.keys())
    const waiting = new Set<Promise<void>>()
    const whole = new Map<number, string[]>()
    for (const [key, { day, start }] of wanted) {
      const pending = inflight.get(key)
      if (pending) waiting.add(pending)
      else if (needsWindow(key)) {
        if (start !== null) {
          waiting.add(
            requestWindows([key], async (signal) => {
              const page = await engine.timelinePage(day, s.view, start, 0, signal)
              return () => keepWindow({ day, start }, page.items, page.place)
            }),
          )
        } else {
          // A contiguous whole-day request must never cross an oversized day.
          const band = wholeBands.value.get(day) ?? 0
          let bandDays = whole.get(band)
          if (!bandDays) whole.set(band, (bandDays = []))
          bandDays.push(day)
        }
      }
    }
    for (const days of whole.values()) waiting.add(loadDays(s.view, days.sort()))
    await Promise.all(waiting)
  }

  function requestWindows(keys: string[], read: (signal: AbortSignal) => Promise<() => void>) {
    const current = generation
    const revision = dayRevision
    const admit = () => current === generation && revision === dayRevision
    const request = read(daysAbort.signal)
      .then((apply) => {
        if (admit()) {
          apply()
          publishWindows(keys)
        }
      })
      .catch((e: unknown) => {
        if (!admit() || isCancelled(e)) return
        logError(e)
        const message = errorText(e)
        for (const key of keys) failedWindows.set(key, message)
        daysError.value = message
      })
      .finally(() => {
        for (const key of keys) if (inflight.get(key) === request) inflight.delete(key)
        // Release before the grid asks again about a superseded read.
        if (current === generation && revision !== dayRevision) notifyDays()
      })
    for (const key of keys) inflight.set(key, request)
    return request
  }

  function loadDays(view: View, missing: string[]) {
    const [from, to] = [missing[0], missing.at(-1)]
    if (from === undefined || to === undefined) return Promise.resolve()
    return requestWindows(missing, async (signal) => {
      const got = await engine.days(from, to, view, signal)
      const found = new Map(got.map((day) => [day.day, day]))
      return () => {
        for (const day of missing) {
          const row = found.get(day)
          keepWindow({ day, start: null }, row?.items ?? [], row?.place)
        }
        // A filter or source edit can remove a selected item while its day remains.
        for (const target of [selected, viewer]) {
          const position = target.value
          if (position && missing.includes(position.day) && !itemAt(position)) target.value = movedOn(position)
        }
      }
    })
  }

  function focusFresh(position: Sel): boolean {
    const index = indexOf(position)
    if (isPaged(position.day) && index < 0) return false
    return fresh.has(keyOf(readFor(position.day, Math.max(0, index))))
  }

  function refreshFocus(position: Sel) {
    const s = scope.value
    if (s.kind !== 'timeline' || focusFresh(position)) return Promise.resolve()
    const { day, id } = position
    if (!isPaged(day)) return ensureDays([day])
    const key = `${day}:id:${id}`
    return (
      inflight.get(key) ??
      requestWindows([key], async (signal) => {
        const page = await engine.timelinePage(day, s.view, 0, id, signal)
        return () => {
          if (page.start >= 0) keepWindow({ day, start: page.start }, page.items, page.place)
          else {
            for (const target of [selected, viewer]) {
              if (target.value?.day === day && target.value.id === id) target.value = movedOn(target.value)
            }
          }
        }
      })
    )
  }

  /** Ask again for the days the grid shows, after a load of them failed. */
  function retryDays() {
    clearWindowErrors()
    for (const position of [selected.value, viewer.value])
      if (position && isPaged(position.day)) void refreshFocus(position)
    notifyDays()
  }

  /**
   * The next (dir 1) or previous (dir -1) asset in grid order, loading the
   * neighbouring day if needed. A day reloaded meanwhile (the library
   * changed) is asked for again once.
   */
  async function neighbour(sel: Sel, dir: 1 | -1): Promise<Sel | null> {
    const current = generation
    const revision = dayRevision
    if (isPaged(sel.day) && !focusFresh(sel)) await refreshFocus(sel)
    if (current !== generation || revision !== dayRevision) return null
    const i = indexOf(sel)
    const count = days.value.get(sel.day)?.length ?? bucketCounts.value.get(sel.day) ?? 0
    const next = i + dir
    if (i >= 0 && next >= 0 && next < count) {
      if (isPaged(sel.day)) await ensurePosition(sel.day, next)
      return current === generation && revision === dayRevision ? selAt(sel.day, next) : null
    }
    const k = buckets.value.findIndex((b) => b.day === sel.day)
    const nb = buckets.value[k + dir]
    if (k < 0 || !nb) return null
    const index = dir > 0 ? 0 : nb.count - 1
    for (let tries = 0; tries < 2 && !gridItemAt(nb.day, index); tries++) {
      await ensurePosition(nb.day, index)
      if (current !== generation || revision !== dayRevision) return null
    }
    const end = dir < 0 ? (days.value.get(nb.day)?.length ?? nb.count) - 1 : 0
    return selAt(nb.day, end)
  }

  /** Show another scope. Searching again with the same words re-runs the search. */
  async function setScope(s: Scope) {
    if (scopeKey(s) === scopeKey(scope.value) && timelineLoaded.value && s.kind !== 'search') {
      if (stale) await refresh()
      return
    }
    const refreshingSearch = s.kind === 'search' && scopeKey(s) === scopeKey(scope.value) && timelineLoaded.value
    scope.value = s
    generation++
    staleDays()
    inflight.clear()
    selected.value = null
    clearSelection()
    viewer.value = null
    if (!refreshingSearch) {
      searchInfo.value = null
      clearGrid()
      buckets.value = []
    }
    fresh.clear()
    timelineLoaded.value = false
    await load()
  }

  /**
   * A grid starts (attach) or stops (detach) showing the scope. The viewer
   * belongs to the grid, so it closes with it.
   */
  function attach() {
    shown++
  }
  function detach() {
    shown = Math.max(0, shown - 1)
    if (!shown) viewer.value = null
  }

  /**
   * Flip an asset's favourite flag: shown at once, put back if the engine
   * refuses. Clicks on one asset take turns, so the flag always ends as the
   * engine has it.
   */
  const favouriting = new Map<number, { persisted: boolean; revision: number }>()
  const favouriteWrites = useFavouriteWrites()
  async function toggleFavourite(p: Sel | null) {
    const it = itemAt(p)
    if (!p || !it) return
    const fav = !it.f
    const set = (value: boolean) => {
      const item = itemAt(p) // the day may have been reloaded meanwhile
      if (item) {
        item.f = value
        notifyDays()
      }
    }
    const status = favouriting.get(it.id) ?? { persisted: !!it.f, revision: 0 }
    favouriting.set(it.id, status)
    const revision = ++status.revision
    // Reserve at the click, before waiting. A per-asset latestSave queue
    // inside these shared turns could enqueue an old click after a new batch.
    const lease = favouriteWrites.begin([it.id])
    let retained = false
    set(fav)
    try {
      const written = await favouriteWrites.take(async () => {
        if (!lease.current(it.id)) return false
        try {
          await engine.setFavourite(it.id, fav)
          status.persisted = fav
          return true
        } catch (e) {
          if (!lease.current(it.id)) return false
          // Another batch may have committed since this control first saved.
          // Re-read under the same turn instead of rolling back a cached flag.
          try {
            const previous = (await engine.searchHits([it.id])).find((item) => item.id === it.id)
            if (previous) status.persisted = !!previous.f
          } catch (readError) {
            logError(readError)
          }
          if (lease.current(it.id)) {
            set(status.persisted)
            reportError(e)
          }
          return false
        }
      })
      if (!lease.current(it.id)) return
      if (written) set(fav)
      const s = scope.value
      if (s.kind === 'timeline' && s.view.filter !== Filter.FilterFavourites && !s.view.album) {
        // An older Undo refresh may still be reading these cells.
        // Keep the committed flag and re-read only visible days.
        staleDays()
        fresh.clear()
        notifyDays()
      } else await refresh().catch(logError)
      await loadCounts()
      if (!written || !lease.current(it.id)) return
      offerFavouriteUndo(favouriteWrites, lease, [it.id], fav, reconcileChanges)
      retained = true
    } finally {
      if (!retained) lease.release()
      if (favouriting.get(it.id) === status && status.revision === revision) favouriting.delete(it.id)
    }
  }

  /**
   * Pause or resume indexing: shown at once, put back (and said) if the
   * engine refuses. The next progress event confirms it.
   */
  let pauseSave: LatestSave<boolean> | null = null
  function setPaused(paused: boolean) {
    const p = progress.value
    pauseSave ??= latestSave(engine.setPaused, p?.paused ?? false, {
      rollback: (value) => {
        if (progress.value) progress.value = { ...progress.value, paused: value }
      },
      failed: reportError,
    })
    if (p) progress.value = { ...p, paused }
    return pauseSave(paused)
  }

  const readCounts = coalescedLoad(engine.counts, (value) => {
    if (disposed) return
    counts.value = value
    countsLoaded.value = true
  })
  /** Read how many assets the Trash holds; a failure is logged, the count stays. */
  async function loadCounts() {
    try {
      await readCounts()
    } catch (e) {
      logError(e)
    }
  }

  /** The Trash changed: the grid and the Trash's count show it now. */
  async function trashChanged() {
    await Promise.all([refresh().catch(logError), loadCounts()])
  }

  const reconcilers = new Set<() => Promise<unknown>>()
  /** Mounted metadata contributes reads of its current entity, never a captured selection. */
  function onReconcile(read: () => Promise<unknown>): () => void {
    reconcilers.add(read)
    return () => reconcilers.delete(read)
  }
  onScopeDispose(() => reconcilers.clear())

  /** Inverse outcomes retain a separate, retryable refresh failure. */
  function reconcileChanges() {
    const grid = refresh()
    // A correction can hide or move the selected item. Let the current grid
    // and its mounted inspector settle before asking for metadata again.
    const metadata = grid
      .catch(() => undefined)
      .then(async () => {
        await nextTick()
        while (!disposed && shown && scope.value.kind === 'timeline' && selected.value && !focusFresh(selected.value)) {
          await refreshFocus(selected.value)
          if (daysError.value) throw new Error(daysError.value)
          await nextTick()
        }
        await refreshAll(...[...reconcilers].map((read) => Promise.resolve().then(read)))
      })
    return refreshAll(grid, readCounts(), metadata)
  }

  /**
   * Run a change that takes the asset at p out of this view (trashing,
   * restoring, deleting from disk) and move the viewer and the selection on
   * to its neighbour, the next photo or else the previous. Failures are
   * reported; the result says whether the change was made, with its value.
   */
  async function removeFromView<T>(p: Sel, change: () => Promise<T>): Promise<{ value: T } | null> {
    const next = (await neighbour(p, 1)) ?? (await neighbour(p, -1))
    let done: { value: T } | null = null
    advancing.set(p.id, next)
    try {
      done = { value: await change() }
    } catch (e) {
      reportError(e)
    } finally {
      advancing.delete(p.id)
    }
    if (done) {
      if (viewer.value?.id === p.id) viewer.value = next
      if (selected.value?.id === p.id) selected.value = next
    }
    await trashChanged() // even after a failure: it may have done part of the work
    return done
  }

  /** Move an asset to the Trash, which offers to undo it. */
  async function moveToTrash(p: Sel) {
    if (await removeFromView(p, () => engine.trashAssets([p.id]))) showTrashUndo([p.id], restoreAssets)
  }

  /** Take the trashed asset at p out of the Trash. */
  async function restoreFromTrash(p: Sel) {
    await removeFromView(p, () => engine.restoreAssets([p.id]))
  }

  /** Take assets out of the Trash (Undo of moving them there). Throws if the engine refuses. */
  async function restoreAssets(ids: number[]) {
    try {
      await engine.restoreAssets(ids)
    } finally {
      await trashChanged()
    }
  }

  /** Reload the folders (after adding or removing one), then what they hold. */
  const reloadSources = coalescedLoad(engine.sources, (got) => (sources.value = got))
  async function sourcesChanged() {
    await reloadSources()
    await refresh()
  }

  return {
    ready,
    sources,
    settings,
    settingsError,
    settingErrors,
    saveVideos,
    saveFormatExcluded,
    resetPreferences,
    saveAIOnBattery,
    savePauseFullScreen,
    savePauseBusy,
    saveIdleOnly,
    saveOCR,
    saveXMP,
    saveEventGap,
    savePersonMinPhotos,
    saveFaceMatch,
    saveFaceClarity,
    saveSearchBreadth,
    saveUseGPU,
    saveThumbCacheMB,
    saveCPUThreads,
    intendTagConfidence,
    saveTagConfidence,
    progress,
    scope,
    buckets,
    timelineLoaded,
    loadError,
    daysError,
    searchInfo,
    searchLoading,
    dayPlaces,
    cancelSearch,
    days,
    selected,
    selectedIDs,
    selectionSnapshot,
    selectVisible,
    selectItems,
    selectAllResults,
    selectDay,
    clearSelection,
    viewer,
    showDetails,
    total,
    selectedItem,
    selectedLoaded,
    viewerItem,
    isSearch,
    inTrash,
    trashCount,
    itemAt,
    gridItemAt,
    findLoaded,
    indexOf,
    selAt,
    init,
    refresh,
    contentRevision,
    refreshVisibility,
    needsDays,
    ensureDays,
    ensurePosition,
    ensureViewport,
    isPaged,
    readDaySelection,
    selectedDayCount,
    retryDays,
    neighbour,
    setScope,
    attach,
    detach,
    toggleFavourite,
    setPaused,
    sourcesChanged,
    loadCounts,
    loadTrashCount: loadCounts,
    counts,
    countsLoaded,
    trashChanged,
    reconcileChanges,
    onReconcile,
    removeFromView,
    moveToTrash,
    restoreFromTrash,
    restoreAssets,
  }
})

type Library = ReturnType<typeof useLibrary>

/** What the Viewer's bar offers besides browsing; an action that is absent is not offered. */
export interface ViewerActions {
  favourite?: () => void
  moveToTrash?: () => void
  restore?: () => void
  deleteFromDisk?: () => void
  /** Whether the details panel, and the key that toggles it, are offered. */
  details: boolean
}

/**
 * Where the Viewer's photos come from: the library grid (and the Trash, which
 * is the grid showing trashed photos) or the Blocked screen's browser. The
 * Viewer asks its source for the photo shown and the one beside it, and for
 * what it may do with it, so it knows nothing of days or blocks.
 */
export interface ViewerSource {
  first?: () => Promise<void>
  /** A bounded neighbourhood, in this source's order. */
  window?: () => Promise<GridItem[]>
  jump?: (id: number) => void
  /** The id of the photo shown, even before its item has loaded. */
  readonly id: number | null
  /** The photo shown, or null while it is not in the source's items. */
  readonly item: GridItem | null
  /** The photo as the library grid addresses it, for the details panel; null for a source without one. */
  readonly sel: Sel | null
  /** Moves to the next (1) or previous (-1) photo, if there is one. */
  step: (dir: 1 | -1) => Promise<void>
  /** Closes the Viewer. */
  close: () => void
  /** Called as the photo is looked at (a video playing), by sources whose screen locks when unused. */
  touch?: () => void
  readonly actions: ViewerActions
}

/**
 * The library grid as a Viewer source. It reads the store at each call, so a
 * change of scope or an item reloaded in place is seen as it happens.
 */
export function libraryViewerSource(lib: Library): ViewerSource {
  return {
    async first() {
      const day = lib.buckets[0]?.day
      const from = lib.viewer
      if (!day || !from) return
      await lib.ensurePosition(day, 0)
      if (lib.viewer === from) lib.viewer = lib.selAt(day, 0)
    },
    async window() {
      const anchor = lib.viewer
      if (!anchor) return []
      const before: GridItem[] = []
      const after: GridItem[] = []
      for (const dir of [-1, 1] as const) {
        let cursor: Sel | null = anchor
        for (let i = 0; i < 12 && cursor; i++) {
          cursor = await lib.neighbour(cursor, dir)
          if (lib.viewer !== anchor) return []
          const item = lib.itemAt(cursor)
          if (item) {
            if (dir === -1) before.unshift(item)
            else after.push(item)
          }
        }
      }
      const current = lib.itemAt(anchor)
      return [...before, ...(current ? [current] : []), ...after]
    },
    jump(id) {
      const position = lib.findLoaded((item) => item.id === id)
      if (position) lib.viewer = position
    },
    get id() {
      return lib.viewer?.id ?? null
    },
    get item() {
      return lib.viewerItem
    },
    get sel() {
      return lib.viewer
    },
    async step(dir) {
      const from = lib.viewer
      if (!from) return
      const next = await lib.neighbour(from, dir)
      if (next && lib.viewer === from) lib.viewer = next // not if the viewer was closed or moved meanwhile
    },
    close() {
      lib.viewer = null
    },
    get actions() {
      // The Trash's photos can be restored or deleted from disk, not edited.
      return lib.inTrash
        ? {
            restore: () => {
              if (lib.viewer) void lib.restoreFromTrash(lib.viewer)
            },
            deleteFromDisk: () => {
              if (lib.viewer) void deleteFromDisk(lib, lib.viewer)
            },
            details: true,
          }
        : {
            favourite: () => void lib.toggleFavourite(lib.viewer),
            moveToTrash: () => {
              if (lib.viewer) void lib.moveToTrash(lib.viewer)
            },
            details: true,
          }
    },
  }
}
