<script setup lang="ts">
// Draws its content when its turn comes (see frameTurn.ts), and holds the
// room for it until then. --frame-turn-h is about the content's height, so
// the page keeps its length and its scroll position.
import { useFrameTurn } from './frameTurn'

const ready = useFrameTurn()
</script>

<template>
  <slot v-if="ready" />
  <div v-else class="pending" aria-hidden="true" />
</template>

<style scoped>
.pending {
  min-height: var(--frame-turn-h, 12rem);
}
</style>
