import { onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import type { CollectionPreviewItem, View } from '../bridge'
import { engine, isCancelled } from '../bridge'
import { onBlocksChanged } from './block'
import { errorText } from './errors'

/** A small, on-demand sample from a collection's newest day, using visibility-checked reads. */
export function useCollectionPreview(view: () => View) {
  const items = shallowRef<CollectionPreviewItem[]>([])
  const loading = ref(false)
  const error = ref('')
  let request: AbortController | undefined
  let revision = 0
  let loaded = false

  function clear() {
    revision++
    request?.abort()
    request = undefined
    items.value = []
    loading.value = false
    error.value = ''
    loaded = false
  }

  async function load() {
    if (!loaded && !loading.value) await read()
  }

  /** Reads the sample again; what is shown stays until then. */
  async function refresh() {
    request?.abort()
    await read()
  }

  async function read() {
    const current = ++revision
    request = new AbortController()
    const signal = request.signal
    loading.value = !loaded
    error.value = ''
    try {
      const result = await engine.previewCollection(view(), true, signal)
      if (current !== revision) return
      items.value = result
      loaded = true
    } catch (e) {
      if (current !== revision || isCancelled(e)) return
      items.value = []
      loaded = false
      error.value = errorText(e)
    } finally {
      if (current === revision) loading.value = false
    }
  }

  // Renaming or pinning replaces the card's payload without changing its scope.
  watch(() => JSON.stringify(view()), clear)
  // Clear before a post-block read can fail, including an already open preview.
  onBeforeUnmount(
    onBlocksChanged(() => {
      clear()
      return Promise.resolve()
    }),
  )
  onBeforeUnmount(clear)
  return { items, loading, error, load, refresh, clear }
}
