<script setup lang="ts" generic="T extends { id: number }">
// The grid collection cards sit in: square tiles (People, Things, Albums)
// or wide rows (Places, Events), as many per line as fit. Give it the items
// and draw one card in #card: a long list then mounts over several frames
// instead of holding the page up. The default slot is for anything else.
import FrameTurn from './FrameTurn.vue'

withDefaults(defineProps<{ layout?: 'tile' | 'row'; items?: readonly T[] }>(), { layout: 'tile', items: () => [] })
defineSlots<{ default?: () => unknown; card?: (props: { item: T }) => unknown }>()
</script>

<template>
  <div class="card-grid" :class="layout === 'row' ? 'of-rows' : 'of-tiles'">
    <FrameTurn v-for="item in items" :key="item.id"><slot name="card" :item="item" /></FrameTurn>
    <slot />
  </div>
</template>

<style scoped>
.card-grid {
  display: grid;
}
.of-tiles {
  --frame-turn-h: 13rem;
  grid-template-columns: repeat(auto-fill, minmax(var(--lumen-card-min), 1fr));
  gap: 1.25rem 1rem;
}
.of-rows {
  --frame-turn-h: 6.875rem;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 21rem), 1fr));
  gap: 0.75rem;
}
</style>
