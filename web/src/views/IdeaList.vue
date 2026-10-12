<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, spacesApi } from '../api'
import SpaceBreadcrumb from '../components/SpaceBreadcrumb.vue'
import StatusBadge from '../components/StatusBadge.vue'
import { ideaStatusFilter, ideaStatusLabel, money, since } from '../format'
import { useSpaces } from '../stores/spaces'
import type { IdeaSummary, SpaceView } from '../types'

const router = useRouter()
const route = useRoute()
const ideas = ref<IdeaSummary[] | null>(null)
const error = ref('')
const showCancelled = ref(false)
// Delivered ideas are archived; ?archived=1 shows them too, so the link can
// be shared. ?status= keeps one status.
const showArchived = ref(route.query.archived === '1')
const status = ref(typeof route.query.status === 'string' ? route.query.status : '')
const spaces = useSpaces()
// The ideas of the active notebook, optionally with those below it.
const includeDescendants = ref(true)
let timer: number | undefined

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
    ideas.value = await api.ideas(showCancelled.value, spaces.activeId, includeDescendants.value, showArchived.value, status.value)
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
}
async function toggleArchived(i: IdeaSummary) {
  try {
    await (i.archived ? api.unarchiveIdea(i.id) : api.archiveIdea(i.id))
    await load()
  } catch (e) {
    error.value = (e as Error).message
  }
}
function onIdeaDragStart(e: DragEvent, i: IdeaSummary) {
  e.dataTransfer?.setData('application/x-forgearr-idea', i.id)
  e.dataTransfer?.setData('text/plain', i.title)
  if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move'
}
onMounted(() => {
  window.addEventListener('forgearr:idea-moved', load)
  load()
  timer = window.setInterval(load, 5000)
})
onUnmounted(() => {
  window.clearInterval(timer)
  window.removeEventListener('forgearr:idea-moved', load)
})
watch([showArchived, status], () => {
  router.replace({ query: { ...route.query, archived: showArchived.value ? '1' : undefined, status: status.value || undefined } })
})
watch(() => route.query, (q) => {
  showArchived.value = q.archived === '1'
  status.value = typeof q.status === 'string' ? q.status : ''
})
watch([showCancelled, showArchived, status, includeDescendants, () => spaces.activeId], load)
const activeRunLabel: Record<string, string> = { plan: 'planificador', review: 'revisor', implementation: 'implementador' }
</script>

<template>
  <SpaceBreadcrumb v-if="spaces.activePath.length" :path="spaces.activePath" />
  <div class="row spread" style="margin-bottom: 16px">
    <h1>Ideas</h1>
    <label class="small muted"><input v-model="includeDescendants" type="checkbox" /> Incluir subcuadernos</label>
    <label class="small muted"><input v-model="showCancelled" type="checkbox" /> Mostrar canceladas</label>
    <label class="small muted"><input v-model="showArchived" type="checkbox" /> Mostrar archivadas</label>
    <select v-model="status" class="small" title="Filtrar por estado">
      <option value="">Todos los estados</option>
      <option v-for="s in ideaStatusFilter" :key="s" :value="s">{{ ideaStatusLabel[s] ?? s }}</option>
    </select>
    <router-link to="/ideas/new" class="button primary">Nueva idea</router-link>
  </div>
  <div v-if="error" class="alert bad">{{ error }}</div>
  <div v-if="ideas && ideas.length === 0" class="card empty">
    <p v-if="status">No hay ideas con el estado «{{ ideaStatusLabel[status] ?? status }}»<template v-if="!showArchived"> sin archivar</template>.</p>
    <p v-else>Todavía no hay ideas en este cuaderno. Escribe una en Markdown y lánzala al planificador en modo plan.</p>
    <p v-if="!showArchived" class="small muted">Las ideas entregadas se archivan: marca «Mostrar archivadas» para verlas.</p>
    <router-link to="/ideas/new" class="button primary">Escribir la primera idea</router-link>
  </div>
  <div v-else-if="ideas" class="card table-wrap" style="padding: 0">
    <table>
      <thead>
        <tr>
          <th>Idea</th>
          <th>Cuaderno</th>
          <th>Estado</th>
          <th class="hide-sm">Ronda</th>
          <th class="hide-sm">Modelo</th>
          <th class="hide-sm">Coste</th>
          <th>Actualizada</th>
          <th></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="i in ideas" :key="i.id" class="clickable" :class="{ archived: i.archived }" draggable="true" title="Arrastra a un cuaderno para moverla" @dragstart="onIdeaDragStart($event, i)" @click="router.push(`/ideas/${i.id}`)">
          <td>
            <router-link :to="`/ideas/${i.id}`" draggable="false" @click.stop>{{ i.title }}</router-link>
            <div class="small muted mono">{{ i.id }}<template v-if="i.repo_path"> · {{ i.repo_path }}</template></div>
          </td>
          <td class="small nowrap">{{ spaceNames[i.space_id] ?? '—' }}</td>
          <td>
            <StatusBadge :status="i.status" />
            <span v-if="i.archived" class="badge" title="Archivada: no sale en la lista por defecto">Archivada</span>
            <div v-if="i.active_run" class="small muted">{{ activeRunLabel[i.active_run.kind] ?? i.active_run.kind }}: {{ i.active_run.status }}</div>
          </td>
          <td class="hide-sm nowrap">{{ i.round }} / {{ i.max_rounds }}</td>
          <td class="hide-sm small mono">{{ i.model }}</td>
          <td class="hide-sm">{{ money(i.total_cost_usd) }}</td>
          <td class="small muted nowrap">{{ since(i.updated_at) }}</td>
          <td><button class="link small nowrap" @click.stop="toggleArchived(i)">{{ i.archived ? 'Desarchivar' : 'Archivar' }}</button></td>
        </tr>
      </tbody>
    </table>
  </div>
  <p v-else class="muted">Cargando…</p>
</template>

<style scoped>
.empty { text-align: center; padding: 40px 16px; }
tr.archived td { opacity: .6; }
</style>
