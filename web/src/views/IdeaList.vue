<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api, spacesApi } from '../api'
import SpaceBreadcrumb from '../components/SpaceBreadcrumb.vue'
import StatusBadge from '../components/StatusBadge.vue'
import { money, since } from '../format'
import { useSpaces } from '../stores/spaces'
import type { IdeaSummary, SpaceView } from '../types'

const router = useRouter()
const ideas = ref<IdeaSummary[] | null>(null)
const error = ref('')
const showCancelled = ref(false)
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
    ideas.value = await api.ideas(showCancelled.value, spaces.activeId, includeDescendants.value)
    error.value = ''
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
watch([showCancelled, includeDescendants, () => spaces.activeId], load)
</script>

<template>
  <SpaceBreadcrumb v-if="spaces.activePath.length" :path="spaces.activePath" />
  <div class="row spread" style="margin-bottom: 16px">
    <h1>Ideas</h1>
    <label class="small muted"><input v-model="includeDescendants" type="checkbox" /> Incluir subcuadernos</label>
    <label class="small muted"><input v-model="showCancelled" type="checkbox" /> Mostrar canceladas</label>
    <router-link to="/ideas/new" class="button primary">Nueva idea</router-link>
  </div>
  <div v-if="error" class="alert bad">{{ error }}</div>
  <div v-if="ideas && ideas.length === 0" class="card empty">
    <p>Todavía no hay ideas en este cuaderno. Escribe una en Markdown y lánzala al planificador en modo plan.</p>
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
        </tr>
      </thead>
      <tbody>
        <tr v-for="i in ideas" :key="i.id" class="clickable" draggable="true" title="Arrastra a un cuaderno para moverla" @dragstart="onIdeaDragStart($event, i)" @click="router.push(`/ideas/${i.id}`)">
          <td>
            <router-link :to="`/ideas/${i.id}`" draggable="false" @click.stop>{{ i.title }}</router-link>
            <div class="small muted mono">{{ i.id }}<template v-if="i.repo_path"> · {{ i.repo_path }}</template></div>
          </td>
          <td class="small nowrap">{{ spaceNames[i.space_id] ?? '—' }}</td>
          <td>
            <StatusBadge :status="i.status" />
            <div v-if="i.active_run" class="small muted">{{ i.active_run.kind === 'plan' ? 'planificador' : 'revisor' }}: {{ i.active_run.status }}</div>
          </td>
          <td class="hide-sm nowrap">{{ i.round }} / {{ i.max_rounds }}</td>
          <td class="hide-sm small mono">{{ i.model }}</td>
          <td class="hide-sm">{{ money(i.total_cost_usd) }}</td>
          <td class="small muted nowrap">{{ since(i.updated_at) }}</td>
        </tr>
      </tbody>
    </table>
  </div>
  <p v-else class="muted">Cargando…</p>
</template>

<style scoped>
.empty { text-align: center; padding: 40px 16px; }
</style>
