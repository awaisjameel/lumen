import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { BlockKind, BlockMode, engine, ErrorCode } from '../bridge'
import type * as Bridge from '../bridge'
import type { Block, CoveragePage, CoveredItem } from '../bridge'
import { confirm } from '../shared/confirm'
import { ERROR_NOTIFICATION } from '../shared/errors'
import { recordNotifications } from '../shared/testing'
import type { RecordedNotifications } from '../shared/testing'
import { t } from '../shared/i18n'
import { faceFixture } from '../people/testing'
import { useCoveredPhotos } from './covered'

vi.mock('../bridge', async (importOriginal) => ({
  ...(await importOriginal<typeof Bridge>()),
  engine: { blockedItems: vi.fn(), trashCovered: vi.fn(), restoreAssets: vi.fn() },
}))

vi.mock('../shared/confirm', () => ({ confirm: vi.fn() }))

const block = (id: number): Block => ({
  id,
  kind: BlockKind.BlockFolder,
  mode: BlockMode.BlockPhotos,
  targetId: 0,
  path: 'C:\\Photos',
  name: `Block ${id}`,
  count: 0,
  cover: 0,
  coverThumb: 0,
  face: { ...faceFixture, id: 0 },
})
const item = (id: number): CoveredItem => ({ id, w: 4, h: 3, t: 1, hiddenBy: [] })
const page = (...ids: number[]): CoveragePage => ({ items: ids.map(item), next: null })
const cursor = { blockId: 5, takenAt: 100, id: 2, revision: 7 }
const locked = () => new Error('locked', { cause: { code: ErrorCode.BlocksLocked } })

let notifications: RecordedNotifications

afterEach(() => notifications.stop())

const hooks = { used: vi.fn(), failed: vi.fn() }

beforeEach(() => {
  hooks.used.mockReset()
  hooks.failed.mockReset()
  vi.mocked(engine.blockedItems)
    .mockReset()
    .mockResolvedValue(page(1, 2, 3))
  vi.mocked(engine.trashCovered).mockReset().mockResolvedValue(undefined)
  vi.mocked(engine.restoreAssets).mockReset().mockResolvedValue(undefined)
  vi.mocked(confirm).mockReset().mockResolvedValue(true)
  notifications = recordNotifications()
})

async function opened() {
  const covered = useCoveredPhotos(hooks)
  await covered.open(block(5))
  hooks.used.mockClear()
  return covered
}

it('loads the photos of the block it is opened on, and counts that as a use', async () => {
  const covered = useCoveredPhotos(hooks)
  const loading = covered.open(block(5))
  expect(covered.loading).toBe(true)
  await loading
  expect(engine.blockedItems).toHaveBeenCalledExactlyOnceWith(5, null, expect.any(AbortSignal))
  expect(covered.block?.id).toBe(5)
  expect(covered.items.map((it) => it.id)).toEqual([1, 2, 3])
  expect(covered.loading).toBe(false)
  expect(hooks.used).toHaveBeenCalledOnce()
})

it('drops the answer for a block that was left before it arrived', async () => {
  let finish: (result: CoveragePage) => void = () => {
    throw new Error('the load has no resolver')
  }
  vi.mocked(engine.blockedItems).mockReturnValueOnce(new Promise((resolve) => (finish = resolve)))
  const covered = useCoveredPhotos(hooks)
  const loading = covered.open(block(5))
  covered.close()
  finish(page(9))
  await loading
  expect(covered.items).toEqual([])
  expect(covered.block).toBeNull()
  expect(hooks.used).not.toHaveBeenCalled()
})

it('closes and hands the failure to the screen when the photos cannot be read', async () => {
  const failure = locked()
  vi.mocked(engine.blockedItems).mockRejectedValue(failure)
  const covered = useCoveredPhotos(hooks)
  await covered.open(block(5))
  expect(covered.block).toBeNull()
  expect(covered.loading).toBe(false)
  expect(hooks.failed).toHaveBeenCalledExactlyOnceWith(failure)
})

it('loads a continuation once when the Viewer and the grid need it at the same time', async () => {
  vi.mocked(engine.blockedItems)
    .mockResolvedValueOnce({ ...page(1, 2), next: cursor })
    .mockResolvedValueOnce(page(3, 4))
  const covered = await opened()
  expect(covered.hasMore).toBe(true)
  covered.select(1, true)
  covered.view(2)
  const window = covered.source.window?.()
  await covered.loadMore()
  expect((await window)?.map((item) => item.id)).toEqual([1, 2, 3, 4])
  expect(engine.blockedItems).toHaveBeenCalledTimes(2)
  expect(engine.blockedItems).toHaveBeenLastCalledWith(5, cursor, expect.any(AbortSignal))
  expect([...covered.selected]).toEqual([1])
  expect(covered.total).toBe(4)
  expect(covered.hasMore).toBe(false)
  await covered.source.step(1)
  expect(covered.source.id).toBe(3)
})

it('aborts a pending continuation when closed and drops any late private results', async () => {
  let finish: (result: CoveragePage) => void = () => {
    throw new Error('the continuation has no resolver')
  }
  vi.mocked(engine.blockedItems)
    .mockResolvedValueOnce({ ...page(1, 2), next: cursor })
    .mockReturnValueOnce(new Promise((resolve) => (finish = resolve)))
  const covered = await opened()
  const loading = covered.loadMore()
  const signal = vi.mocked(engine.blockedItems).mock.lastCall?.[2]
  covered.close()
  expect(signal?.aborted).toBe(true)
  finish(page(3, 4))
  await loading
  expect(covered.items).toEqual([])
  expect(covered.hasMore).toBe(false)
})

it('starts at the first page again when coverage changed between reads', async () => {
  vi.mocked(engine.blockedItems)
    .mockResolvedValueOnce({ ...page(1, 2), next: cursor })
    .mockRejectedValueOnce(new Error('changed', { cause: { code: ErrorCode.SelectionChanged } }))
    .mockResolvedValueOnce(page(4, 5))
  const covered = await opened()
  await covered.loadMore()
  expect(covered.items).toEqual(page(1, 2).items)
  expect(covered.error).toBeTruthy()
  await covered.retry()
  expect(covered.error).toBe('')
  expect(covered.items).toEqual(page(4, 5).items)
  expect(engine.blockedItems).toHaveBeenLastCalledWith(5, null, expect.any(AbortSignal))
})

it('forgets the photos and the open photo when closed', async () => {
  const covered = await opened()
  covered.view(2)
  covered.close()
  expect(covered.items).toEqual([])
  expect(covered.block).toBeNull()
  expect(covered.viewing).toBeNull()
  expect(covered.source.item).toBeNull()
})

it('gives the Viewer the photo shown and steps through the photos in order, stopping at the ends', async () => {
  const covered = await opened()
  covered.view(2)
  expect(covered.source.id).toBe(2)
  expect(covered.source.item?.id).toBe(2)
  await covered.source.step(1)
  expect(covered.viewing).toBe(3)
  await covered.source.step(1)
  expect(covered.viewing).toBe(3)
  await covered.source.step(-1)
  await covered.source.step(-1)
  await covered.source.step(-1)
  expect(covered.viewing).toBe(1)
})

it('offers the Viewer Move to Trash and nothing that edits or inspects', async () => {
  const covered = await opened()
  const { actions } = covered.source
  expect(actions.moveToTrash).toBeTypeOf('function')
  expect(actions.favourite).toBeUndefined()
  expect(actions.restore).toBeUndefined()
  expect(actions.deleteFromDisk).toBeUndefined()
  expect(actions.details).toBe(false)
  expect(covered.source.sel).toBeNull()
})

it('closes the Viewer when it is closed', async () => {
  const covered = await opened()
  covered.view(1)
  covered.source.close()
  expect(covered.viewing).toBeNull()
  expect(covered.items).toHaveLength(3) // the browser stays open behind it
})

it.each([
  ['a middle photo', 2, 3, [1, 3]],
  ['the last photo', 3, 2, [1, 2]],
  ['the first photo', 1, 2, [2, 3]],
])('moves %s to the Trash and the Viewer on to its neighbour', async (_name, id, next, left) => {
  const covered = await opened()
  covered.view(id)
  covered.source.actions.moveToTrash?.()
  await vi.waitFor(() => expect(covered.items.map((it) => it.id)).toEqual(left))
  expect(engine.trashCovered).toHaveBeenCalledExactlyOnceWith([id])
  expect(covered.viewing).toBe(next)
})

it('closes the Viewer when the photo moved to the Trash was the last', async () => {
  vi.mocked(engine.blockedItems).mockResolvedValue(page(1))
  const covered = await opened()
  covered.view(1)
  covered.source.actions.moveToTrash?.()
  await vi.waitFor(() => expect(covered.items).toEqual([]))
  expect(covered.viewing).toBeNull()
})

it('keeps everything and says why when the Trash refuses', async () => {
  const covered = await opened()
  covered.view(2)
  vi.mocked(engine.trashCovered).mockRejectedValue(new Error('disk on fire'))
  covered.source.actions.moveToTrash?.()
  await vi.waitFor(() => expect(notifications.find(ERROR_NOTIFICATION)?.title).toContain('disk on fire'))
  expect(covered.items).toHaveLength(3)
  expect(covered.viewing).toBe(2)
  expect(hooks.failed).not.toHaveBeenCalled()
})

it('leaves it to the screen to relock when the Trash says the screen is locked', async () => {
  const covered = await opened()
  covered.view(2)
  const failure = locked()
  vi.mocked(engine.trashCovered).mockRejectedValue(failure)
  covered.source.actions.moveToTrash?.()
  await vi.waitFor(() => expect(hooks.failed).toHaveBeenCalledExactlyOnceWith(failure))
  expect(notifications.find(ERROR_NOTIFICATION)?.title).toBeUndefined()
})

it('does not bring photos back when the browser was closed while the Trash was working', async () => {
  const covered = await opened()
  covered.view(2)
  hooks.used.mockClear()
  let finish: () => void = () => {
    throw new Error('the move has no resolver')
  }
  vi.mocked(engine.trashCovered).mockReturnValue(new Promise<void>((resolve) => (finish = resolve)))
  covered.source.actions.moveToTrash?.()
  covered.close()
  finish()
  await Promise.resolve()
  expect(covered.items).toEqual([])
  expect(covered.viewing).toBeNull()
  expect(hooks.used).not.toHaveBeenCalled()
})

it('asks first, saying the Trash is open to anyone, and moves nothing if the user declines', async () => {
  const covered = await opened()
  covered.view(2)
  vi.mocked(confirm).mockResolvedValue(false)
  covered.source.actions.moveToTrash?.()
  await vi.waitFor(() => expect(confirm).toHaveBeenCalledOnce())
  expect(confirm).toHaveBeenCalledWith(t('covered.trashTitle'), t('covered.trashText'), t('trash.move'))
  expect(t('covered.trashText')).toContain('without your PIN')
  await Promise.resolve()
  expect(engine.trashCovered).not.toHaveBeenCalled()
  expect(covered.items).toHaveLength(3)
  expect(covered.viewing).toBe(2)
})

it('moves nothing when the screen locks while the question is open', async () => {
  const covered = await opened()
  covered.view(2)
  let answer: (yes: boolean) => void = () => {
    throw new Error('the question has no resolver')
  }
  vi.mocked(confirm).mockReturnValue(new Promise<boolean>((resolve) => (answer = resolve)))
  covered.source.actions.moveToTrash?.()
  covered.close()
  answer(true)
  await Promise.resolve()
  await Promise.resolve()
  expect(engine.trashCovered).not.toHaveBeenCalled()
})

it('tells the screen the photos are in use at most once every few seconds', async () => {
  vi.useFakeTimers()
  try {
    const covered = await opened()
    covered.touch()
    covered.touch()
    covered.source.touch?.()
    expect(hooks.used).toHaveBeenCalledOnce()
    await vi.advanceTimersByTimeAsync(5000)
    covered.touch()
    expect(hooks.used).toHaveBeenCalledTimes(2)
  } finally {
    vi.useRealTimers()
  }
})

it('moves nothing when the browser was opened again while the question was open', async () => {
  const covered = await opened()
  covered.view(2)
  let answer: (yes: boolean) => void = () => {
    throw new Error('the question has no resolver')
  }
  vi.mocked(confirm).mockReturnValue(new Promise<boolean>((resolve) => (answer = resolve)))
  covered.source.actions.moveToTrash?.()
  await covered.open(block(6)) // the same photos are listed again, for another block
  covered.view(2)
  answer(true)
  await vi.waitFor(() => expect(confirm).toHaveBeenCalledOnce())
  await Promise.resolve()
  await Promise.resolve()
  expect(engine.trashCovered).not.toHaveBeenCalled()
  expect(covered.items).toHaveLength(3)
})

it('moves selected media only after the privacy warning and clears the successful selection', async () => {
  const covered = await opened()
  covered.select(1, true)
  covered.select(3, true)
  covered.select(9, true)
  await covered.trashSelection()
  expect(confirm).toHaveBeenCalledExactlyOnceWith(t('covered.trashTitle'), t('covered.trashText'), t('trash.move'))
  expect(engine.trashCovered).toHaveBeenCalledExactlyOnceWith([1, 3])
  expect(covered.items.map((item) => item.id)).toEqual([2])
  expect(covered.selected.size).toBe(0)
  expect(covered.trashing).toBe(false)
})

it('preserves the selection when moving selected media fails', async () => {
  const covered = await opened()
  covered.select(2, true)
  vi.mocked(engine.trashCovered).mockRejectedValue(new Error('disk on fire'))
  await covered.trashSelection()
  expect([...covered.selected]).toEqual([2])
  expect(covered.items).toHaveLength(3)
  expect(notifications.find(ERROR_NOTIFICATION)?.title).toContain('disk on fire')
  expect(covered.trashing).toBe(false)
})

it('forgets the selection and rejects a delayed bulk confirmation after locking', async () => {
  const covered = await opened()
  covered.select(1, true)
  let answer: (yes: boolean) => void = () => {
    throw new Error('the question has no resolver')
  }
  vi.mocked(confirm).mockReturnValue(
    new Promise((resolve) => {
      answer = resolve
    }),
  )
  const moving = covered.trashSelection()
  covered.close()
  answer(true)
  await moving
  expect(engine.trashCovered).not.toHaveBeenCalled()
  expect(covered.selected.size).toBe(0)
  expect(covered.items).toEqual([])
  expect(covered.trashing).toBe(false)
})

it('keeps a failed coverage load open for an explicit retry', async () => {
  vi.mocked(engine.blockedItems).mockRejectedValueOnce(new Error('library busy'))
  const covered = useCoveredPhotos(hooks)
  await covered.open(block(5))
  expect(covered.block?.id).toBe(5)
  expect(covered.error).toContain('library busy')
  await covered.retry()
  expect(covered.error).toBe('')
  expect(covered.items).toHaveLength(3)
})

it('offers Trash Undo and reloads current coverage after restoring the successful selection', async () => {
  const covered = await opened()
  covered.select(1, true)
  await covered.trashSelection()
  expect(notifications.find('trash.undo')?.title).toBe(t('trash.moved', { n: 1 }))
  notifications.find('trash.undo')?.actions?.[0]?.run()
  await vi.waitFor(() => expect(engine.restoreAssets).toHaveBeenCalledExactlyOnceWith([1]))
  await vi.waitFor(() => expect(covered.items).toHaveLength(3))
})

it('dismisses private Trash Undo on close and ignores its captured action afterwards', async () => {
  const covered = await opened()
  covered.select(1, true)
  await covered.trashSelection()
  const undo = notifications.find('trash.undo')?.actions?.[0]
  covered.close()
  expect(notifications.find('trash.undo')).toBeUndefined()
  undo?.run()
  await Promise.resolve()
  expect(engine.restoreAssets).not.toHaveBeenCalled()
})

it('retries a failed Trash action with the same selected targets', async () => {
  const covered = await opened()
  covered.select(2, true)
  vi.mocked(engine.trashCovered).mockRejectedValueOnce(new Error('library busy'))
  await covered.trashSelection()
  expect(covered.error).toContain('library busy')
  await covered.retry()
  expect(vi.mocked(engine.trashCovered).mock.calls).toEqual([[[2]], [[2]]])
  expect(covered.selected.size).toBe(0)
  expect(covered.error).toBe('')
})

it('clears a private operation error when its browser closes', async () => {
  const covered = await opened()
  covered.select(1, true)
  vi.mocked(engine.trashCovered).mockRejectedValueOnce(new Error('private path unavailable'))
  await covered.trashSelection()
  expect(notifications.find(ERROR_NOTIFICATION)).toBeDefined()
  covered.close()
  expect(notifications.find(ERROR_NOTIFICATION)).toBeUndefined()
  expect(covered.error).toBe('')
})

it('never reinstalls photos restored by an Undo that finished after closing', async () => {
  const covered = await opened()
  covered.select(1, true)
  await covered.trashSelection()
  let finish: () => void = () => {
    throw new Error('restore has no resolver')
  }
  vi.mocked(engine.restoreAssets).mockReturnValueOnce(
    new Promise<void>((resolve) => {
      finish = resolve
    }),
  )
  notifications.find('trash.undo')?.actions?.[0]?.run()
  covered.close()
  finish()
  await Promise.resolve()
  await Promise.resolve()
  expect(covered.items).toEqual([])
  expect(engine.blockedItems).toHaveBeenCalledTimes(1)
})
