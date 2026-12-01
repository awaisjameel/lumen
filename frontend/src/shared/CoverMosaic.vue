<script setup lang="ts">
// A collection's cover drawn from its first photos: up to three of them in a
// mosaic, read only once the cover scrolls into view. With one photo, or
// before they arrive, it shows the collection's own cover, else its icon.
import { onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { engine, isCancelled, thumbUrl } from '../bridge'
import type { CollectionPreviewItem, View } from '../bridge'
import type { IconName } from '../design/icons'
import Icon from './Icon.vue'
import { onBlocksChanged } from './block'
import { logError } from './errors'
import { useLiveReload } from './liveReload'

const props = defineProps<{
  /** Which photos the collection holds. */
  view: View
  count: number
  cover?: number
  coverThumb?: number
  icon: IconName
}>()
const root = ref<HTMLElement | null>(null)
const items = shallowRef<CollectionPreviewItem[]>([])
let observer: IntersectionObserver | undefined
let controller: AbortController | undefined
let visible = false
let dirty = true
let revision = 0

function invalidate() {
  revision++
  controller?.abort()
  dirty = true
}

async function load() {
  if (!visible || !dirty || props.count < 2) return
  const mine = ++revision
  dirty = false
  const request = new AbortController()
  controller = request
  try {
    const covers = await engine.previewCollection(props.view, false, request.signal)
    if (mine === revision) items.value = covers
  } catch (e) {
    if (mine !== revision) return
    dirty = true
    if (!isCancelled(e)) logError(e)
  } finally {
    if (controller === request) controller = undefined
  }
}

onMounted(() => {
  if (!root.value || typeof IntersectionObserver === 'undefined') return
  observer = new IntersectionObserver((entries) => {
    const entry = entries.at(-1)
    if (!entry) return
    visible = entry.isIntersecting
    if (visible) void load()
  })
  observer.observe(root.value)
})
watch(
  () => [JSON.stringify(props.view), props.count, props.cover, props.coverThumb],
  () => {
    invalidate()
    items.value = []
    void load()
  },
)
// Dates and membership can change the secondary tiles with the same count and cover.
useLiveReload(
  async () => {
    invalidate()
    await load()
  },
  (c) =>
    props.count > 1 &&
    (visible || !dirty) &&
    (c.assets ||
      c.thumbs ||
      (c.tags && (Boolean(props.view.tag) || Boolean(props.view.album))) ||
      (c.people && (Boolean(props.view.person) || Boolean(props.view.album)))),
)
// A block can hide any photo shown here: they go at once, before the
// collection is read again and its new count or cover loads them afresh.
const stopBlocks = onBlocksChanged(() => {
  invalidate()
  items.value = []
  return Promise.resolve()
})
onBeforeUnmount(() => {
  invalidate()
  observer?.disconnect()
  stopBlocks()
})
</script>

<template>
  <div ref="root" class="cover-mosaic" :class="{ mosaic: items.length > 1 }" data-cover-mosaic>
    <template v-if="items.length > 1">
      <img
        v-for="item in items"
        :key="item.id"
        :src="thumbUrl(item.id, item.t)"
        alt=""
        loading="lazy"
        decoding="async"
        draggable="false"
      />
    </template>
    <img
      v-else-if="cover && coverThumb"
      :src="thumbUrl(cover, coverThumb)"
      alt=""
      loading="lazy"
      decoding="async"
      draggable="false"
    />
    <Icon v-else :name="icon" :size="40" />
  </div>
</template>

<style scoped>
.cover-mosaic {
  display: grid;
  place-items: center;
  width: 100%;
  height: 100%;
  overflow: hidden;
  color: var(--ui-text-dimmed);
}
.cover-mosaic img {
  width: 100%;
  height: 100%;
  min-height: 0;
  object-fit: cover;
}
/* The newest large, the next two stacked beside it; two share the height. */
.mosaic {
  grid-template-columns: minmax(0, 2fr) minmax(0, 1fr);
  grid-template-rows: repeat(2, minmax(0, 1fr));
  gap: 0.125rem;
}
.mosaic img:first-child,
.mosaic img:first-child:nth-last-child(2) ~ img {
  grid-row: span 2;
}
</style>
