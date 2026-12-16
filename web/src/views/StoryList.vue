<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, spacesApi } from '../api'
import StoryTable from '../components/StoryTable.vue'
import RecentArchived from '../components/RecentArchived.vue'
import SpaceBreadcrumb from '../components/SpaceBreadcrumb.vue'
import { storyStatusFilter, storyStatusLabel } from '../format'
import { newStoryLink } from '../storyWrite'
import { useSpaces } from '../stores/spaces'
import type { StorySummary, SpaceView } from '../types'

const router = useRouter()
const route = useRoute()
// The stories that are not archived; the archived ones are in RecentArchived.
const stories = ref<StorySummary[] | null>(null)
const error = ref('')
const showCancelled = ref(false)
// ?status= keeps one status, so the link can be shared.
const status = ref(typeof route.query.status === 'string' ? route.query.status : '')
const spaces = useSpaces()
// The stories of the active notebook, optionally with those below it.
const includeDescendants = ref(true)
const recent = ref<InstanceType<typeof RecentArchived> | null>(null)
let timer: number | undefined

// Started stories (cancelled ones too when shown) and drafts.
const inProgress = computed(() => (stories.value ?? []).filter((i) => i.status !== 'DRAFT'))
const pending = computed(() => (stories.value ?? []).filter((i) => i.status === 'DRAFT'))
const noActive = computed(() => inProgress.value.length === 0 && pending.value.length === 0)
const statusEmpty = computed(() => !!status.value && noActive.value)
const globalEmpty = computed(() => !status.value && noActive.value && recent.value?.total === 0)

const spaceNames = ref<Record<string, string>>({})
async function loadSpaceNames() {
  const names: Record<string, string> = {}
  const walk = (list: SpaceView[]) => list.forEach((s) => { names[s.id] = s.name; walk(s.children ?? []) })
  walk(await spacesApi.list({ tree: true }))
  spaceNames.value = names
}

async function load() {
  try {
    await loadSpaceNames()
    stories.value = await api.stories(showCancelled.value, spaces.activeId, includeDescendants.value, false, status.value)
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
}
// The archived block is cheap to reload: it holds two stories.
function refresh() {
  recent.value?.reload()
  return load()
}
async function archive(i: StorySummary) {
  try {
    await api.archiveStory(i.id)
    await refresh()
  } catch (e) {
    error.value = (e as Error).message
  }
}
onMounted(() => {
  window.addEventListener('forgearr:story-moved', refresh)
  load()
  timer = window.setInterval(refresh, 5000)
})
onUnmounted(() => {
  window.clearInterval(timer)
  window.removeEventListener('forgearr:story-moved', refresh)
})
watch(status, () => {
  router.replace({ query: { ...route.query, status: status.value || undefined } })
})
watch(() => route.query, (q) => {
  status.value = typeof q.status === 'string' ? q.status : ''
})
watch([showCancelled, status, includeDescendants, () => spaces.activeId], load)
</script>

<template>
  <SpaceBreadcrumb v-if="spaces.activePath.length" :path="spaces.activePath" />
  <div class="row spread" style="margin-bottom: 16px">
    <h1>Historias</h1>
    <label class="small muted"><input v-model="includeDescendants" type="checkbox" /> Incluir subcuadernos</label>
    <label class="small muted"><input v-model="showCancelled" type="checkbox" /> Mostrar canceladas</label>
    <select v-model="status" class="small" title="Filtrar por estado">
      <option value="">Todos los estados</option>
      <option v-for="s in storyStatusFilter" :key="s" :value="s">{{ storyStatusLabel[s] ?? s }}</option>
    </select>
    <router-link :to="newStoryLink(spaces.activeId)" class="button primary">Nueva historia</router-link>
  </div>
  <div v-if="error" class="alert bad">{{ error }}</div>
  <p v-if="!stories" class="muted">Cargando…</p>
  <div v-else-if="globalEmpty" class="card empty">
    <p>Todavía no hay historias en este cuaderno. Escribe una en Markdown y lánzala al planificador en modo plan.</p>
    <router-link :to="newStoryLink(spaces.activeId)" class="button primary">Escribir la primera historia</router-link>
  </div>
  <p v-else-if="statusEmpty" class="muted">No hay historias con el estado «{{ storyStatusLabel[status] ?? status }}» sin archivar.</p>
  <section v-else class="block">
    <h3>En progreso ({{ inProgress.length }})</h3>
    <StoryTable v-if="inProgress.length" :stories="inProgress" columns="full" :space-names="spaceNames" date-field="updated_at" show-archive-toggle @toggle-archived="archive" />
    <p v-else class="small muted">No hay historias en marcha.</p>
  </section>

  <!-- Always mounted: its total decides the empty state above. -->
  <RecentArchived ref="recent" :space-id="spaces.activeId" :include-descendants="includeDescendants" columns="full" :space-names="spaceNames" @changed="load" />

  <section v-if="stories && !globalEmpty && !statusEmpty" class="block">
    <h3>Pendientes ({{ pending.length }})</h3>
    <StoryTable v-if="pending.length" :stories="pending" columns="full" :space-names="spaceNames" date-field="updated_at" show-archive-toggle @toggle-archived="archive" />
    <p v-else class="small muted">No hay borradores pendientes.</p>
  </section>
</template>

<style scoped>
.empty { text-align: center; padding: 40px 16px; }
.block { margin-bottom: 16px; }
.block h3 { margin: 0 0 8px; }
</style>
