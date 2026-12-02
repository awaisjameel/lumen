<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import UAlert from '@nuxt/ui/components/Alert.vue'
import UButton from '@nuxt/ui/components/Button.vue'
import UInput from '@nuxt/ui/components/Input.vue'
import UModal from '@nuxt/ui/components/Modal.vue'
import USelect from '@nuxt/ui/components/Select.vue'
import UCheckbox from '@nuxt/ui/components/Checkbox.vue'
import {
  engine,
  ExportFormat,
  ExportState,
  OrganiseMoveState,
  OrganiseRunState,
  RENDER_SIDE,
  RENDER_SIDE_MIN,
} from '../bridge'
import type { ExportJob, OrganisePlan, Selection, SidecarState } from '../bridge'
import { errorText } from '../shared/errors'
import { reasonText } from '../shared/fileReasons'
import { t } from '../shared/i18n'
import { useLiveReload } from '../shared/liveReload'
import { usePreferences } from '../shared/preferences'
import OutcomeList from '../shared/OutcomeList.vue'

type Operation = ExportFormat | 'move' | 'rename'
interface Choice {
  value: Operation
  label: string
  disabled?: boolean
}
const props = defineProps<{
  ids: number[]
  selection?: Selection | null
  frame?: number
  initialOperation?: Operation
}>()
const emit = defineEmits<{ changed: [] }>()
const open = defineModel<boolean>('open', { default: false })
/** A journalled state in words; the bindings' empty zero value is none. */
const stateText = (state: ExportState | OrganiseMoveState | SidecarState) => (state ? t(`files.state.${state}`) : '')
// A frame of a video can only be rendered; anything else starts as a plain copy.
const startOperation = (): Operation =>
  props.initialOperation ?? (props.frame === undefined ? ExportFormat.ExportOriginal : ExportFormat.ExportJPEG)
const operation = ref<Operation>(startOperation())
const directory = ref('')
const name = ref('')
const quality = ref('92')
const side = ref(String(RENDER_SIDE))
const adjust = ref(true)
const busy = ref(false)
const error = ref('')
// A saved preset fills in the export's choices; they can still be changed
// before the preview, and the destination is always chosen here.
const NO_PRESET = ''
const prefs = usePreferences()
const preset = ref(NO_PRESET)
const presetItems = computed(() => [
  { value: NO_PRESET, label: t('files.presetNone') },
  ...prefs.prefs.exportPresets
    // A video frame can only be rendered, so a preset for originals does not apply to it.
    .filter((p) => props.frame === undefined || p.format !== ExportFormat.ExportOriginal)
    .map((p) => ({ value: p.name, label: p.name })),
])
watch(preset, (name) => {
  const chosen = prefs.prefs.exportPresets.find((p) => p.name === name)
  if (!chosen) return
  operation.value = chosen.format
  side.value = String(chosen.side)
  quality.value = String(chosen.quality)
  adjust.value = chosen.adjust
})
const moves = ref<OrganisePlan | null>(null)
const exports = ref<ExportJob[]>([])
const planIDs = ref<number[]>([])
const plannedKey = ref('')
const inputKey = computed(() =>
  JSON.stringify({
    operation: operation.value,
    directory: directory.value,
    name: name.value,
    quality: quality.value,
    side: side.value,
    adjust: adjust.value,
    frame: props.frame,
    ids: props.ids,
    selection: props.selection,
  }),
)
const runID = ref(0)
const moveState = ref<OrganiseRunState>(OrganiseRunState.OrganisePlanned)
let poll: ReturnType<typeof setTimeout> | undefined
let generation = 0
let exportAbort: AbortController | undefined
const history = ref<ExportJob[]>([])
let historyRequest = 0
async function loadHistory() {
  const mine = ++historyRequest
  if (!open.value) {
    history.value = []
    return
  }
  // What is shown stays until the next is read: emptying the list would close
  // it under the reader each time indexing changes the library.
  try {
    const jobs = await engine.exportJobs()
    if (mine === historyRequest) history.value = jobs
  } catch (e) {
    if (mine !== historyRequest) return
    history.value = []
    error.value = errorText(e)
  }
}
useLiveReload(loadHistory, (change) => change.assets, 1)
const activeBatch = ref(0)
async function cancelExport() {
  try {
    await engine.cancelExport(activeBatch.value)
  } catch (e) {
    error.value = errorText(e)
  }
}
const options = computed((): Choice[] => {
  const rendered: Choice[] = [
    { value: ExportFormat.ExportJPEG, label: t('files.jpeg') },
    { value: ExportFormat.ExportPNG, label: t('files.png') },
  ]
  if (props.frame !== undefined) return rendered
  return [
    { value: ExportFormat.ExportOriginal, label: t('files.original') },
    ...rendered,
    { value: 'move', label: t('files.move') },
    { value: 'rename', label: t('files.rename'), disabled: props.ids.length !== 1 },
  ]
})
const moving = computed(() => operation.value === 'move' || operation.value === 'rename')
const completed = ref(false)
const preview = computed(() => [
  ...(moves.value?.moves ?? []).map((m) => ({
    id: m.seq,
    from: m.from,
    to: m.to,
    state: m.state,
    error: m.error,
    sidecar: m.sidecar,
  })),
  ...exports.value.map((j) => ({
    id: j.id,
    from: j.from,
    to: j.to,
    state: j.state,
    error: j.error,
    sidecar: undefined,
  })),
])
watch(inputKey, () => {
  plannedKey.value = ''
  if (!busy.value) {
    moves.value = null
    exports.value = []
    completed.value = false
    runID.value = 0
  }
})
watch(
  open,
  (value) => {
    if (!value) invalidate()
    if (value && props.frame !== undefined) operation.value = startOperation()
    void loadHistory()
  },
  { immediate: true, flush: 'sync' },
)

async function chooseDirectory() {
  const mine = generation
  try {
    const path = await engine.pickFolder()
    if (path && mine === generation && open.value && !busy.value) directory.value = path
  } catch (e) {
    if (mine === generation) error.value = errorText(e)
  }
}
async function prepare(retryIDs?: number[]) {
  if (busy.value || !open.value) return
  const chosen = operation.value
  busy.value = true
  completed.value = false
  runID.value = 0
  error.value = ''
  moves.value = null
  exports.value = []
  if (
    chosen !== 'rename' &&
    (!directory.value.trim() ||
      (!moving.value &&
        chosen !== ExportFormat.ExportOriginal &&
        (!Number.isInteger(Number(side.value)) ||
          Number(side.value) < RENDER_SIDE_MIN ||
          Number(side.value) > RENDER_SIDE ||
          (chosen === ExportFormat.ExportJPEG &&
            (!Number.isInteger(Number(quality.value)) || Number(quality.value) < 1 || Number(quality.value) > 100)))))
  ) {
    error.value = t('files.invalidExport')
    busy.value = false
    return
  }
  const mine = ++generation
  const key = inputKey.value
  const ids = [...(retryIDs ?? props.ids)]
  if (!ids.length || (chosen === 'rename' && props.ids.length !== 1)) {
    error.value = t('files.noSelection')
    busy.value = false
    return
  }
  try {
    if (props.selection) await engine.validateSelection(props.selection)
    if (mine !== generation || key !== inputKey.value) return
    if (chosen === 'move' || chosen === 'rename') {
      const result = await engine.planFileMoves(
        ids,
        chosen === 'move' ? directory.value : '',
        chosen === 'rename' ? name.value : '',
      )
      if (mine === generation && key === inputKey.value) moves.value = result
    } else {
      const result = await engine.planExport(ids, directory.value, {
        format: chosen,
        side: Number(side.value),
        quality: Number(quality.value),
        adjust: adjust.value,
        frame: props.frame ?? -1,
      })
      if (mine === generation && key === inputKey.value) exports.value = result
    }
    if (mine === generation && key === inputKey.value) {
      planIDs.value = ids
      plannedKey.value = key
    }
  } catch (e) {
    if (mine === generation) error.value = errorText(e)
  } finally {
    if (mine === generation) busy.value = false
  }
}

async function updateRun(id: number, mine = generation) {
  try {
    const run = (await engine.organiseRuns()).find((r) => r.id === id)
    if (!run) return
    if (runID.value !== id || mine !== generation) return
    const outcomes = await engine.fileMoveOutcomes(id)
    if (runID.value !== id || mine !== generation) return
    if (moves.value) moves.value.moves = outcomes
    moveState.value = run.state
    if (run.state === OrganiseRunState.OrganiseRunning || run.state === OrganiseRunState.OrganiseUndoing)
      poll = setTimeout(() => {
        void updateRun(id, mine)
      }, 250)
    else {
      busy.value = false
      completed.value = true
      emit('changed')
    }
  } catch (e) {
    if (mine !== generation) return
    error.value = errorText(e)
    busy.value = false
  }
}
async function commit() {
  const key = plannedKey.value
  if (
    busy.value ||
    !open.value ||
    !key ||
    key !== inputKey.value ||
    planIDs.value.some((id) => !props.ids.includes(id))
  )
    return
  busy.value = true
  error.value = ''
  const mine = ++generation
  try {
    if (mine !== generation || key !== inputKey.value) return
    if (props.selection) await engine.validateSelection(props.selection)
    if (mine !== generation || key !== inputKey.value) return
    if (moves.value) {
      runID.value = moves.value.runId
      await engine.startOrganise(runID.value)
      await updateRun(runID.value)
    } else {
      const batch = exports.value[0]?.batch
      if (batch) {
        exportAbort = new AbortController()
        activeBatch.value = batch
        pollExport(batch, mine)
        try {
          await engine.runExport(batch, exportAbort.signal)
        } finally {
          if (mine === generation) {
            clearTimeout(poll)
            exportAbort = undefined
            activeBatch.value = 0
            const jobs = await engine.exportJobs(batch)
            if (mine === generation) exports.value = jobs
          }
        }
      }
      if (mine !== generation) return
      busy.value = false
      completed.value = true
      emit('changed')
    }
  } catch (e) {
    if (mine !== generation) return
    error.value = errorText(e)
    busy.value = false
  } finally {
    if (mine === generation && !runID.value) busy.value = false
  }
}
async function undo() {
  if (busy.value) return
  const mine = generation
  const id = runID.value
  busy.value = true
  try {
    if (mine !== generation || runID.value !== id) return
    await engine.undoOrganise(id)
    await updateRun(id, mine)
  } catch (e) {
    if (mine !== generation) return
    busy.value = false
    error.value = errorText(e)
  }
}
const step = computed(() =>
  completed.value
    ? 'done'
    : activeBatch.value || (busy.value && runID.value)
      ? 'working'
      : preview.value.length
        ? 'preview'
        : 'choose',
)
const processed = computed(
  () =>
    preview.value.filter((row) =>
      ['done', 'failed', 'cancelled', 'moved', 'kept', 'skipped', 'undone'].includes(row.state),
    ).length,
)
const failures = computed(
  () =>
    preview.value.filter(
      (row) => row.state === (moving.value ? OrganiseMoveState.MoveFailed : ExportState.ExportFailed),
    ).length,
)
const commitText = computed(() =>
  t(
    operation.value === 'move' ? 'files.moveNow' : operation.value === 'rename' ? 'files.renameNow' : 'files.exportNow',
  ),
)
function back() {
  moves.value = null
  exports.value = []
  completed.value = false
  plannedKey.value = ''
  runID.value = 0
}
async function retry() {
  const ids = moves.value
    ? moves.value.moves.filter((row) => row.state === OrganiseMoveState.MoveFailed).map((row) => row.assetId)
    : exports.value.filter((row) => row.state === ExportState.ExportFailed).map((row) => row.assetId)
  await prepare([...new Set(ids)])
}

function invalidate() {
  generation++
  historyRequest++
  exportAbort?.abort()
  exportAbort = undefined
  clearTimeout(poll)
  activeBatch.value = 0
  busy.value = false
  plannedKey.value = ''
  runID.value = 0
  moves.value = null
  exports.value = []
  completed.value = false
}
onBeforeUnmount(invalidate)

function pollExport(batch: number, mine: number) {
  poll = setTimeout(() => {
    if (!busy.value || activeBatch.value !== batch || mine !== generation) return
    void engine
      .exportJobs(batch)
      .then((jobs) => {
        if (activeBatch.value !== batch || mine !== generation) return
        exports.value = jobs
        pollExport(batch, mine)
      })
      .catch((e: unknown) => {
        if (activeBatch.value === batch && mine === generation) error.value = errorText(e)
      })
  }, 250)
}
</script>
<template>
  <UModal
    v-model:open="open"
    :title="t('files.title')"
    :description="t('files.hint')"
    :dismissible="!busy"
    :close="!busy"
  >
    <template #body>
      <UAlert v-if="error" color="error" :title="error" />
      <p class="step" data-file-step>{{ t(`files.step.${step}`) }}</p>
      <div v-if="step === 'choose'" class="file-fields">
        <USelect
          v-if="presetItems.length > 1"
          v-model="preset"
          data-export-preset
          :items="presetItems"
          :disabled="busy"
          :aria-label="t('files.preset')"
        />
        <USelect v-model="operation" :items="options" :disabled="busy" :aria-label="t('files.operation')" />
        <p v-if="ids.length !== 1" class="text-sm text-muted">{{ t('files.renameReason') }}</p>
        <template v-if="operation === 'rename'"
          ><UInput v-model="name" :disabled="busy" :aria-label="t('files.name')" :placeholder="t('files.name')"
        /></template>
        <template v-else
          ><UInput
            v-model="directory"
            :disabled="busy"
            :aria-label="t('files.destination')"
            :placeholder="t('files.destination')"
          /><UButton :disabled="busy" variant="outline" @click="chooseDirectory">{{
            t('files.choose')
          }}</UButton></template
        >
        <template v-if="!moving && operation !== ExportFormat.ExportOriginal">
          <label
            >{{ t('files.size')
            }}<UInput
              v-model="side"
              type="number"
              :min="RENDER_SIDE_MIN"
              :max="RENDER_SIDE"
              :disabled="busy"
              :aria-label="t('files.size')"
          /></label>
          <label v-if="operation === ExportFormat.ExportJPEG"
            >{{ t('files.quality')
            }}<UInput
              v-model="quality"
              type="number"
              :min="1"
              :max="100"
              :disabled="busy"
              :aria-label="t('files.quality')"
          /></label>
          <UCheckbox v-model="adjust" :disabled="busy" :label="t('files.adjust')" />
          <p>{{ t('files.stripped') }}</p>
        </template>
        <p v-if="operation === ExportFormat.ExportOriginal">{{ t('files.metadata') }}</p>
        <p v-if="moving">{{ t('files.moveHint') }}</p>
      </div>
      <div v-if="step === 'working'" class="my-4">
        <p role="status">{{ t('files.progress', { n: processed, total: preview.length, failed: failures }) }}</p>
        <progress
          class="w-full"
          :value="processed"
          :max="Math.max(1, preview.length)"
          :aria-label="t('files.working')"
        />
      </div>
      <OutcomeList v-if="step !== 'choose'" v-slot="{ item: row }" :items="preview">
        <div :key="row.id" class="file-outcome">
          <p>{{ row.from }}</p>
          <p>→ {{ row.to }}</p>
          <p>{{ stateText(row.state) }}{{ row.error ? `: ${reasonText(row.error)}` : '' }}</p>
          <p v-if="row.sidecar">
            {{ t('files.sidecar') }}: {{ row.from }}.xmp → {{ row.to }}.xmp ({{ stateText(row.sidecar) }})
          </p>
        </div>
      </OutcomeList>
      <details v-if="history.length" class="file-history">
        <summary>{{ t('files.history') }}</summary>
        <OutcomeList v-slot="{ item: job }" :items="history"
          ><p :key="job.id">
            {{ job.to }}: {{ stateText(job.state) }}{{ job.error ? `: ${reasonText(job.error)}` : '' }}
          </p></OutcomeList
        >
      </details>
    </template>
    <template #footer>
      <div class="w-full flex flex-wrap items-center justify-end gap-2">
        <UButton v-if="step === 'preview'" :disabled="busy" variant="ghost" color="neutral" @click="back">{{
          t('files.back')
        }}</UButton>
        <UButton
          v-if="step === 'done' && runID && moveState === OrganiseRunState.OrganiseDone"
          :disabled="busy"
          variant="outline"
          color="neutral"
          @click="undo"
          >{{ t('files.undoMove') }}</UButton
        >
        <UButton v-if="!busy" variant="ghost" color="neutral" @click="open = false">{{
          t(step === 'done' ? 'common.close' : 'common.cancel')
        }}</UButton>
        <UButton v-if="busy && activeBatch" variant="outline" color="neutral" @click="cancelExport">{{
          t('files.cancel')
        }}</UButton>
        <UButton v-if="step === 'done' && failures" color="primary" variant="solid" :disabled="busy" @click="retry">{{
          t('files.retry')
        }}</UButton>
        <UButton
          v-if="step === 'choose'"
          color="primary"
          variant="solid"
          :disabled="busy || !ids.length"
          :loading="busy"
          @click="prepare()"
          >{{ t('files.preview') }}</UButton
        >
        <UButton
          v-if="step === 'preview' && plannedKey === inputKey && !runID"
          data-files-commit
          color="primary"
          variant="solid"
          :disabled="busy"
          :loading="busy"
          @click="commit"
          >{{ commitText }}</UButton
        >
      </div>
    </template>
  </UModal>
</template>
<style scoped>
.file-fields {
  display: grid;
  gap: 0.75rem;
}
.file-outcome {
  padding: 0.75rem 0;
  overflow-wrap: anywhere;
  font-variant-numeric: tabular-nums;
  border-top: 1px solid var(--ui-border);
}
.file-history p {
  overflow-wrap: anywhere;
  margin: 0.25rem 0;
  font-size: 0.8125rem;
}
.step {
  margin-bottom: 1rem;
  color: var(--ui-text-dimmed);
  font-size: 0.8125rem;
  font-variant-numeric: tabular-nums;
}
progress {
  accent-color: var(--ui-primary);
}
</style>
