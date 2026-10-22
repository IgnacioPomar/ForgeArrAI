<script setup lang="ts">
import { useRouter } from 'vue-router'
import StatusBadge from './StatusBadge.vue'
import { money, since } from '../format'
import type { StorySummary } from '../types'

// A table of stories. compact: story, status and date (notebook page); full:
// every column of the home page. Rows can be dragged onto a notebook.
const props = withDefaults(defineProps<{
  stories: StorySummary[]
  columns: 'compact' | 'full'
  spaceNames?: Record<string, string>
  dateField: 'updated_at' | 'archived_at'
  showArchiveToggle?: boolean
}>(), { spaceNames: () => ({}), showArchiveToggle: false })
defineEmits<{ 'toggle-archived': [story: StorySummary] }>()

const router = useRouter()

function onStoryDragStart(e: DragEvent, i: StorySummary) {
  e.dataTransfer?.setData('application/x-forgearr-story', i.id)
  e.dataTransfer?.setData('text/plain', i.title)
  if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move'
}
const activeRunLabel: Record<string, string> = { plan: 'planificador', review: 'revisor', implementation: 'implementador' }
const dateLabel = props.dateField === 'archived_at' ? 'Archivada' : 'Actualizada'
</script>

<template>
  <div class="card table-wrap" style="padding: 0">
    <table>
      <thead>
        <tr v-if="columns === 'full'">
          <th>Historia</th>
          <th>Cuaderno</th>
          <th>Estado</th>
          <th class="hide-sm">Ronda</th>
          <th class="hide-sm">Modelo</th>
          <th class="hide-sm">Coste</th>
          <th>{{ dateLabel }}</th>
          <th v-if="showArchiveToggle"></th>
        </tr>
        <tr v-else>
          <th>Historia</th>
          <th>Estado</th>
          <th>{{ dateLabel }}</th>
          <th v-if="showArchiveToggle"></th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="i in stories" :key="i.id" class="clickable" :class="{ archived: i.archived }" draggable="true" title="Arrastra a un cuaderno para moverla" @dragstart="onStoryDragStart($event, i)" @click="router.push(`/stories/${i.id}`)">
          <td>
            <router-link :to="`/stories/${i.id}`" draggable="false" @click.stop>{{ i.title }}</router-link>
            <div v-if="columns === 'full'" class="small muted mono">{{ i.id }}<template v-if="i.repo_path"> · {{ i.repo_path }}</template></div>
          </td>
          <td v-if="columns === 'full'" class="small nowrap">{{ spaceNames[i.space_id] ?? '—' }}</td>
          <td>
            <StatusBadge :status="i.status" />
            <span v-if="i.archived" class="badge" title="Archivada: no sale en la lista por defecto">Archivada</span>
            <div v-if="columns === 'full' && i.active_run" class="small muted">{{ activeRunLabel[i.active_run.kind] ?? i.active_run.kind }}: {{ i.active_run.status }}</div>
          </td>
          <template v-if="columns === 'full'">
            <td class="hide-sm nowrap">{{ i.round }} / {{ i.max_rounds }}</td>
            <td class="hide-sm small mono">{{ i.model }}</td>
            <td class="hide-sm">{{ money(i.total_cost_usd) }}</td>
          </template>
          <td class="small muted nowrap">{{ i[dateField] ? since(i[dateField]!) : '—' }}</td>
          <td v-if="showArchiveToggle"><button class="link small nowrap" @click.stop="$emit('toggle-archived', i)">{{ i.archived ? 'Desarchivar' : 'Archivar' }}</button></td>
        </tr>
      </tbody>
    </table>
  </div>
</template>

<style scoped>
tr.archived td { opacity: .6; }
</style>
