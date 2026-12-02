import { onBeforeUnmount } from 'vue'
import { onLibraryChanged } from '../bridge'
import type { Changes } from '../bridge'
import { logError } from './errors'

/**
 * Calls reload now and then while the library changes (counts grow as the
 * AI works), at most every few seconds, for as long as the calling
 * component is mounted. when says which changes matter to it (by default,
 * any): a list of people needn't reload while only tags change. A reload
 * slower than that is waited for: a new one would supersede it, and a list
 * of a big library would not show until indexing ends.
 */
export function useLiveReload(
  reload: () => Promise<unknown>,
  when: (c: Changes) => boolean = () => true,
  every = 3000,
): void {
  let timer = 0
  let reading = false
  let changed = false // since the reload under way began
  let mounted = true
  function schedule() {
    timer = window.setTimeout(() => {
      timer = 0
      reading = true
      reload()
        .catch(logError)
        .finally(() => {
          reading = false
          if (changed && mounted) schedule()
          changed = false
        })
    }, every)
  }
  const stop = onLibraryChanged((c) => {
    if (timer || !when(c)) return
    if (reading) changed = true
    else schedule()
  })
  onBeforeUnmount(() => {
    mounted = false
    stop()
    clearTimeout(timer)
  })
}
