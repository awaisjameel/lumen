<script setup lang="ts">
// Where a job of several stages has got to: the stages done, the one it is
// at and those to come. It only reports; the page moves between them.
import type { SimpleMessageKey } from './i18n'
import { t } from './i18n'

defineProps<{
  /** What the stages belong to, for screen readers. */
  label: string
  steps: readonly SimpleMessageKey[]
  /** The index of the stage the job is at. */
  current: number
}>()
</script>

<template>
  <ol class="steps" :aria-label="label">
    <li
      v-for="(step, index) in steps"
      :key="step"
      class="step"
      :class="{ current: index === current, complete: index < current }"
      :aria-current="index === current ? 'step' : undefined"
    >
      <span class="step-number">{{ index + 1 }}</span>{{ t(step) }}
    </li>
  </ol>
</template>

<style scoped>
.steps {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  margin: 0;
  padding: 0.75rem 0;
  list-style: none;
}
.step {
  display: flex;
  align-items: center;
  gap: 0.5rem;
  color: var(--ui-text-dimmed);
  font-size: 0.8125rem;
  white-space: nowrap;
}
/* The line to the next stage is coloured once this one is done. */
.step:not(:last-child) {
  flex: 1 1 auto;
}
.step:not(:last-child)::after {
  content: '';
  flex: 1;
  min-width: 0.5rem;
  height: 1px;
  background: var(--ui-border);
  transition: background-color var(--lumen-d-fast) var(--lumen-ease-out);
}
.step.complete::after {
  background: var(--ui-primary);
}
.step.current {
  color: var(--ui-text-highlighted);
  font-weight: 600;
}
.step-number {
  display: grid;
  flex: none;
  place-items: center;
  width: 1.5rem;
  height: 1.5rem;
  border: 1px solid var(--ui-border-accented);
  border-radius: 50%;
  font-size: 0.6875rem;
  font-variant-numeric: tabular-nums;
}
.current .step-number {
  border-color: var(--ui-primary);
  color: var(--ui-primary);
  box-shadow: 0 0 0 0.25rem var(--lumen-primary-soft);
}
.complete .step-number {
  border-color: var(--ui-primary);
  background: var(--ui-primary);
  color: var(--lumen-on-primary);
}
@container (max-width: 44rem) {
  .step {
    gap: 0.25rem;
    font-size: 0.75rem;
  }
}
</style>
