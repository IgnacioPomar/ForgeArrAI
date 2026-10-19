<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api'
import StatusBadge from '../components/StatusBadge.vue'
import { dateTime, duration, money, runKindLabel, runTitle } from '../format'
import type { RunListItem } from '../types'

// Every run (planning, review and implementation), newest first. ?type= and
// ?idea_id= filter it, so the link can be shared.
const route = useRoute()
const router = useRouter()
const runs = ref<RunListItem[] | null>(null)
const error = ref('')
const type = ref(typeof route.query.type === 'string' ? route.query.type : '')
const ideaId = ref(typeof route.query.idea_id === 'string' ? route.query.idea_id : '')
let timer: number | undefined

async function load() {
  try {
    runs.value = await api.runs(type.value, ideaId.value)
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
}
onMounted(() => {
  load()
  timer = window.setInterval(load, 5000)
})
onUnmounted(() => window.clearInterval(timer))
watch([type, ideaId], () => {
  router.replace({ query: { type: type.value || undefined, idea_id: ideaId.value || undefined } })
  load()
})
</script>

<template>
  <div class="row spread" style="margin-bottom: 16px">
    <h1>Ejecuciones</h1>
    <select v-model="type" title="Tipo de ejecución">
      <option value="">Todos los tipos</option>
      <option v-for="(label, k) in runKindLabel" :key="k" :value="k">{{ label }}</option>
    </select>
    <span v-if="ideaId" class="row small">
      Historia <router-link :to="`/ideas/${ideaId}`" class="mono">{{ ideaId }}</router-link>
      <button class="link small" @click="ideaId = ''">quitar filtro</button>
    </span>
  </div>
  <div v-if="error" class="alert bad">{{ error }}</div>
  <p v-if="runs && runs.length === 0" class="muted">No hay ejecuciones con estos filtros.</p>
  <div v-else-if="runs" class="card table-wrap" style="padding: 0">
    <table>
      <thead>
        <tr>
          <th>Ejecución de agente</th><th>Historia</th><th>Tipo</th><th>Estado</th>
          <th class="hide-sm">Coste</th><th class="hide-sm">Duración</th><th>Inicio</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="r in runs" :key="r.id" class="clickable" @click="router.push(`/runs/${r.id}`)">
          <td>
            <router-link :to="`/runs/${r.id}`" @click.stop>{{ runTitle(r) }}</router-link>
            <div class="small muted mono">{{ r.id }}</div>
          </td>
          <td>
            <router-link :to="`/ideas/${r.idea_id}`" @click.stop>{{ r.idea_title }}</router-link>
            <div><button class="link small" @click.stop="ideaId = r.idea_id">solo esta historia</button></div>
          </td>
          <td class="small">{{ runKindLabel[r.kind] ?? r.kind }}</td>
          <td>
            <StatusBadge :status="r.status" kind="run" />
            <div v-if="r.error_kind" class="small" style="color: var(--bad)">{{ r.error_kind }}</div>
          </td>
          <td class="hide-sm">{{ money(r.cost_usd) }}</td>
          <td class="hide-sm">{{ duration(r.duration_ms) }}</td>
          <td class="small muted nowrap">{{ dateTime(r.started_at ?? r.created_at) }}</td>
        </tr>
      </tbody>
    </table>
  </div>
  <p v-else class="muted">Cargando…</p>
</template>
