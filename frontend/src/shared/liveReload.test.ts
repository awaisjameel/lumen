import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import type { Changes } from '../bridge'
import { useLiveReload } from './liveReload'

const { listeners } = vi.hoisted(() => ({ listeners: new Set<(c: Changes) => void>() }))
vi.mock('../bridge', async (importOriginal) => ({
  ...(await importOriginal<object>()),
  onLibraryChanged: (listener: (c: Changes) => void) => {
    listeners.add(listener)
    return () => listeners.delete(listener)
  },
}))

beforeEach(() => void vi.useFakeTimers())
afterEach(() => {
  vi.useRealTimers()
  listeners.clear()
})

const change = (c: Partial<Changes> = {}) => {
  for (const listener of listeners) listener({ assets: true, thumbs: false, tags: false, people: false, ...c })
}
function mounted(reload: () => Promise<unknown>, when?: (c: Changes) => boolean) {
  return mount(
    defineComponent({
      setup() {
        useLiveReload(reload, when)
        return () => null
      },
    }),
  )
}

it('waits for a slow reload before reading again, then reads what changed meanwhile', async () => {
  let finish: (() => void) | undefined
  const reload = vi.fn(() => new Promise<void>((resolve) => (finish = resolve)))
  const wrapper = mounted(reload)
  change()
  await vi.advanceTimersByTimeAsync(3000)
  expect(reload).toHaveBeenCalledOnce()
  for (let i = 0; i < 20; i++) {
    change()
    await vi.advanceTimersByTimeAsync(1000)
  }
  expect(reload).toHaveBeenCalledOnce()
  finish?.()
  await vi.advanceTimersByTimeAsync(3000)
  expect(reload).toHaveBeenCalledTimes(2)
  finish?.()
  await vi.advanceTimersByTimeAsync(10000)
  expect(reload).toHaveBeenCalledTimes(2)
  wrapper.unmount()
})

it('ignores changes that do not matter, keeps going after a failure and stops when unmounted', async () => {
  const reload = vi.fn().mockRejectedValueOnce(new Error('busy')).mockResolvedValue(undefined)
  const wrapper = mounted(reload, (c) => c.people)
  change()
  await vi.advanceTimersByTimeAsync(3000)
  expect(reload).not.toHaveBeenCalled()
  for (let i = 1; i <= 2; i++) {
    change({ people: true })
    await vi.advanceTimersByTimeAsync(3000)
    expect(reload).toHaveBeenCalledTimes(i)
  }
  change({ people: true })
  wrapper.unmount()
  await vi.advanceTimersByTimeAsync(3000)
  expect(reload).toHaveBeenCalledTimes(2)
  expect(listeners.size).toBe(0)
})
