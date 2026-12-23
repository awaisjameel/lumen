<script setup lang="ts">
import { isGridDestination, mediaOf, scopeOf, withMedia } from './navigation'
import { destination } from '../shared/navigation/contract'
import IconButton from '../shared/IconButton.vue'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '../shared/navigation/NavButton.vue'
import UCheckbox from '@nuxt/ui/components/Checkbox.vue'
import UDropdownMenu from '../shared/navigation/NavDropdownMenu.vue'
import UModal from '@nuxt/ui/components/Modal.vue'
import USelect from '@nuxt/ui/components/Select.vue'
import USlider from '@nuxt/ui/components/Slider.vue'
import UContextMenu from '../shared/navigation/NavContextMenu.vue'
import { computed, defineAsyncComponent, nextTick, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { useLocation, useNavigation, useDestination } from '../shared/navigation/router'
import { elementScroll, useVirtualizer } from '@tanstack/vue-virtual'
import {
  AlbumKind,
  BatchAction,
  engine,
  ExportFormat,
  Filter,
  INSPECTOR_WIDTH_DEFAULT,
  INSPECTOR_WIDTH_MAX,
  INSPECTOR_WIDTH_MIN,
  isCancelled,
  SIDEBAR_WIDTH_DEFAULT,
  SIDEBAR_WIDTH_MAX,
  SIDEBAR_WIDTH_MIN,
  TILE_SIZE_MAX,
  TILE_SIZE_MIN,
} from '../bridge'
import type { Event, GridItem, Place } from '../bridge'
import { icons } from '../design/icons'
import type { IconName } from '../design/icons'
import { capsOf, dispatchKey, runCommand, useCommands } from '../shared/commands'
import type { Command } from '../shared/commands'
import { logError } from '../shared/errors'
import { coalescedLoad } from '../shared/listStore'
import { useLiveReload } from '../shared/liveReload'
import FeatureState from '../shared/FeatureState.vue'
import { dateLabel, dayLabel, spanOfDays } from '../shared/format'
import { listFormat, t } from '../shared/i18n'
import type { MessageKey } from '../shared/i18n'
import { useLayoutMode } from '../shared/layout'
import Chip from '../shared/Chip.vue'
import Icon from '../shared/Icon.vue'
import MediaTile from '../shared/MediaTile.vue'
import Page from '../shared/Page.vue'
import PageHeader from '../shared/PageHeader.vue'
import { usePreferences } from '../shared/preferences'
import { shortcutsSuspended } from '../shared/overlay'
import { observeResize } from '../shared/observeResize'
import PersonHeader from '../people/PersonHeader.vue'
import { usePeople } from '../people/store'
import SearchBox from '../search/SearchBox.vue'
import SearchRefine from '../search/SearchRefine.vue'
import SearchSummary from '../search/SearchSummary.vue'
import SourcesNotice from './SourcesNotice.vue'
import { useThings } from '../things/store'
import { useAlbums } from '../albums/store'
import {
  buildLayout,
  GAP,
  move,
  prefetchDays,
  PREFETCH_ITEMS_PER_SIDE,
  rowHeight,
  rowOfItem,
  tileThumb,
} from './layout'
import type { Row } from './layout'
import TrashBar from '../trash/TrashBar.vue'
import TrashCaption from '../trash/TrashCaption.vue'
import { BEST, isResults, scopeKey, useLibrary } from './store'
import type { DayWindow, Sel } from './store'
import TimelineScrubber from './TimelineScrubber.vue'
import VideoThumb from './VideoThumb.vue'
import LibraryThumb from './LibraryThumb.vue'
import SelectionDock from '../shared/SelectionDock.vue'
import Segmented from '../shared/Segmented.vue'
import ViewBar from '../shared/ViewBar.vue'
import CollectionHead from './CollectionHead.vue'
import { notify } from '../shared/notify'
import OutcomeList from '../shared/OutcomeList.vue'
import { useTrashActions } from '../trash/actions'
import { useSelectionActions } from './selectionActions'
import { BatchTools, FileTools } from '../media/lazy'
import { compressionCommand } from '../shared/compression'

const TRASH_CAPTION_H = 48 // a Trash tile's file name and size, under it

const lib = useLibrary()
// The viewer is as large as the grid itself, and a session may never open it.
const FirstScan = defineAsyncComponent(() => import('../onboarding/FirstScan.vue'))
const scanDismissed = ref(false)
const Viewer = defineAsyncComponent(() => import('./Viewer.vue'))
const DetailsPanel = defineAsyncComponent(() => import('./DetailsPanel.vue'))
// Keep each dialog mounted after its first use so closing it can finish normally.
const filesUsed = ref(false)
const batchUsed = ref(false)
const filesOpen = ref(false)
const batchOpen = ref(false)
const fileOperation = ref<ExportFormat | 'move' | 'rename'>(ExportFormat.ExportOriginal)
const batchOperation = ref<BatchAction | 'tag' | 'block' | 'delete'>(BatchAction.BatchFavourite)
const albumOpen = ref(false)
const targetAlbum = ref(0)
const layoutOpen = ref(false)
const work = useSelectionActions(lib)
const trash = useTrashActions(lib)
const collectionHead = ref<{ addPhotos: () => void; editRule: () => void } | null>(null)
const fileIDs = computed(() => (lib.selectedIDs.size ? [...lib.selectedIDs] : lib.selected ? [lib.selected.id] : []))
const fileMenu = computed(() => [
  {
    label: t('compression.action'),
    icon: icons.files,
    disabled: !fileIDs.value.length || lib.inTrash,
    onSelect: () => {
      void runCommand('library.compress')
    },
  },
  {
    label: t('files.title'),
    icon: icons.files,
    disabled: !fileIDs.value.length || lib.inTrash,
    onSelect: () => {
      void runCommand('library.files')
    },
  },
  {
    label: t('files.open'),
    icon: icons.external,
    disabled: fileIDs.value.length !== 1 || lib.inTrash,
    onSelect: () => {
      void runCommand('library.open')
    },
  },
])
// Scrolling mounts cells continuously. The grid shares one menu and gives
// it the current cell when a pointer opens it.
const fileMenuKey = ref(0)
let fileMenuTarget: Sel | null = null

function selectFileMenuTarget(event: MouseEvent) {
  const cell = event.target instanceof Element ? event.target.closest('[data-menu-day]') : null
  const day = cell?.getAttribute('data-menu-day')
  const id = Number(cell?.id.slice('cell-'.length))
  if (!day || !id) {
    event.preventDefault()
    return
  }
  fileMenuTarget = { day, id }
  if (!lib.selectedIDs.has(id)) void lib.selectItems(fileMenuTarget, false, false)
}

watch(
  () => lib.days,
  () => {
    if (fileMenuTarget && !lib.itemAt(fileMenuTarget)) {
      fileMenuTarget = null
      fileMenuKey.value++
    }
  },
)

const prefs = usePreferences()
const mode = useLayoutMode()
const things = useThings()
const people = usePeople()
const albums = useAlbums()
const location = useLocation()
const route = computed(() => (isGridDestination(location.value) ? location.value : undefined))
const searchRoute = useDestination('search')
const router = useNavigation()
const media = computed(() => mediaOf(route.value))
function showMedia(value: Filter) {
  if (route.value) void router.replace(withMedia(route.value, value))
}
const mediaItems = computed(() => [
  { value: Filter.FilterAll, label: t('library.all') },
  { value: Filter.FilterPhotos, label: t('library.photos') },
  ...(lib.settings.videos ? [{ value: Filter.FilterVideos, label: t('library.videos') }] : []),
])
const manualAlbums = computed(() =>
  albums.list.filter((a) => a.kind === AlbumKind.AlbumManual).map((a) => ({ value: a.id, label: a.name })),
)
function addToAlbum() {
  void work.apply(BatchAction.BatchAlbum, targetAlbum.value)
  albumOpen.value = false
}
function openFiles(operation: ExportFormat | 'move' | 'rename') {
  fileOperation.value = operation
  filesUsed.value = true
  filesOpen.value = true
}
function openBatch(operation: BatchAction | 'tag' | 'block' | 'delete') {
  batchOperation.value = operation
  batchUsed.value = true
  batchOpen.value = true
}

// Only validated grid locations may change the library's scope.
const scope = computed(() => scopeOf(route.value))
lib.attach()
watch(
  () => (scope.value ? scopeKey(scope.value) : undefined),
  () => {
    if (scope.value) void lib.setScope(scope.value).catch(logError)
  },
  { immediate: true },
)

const titles: Record<Filter, MessageKey> = {
  [Filter.FilterPhotos]: 'albums.photos',
  [Filter.FilterAll]: 'nav.library',
  [Filter.FilterFavourites]: 'nav.favourites',
  [Filter.FilterVideos]: 'nav.videos',
  [Filter.FilterTrash]: 'nav.trash',
}

const tagId = computed(() => (scope.value?.kind === 'timeline' ? (scope.value.view.tag ?? 0) : 0))
const personId = computed(() => (scope.value?.kind === 'timeline' ? (scope.value.view.person ?? 0) : 0))
const albumId = computed(() => (scope.value?.kind === 'timeline' ? (scope.value.view.album ?? 0) : 0))
const placeId = computed(() => (scope.value?.kind === 'timeline' ? (scope.value.view.place ?? 0) : 0))
const eventId = computed(() => (scope.value?.kind === 'timeline' ? (scope.value.view.event ?? 0) : 0))
const groupTitle = ref('')
const group = shallowRef<Event | Place | null>(null)
let active = true
const readGroupTitle = coalescedLoad(
  async () => {
    const place = placeId.value
    const event = eventId.value
    const result = !active ? null : place ? await engine.place(place) : event ? await engine.event(event) : null
    return { place, event, name: result?.name ?? '', group: result }
  },
  (result) => {
    if (active && result.place === placeId.value && result.event === eventId.value) {
      groupTitle.value = result.name
      group.value = result.group
    }
  },
)
async function loadGroupTitle() {
  try {
    await readGroupTitle()
  } catch (e) {
    if (active) {
      groupTitle.value = ''
      logError(e)
    }
  }
}
watch(
  [placeId, eventId],
  () => {
    groupTitle.value = ''
    group.value = null
    void loadGroupTitle()
  },
  { immediate: true },
)
useLiveReload(loadGroupTitle, (change) => change.assets && !!(eventId.value || placeId.value))
watch(
  albumId,
  (id) => {
    if (id && !albums.byId.has(id)) void albums.load().catch(logError)
  },
  { immediate: true },
)
watch(
  personId,
  (id) => {
    if (id && !people.byId.has(id)) void people.load().catch(logError)
  },
  { immediate: true },
)
watch(
  tagId,
  (id) => {
    if (id && !things.byId.has(id)) void things.load().catch(logError)
  },
  { immediate: true },
)

const title = computed(() => {
  const s = scope.value
  if (!s) return t('nav.library')
  if (s.kind === 'search') return s.query ? t('search.title', { q: s.query }) : t('search.command')
  if (tagId.value) return things.byId.get(tagId.value)?.name ?? t('nav.things')
  if (personId.value) return people.byId.get(personId.value)?.name || t('person.unnamed')
  if (albumId.value) return albums.byId.get(albumId.value)?.name || t('nav.albums')
  if (placeId.value) return groupTitle.value || t('nav.places')
  if (eventId.value) return groupTitle.value || t('nav.events')
  return t(titles[s.view.filter])
})

const collectionKind = computed(() =>
  tagId.value
    ? 'thing'
    : placeId.value
      ? 'place'
      : eventId.value
        ? 'event'
        : albumId.value
          ? albums.byId.get(albumId.value)?.kind === AlbumKind.AlbumSmart
            ? 'smart'
            : 'album'
          : route.value?.name === 'favourites'
            ? 'favourites'
            : null,
)
const collectionID = computed(() => tagId.value || placeId.value || eventId.value || albumId.value)
const back = computed(() => {
  const name = personId.value
    ? 'people'
    : tagId.value
      ? 'things'
      : placeId.value
        ? 'places'
        : eventId.value
          ? 'events'
          : albumId.value
            ? 'albums'
            : route.value?.name === 'favourites'
              ? 'library'
              : null
  return name ? { to: destination({ name }), label: t(`nav.${name}`) } : undefined
})
function reloadCollection() {
  void loadGroupTitle()
  void lib.refresh().catch(logError)
}
// A search is refined by its kind, Favourites, dates and place (SearchRefine).
const filtered = computed(
  () =>
    media.value !== Filter.FilterAll ||
    (lib.isSearch &&
      !!(
        searchRoute.value?.query.favourites ??
        searchRoute.value?.query.from ??
        searchRoute.value?.query.to ??
        searchRoute.value?.query.place
      )),
)
function clearFilters() {
  if (lib.isSearch) void router.replace(destination({ name: 'search', query: { q: searchRoute.value?.query.q } }))
  else showMedia(Filter.FilterAll)
}
/** Starts over with an empty search box, its suggestions open. */
async function searchAgain() {
  await router.push(destination({ name: 'search' }))
  await runCommand('search.focus')
}
const examples = computed(() => [t('search.example.sunset'), t('search.example.cake'), t('search.example.text')])

// --- Layout and virtualization --------------------------------------------

const scroller = ref<HTMLElement | null>(null)
// The photos' own box, inside the page's margin: its width is what a row can
// fill, whatever the spacing and the text size make that margin.
const gridBox = ref<HTMLElement | null>(null)
const width = ref(0)
const viewportH = ref(0)
const scrollTop = ref(0)
let stopResize: (() => void) | undefined

onMounted(() => {
  const boxes = [scroller.value, gridBox.value].filter((box) => box !== null)
  stopResize = observeResize(boxes, () => {
    if (!scroller.value || !gridBox.value) return
    width.value = gridBox.value.clientWidth
    viewportH.value = scroller.value.clientHeight
  })
})
onBeforeUnmount(() => {
  active = false
  stopResize?.()
  clearTimeout(focusTimer)
  lib.detach()
})

const thumbSize = (item: GridItem) => tileThumb(item, layout.value.cell, window.devicePixelRatio, prefs.prefs.thumbFit)

const layout = computed(() =>
  buildLayout(lib.buckets, Math.max(width.value, 200), prefs.prefs.tileSize, {
    caption: lib.inTrash ? TRASH_CAPTION_H : 0,
  }),
)

// The last batch can arrive after the scan reports completion. Keep the
// reading position until the user returns to the top or changes the view.
const newerDays = ref(false)
const scanning = computed(() => !!lib.progress?.scanning && !lib.isSearch && !lib.inTrash)
watch(
  () => lib.buckets[0]?.day,
  (day, previous) => {
    if (!day || !previous) newerDays.value = false
    else if (scanning.value && day > previous) newerDays.value = true
  },
)

// Vue updates the virtualizer before rendering the taller list. An immediate
// scroll would stop at the old bottom if a batch added more than a screen.
const scrollAfterRender: typeof elementScroll<HTMLElement> = (...args) => {
  void nextTick(() => elementScroll(...args))
}

const virtualizer = useVirtualizer(
  computed(() => {
    // The virtualizer needs both layouts to find the previous top row by key.
    const grid = layout.value
    const anchor = scanning.value || newerDays.value
    return {
      count: grid.rows.length,
      getScrollElement: () => scroller.value,
      anchorTo: anchor ? 'end' : 'start',
      scrollToFn: anchor ? scrollAfterRender : elementScroll<HTMLElement>,
      getItemKey: (i: number) => {
        const row = grid.rows[i]
        return row ? `${row.day}:${row.kind === 'cells' ? row.start : 'h'}` : i
      },
      estimateSize: (i: number) => {
        const row = grid.rows[i]
        return row ? rowHeight(row, grid) : grid.cell
      },
      overscan: 2,
      useAnimationFrameWithResizeObserver: true,
    } as const
  }),
)

interface VirtualRow {
  key: string
  top: number
  height: number
  row: Row
}

const virtualRows = computed<VirtualRow[]>(() =>
  virtualizer.value.getVirtualItems().flatMap((v) => {
    const row = layout.value.rows[v.index]
    if (!row) return [] // the layout shrank; the virtualizer catches up next tick
    return [{ key: String(v.key), top: v.start, height: v.size, row }]
  }),
)
const visible = computed(() =>
  virtualRows.value.map((v) => {
    const { row } = v
    const items =
      row.kind === 'cells' ? Array.from({ length: row.n }, (_, k) => lib.gridItemAt(row.day, row.start + k)) : []
    return { ...v, items }
  }),
)

/** The days of layout rows from to to (clamped). */
function daysOfRows(from: number, to: number): string[] {
  const rows = layout.value.rows
  const out = new Set<string>()
  for (let i = Math.max(0, from); i <= Math.min(rows.length - 1, to); i++) {
    const row = rows[i]
    if (row) out.add(row.day)
  }
  return [...out]
}

// Ordinary days are cheap to fetch together, a few screens at a time.
// Oversized days fetch only the pages intersecting their virtual rows.
const viewportDays = computed(() => {
  const range = virtualizer.value.range
  if (range) return daysOfRows(range.startIndex, range.endIndex)
  return [...new Set(virtualRows.value.map(({ row }) => row.day))]
})
watch(
  [virtualRows, () => lib.days],
  () => {
    if (lib.isSearch) return
    const range = lib.total > PREFETCH_ITEMS_PER_SIDE ? virtualizer.value.range : null
    const days = viewportDays.value
    if (!days.length) return
    const items = virtualizer.value.getVirtualItems()
    const first = items[0]?.index ?? 0
    const last = items.at(-1)?.index ?? first
    const screen = last - first + 1
    const readDays = (from: number, to: number) =>
      range ? prefetchDays(layout.value, range.startIndex, range.endIndex, from, to) : daysOfRows(from, to)
    const near = readDays(first - screen, last + screen)
    const want = lib.needsDays(near) ? readDays(first - 3 * screen, last + 3 * screen) : days
    const inView = new Set(days)
    const windows = new Map<string, DayWindow>()
    for (const { row } of virtualRows.value) {
      const { day } = row
      if (!inView.has(day) || !lib.isPaged(day)) continue
      const start = row.kind === 'cells' ? row.start : 0
      const end = start + (row.kind === 'cells' ? row.n : 1)
      const window = windows.get(day)
      if (window) window.end = end
      else windows.set(day, { day, start, end })
    }
    void lib.ensureViewport(want, [...windows.values()])
  },
  { flush: 'post' },
)

let focusTimer = 0
watch(
  [() => viewportDays.value[0], () => viewportDays.value.at(-1), () => lib.inTrash, () => lib.isSearch],
  ([newest, oldest, trash, search]) => {
    clearTimeout(focusTimer)
    if (!trash && !search && newest && oldest)
      focusTimer = window.setTimeout(() => void engine.focus(oldest, newest).catch(logError), 300)
  },
  { flush: 'post' },
)

function onScroll() {
  scrollTop.value = scroller.value?.scrollTop ?? 0
  if (!scrollTop.value) newerDays.value = false
}

function jumpToNewest() {
  scroller.value?.focus({ preventScroll: true })
  seek(0)
}

function seek(y: number) {
  scroller.value?.scrollTo({ top: y })
}

// --- Selection, keyboard, viewer ------------------------------------------

function select(day: string, item: GridItem | null, event?: MouseEvent) {
  if (!item) return
  void lib.selectItems({ day, id: item.id }, event ? event.ctrlKey || event.metaKey : false, event?.shiftKey ?? false)
}

/** In the selection, or the one item focused while nothing is selected. */
function isSelected(item: GridItem | null): boolean {
  if (!item) return false
  return lib.selectedIDs.size ? lib.selectedIDs.has(item.id) : lib.selected?.id === item.id
}

/**
 * Of several selected, the one the details panel shows (and the grid's keys
 * act on): ringed, as only it is changed by a correction made there.
 */
function isShown(item: GridItem | null): boolean {
  return !!item && lib.selectedIDs.size > 1 && lib.selected?.id === item.id
}
// Stepping through the selection in the details panel brings each into view.
watch(
  () => lib.selected,
  (sel) => {
    if (sel && lib.showDetails && lib.selectedIDs.size > 1 && !lib.viewer) scrollIntoView(sel)
  },
)

function selectVisible() {
  lib.selectVisible(
    visible.value
      .filter(
        (v) => v.top + rowHeight(v.row, layout.value) > scrollTop.value && v.top < scrollTop.value + viewportH.value,
      )
      .flatMap((row) => row.items.flatMap((item) => (item ? [item.id] : []))),
  )
}
function clearSelection() {
  lib.clearSelection()
  lib.selected = null
}

/**
 * The grid is one listbox: keyboard focus stays on the scroller (cells are
 * not focusable, so none can take focus away and vanish with its row as the
 * grid scrolls), and aria-activedescendant names the selected cell.
 */
function cellId(id: number): string {
  return `cell-${id}`
}
const activeCell = computed(() => {
  const sel = lib.selected
  return sel && visible.value.some((v) => v.items.some((it) => it?.id === sel.id)) ? cellId(sel.id) : undefined
})

/** A Trash caption's details button: that item, in the details panel. */
function showInfo(day: string, item: GridItem) {
  void lib.selectItems({ day, id: item.id }, false, false)
  lib.showDetails = true
}

function open(day: string, item: GridItem | null) {
  if (!item) return
  lib.selected = { day, id: item.id }
  lib.viewer = { day, id: item.id }
}

function scrollIntoView(sel: Sel) {
  const r = rowOfItem(layout.value, sel.day, lib.indexOf(sel))
  if (r >= 0) virtualizer.value.scrollToIndex(r, { align: 'auto' })
}

const arrows: Partial<Record<string, 'left' | 'right' | 'up' | 'down'>> = {
  ArrowLeft: 'left',
  ArrowRight: 'right',
  ArrowUp: 'up',
  ArrowDown: 'down',
}

// What can be done with the grid and its selected photo: one definition for
// the toolbar, the command palette and the keys (the grid passes its own key
// events on, so F and I act only while it has the focus, as before).
const ZOOM_STEP = 8
function setTileSize(v: number) {
  void prefs.set({ tileSize: Math.min(TILE_SIZE_MAX, Math.max(TILE_SIZE_MIN, v)) })
}
const gridCommands: Command[] = [
  compressionCommand(
    'library.compress',
    () => !!fileIDs.value.length && !lib.inTrash && !lib.viewer,
    () => fileIDs.value.map((assetId) => ({ assetId, path: '' })),
    () => lib.selectionSnapshot,
  ),
  {
    id: 'library.files',
    available: () => !!fileIDs.value.length && !lib.inTrash && !lib.viewer,
    run: () => {
      openFiles(ExportFormat.ExportOriginal)
    },
  },
  {
    id: 'library.batch',
    available: () => !!fileIDs.value.length && !lib.viewer,
    run: () => {
      openBatch(BatchAction.BatchFavourite)
    },
  },
  {
    id: 'library.open',
    available: () => fileIDs.value.length === 1 && !lib.inTrash && !lib.viewer,
    run: async () => {
      const id = fileIDs.value[0]
      if (id) await engine.openMedia(id)
    },
  },
  {
    id: 'media.favourite',
    title: () => t(lib.selectedItem?.f ? 'details.unfavourite' : 'details.favourite'),
    available: () => !!lib.selected && !lib.inTrash && !lib.viewer,
    run: () => lib.toggleFavourite(lib.selected),
  },
  {
    id: 'media.open',
    available: () => !!lib.selected && !lib.viewer,
    run: () => {
      if (lib.selected) lib.viewer = { ...lib.selected }
    },
  },
  {
    id: 'view.details',
    available: () => !lib.viewer,
    run: () => (lib.showDetails = !lib.showDetails),
  },
  {
    id: 'view.largerTiles',
    enabled: () => prefs.prefs.tileSize < TILE_SIZE_MAX,
    reason: () => t('library.largest'),
    run: () => setTileSize(prefs.prefs.tileSize + ZOOM_STEP * 3),
  },
  {
    id: 'view.smallerTiles',
    enabled: () => prefs.prefs.tileSize > TILE_SIZE_MIN,
    reason: () => t('library.smallest'),
    run: () => setTileSize(prefs.prefs.tileSize - ZOOM_STEP * 3),
  },
]
useCommands(gridCommands)

const selectionDefinitions: Command[] = [
  {
    id: 'library.favouriteSelection',
    run: () => work.apply(BatchAction.BatchFavourite),
  },
  {
    id: 'library.albumSelection',
    run: () => {
      targetAlbum.value = 0
      albumOpen.value = true
      void albums.load().catch(logError)
    },
  },
  {
    id: 'library.exportSelection',
    run: () => openFiles(ExportFormat.ExportOriginal),
  },
  {
    id: 'library.trashSelection',
    run: () => work.apply(BatchAction.BatchTrash),
  },
  {
    id: 'library.unfavouriteSelection',
    run: () => work.apply(BatchAction.BatchUnfavourite),
  },
  {
    id: 'library.tagSelection',
    run: () => openBatch('tag'),
  },
  {
    id: 'library.removeAlbumSelection',
    available: () => !!albumId.value && albums.byId.get(albumId.value)?.kind === AlbumKind.AlbumManual,
    run: () => work.apply(BatchAction.BatchRemoveAlbum, albumId.value),
  },
  {
    id: 'library.moveSelection',
    run: () => openFiles('move'),
  },
  {
    id: 'library.renameSelection',
    enabled: () => fileIDs.value.length === 1,
    reason: () => t('library.singleFile'),
    run: () => openFiles('rename'),
  },
  {
    id: 'library.revealSelection',
    enabled: () => fileIDs.value.length === 1,
    reason: () => t('library.singleFile'),
    run: () => {
      const id = fileIDs.value[0]
      if (id) return engine.showInFolder(id)
    },
  },
  {
    id: 'library.copyPath',
    enabled: () => fileIDs.value.length === 1,
    reason: () => t('library.singleFile'),
    run: async () => {
      const id = fileIDs.value[0]
      if (!id) return
      const detail = await engine.asset(id)
      const path = detail.paths[0]
      if (!path) return
      await navigator.clipboard.writeText(path)
      notify({ id: 'library.copied', kind: 'success', title: t('files.copied', { name: path }) })
    },
  },
  {
    id: 'library.rotateSelection',
    enabled: () => fileIDs.value.length === 1 && !lib.selectedItem?.v,
    reason: () => t('library.singleFile'),
    run: async () => {
      const id = fileIDs.value[0]
      if (!id) return
      const detail = await engine.asset(id)
      await engine.setAdjustment(id, (detail.adjustment?.rotation ?? 0) + 1, detail.adjustment?.flip ?? false)
      await lib.refresh()
    },
  },
  {
    id: 'library.blockSelection',
    run: () => openBatch('block'),
  },
]
const selectionCommands = selectionDefinitions.map((command) => ({
  ...command,
  enabled: () => !work.busy.value && (command.enabled?.() ?? true),
  available: () => !lib.inTrash && fileIDs.value.length > 0 && (command.available?.() ?? true),
}))
useCommands(selectionCommands)
useCommands(trash.commands)
const dockActions = computed(() =>
  lib.inTrash
    ? trash.commands
    : [
        ...selectionCommands.slice(0, 3),
        ...gridCommands.filter((c) => c.id === 'library.compress'),
        ...selectionCommands.slice(3, 4),
      ],
)
const dockMore = computed(() => [
  ...selectionCommands.slice(4),
  ...gridCommands.filter(
    (c) => typeof c.id === 'string' && ['library.files', 'library.batch', 'library.open'].includes(c.id),
  ),
])
const selectionOptions = computed(() => [
  { label: t('selection.visible'), onSelect: selectVisible },
  { label: t('selection.all'), onSelect: () => lib.selectAllResults() },
  {
    label: t('library.layout'),
    onSelect: () => {
      layoutOpen.value = true
    },
  },
  { label: t('library.sidebar'), kbds: capsOf('app.toggleSidebar'), onSelect: () => runCommand('app.toggleSidebar') },
  { label: t('selection.clear'), disabled: !lib.selectedIDs.size, onSelect: clearSelection },
])
const visibleHeaders = computed(() => virtualRows.value.flatMap(({ row }) => (row.kind === 'header' ? [row] : [])))
const dayStates = computed(
  () =>
    new Map(
      visibleHeaders.value.map(({ day, count }) => {
        const selected = lib.selectedDayCount(day)
        return [day, selected === 0 ? false : selected === count ? true : 'indeterminate'] as const
      }),
    ),
)
watch(
  [visibleHeaders, () => lib.selectedIDs.size > 1, () => lib.days],
  ([headers, selecting]) => {
    const large = selecting ? headers.find(({ day }) => lib.isPaged(day)) : undefined
    if (large)
      void lib.readDaySelection(large.day).catch((e: unknown) => {
        if (!isCancelled(e)) logError(e)
      })
  },
  { flush: 'post' },
)
function check(day: string, item: GridItem | null, event: MouseEvent) {
  if (!item) return
  void lib.selectItems({ day, id: item.id }, true, event.shiftKey)
  scroller.value?.focus()
}

async function onKey(e: KeyboardEvent) {
  if (e.defaultPrevented || e.isComposing || shortcutsSuspended()) return
  // The dock hears the selection's keys too, but is not there for the one
  // item focused while nothing is selected.
  if (dispatchKey(e, 'grid') || dispatchKey(e, 'selection')) return
  if (e.ctrlKey || e.altKey || e.metaKey) return // leave shortcuts like Ctrl+F alone
  const sel = lib.selected
  const dir = arrows[e.key]
  if (dir) {
    e.preventDefault()
    // Loading a day takes a moment: a click or Escape meanwhile wins.
    const select = async (day: string, i: number) => {
      const next = lib.selected === sel ? lib.selAt(day, i) : undefined
      if (next) {
        await lib.selectItems(next, false, e.shiftKey)
        scrollIntoView(next)
      }
    }
    if (!sel) {
      const first = lib.buckets[0]
      if (first) {
        await lib.ensurePosition(first.day, 0)
        await select(first.day, 0)
      }
      return
    }
    const pos = move(layout.value, { day: sel.day, i: lib.indexOf(sel) }, dir)
    if (!pos) return
    await lib.ensurePosition(pos.day, pos.i)
    await select(pos.day, pos.i)
  } else if (e.key === 'Escape') {
    clearSelection()
  }
}

// When the viewer closes, keep the grid on the photo that was last viewed.
// After the DOM update: the grid can only take focus once the viewer is gone.
watch(
  () => lib.viewer,
  (now, before) => {
    if (!now && before && lib.itemAt(before)) {
      // A selection of several is the user's and stays; the one photo the
      // grid's keys act on moves with the viewer, and is shown as selected.
      if (lib.selectedIDs.size > 1) lib.selected = before
      else void lib.selectItems(before, false, false)
      scrollIntoView(before)
      scroller.value?.focus()
    }
  },
  { flush: 'post' },
)

const empty = computed(() => lib.timelineLoaded && lib.buckets.length === 0)
// A search can take seconds (the first one loads the text model): say so.
const searching = computed(() => lib.isSearch && lib.searchLoading)
const emptyText = computed((): [string, string] => {
  const s = scope.value
  if (!s) return ['', '']
  if (s.kind === 'search') {
    if (!s.query) return [t('search.resultsFirstUse'), t('search.resultsFirstUseHint')]
    if (lib.searchInfo?.blocked) return [t('search.blockedTitle'), t('search.blockedHint')]
    return lib.searchInfo?.noAI
      ? [t('search.unavailable'), t('search.unavailableHint')]
      : [t('search.none'), t('search.noneHint')]
  }
  if (media.value !== Filter.FilterAll && route.value?.name !== 'videos')
    return [t('library.noResults'), t('library.noResultsHint')]
  if (tagId.value) return [t('things.viewEmpty'), t('things.viewEmptyHint')]
  if (personId.value) return [t('person.empty'), t('person.emptyHint')]
  if (albumId.value)
    return [
      t('albums.viewEmpty'),
      t(
        albums.byId.get(albumId.value)?.kind === AlbumKind.AlbumSmart
          ? 'albums.smartEmptyHint'
          : 'albums.manualEmptyHint',
      ),
    ]
  if (lib.inTrash) return [t('trash.empty'), t('trash.emptyHint')]
  if (placeId.value) return [t('places.viewEmpty'), t('places.emptyHint')]
  if (eventId.value) return [t('events.viewEmpty'), t('events.emptyHint')]
  const keys: [MessageKey, MessageKey] =
    s.view.filter === Filter.FilterFavourites
      ? ['favourites.empty', 'favourites.emptyHint']
      : s.view.filter === Filter.FilterVideos
        ? ['videos.empty', 'videos.emptyHint']
        : lib.progress?.scanning
          ? ['library.emptyScanning', 'library.emptyScanningHint']
          : ['library.empty', 'library.emptyHint']
  return [t(keys[0]), t(keys[1])]
})

// How many files the Trash holds on disk (an item can have sidecars), as
// TrashBar reports it; unknown until it has asked.
const trashFiles = ref<number | null>(null)
const countText = computed(() => {
  if (lib.isSearch) {
    if (searching.value) return t('search.searching')
    if (scope.value?.kind === 'search' && !scope.value.query) return t('search.onThisPC')
    return lib.total ? t('search.results', { n: lib.total }) : t('search.none')
  }
  if (lib.inTrash && trashFiles.value !== null && lib.total)
    return t('trash.count', {
      items: t('status.items', { n: lib.total }),
      files: t('trash.files', { n: trashFiles.value }),
    })
  // A collection says when, as its hero does: "Jan 2021 – Oct 2026 · 248 items".
  if (collectionKind.value)
    return [
      spanOfDays(
        lib.buckets.map((b) => b.day),
        collectionKind.value === 'event',
      ),
      t('collection.items', { n: lib.total }),
    ]
      .filter(Boolean)
      .join(' · ')
  if (personId.value || lib.inTrash) return t('status.items', { n: lib.total })
  if (media.value === Filter.FilterPhotos) return t('library.photoCount', { n: lib.total })
  if (media.value === Filter.FilterVideos) return t('library.videoCount', { n: lib.total })
  if (!lib.countsLoaded) return t('status.items', { n: lib.total })
  // A library without videos is not told it has none.
  return lib.counts.videos
    ? t('library.caption', {
        photos: t('library.photoCount', { n: lib.counts.photos }),
        videos: t('library.videoCount', { n: lib.counts.videos }),
      })
    : t('library.photoCount', { n: lib.counts.photos })
})

const emptyIcon = computed<IconName>(() => (lib.isSearch ? 'search' : lib.inTrash ? 'trash' : 'photos'))

// The slider reports each step of a drag: the preference store shows it at
// once and saves the newest.
function onZoom(v: number | undefined) {
  if (v !== undefined) setTileSize(v)
}

/** What a cell is, for screen readers: the kind, the day, a favourite. */
function cellLabel(day: string, it: GridItem): string {
  if (lib.inTrash)
    return t('trash.cell', { name: it.name || t(it.v ? 'library.video' : 'library.photo'), day: dateLabel(day) })
  const what = isResults(day)
    ? t(it.v ? 'library.video' : 'library.photo')
    : t(it.v ? 'library.videoOn' : 'library.photoOn', { day: dayLabel(day) })
  return it.f ? t('library.favouriteItem', { item: what }) : what
}

/**
 * A search group's heading: the best few, said by what made them best (the
 * description's meaning, else the people named), then the rest.
 */
function resultsHead(day: string): [string, string] {
  if (day !== BEST) return [t('search.resultsMore'), t('search.bestFirst')]
  const info = lib.searchInfo
  const byPeople = !!info?.people.length && (!info.description || info.noAI)
  return [
    t('search.resultsFirst'),
    byPeople
      ? t('search.withPeople', { names: listFormat.format(info.people.map((p) => p.text)) })
      : t('search.closest'),
  ]
}
</script>

<template>
  <div class="library">
    <Page class="main" :scroll="false">
      <template #header>
        <PageHeader :title="title" :subtitle="countText" :back="back">
          <template v-if="!lib.inTrash" #search><SearchBox :button="lib.isSearch" /></template>
          <TrashBar v-if="lib.inTrash" @files="trashFiles = $event" />
          <!-- The Trash opens an item's details from its caption, and closes them in the panel. -->
          <IconButton
            v-if="!lib.inTrash"
            :kbds="capsOf('view.details')"
            :icon="icons.inspector"
            :label="t('library.info')"
            :tip="t(lib.showDetails ? 'library.hideInfo' : 'library.showInfo')"
            :aria-pressed="lib.showDetails"
            color="neutral"
            :variant="lib.showDetails ? 'soft' : 'ghost'"
            @click="lib.showDetails = !lib.showDetails"
          />
        </PageHeader>
        <PersonHeader v-if="personId" :id="personId" />
        <CollectionHead
          v-else-if="collectionKind"
          :id="collectionID"
          ref="collectionHead"
          :kind="collectionKind"
          :name="title"
          :count="lib.total"
          :revision="lib.contentRevision"
          :days="lib.buckets.map((b) => b.day)"
          :group="group"
          @changed="reloadCollection"
        />
      </template>

      <template #toolbar>
        <UAlert
          v-if="lib.loadError && lib.total"
          :title="t('library.loadFailed')"
          :description="lib.loadError"
          color="error"
          ><template #actions
            ><UButton color="neutral" variant="outline" @click="scope && lib.setScope(scope).catch(logError)">{{
              t('common.retry')
            }}</UButton></template
          ></UAlert
        >
        <div v-if="lib.inTrash && lib.total" class="trash-intro" data-trash-notice>
          <p>{{ t('trash.summary', { n: lib.total }) }}</p>
          <p class="note"><Icon name="info" :size="14" />{{ t('trash.recoveryHint') }}</p>
        </div>
        <UAlert
          v-if="lib.daysError"
          :title="t('library.daysFailed')"
          :description="`${t('library.disconnected')} ${lib.daysError}`"
          color="error"
          orientation="horizontal"
          role="alert"
        >
          <template #actions>
            <UButton color="neutral" variant="outline" @click="lib.retryDays()">{{ t('common.retry') }}</UButton>
          </template>
        </UAlert>
        <!-- The Trash lists files to restore or delete: no view to change. -->
        <ViewBar v-if="!lib.inTrash" :label="t(lib.isSearch ? 'search.refine' : 'library.view')">
          <SearchRefine v-if="lib.isSearch" :media="media" :videos="lib.settings.videos" />
          <Segmented
            v-else
            :model-value="media"
            :items="mediaItems"
            :label="t('library.show')"
            @update:model-value="showMedia"
          />
          <template #end>
            <span v-if="lib.isSearch" class="order" :title="t('search.relevanceHint')"
              ><Icon name="sliders" :size="14" />{{ t('search.relevance') }}</span
            >
            <IconButton
              v-if="newerDays && scrollTop > 0"
              :icon="icons['chevron-up']"
              :label="t('library.jumpNewest')"
              variant="soft"
              @click="jumpToNewest"
            />
            <div class="zoom" role="group" :aria-label="t('library.zoom')">
              <IconButton
                :icon="icons['zoom-out']"
                :label="t('library.zoomOut')"
                :tip="t(prefs.prefs.tileSize <= TILE_SIZE_MIN ? 'library.smallest' : 'library.zoomOut')"
                color="neutral"
                variant="ghost"
                size="xs"
                :disabled="prefs.prefs.tileSize <= TILE_SIZE_MIN"
                command="view.smallerTiles"
              />
              <USlider
                class="zoom-slider"
                :model-value="prefs.prefs.tileSize"
                :min="TILE_SIZE_MIN"
                :max="TILE_SIZE_MAX"
                :step="ZOOM_STEP"
                size="xs"
                :aria-label="t('library.zoom')"
                @update:model-value="onZoom"
              />
              <IconButton
                :icon="icons['zoom-in']"
                :label="t('library.zoomIn')"
                :tip="t(prefs.prefs.tileSize >= TILE_SIZE_MAX ? 'library.largest' : 'library.zoomIn')"
                color="neutral"
                variant="ghost"
                size="xs"
                :disabled="prefs.prefs.tileSize >= TILE_SIZE_MAX"
                command="view.largerTiles"
              />
            </div>
            <UDropdownMenu :items="selectionOptions" :content="{ align: 'end' }">
              <IconButton :icon="icons.select" :label="t('library.options')" color="neutral" variant="ghost" />
            </UDropdownMenu>
          </template>
        </ViewBar>
        <SearchSummary
          v-if="lib.isSearch && scope?.kind === 'search' && scope.query"
          :info="lib.searchInfo"
          :total="lib.total"
          :searching="searching"
          @cancel="lib.cancelSearch()"
        />
        <SourcesNotice />
        <UAlert
          v-if="work.total.value"
          class="batch-banner"
          :title="work.caption.value"
          :color="work.failed.value.length ? 'warning' : 'neutral'"
          role="status"
        >
          <template #actions>
            <UButton v-if="work.busy.value" color="neutral" variant="outline" @click="work.cancel">{{
              t('library.cancelRemaining')
            }}</UButton>
            <UButton color="neutral" variant="ghost" @click="work.open.value = true">{{
              t('library.outcomes')
            }}</UButton>
          </template>
        </UAlert>
      </template>
      <div class="grid-wrap">
        <div
          ref="scroller"
          class="scroller"
          tabindex="0"
          role="listbox"
          aria-multiselectable="true"
          :aria-label="title"
          :aria-activedescendant="activeCell"
          :aria-busy="searching"
          @scroll.passive="onScroll"
          @keydown="onKey"
        >
          <FeatureState
            v-if="lib.loadError"
            class="overlay"
            kind="error"
            :title="t('library.loadFailed')"
            :text="lib.loadError"
          >
            <UButton @click="scope && lib.setScope(scope).catch(logError)">{{ t('common.retry') }}</UButton>
          </FeatureState>
          <div
            v-else-if="!lib.timelineLoaded"
            class="loading-grid"
            :aria-label="t(lib.isSearch ? 'search.searching' : 'library.loading')"
            role="status"
          >
            <!-- A search says it is at work, with its Cancel, above the grid. -->
            <p v-if="!lib.isSearch">{{ t('library.loading') }}</p>
            <div class="skeletons"><span v-for="i in 12" :key="i" class="lumen-skeleton" /></div>
          </div>
          <div v-else-if="empty && lib.progress?.scanning && lib.sources.length && !scanDismissed" class="scan-state">
            <FirstScan @complete="scanDismissed = true" />
          </div>
          <FeatureState
            v-else-if="empty"
            class="overlay"
            kind="empty"
            :icon="emptyIcon"
            :title="emptyText[0]"
            :text="emptyText[1]"
          >
            <UButton v-if="filtered" @click="clearFilters">{{ t('library.clearFilters') }}</UButton>
            <template v-else-if="lib.isSearch">
              <!-- First use offers searches to try; no match offers starting over, then them. -->
              <template v-if="scope?.kind === 'search' && !scope.query">
                <UButton
                  v-for="example in examples"
                  :key="example"
                  color="neutral"
                  variant="outline"
                  :trailing-icon="icons['arrow-right']"
                  data-search-example
                  @click="router.push(destination({ name: 'search', query: { q: example } }))"
                  >{{ example }}</UButton
                >
              </template>
              <UButton v-else color="neutral" variant="outline" data-search-again @click="searchAgain">{{
                t(lib.searchInfo?.noAI && !lib.searchInfo.blocked ? 'search.forPerson' : 'search.tryAnother')
              }}</UButton>
              <div v-if="scope?.kind === 'search' && scope.query && !lib.searchInfo?.blocked" class="examples">
                <span>{{ t('search.tryFor') }}</span>
                <Chip
                  v-for="example in examples"
                  :key="example"
                  data-search-example
                  @click="router.push(destination({ name: 'search', query: { q: example } }))"
                  >{{ example }}<Icon name="arrow-right" :size="14"
                /></Chip>
              </div>
            </template>
            <UButton v-else-if="collectionKind === 'album'" @click="collectionHead?.addPhotos()">{{
              t('collection.addPhotos')
            }}</UButton>
            <UButton v-else-if="collectionKind === 'smart'" @click="collectionHead?.editRule()">{{
              t('collection.editRule')
            }}</UButton>
            <UButton v-else-if="route?.name === 'favourites'" :to="destination({ name: 'library' })">{{
              t('nav.library')
            }}</UButton>
            <UButton v-else-if="!lib.inTrash && !collectionKind && !personId" :to="destination({ name: 'settings' })">{{
              t('settings.addFolder')
            }}</UButton>
          </FeatureState>

          <div ref="gridBox" class="grid-box">
            <UContextMenu :key="fileMenuKey" :items="fileMenu">
              <div
                class="rows"
                :style="{ height: virtualizer.getTotalSize() + 'px' }"
                @contextmenu.capture="selectFileMenuTarget"
              >
                <div
                  v-for="v in visible"
                  :key="v.key"
                  class="row"
                  :style="{ transform: `translateY(${v.top}px)`, height: v.height + 'px' }"
                >
                  <!-- Each cell says its day, so the headings are for the eye only. -->
                  <div
                    v-if="v.row.kind === 'header'"
                    class="day-header"
                    :class="{ selecting: lib.selectedIDs.size > 0 }"
                  >
                    <!-- The Trash groups by the day items were moved there, and
                  offers its day's selection in words, as its tiles are files. -->
                    <template v-if="lib.inTrash">
                      <h2>{{ t('trash.movedOn', { day: dateLabel(v.row.day) }) }}</h2>
                      <UButton
                        class="day-select"
                        color="neutral"
                        variant="ghost"
                        size="sm"
                        :aria-label="
                          t(dayStates.get(v.row.day) === true ? 'trash.clearDay' : 'trash.selectDay', {
                            day: dateLabel(v.row.day),
                          })
                        "
                        data-trash-select-day
                        @click="lib.selectDay(v.row.day)"
                        >{{ t(dayStates.get(v.row.day) === true ? 'selection.clear' : 'trash.selectAll') }}</UButton
                      >
                    </template>
                    <template v-else-if="isResults(v.row.day)">
                      <h2>{{ resultsHead(v.row.day)[0] }}</h2>
                      <span class="results-hint">{{ resultsHead(v.row.day)[1] }}</span>
                      <span class="day-count">{{ t('search.groupCount', { n: v.row.count }) }}</span>
                    </template>
                    <template v-else>
                      <UCheckbox
                        class="day-check"
                        :ui="{ base: 'size-6' }"
                        :model-value="dayStates.get(v.row.day) ?? false"
                        :aria-label="t('library.selectDay', { day: dayLabel(v.row.day) })"
                        @update:model-value="lib.selectDay(v.row.day)"
                      />
                      <h2>{{ dayLabel(v.row.day) }}</h2>
                      <span v-if="lib.dayPlaces.get(v.row.day)" class="day-place" data-day-place
                        ><Icon name="places" :size="14" />{{ lib.dayPlaces.get(v.row.day) }}</span
                      >
                      <span class="day-count">{{ t('library.dayCount', { n: v.row.count }) }}</span>
                    </template>
                  </div>
                  <div v-else class="cells" role="presentation" :style="{ gap: GAP + 'px' }">
                    <div
                      v-for="(it, k) in v.items"
                      :id="it ? cellId(it.id) : undefined"
                      :key="it?.id ?? `p${k}`"
                      class="cell"
                      :class="{ selected: isSelected(it), shown: isShown(it) }"
                      :style="{ width: layout.cell + 'px', height: layout.cell + layout.caption + 'px' }"
                      :role="it ? 'option' : undefined"
                      :aria-label="it ? cellLabel(v.row.day, it) : undefined"
                      :aria-selected="it ? isSelected(it) : undefined"
                      :aria-hidden="it ? undefined : 'true'"
                      :data-menu-day="it ? v.row.day : undefined"
                      @click="select(v.row.day, it, $event)"
                      @dblclick="open(v.row.day, it)"
                    >
                      <MediaTile
                        :id="it?.id ?? 0"
                        :style="{ height: layout.cell + 'px' }"
                        :thumb="it?.t ?? 0"
                        :video="it?.v"
                        :duration-ms="it?.d"
                        :favourite="it?.f"
                        :selected="isSelected(it)"
                        :checkable="!!it"
                        :selecting="lib.selectedIDs.size > 0 || lib.inTrash"
                        @check="check(v.row.day, it, $event)"
                      >
                        <template v-if="it && !lib.inTrash" #actions>
                          <button
                            type="button"
                            :aria-label="t(it.f ? 'details.unfavourite' : 'details.favourite')"
                            :aria-pressed="!!it.f"
                            :title="t(it.f ? 'details.unfavourite' : 'details.favourite')"
                            @click.stop="lib.toggleFavourite({ day: v.row.day, id: it.id })"
                            @dblclick.stop
                          >
                            <Icon name="heart" :size="16" :filled="it.f" />
                          </button>
                        </template>
                        <template v-if="it && it.t" #media>
                          <LibraryThumb v-if="!it.v" :id="it.id" :thumb="it.t" :size="thumbSize(it)" />
                          <VideoThumb v-else :key="it.id" :item="it" :cell="layout.cell" :size="thumbSize(it)" />
                        </template>
                      </MediaTile>
                      <TrashCaption v-if="lib.inTrash && it" :item="it" @info="showInfo(v.row.day, it)" />
                    </div>
                  </div>
                </div>
              </div>
            </UContextMenu>
          </div>
        </div>

        <TimelineScrubber
          v-if="!empty && !lib.isSearch && layout.total > viewportH"
          :buckets="lib.buckets"
          :layout="layout"
          :scroll-top="scrollTop"
          :viewport-h="viewportH"
          @seek="seek"
        />
      </div>
      <template #dock>
        <SelectionDock
          :count="lib.selectedIDs.size"
          :summary="
            t(
              lib.selectionSnapshot && lib.selectedIDs.size === lib.total ? 'selection.allResults' : 'selection.count',
              { n: lib.selectedIDs.size },
            )
          "
          :actions="dockActions"
          :more="lib.inTrash ? undefined : dockMore"
          @clear="clearSelection"
        />
      </template>
    </Page>

    <!-- The viewer has its own panel; this one would only load the same again behind it. -->
    <DetailsPanel v-if="lib.showDetails && !lib.viewer" :sel="lib.selected" />
    <Viewer v-if="lib.viewer" />
    <FileTools
      v-if="filesUsed"
      :key="fileOperation"
      v-model:open="filesOpen"
      :initial-operation="fileOperation"
      :ids="fileIDs"
      :selection="lib.selectionSnapshot"
      @changed="lib.refresh()"
    />
    <BatchTools
      v-if="batchUsed"
      :key="batchOperation"
      v-model:open="batchOpen"
      :initial-operation="batchOperation"
      :ids="fileIDs"
      :selection="lib.selectionSnapshot"
      :trash="lib.inTrash"
      @changed="lib.trashChanged()"
    />
    <UModal
      v-model:open="albumOpen"
      :title="t('library.album')"
      :description="t('selection.count', { n: lib.selectedIDs.size })"
    >
      <template #body>
        <USelect
          v-if="manualAlbums.length"
          v-model="targetAlbum"
          :items="manualAlbums"
          :aria-label="t('collection.chooseAlbum')"
        />
        <p v-else>{{ t('collection.noAlbums') }}</p>
        <UButton v-if="!manualAlbums.length" :to="destination({ name: 'albums' })">{{ t('nav.albums') }}</UButton>
      </template>
      <template #footer>
        <UButton color="neutral" variant="ghost" @click="albumOpen = false">{{ t('common.cancel') }}</UButton>
        <UButton :disabled="!targetAlbum || work.busy.value" @click="addToAlbum">{{ t('library.album') }}</UButton>
      </template>
    </UModal>
    <UModal v-model:open="work.open.value" :title="t('library.batchTitle')" :description="work.caption.value">
      <template #body
        ><OutcomeList v-slot="{ item }" :items="work.outcomes.value"
          ><p>{{ item.id }}: {{ work.text(item) }}</p></OutcomeList
        ></template
      >
      <template #footer
        ><UButton :disabled="work.busy.value || !work.failed.value.length" @click="work.retry">{{
          t('library.retryFailed')
        }}</UButton></template
      >
    </UModal>
    <UModal v-model:open="layoutOpen" :title="t('library.layout')">
      <template #body>
        <div class="refine">
          <label
            >{{ t('shell.navigation')
            }}<USlider
              :model-value="prefs.prefs.sidebarWidth"
              :min="SIDEBAR_WIDTH_MIN"
              :max="SIDEBAR_WIDTH_MAX"
              :disabled="mode !== 'wide'"
              :aria-label="t('shell.navigation')"
              @update:model-value="(v) => v !== undefined && prefs.set({ sidebarWidth: v })"
          /></label>
          <label
            >{{ t('library.info')
            }}<USlider
              :model-value="prefs.prefs.inspectorWidth"
              :min="INSPECTOR_WIDTH_MIN"
              :max="INSPECTOR_WIDTH_MAX"
              :aria-label="t('library.info')"
              @update:model-value="(v) => v !== undefined && prefs.set({ inspectorWidth: v })"
          /></label>
        </div>
      </template>
      <template #footer>
        <UButton
          color="neutral"
          variant="outline"
          @click="
            prefs.set({
              sidebarWidth: SIDEBAR_WIDTH_DEFAULT,
              inspectorWidth: INSPECTOR_WIDTH_DEFAULT,
              sidebarCollapsed: false,
            })
          "
          >{{ t('library.resetLayout') }}</UButton
        >
        <UButton @click="layoutOpen = false">{{ t('common.close') }}</UButton>
      </template>
    </UModal>
  </div>
</template>

<style scoped>
.library {
  display: flex;
  height: 100%;
  min-width: 0;
}

.main {
  flex: 1;
}

.note {
  margin: 0 var(--lumen-page-x) 0.5rem;
  color: var(--ui-text-dimmed);
  font-size: 0.75rem;
}

/* What the Trash keeps and what deleting does, said once above its items. */
.trash-intro {
  margin: 0.25rem var(--lumen-page-x) 0.5rem;
}
.trash-intro > p:first-child {
  max-width: 65ch;
  margin: 0 0 0.5rem;
  color: var(--ui-text-toned);
}
.trash-intro .note {
  display: flex;
  align-items: center;
  gap: 0.375rem;
  margin: 0;
}

.zoom {
  display: flex;
  align-items: center;
  gap: 0.25rem;
  flex-shrink: 0;
  color: var(--ui-text-dimmed);
}

.zoom-slider {
  width: 6.5rem;
}

.zoom-pop {
  display: grid;
  gap: 0.625rem;
  width: 14rem;
  padding: 0.75rem;
  color: var(--ui-text-muted);
  font-size: 0.8125rem;
}

.grid-wrap {
  position: absolute;
  inset: 0;
}

.scroller {
  position: absolute;
  inset: 0;
  overflow-y: auto;
  overflow-x: hidden;
  outline: none;
}

/* Keyboard focus is on the grid itself: show it on the selected cell. */
.scroller:focus-visible .cell.selected {
  box-shadow: inset 0 0 0 5px var(--ui-bg);
}

.cell.shown :deep(.media-tile) {
  box-shadow:
    0 0 0 2px var(--ui-bg),
    0 0 0 4px var(--ui-primary);
}

.grid-box {
  margin: 0 var(--lumen-page-x);
}

.rows {
  position: relative;
  width: 100%;
}

.row {
  position: absolute;
  top: 0;
  left: 0;
  width: 100%;
}

.day-header {
  position: relative;
  display: flex;
  align-items: center;
  gap: 0.5rem;
  height: 100%;
  padding-top: 0.5rem;
}

.day-header h2 {
  margin: 0;
  color: var(--ui-text-highlighted);
  font-size: 0.875rem;
  font-weight: 600;
}

.cells {
  display: flex;
}

.cell {
  position: relative;
  flex-shrink: 0;
  cursor: pointer;
}

.overlay {
  position: absolute;
  inset: 0;
  z-index: 1;
}

@media (forced-colors: active) {
  .scroller:focus-visible .cell.selected {
    outline: 3px solid Highlight;
    outline-offset: -3px;
  }
  .cell.shown :deep(.media-tile) {
    outline: 3px solid Highlight;
  }
}
.results-hint,
.order {
  color: var(--ui-text-dimmed);
  font-size: 0.75rem;
}
.order {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  white-space: nowrap;
}
.examples {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: center;
  gap: 0.5rem;
  margin-top: 0.5rem;
  color: var(--ui-text-dimmed);
  font-size: 0.75rem;
}
.examples > span {
  flex-basis: 100%;
}
.scan-state {
  padding: 1rem var(--lumen-page-x);
}
.day-place {
  display: inline-flex;
  align-items: center;
  gap: 0.25rem;
  min-width: 0;
  margin-left: auto;
  overflow: hidden;
  color: var(--ui-text-muted);
  font-size: 0.75rem;
  white-space: nowrap;
  text-overflow: ellipsis;
}
.day-place + .day-count {
  margin-left: 0.75rem;
}
.day-count {
  margin-left: auto;
  color: var(--ui-text-dimmed);
  font-size: 0.75rem;
  font-variant-numeric: tabular-nums;
}
/* The day's checkbox waits behind its heading, which lines up with the photos
   and makes room when the checkbox is wanted. */
.day-check {
  position: absolute;
  opacity: 0;
  transition: opacity var(--lumen-d-fast) var(--lumen-ease-out);
}
.day-check ~ :not(.day-count) {
  transition: transform var(--lumen-d-fast) var(--lumen-ease-out);
}
.day-select {
  margin-left: auto;
}
.day-header:hover .day-check,
.day-header:focus-within .day-check,
.day-header.selecting .day-check {
  opacity: 1;
}
.day-header:hover .day-check ~ :not(.day-count),
.day-header:focus-within .day-check ~ :not(.day-count),
.day-header.selecting .day-check ~ :not(.day-count) {
  transform: translateX(2rem);
}
.batch-banner {
  margin: 0 var(--lumen-page-x) 0.5rem;
}
.loading-grid {
  padding: 1rem var(--lumen-page-x);
  color: var(--ui-text-toned);
}
.skeletons {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(8rem, 1fr));
  gap: 0.25rem;
  margin-top: 1rem;
}
.skeletons span {
  aspect-ratio: 1;
}
/* The timeline scrubber replaces the scrollbar wherever it shows. */
.grid-wrap:has(.scrubber) .scroller {
  right: 3.5rem;
  scrollbar-width: none;
}
@container (max-width: 760px) {
  .grid-wrap:has(.scrubber) .scroller {
    right: 0;
    scrollbar-width: auto;
  }
  .scrubber {
    display: none;
  }
  .zoom-slider {
    width: 4rem;
  }
}
@container (max-width: 432px) {
  .zoom-slider {
    display: none;
  }
}
@media (pointer: coarse) {
  .day-check {
    opacity: 1;
  }
  .day-check ~ :not(.day-count) {
    transform: translateX(2rem);
  }
}
</style>
