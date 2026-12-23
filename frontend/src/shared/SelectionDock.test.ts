import { flushPromises } from '@vue/test-utils'
import type { VueWrapper } from '@vue/test-utils'
import { afterEach, expect, it, vi } from 'vitest'
import { h, ref } from 'vue'
import { registerCommands, setShortcutOverrides } from './commands'
import type { StaticCommandId } from './commandContract'
import SelectionDock from './SelectionDock.vue'
import { mountInApp } from './testing'

const undo: (() => void)[] = []
afterEach(() => {
  for (const stop of undo.splice(0)) stop()
  setShortcutOverrides({})
  document.body.replaceChildren()
})

function command(id: StaticCommandId) {
  const run = vi.fn()
  undo.push(registerCommands([{ id, title: () => id, run }]))
  return run
}
function dock() {
  const count = ref(1)
  const clear = vi.fn()
  const wrapper: VueWrapper = mountInApp({
    render: () => [
      h('button', { class: 'elsewhere' }),
      h('input', { class: 'field' }),
      h(SelectionDock, { count: count.value, summary: 'Selected', onClear: clear }),
    ],
  })
  undo.push(() => wrapper.unmount())
  const press = async (key: string, on = '.elsewhere') => {
    const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true })
    wrapper.get(on).element.dispatchEvent(event)
    await flushPromises()
    return event
  }
  return { count, clear, press }
}

it('moves the selection to the Trash on Delete wherever the focus is on the page', async () => {
  const trash = command('library.trashSelection')
  const { count, press } = dock()
  expect((await press('Delete')).defaultPrevented).toBe(true)
  expect(trash).toHaveBeenCalledOnce()
  await press('Delete', '.field') // deletes a character
  count.value = 0
  await flushPromises()
  await press('Delete')
  expect(trash).toHaveBeenCalledOnce()
})

it.each(['trash.recycle', 'blocked.covered.trash'] as const)(
  'runs %s by the key the user chose for moving a selection to the Trash',
  async (id) => {
    const run = command(id)
    const { press } = dock()
    await press('Delete')
    expect(run).toHaveBeenCalledOnce()
    setShortcutOverrides({ 'library.trashSelection': 'X' })
    await press('Delete')
    expect(run).toHaveBeenCalledOnce()
    await press('x')
    expect(run).toHaveBeenCalledTimes(2)
  },
)

it('shows icons alone where the labels do not fit, and the labels again where they do', async () => {
  let room = 400
  vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockImplementation(() => room)
  vi.spyOn(HTMLElement.prototype, 'scrollWidth', 'get').mockImplementation(() => 900)
  command('library.trashSelection')
  const summary = ref('1 selected')
  const wrapper = mountInApp({
    render: () =>
      h(SelectionDock, { count: 1, summary: summary.value, actions: [{ id: 'library.trashSelection' as const }] }),
  })
  undo.push(() => wrapper.unmount())
  await flushPromises()
  const toolbar = wrapper.get('[role="toolbar"]')
  expect(toolbar.classes()).toContain('icons-only')
  room = 900
  summary.value = '2 selected'
  await flushPromises()
  expect(toolbar.classes()).not.toContain('icons-only')
})

it('clears the selection on Escape, but not while a menu is open to take it', async () => {
  const { clear, press } = dock()
  const menu = document.createElement('div')
  menu.setAttribute('role', 'menu')
  menu.dataset.state = 'open'
  document.body.append(menu)
  await press('Escape')
  expect(clear).not.toHaveBeenCalled()
  menu.remove()
  await press('Escape')
  expect(clear).toHaveBeenCalledOnce()
})
