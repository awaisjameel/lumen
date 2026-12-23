<script setup lang="ts">
import CommandButton from '../shared/CommandButton.vue'
import { destination } from '../shared/navigation/contract'
import UButton from '../shared/navigation/NavButton.vue'
import UDropdownMenu from '../shared/navigation/NavDropdownMenu.vue'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import RouterLink from '../shared/navigation/NavLink.vue'
import { useNavigation } from '../shared/navigation/router'
import { BlockKind, engine, ErrorCode, errorCode, Filter } from '../bridge'
import type { NamedPlace, Person, PersonFacts } from '../bridge'
import { icons } from '../design/icons'
import { block, onBlocksChanged } from '../shared/block'
import Chip from '../shared/Chip.vue'
import CollectionHero from '../shared/CollectionHero.vue'
import { menuItems, useCommands } from '../shared/commands'
import { errorText, logError } from '../shared/errors'
import Icon from '../shared/Icon.vue'
import IconButton from '../shared/IconButton.vue'
import { formatNumber, t } from '../shared/i18n'
import { useLiveReload } from '../shared/liveReload'
import { notify } from '../shared/notify'
import { useRename } from '../shared/rename'
import FaceThumb from './FaceThumb.vue'
import { showNameSaved } from './naming'
import PersonNameEditor from './PersonNameEditor.vue'
import RelationshipEditor from './RelationshipEditor.vue'
import { personName, relationText, setMe } from './relationships'
import { usePeople } from './store'

const props = defineProps<{ id: number; reviewing?: boolean; faceCount?: number }>()
const emit = defineEmits<{ loaded: [person: Person] }>()
const router = useNavigation()
const people = usePeople()
const person = ref<Person | null>(null)
const dates = ref('')
const facts = ref<PersonFacts | null>(null)
const places = ref<NamedPlace[]>([])
const rename = useRename<true>()
const { editing } = rename
const relate = useRename<true>()
const relating = relate.editing
const error = ref('')
const loading = ref(false)
let request = 0
let alive = true
onBeforeUnmount(() => {
  alive = false
  request++
})
/** Forgets what was shown, so nothing of someone lingers once they are gone or blocked. */
function clear() {
  person.value = null
  dates.value = ''
  facts.value = null
  places.value = []
}
async function load() {
  const asked = ++request
  const id = props.id
  loading.value = true
  try {
    const got = await engine.person(id)
    if (asked !== request) return
    person.value = got
    emit('loaded', got)
    error.value = ''
    // Dates and places come from the same visible timeline as the person's photos.
    const view = { filter: Filter.FilterAll, person: id }
    const [days, gotFacts, top] = await Promise.all([
      engine.timeline(view),
      engine.personFacts(id),
      engine.topPlaces(view),
    ])
    if (asked !== request) return
    facts.value = gotFacts
    places.value = top
    const years = days
      .map((d) => d.day.slice(0, 4))
      .filter((year) => /^\d{4}$/.test(year))
      .sort()
    const first = years[0],
      last = years.at(-1)
    dates.value = first && last ? (first === last ? first : `${first}–${last}`) : ''
  } catch (e) {
    if (asked !== request) return
    if (errorCode(e) === ErrorCode.NotFound) person.value = null
    error.value = errorText(e)
  } finally {
    if (asked === request) loading.value = false
  }
}
watch(
  () => props.id,
  () => {
    clear()
    error.value = ''
    void rename.close(false)
    void relate.close(false)
    void load()
  },
  { immediate: true },
)
useLiveReload(load, (c) => c.people || c.assets || c.thumbs)
onBeforeUnmount(
  onBlocksChanged(async () => {
    clear()
    await load()
  }),
)
const name = computed(() => person.value?.name || t('person.unnamed'))
const relation = computed(() => (person.value ? relationText(person.value) : ''))
const faces = computed(() => props.faceCount ?? facts.value?.faces)
const companions = computed(() => facts.value?.companions ?? [])
const meta = computed(
  () => `${t('person.photos', { n: person.value?.count ?? 0 })}${dates.value ? ` · ${dates.value}` : ''}`,
)
const review = () => router.push(destination({ name: 'personFaces', params: { id: props.id } }))
function edit() {
  if (person.value) void rename.open(true, person.value.name)
}
async function saved(shown: number, name: string) {
  const previous = person.value
  await rename.close()
  if (!previous) return
  if (shown === previous.id)
    showNameSaved(previous.id, previous.name, name, async () => {
      await Promise.all([load(), people.load()])
    })
  else notify({ id: 'people.merged', kind: 'success', title: t('person.merged', { name }) })
  void people.load().catch(logError)
  if (!alive || props.id !== previous.id) return
  if (shown !== props.id) await router.replace(destination({ name: 'person', params: { id: shown } }))
  else await load()
}
function editRelation() {
  if (person.value && !person.value.me) void relate.open(true, '')
}
async function relationSaved(saved: Person) {
  await relate.close()
  if (!alive || saved.id !== props.id || !person.value) return
  // The engine returns them as kept: a typed "Mum" comes back as Mum.
  person.value = { ...person.value, relation: saved.relation, relationLabel: saved.relationLabel }
  const now = relationText(saved)
  notify({
    id: `person.${saved.id}.relation`,
    kind: 'success',
    title: now ? t('person.relationSaved', { name: personName(saved), relation: now }) : t('person.relationRemoved'),
  })
  void people.load().catch(logError)
}
/** Marks them as the user, or says they are not after all. */
async function toggleMe() {
  const shown = person.value
  if (!shown) return
  if (shown.me) await engine.removeMe(shown.id)
  else if (!(await setMe(shown))) return
  notify({
    id: 'person.me',
    kind: 'success',
    title: t(shown.me ? 'person.notMe' : 'person.isMe', { name: personName(shown) }),
  })
  void people.load().catch(logError)
  if (alive && props.id === shown.id) await load()
}
async function blockPerson(hide = false) {
  if (!person.value) return
  const id = props.id
  if (await block(BlockKind.BlockPerson, id, name.value, true, '', !hide)) {
    // Remove cached identity before navigating, including its portrait.
    if (!alive || id !== props.id) return
    clear()
    await router.push(destination({ name: 'people' }))
  }
}
const actions = computed(() => {
  const rename = menuItems([{ id: 'person.rename' }])
  return [
    ...rename,
    ...menuItems([{ id: 'person.me' }, { id: 'person.relation' }]),
    {
      label: t('person.changePicture'),
      icon: icons.face,
      to: destination({ name: 'personFaces', params: { id: props.id }, query: { picture: '1' } }),
    },
    { label: t('person.review'), icon: icons.face, to: destination({ name: 'personFaces', params: { id: props.id } }) },
    ...rename.map((item) => ({ ...item, label: t('person.mergeWith'), icon: icons.merge })),
    { label: t('people.hide'), icon: icons['eye-off'], onSelect: () => blockPerson(true) },
    ...menuItems([{ id: 'person.block' }]).map((item) => ({ ...item, color: 'error' as const })),
  ]
})
useCommands([
  {
    id: 'person.rename',
    available: () => person.value !== null,
    enabled: () => !editing.value,
    run: edit,
  },
  {
    id: 'person.review',
    available: () => person.value !== null,
    run: review,
  },
  {
    id: 'person.me',
    title: () => t(person.value?.me ? 'person.removeMe' : 'person.setMe'),
    available: () => person.value !== null,
    enabled: () => !editing.value && !relating.value,
    run: toggleMe,
  },
  {
    id: 'person.relation',
    title: () => t(relation.value ? 'person.changeRelation' : 'person.addRelation'),
    available: () => person.value !== null,
    enabled: () => !relating.value && !person.value?.me,
    reason: () => (person.value?.me ? t('person.relationOfMe') : undefined),
    run: editRelation,
  },
  {
    id: 'person.block',
    available: () => person.value !== null,
    run: () => blockPerson(),
  },
])
</script>

<template>
  <div class="person-header">
    <CollectionHero v-if="person" :name="name" :meta="meta" round>
      <template #cover><FaceThumb :face="person.cover" :size="128" fill round /></template>
      <template #name>
        <PersonNameEditor v-if="editing" :key="person.id" :person="person" @cancel="rename.close()" @saved="saved" />
        <h2 v-else class="heading">
          <CommandButton
            :ref="rename.triggerRef(true)"
            class="name"
            data-action="rename"
            color="neutral"
            variant="ghost"
            :title="t('person.rename')"
            command="person.rename"
            ><bdi class="name-text" :title="name">{{ name }}</bdi
            ><Icon name="pencil" :size="16"
          /></CommandButton>
        </h2>
        <RelationshipEditor
          v-if="relating"
          :key="`relation-${person.id}`"
          :person="person"
          @cancel="relate.close()"
          @saved="relationSaved"
        />
      </template>
      <template #meta>
        <span v-if="person.me" class="role me" data-person-role="me"
          ><Icon name="user-check" :size="14" />{{ t('person.me') }}</span
        >
        <CommandButton
          v-else-if="!relating"
          :ref="relate.triggerRef(true)"
          class="role"
          color="neutral"
          :variant="relation ? 'soft' : 'ghost'"
          command="person.relation"
          :aria-label="relation ? t('person.relationOf', { relation }) : t('person.addRelation')"
          data-person-role="relation"
          ><Icon name="people" :size="14" /><bdi>{{ relation || t('person.addRelation') }}</bdi
          ><Icon name="pencil" :size="12"
        /></CommandButton>
        <span>{{ meta }}</span>
      </template>
      <template #facts>
        <div v-if="companions.length || places.length" class="facts" data-person-facts>
          <template v-if="companions.length">
            <span class="caption">{{ t('person.oftenWith') }}</span>
            <Chip
              v-for="p in companions"
              :key="p.id"
              class="companion"
              :to="destination({ name: 'person', params: { id: p.id } })"
              data-person-companion
            >
              <FaceThumb v-if="p.cover.id" :face="p.cover" :size="20" round />
              <Icon v-else name="people" :size="14" />
              <bdi>{{ p.name }}</bdi>
            </Chip>
          </template>
          <template v-if="places.length">
            <span class="caption"><Icon name="places" :size="14" />{{ t('person.topPlaces') }}</span>
            <template v-for="(p, i) in places" :key="p.id">
              <span v-if="i" class="caption" aria-hidden="true">·</span>
              <RouterLink class="place" :to="destination({ name: 'place', params: { id: p.id } })" data-person-place
                ><bdi>{{ p.name }}</bdi></RouterLink
              >
            </template>
          </template>
        </div>
      </template>
      <template #actions>
        <UButton
          v-if="!reviewing"
          color="primary"
          variant="solid"
          :to="destination({ name: 'personFaces', params: { id } })"
          :icon="icons.face"
          >{{ t('person.review') }}</UButton
        >
        <UDropdownMenu :items="actions"
          ><IconButton
            :icon="icons.more"
            :label="t('person.actions')"
            color="neutral"
            variant="ghost"
            :disabled="editing !== null || relating !== null"
        /></UDropdownMenu>
      </template>
    </CollectionHero>
    <nav v-if="person" class="person-tabs" :aria-label="t('person.view')">
      <RouterLink
        :to="destination({ name: 'person', params: { id } })"
        class="tab"
        :class="{ active: !reviewing }"
        :aria-current="!reviewing ? 'page' : undefined"
        >{{ t('person.photosTab') }}<span>{{ formatNumber(person.count) }}</span></RouterLink
      >
      <RouterLink
        :to="destination({ name: 'personFaces', params: { id } })"
        class="tab"
        :class="{ active: reviewing }"
        :aria-current="reviewing ? 'page' : undefined"
        >{{ t('person.facesTab') }}<span v-if="faces !== undefined">{{ formatNumber(faces) }}</span></RouterLink
      >
    </nav>
    <div v-else-if="!error" class="hero-skeleton" role="status" :aria-label="t('person.loading')">
      <span class="lumen-skeleton portrait" /><span class="lumen-skeleton name-line" /><span class="sr-only">{{
        t('person.loading')
      }}</span>
    </div>
    <div v-if="error" class="load-error" role="alert">
      <span>{{ error }}</span><UButton :disabled="loading" color="neutral" variant="outline" @click="load">{{
        t('common.retry')
      }}</UButton>
    </div>
  </div>
</template>

<style scoped>
.person-tabs {
  display: flex;
  gap: 1rem;
  margin: 1rem var(--lumen-page-x) 0;
  border-bottom: 1px solid var(--ui-border);
}
.tab {
  display: inline-flex;
  align-items: center;
  gap: 0.5rem;
  min-height: 2.5rem;
  padding: 0.5rem 0.75rem;
  color: var(--ui-text-toned);
  font-size: 0.8125rem;
  border-bottom: 2px solid transparent;
}
.tab.active {
  border-bottom-color: var(--ui-primary);
  color: var(--ui-text-highlighted);
}
.tab span {
  color: var(--ui-text-dimmed);
  font-size: 0.75rem;
  font-variant-numeric: tabular-nums;
}
.facts {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 0.5rem 0.75rem;
}
.caption {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  color: var(--ui-text-dimmed);
  font-size: 0.75rem;
}
.companion {
  min-height: 1.75rem;
  padding-left: 0.25rem;
}
.place {
  color: var(--ui-text-highlighted);
  font-size: 0.8125rem;
}
.place:hover {
  text-decoration: underline;
}
.heading {
  margin: 0;
  min-width: 0;
}
.role {
  display: inline-flex;
  align-items: center;
  gap: 0.375rem;
  min-height: 1.75rem;
  margin-right: 0.5rem;
  padding: 0.125rem 0.5rem;
  font-size: 0.8125rem;
  vertical-align: middle;
}
.role.me {
  border-radius: var(--lumen-r-sm);
  background: var(--lumen-light-soft);
  color: var(--ui-text-highlighted);
  font-weight: 600;
}
@media (forced-colors: active) {
  .role.me {
    border: 1px solid CanvasText;
  }
}
.name {
  max-width: 100%;
  min-width: 0;
  padding: 0;
  color: var(--ui-text-highlighted);
  font: 600 2.25rem/1.35 var(--font-display);
  letter-spacing: -0.02em;
  text-align: left;
}
.name-text {
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}
.name :deep(svg) {
  flex: none;
  color: var(--ui-text-dimmed);
}
.hero-skeleton {
  display: flex;
  align-items: center;
  gap: 1.5rem;
  padding: 1rem var(--lumen-page-x);
}
.hero-skeleton .portrait {
  width: 8rem;
  height: 8rem;
  border-radius: 50%;
}
.name-line {
  width: min(16rem, 50%);
  height: 2rem;
}
.load-error {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 0.75rem;
  padding: 0.5rem var(--lumen-page-x);
  font-size: 0.8125rem;
  color: var(--ui-error);
}
@container (max-width: 47.5rem) {
  .name {
    font-size: 1.875rem;
  }
  .facts {
    display: none;
  }
  .person-header :deep(.round .cover) {
    display: block;
    width: 4rem;
    height: 4rem;
  }
}
@media (max-height: 600px) {
  .person-header :deep(.round .cover) {
    display: block;
    width: 4rem;
    height: 4rem;
  }
}
</style>
