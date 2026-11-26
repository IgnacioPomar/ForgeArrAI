<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, spacesApi } from '../api'
import StoryTable from '../components/StoryTable.vue'
import SpaceBreadcrumb from '../components/SpaceBreadcrumb.vue'
import type { StoryPage, StorySummary, SpaceDetail, SpaceView } from '../types'

// Every archived story of a notebook, most recently archived first. ?page=
// (from 1) and ?descendants=1 live in the URL so the view can be shared.
const PAGE_SIZE = 20

const props = defineProps<{ id: string }>()
const route = useRoute()
const router = useRouter()

const space = ref<SpaceDetail | null>(null)
const result = ref<StoryPage | null>(null)
const error = ref('')
const spaceNames = ref<Record<string, string>>({})

const page = computed(() => Math.max(1, Number.parseInt(String(route.query.page ?? '1'), 10) || 1))
const descendants = computed(() => route.query.descendants === '1')
const pages = computed(() => Math.max(1, Math.ceil((result.value?.total ?? 0) / PAGE_SIZE)))

function setQuery(p: number, desc: boolean) {
  router.replace({ query: { ...route.query, page: p > 1 ? String(p) : undefined, descendants: desc ? '1' : undefined } })
}
const includeDescendants = computed({
  get: () => descendants.value,
  set: (v: boolean) => setQuery(1, v),
})

async function loadSpace() {
  try {
    space.value = await spacesApi.get(props.id)
    const names: Record<string, string> = {}
    const walk = (list: SpaceView[]) => list.forEach((s) => { names[s.id] = s.name; walk(s.children ?? []) })
    walk(await spacesApi.list({ tree: true }))
    spaceNames.value = names
  } catch (e) {
    error.value = (e as Error).message
  }
}
async function load() {
  try {
    result.value = await api.archivedStories(props.id, descendants.value, PAGE_SIZE, (page.value - 1) * PAGE_SIZE)
    error.value = ''
    // The last page may be empty after an unarchive or a move.
    if (result.value.items.length === 0 && page.value > 1) setQuery(page.value - 1, descendants.value)
  } catch (e) {
    error.value = (e as Error).message
  }
}
watch(() => props.id, loadSpace, { immediate: true })
watch([() => props.id, page, descendants], load, { immediate: true })

async function unarchive(i: StorySummary) {
  try {
    await api.unarchiveStory(i.id)
    await load()
  } catch (e) {
    error.value = (e as Error).message
  }
}

const reload = () => { load() }
onMounted(() => window.addEventListener('forgearr:story-moved', reload))
onUnmounted(() => window.removeEventListener('forgearr:story-moved', reload))
</script>

<template>
  <SpaceBreadcrumb v-if="space" :path="[...space.ancestors, { id: space.id, type: space.type, name: space.name, slug: space.slug }]" />
  <div class="row spread" style="margin-bottom: 16px">
    <h1>Historias archivadas<template v-if="space"> · {{ space.name }}</template></h1>
    <label class="small muted"><input v-model="includeDescendants" type="checkbox" /> Incluir subcuadernos</label>
    <router-link :to="`/spaces/${id}`" class="small">← Volver al cuaderno</router-link>
  </div>
  <div v-if="error" class="alert bad">{{ error }}</div>
  <template v-if="result">
    <p v-if="result.total === 0" class="muted">No hay historias archivadas en este cuaderno{{ descendants ? ' ni en sus subcuadernos' : '' }}.</p>
    <template v-else>
      <StoryTable :stories="result.items" columns="full" :space-names="spaceNames" date-field="archived_at" show-archive-toggle @toggle-archived="unarchive" />
      <div class="row pager">
        <button :disabled="page <= 1" @click="setQuery(page - 1, descendants)">← Anterior</button>
        <span class="small muted">Página {{ page }} de {{ pages }}</span>
        <button :disabled="page >= pages" @click="setQuery(page + 1, descendants)">Siguiente →</button>
      </div>
    </template>
  </template>
  <p v-else-if="!error" class="muted">Cargando…</p>
</template>

<style scoped>
.pager { justify-content: center; gap: 12px; margin-top: 12px; }
</style>
