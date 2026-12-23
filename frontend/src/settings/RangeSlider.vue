<script setup lang="ts">
// A setting on a scale: what each end means, and where it stands between them.
// The number follows the handle while it moves (`input`); `change` says the
// value once the handle is let go, which is when a costly setting saves.
import { nextTick, ref, watch } from 'vue'
import USlider from '@nuxt/ui/components/Slider.vue'

const { value, text = String } = defineProps<{
  value: number
  min: number
  max: number
  low: string
  high: string
  /** How the number reads; plain digits by default. */
  text?: (value: number) => string
}>()
const emit = defineEmits<{ input: [value: number]; change: [value: number] }>()
defineOptions({ inheritAttrs: false })

const draft = ref<number | null>(null)
watch(
  () => value,
  () => (draft.value = null),
)
function onInput(next: number | number[] | undefined) {
  if (typeof next !== 'number') return
  draft.value = next
  emit('input', next)
}
async function onChange() {
  // A key press says it is done just before it says the new value.
  await nextTick()
  const chosen = Math.round(draft.value ?? value)
  draft.value = null
  emit('change', chosen)
}
</script>
<template>
  <div class="slider-controls">
    <USlider
      v-bind="$attrs"
      :model-value="draft ?? value"
      :min="min"
      :max="max"
      :step="1"
      @update:model-value="onInput"
      @change="onChange"
    />
    <div class="slider-ends">
      <span>{{ low }}</span>
      <span class="slider-value">{{ text(draft ?? value) }}</span>
      <span>{{ high }}</span>
    </div>
  </div>
</template>
<style scoped>
.slider-controls {
  width: min(20rem, 100%);
  min-width: 10rem;
}
.slider-ends {
  display: flex;
  justify-content: space-between;
  gap: 0.75rem;
  margin-top: 0.5rem;
  color: var(--ui-text-dimmed);
  font-size: 0.75rem;
}
.slider-value {
  color: var(--ui-text);
}
</style>
