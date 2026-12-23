import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { h } from 'vue'
import CardGrid from './CardGrid.vue'
import { IMMEDIATE_TURNS } from './frameTurn'

// The real turns: src/testSetup.ts has every other test skip them.
vi.unmock('./frameTurn')

// Each card takes 5 ms to mount, so the second one of a frame spends its budget.
let now = 0
beforeEach(() => {
  now = 0
  vi.useFakeTimers({ toFake: ['requestAnimationFrame', 'cancelAnimationFrame'] })
  vi.spyOn(performance, 'now').mockImplementation(() => now)
})
afterEach(async () => {
  await vi.runAllTimersAsync() // the turns are the page's: leave none for the next test
  vi.useRealTimers()
  vi.restoreAllMocks()
})

const Card = {
  props: { id: { type: Number, required: true } },
  setup(props: { id: number }) {
    now += 5
    return () => h('article', props.id)
  },
}
const items = (n: number) => Array.from({ length: n }, (_, i) => ({ id: i + 1 }))
function grid(n: number) {
  return mount(CardGrid, {
    props: { items: items(n) },
    slots: { card: ({ item }: { item: { id: number } }) => h(Card, { id: item.id }) },
  })
}
const shown = (wrapper: ReturnType<typeof grid>) => wrapper.findAll('article').map((card) => Number(card.text()))

it('mounts a long list over several frames, in order, holding the room for the rest', async () => {
  const wrapper = grid(IMMEDIATE_TURNS + 5)
  expect(shown(wrapper)).toHaveLength(IMMEDIATE_TURNS)
  expect(wrapper.findAll('.pending')).toHaveLength(5)
  await vi.advanceTimersToNextTimerAsync()
  expect(shown(wrapper)).toHaveLength(IMMEDIATE_TURNS + 2)
  await vi.advanceTimersToNextTimerAsync()
  expect(shown(wrapper)).toHaveLength(IMMEDIATE_TURNS + 4)
  await vi.advanceTimersToNextTimerAsync()
  expect(shown(wrapper)).toEqual(items(IMMEDIATE_TURNS + 5).map((item) => item.id))
  expect(wrapper.find('.pending').exists()).toBe(false)
  wrapper.unmount()
})

it('gives the next page its own first cards at once, and does not mount those of a page that was left', async () => {
  const left = grid(IMMEDIATE_TURNS + 20)
  const mounted = now
  left.unmount()
  await vi.runAllTimersAsync()
  expect(now).toBe(mounted)
  const next = grid(IMMEDIATE_TURNS)
  expect(shown(next)).toHaveLength(IMMEDIATE_TURNS)
  next.unmount()
})
