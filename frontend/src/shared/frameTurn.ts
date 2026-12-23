import { nextTick, onBeforeUnmount, readonly, ref } from 'vue'
import type { Ref } from 'vue'

// A card with a menu, tooltips and a cover costs milliseconds to mount, so a
// page that mounts a hundred at once stops answering for as long. Cards take
// turns instead: the first few mount with the page, the rest a few per frame.

/** How many mount with the page: about the first two lines of a wide window. */
export const IMMEDIATE_TURNS = 12
/** How much of a frame the others may take; layout and paint need the rest. */
const FRAME_BUDGET_MS = 8

const waiting = new Set<() => void>()
let granted = 0
let running = false

/** Whether this component's turn to draw its content has come. It never ends. */
export function useFrameTurn(): Readonly<Ref<boolean>> {
  const ready = ref(false)
  if (granted < IMMEDIATE_TURNS && !waiting.size) {
    granted++
    ready.value = true
  } else {
    const show = () => (ready.value = true)
    waiting.add(show)
    onBeforeUnmount(() => waiting.delete(show))
  }
  if (!running) {
    running = true
    requestAnimationFrame(() => void takeTurns())
  }
  return readonly(ready)
}

async function takeTurns() {
  const start = performance.now()
  for (const show of waiting) {
    waiting.delete(show)
    show()
    await nextTick() // it mounts here, which is what the budget measures
    if (performance.now() - start >= FRAME_BUDGET_MS) break
  }
  if (waiting.size) requestAnimationFrame(() => void takeTurns())
  else {
    running = false
    granted = 0
  }
}
