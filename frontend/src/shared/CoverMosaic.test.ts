import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h, nextTick, ref } from 'vue'
import { engine, Filter, onLibraryChanged } from '../bridge'
import type * as Bridge from '../bridge'
import { showBlocksChanged } from './block'
import { mountInApp } from './testing'
import CoverMosaic from './CoverMosaic.vue'

vi.mock('../bridge', async (importOriginal) => ({
  ...(await importOriginal<typeof Bridge>()),
  engine: { previewCollection: vi.fn() },
  onLibraryChanged: vi.fn(() => () => undefined),
}))
const album = {
  view: { filter: Filter.FilterAll, album: 4 },
  count: 5,
  cover: 1,
  coverThumb: 1,
  icon: 'albums' as const,
}
let wrapper: ReturnType<typeof mountInApp> | undefined
let intersect: ((visible: boolean) => void) | undefined
const previewItem = { day: '2026-10-16', id: 1, t: 2, w: 1, h: 1 }
beforeEach(() => {
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(private readonly callback: (entries: { isIntersecting: boolean }[]) => void) {}
      observe() {
        intersect = (visible) => this.callback([{ isIntersecting: visible }])
      }
      disconnect = vi.fn()
    },
  )
  vi.mocked(engine.previewCollection)
    .mockReset()
    .mockResolvedValue([1, 2, 3].map((id) => ({ ...previewItem, id })))
  vi.mocked(onLibraryChanged).mockClear()
})
afterEach(() => {
  wrapper?.unmount()
  intersect = undefined
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

it('loads at most three mosaic images only when the cover enters view', async () => {
  wrapper = mountInApp(CoverMosaic, { props: album })
  expect(engine.previewCollection).not.toHaveBeenCalled()
  intersect?.(true)
  await flushPromises()
  expect(engine.previewCollection).toHaveBeenCalledExactlyOnceWith(
    { filter: Filter.FilterAll, album: 4 },
    false,
    expect.any(AbortSignal),
  )
  expect(wrapper.findAll('img')).toHaveLength(3)
  expect(wrapper.findAll('img').every((img) => img.attributes('alt') === '')).toBe(true)
})

it('uses a single existing cover without extra reads for a one-item collection', async () => {
  wrapper = mountInApp(CoverMosaic, { props: { ...album, count: 1 } })
  intersect?.(true)
  await flushPromises()
  expect(engine.previewCollection).not.toHaveBeenCalled()
  expect(wrapper.findAll('img')).toHaveLength(1)
})

it('clears old mosaic images before loading a changed collection', async () => {
  const current = ref(album)
  const Host = defineComponent({ setup: () => () => h(CoverMosaic, current.value) })
  wrapper = mountInApp(Host)
  intersect?.(true)
  await flushPromises()
  vi.mocked(engine.previewCollection).mockReturnValue(new Promise(() => undefined))
  current.value = { ...album, cover: 6, coverThumb: 3 }
  await nextTick()
  expect(wrapper.findAll('img')).toHaveLength(1)
  expect(wrapper.get('img').attributes('src')).toContain('/6')
})

it('draws any view, such as Favourites, and falls back to its icon', async () => {
  vi.mocked(engine.previewCollection).mockResolvedValue([])
  wrapper = mountInApp(CoverMosaic, { props: { view: { filter: Filter.FilterFavourites }, count: 12, icon: 'heart' } })
  intersect?.(true)
  await flushPromises()
  expect(engine.previewCollection).toHaveBeenCalledWith(
    { filter: Filter.FilterFavourites },
    false,
    expect.any(AbortSignal),
  )
  expect(wrapper.find('img').exists()).toBe(false)
  expect(wrapper.find('.lumen-icon').exists()).toBe(true)
})

it('fills the mosaic from earlier days when the newest day has one photo', async () => {
  vi.mocked(engine.previewCollection).mockResolvedValue([
    { ...previewItem, id: 9 },
    { ...previewItem, day: '2026-10-02', id: 8 },
    { ...previewItem, day: '2026-10-02', id: 7 },
  ])
  wrapper = mountInApp(CoverMosaic, { props: album })
  intersect?.(true)
  await flushPromises()
  expect(wrapper.findAll('img').map((img) => img.attributes('src'))).toEqual([
    expect.stringContaining('/9'),
    expect.stringContaining('/8'),
    expect.stringContaining('/7'),
  ])
})

it('takes its photos away at once when blocks change, leaving the cover', async () => {
  setActivePinia(createPinia())
  wrapper = mountInApp(CoverMosaic, { props: album })
  intersect?.(true)
  await flushPromises()
  expect(wrapper.findAll('img')).toHaveLength(3)
  await showBlocksChanged()
  await nextTick()
  expect(wrapper.findAll('img')).toHaveLength(1)
})

it('ignores a preview that finishes after blocking clears the mosaic', async () => {
  let complete: ((items: Bridge.CollectionPreviewItem[]) => void) | undefined
  vi.mocked(engine.previewCollection).mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        complete = resolve
      }),
  )
  wrapper = mountInApp(CoverMosaic, { props: album })
  intersect?.(true)
  const signal = vi.mocked(engine.previewCollection).mock.calls[0]?.[2]
  await showBlocksChanged()
  expect(signal?.aborted).toBe(true)
  complete?.([previewItem, { ...previewItem, id: 2 }])
  await flushPromises()
  expect(wrapper.findAll('img')).toHaveLength(1)
  expect(wrapper.get('img').attributes('src')).toContain('/1')
})

it('refreshes changed tiles without a cover or count change when the card returns on screen', async () => {
  vi.useFakeTimers()
  wrapper = mountInApp(CoverMosaic, { props: album })
  intersect?.(true)
  await flushPromises()
  expect(wrapper.findAll('img')).toHaveLength(3)
  intersect?.(false)
  vi.mocked(engine.previewCollection).mockResolvedValue([1, 4, 5].map((id) => ({ ...previewItem, id })))
  vi.mocked(onLibraryChanged).mock.calls[0]?.[0]({ assets: true, thumbs: false, tags: false, people: false })
  await vi.advanceTimersByTimeAsync(3000)
  expect(engine.previewCollection).toHaveBeenCalledTimes(1)
  intersect?.(true)
  await flushPromises()
  expect(engine.previewCollection).toHaveBeenCalledTimes(2)
  expect(wrapper.findAll('img').map((img) => img.attributes('src'))).toEqual([
    expect.stringContaining('/1'),
    expect.stringContaining('/4'),
    expect.stringContaining('/5'),
  ])
})
