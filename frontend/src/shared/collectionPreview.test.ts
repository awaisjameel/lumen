import { defineComponent, ref } from 'vue'
import { createPinia } from 'pinia'
import { afterEach, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import type * as Bridge from '../bridge'
import { engine, Filter } from '../bridge'
import { showBlocksChanged } from './block'
import { useCollectionPreview } from './collectionPreview'
import { mountInApp } from './testing'

vi.mock('../bridge', async (importOriginal) => ({
  ...(await importOriginal<typeof Bridge>()),
  engine: { previewCollection: vi.fn() },
}))
let wrapper: ReturnType<typeof mountInApp> | undefined
afterEach(() => {
  wrapper?.unmount()
  vi.mocked(engine.previewCollection).mockReset()
})

const item = { day: '2026-10-01', id: 1, w: 100, h: 100, t: 1 }

function mounted() {
  let sample: ReturnType<typeof useCollectionPreview> | undefined
  const scope = ref<Bridge.View>({ filter: Filter.FilterAll, place: 1 })
  const pinia = createPinia()
  const Host = defineComponent({
    setup() {
      sample = useCollectionPreview(() => scope.value)
      return () => null
    },
  })
  wrapper = mountInApp(Host, { plugins: [pinia] })
  if (!sample) throw new Error('Preview was not mounted')
  return { sample, scope }
}

it('uses one on-demand read for the newest-day sample and retains the navigation dates', async () => {
  const items = Array.from({ length: 5 }, (_, i) => ({ ...item, id: i + 1 }))
  vi.mocked(engine.previewCollection).mockResolvedValue(items)
  const { sample } = mounted()
  expect(engine.previewCollection).not.toHaveBeenCalled()
  await sample.load()
  expect(engine.previewCollection).toHaveBeenCalledExactlyOnceWith(
    { filter: Filter.FilterAll, place: 1 },
    true,
    expect.any(AbortSignal),
  )
  expect(sample.items.value).toEqual(items)
  await sample.load()
  expect(engine.previewCollection).toHaveBeenCalledTimes(1)
})

it('drops an older response when its collection changes', async () => {
  let finish: ((value: Bridge.CollectionPreviewItem[]) => void) | undefined
  vi.mocked(engine.previewCollection).mockImplementation(
    () =>
      new Promise((resolve) => {
        finish = resolve
      }),
  )
  const { sample, scope } = mounted()
  const pending = sample.load()
  await flushPromises()
  scope.value = { filter: Filter.FilterAll, place: 2 }
  await flushPromises()
  expect(vi.mocked(engine.previewCollection).mock.calls[0]?.[2]?.aborted).toBe(true)
  finish?.([item])
  await pending
  expect(sample.items.value).toEqual([])
  expect(sample.loading.value).toBe(false)
})

it('clears private previews immediately when blocks change', async () => {
  vi.mocked(engine.previewCollection).mockResolvedValue([item])
  const { sample } = mounted()
  await sample.load()
  expect(sample.items.value).toHaveLength(1)
  await showBlocksChanged()
  expect(sample.items.value).toEqual([])
})

it('keeps a loaded mosaic when a card payload is replaced with the same scope', async () => {
  vi.mocked(engine.previewCollection).mockResolvedValue([item])
  const { sample, scope } = mounted()
  await sample.load()
  scope.value = { filter: Filter.FilterAll, place: 1 }
  await flushPromises()
  expect(sample.items.value).toHaveLength(1)
  await sample.load()
  expect(engine.previewCollection).toHaveBeenCalledTimes(1)
})

it('keeps the sample shown while it is read again, and can be retried after that fails', async () => {
  vi.mocked(engine.previewCollection).mockResolvedValueOnce([item])
  const { sample } = mounted()
  await sample.load()
  let fail: ((error: Error) => void) | undefined
  vi.mocked(engine.previewCollection).mockReturnValueOnce(
    new Promise((_resolve, reject) => {
      fail = reject
    }),
  )
  const reading = sample.refresh()
  expect(sample.items.value).toEqual([item])
  expect(sample.loading.value).toBe(false)
  fail?.(new Error('busy'))
  await reading
  expect(sample.items.value).toEqual([])
  expect(sample.error.value).toContain('busy')
  vi.mocked(engine.previewCollection).mockResolvedValueOnce([item])
  await sample.load()
  expect(sample.items.value).toEqual([item])
  expect(sample.error.value).toBe('')
})
