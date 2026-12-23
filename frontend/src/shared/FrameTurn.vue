<script setup lang="ts">
// Draws its content when its turn comes (see frameTurn.ts), and holds the
// room for it until then. --frame-turn-h is about the content's height, so
// the page keeps its length and its scroll position. A part of the page that
// is hidden at first (a settings category) says when it is shown: it is drawn
// at once then, and in a later frame otherwise.
import { ref, watchEffect } from 'vue'
import { useFrameTurn } from './frameTurn'

const props = withDefaults(defineProps<{ shown?: boolean | undefined }>(), { shown: undefined })
const turn = props.shown ? ref(true) : useFrameTurn(props.shown === false)
const ready = ref(false)
watchEffect(() => {
  if (turn.value || props.shown) ready.value = true
})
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
