<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { api } from '../api'
import StatusBadge from '../components/StatusBadge.vue'
import Transcript from '../components/Transcript.vue'
import { dateTime, duration, integrationText, money, shortSha } from '../format'
import type { RunListItem, TaskView } from '../types'

const props = defineProps<{ id: string }>()
const task = ref<TaskView | null>(null)
// The implementation run of the task (the newest), if it has one.
const run = ref<RunListItem | null>(null)
const loaded = ref(false)
const error = ref('')
const lastActivity = ref('')
const now = ref(Date.now())
let timer: number | undefined
let clock: number | undefined

const taskRunning = computed(() => !!task.value && ['IMPLEMENTING', 'TESTING', 'CORRECTING', 'INTEGRATING'].includes(task.value.status))
const runActive = computed(() => run.value?.status === 'queued' || run.value?.status === 'running')
const active = computed(() => !loaded.value || taskRunning.value || runActive.value)
const executions = computed(() => task.value?.executions ?? [])

async function load() {
  try {
    task.value = await api.task(props.id)
    // Tasks without an idea have no run: the list is simply empty.
    const runs = await api.runs('implementation', '', props.id)
    run.value = runs[0] ?? null
    loaded.value = true
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
  window.clearTimeout(timer)
  if (active.value) timer = window.setTimeout(load, 3000)
}
onMounted(() => {
  load()
  clock = window.setInterval(() => (now.value = Date.now()), 1000)
})
onUnmounted(() => {
  window.clearTimeout(timer)
  window.clearInterval(clock)
})

// While the run is active its duration grows from the start.
const runDuration = computed(() => {
  const r = run.value
  if (!r) return '—'
  if (r.duration_ms != null) return duration(r.duration_ms)
  if (!r.started_at) return '—'
  const end = r.ended_at ? new Date(r.ended_at).getTime() : now.value
  return duration(end - new Date(r.started_at).getTime())
})

function ago(iso: string): string {
  const s = Math.max(0, Math.round((now.value - new Date(iso).getTime()) / 1000))
  if (s < 60) return `hace ${s}s`
  if (s < 3600) return `hace ${Math.floor(s / 60)} min ${s % 60}s`
  return dateTime(iso)
}

const activity = computed(() => {
  const ts = lastActivity.value || run.value?.started_at
  return ts ? ago(ts) : '—'
})

async function transcriptDone() {
  window.clearTimeout(timer)
  await load()
}
</script>

<template>
  <div v-if="error && !task" class="alert bad">{{ error }}</div>
  <p v-else-if="!task" class="muted">Cargando…</p>
  <template v-else>
    <p class="row small">
      <router-link v-if="task.idea_id" :to="`/ideas/${task.idea_id}`">← Idea {{ task.idea_id }}</router-link>
      <router-link v-if="run" :to="`/runs/${run.id}`">Ejecución {{ run.id }}</router-link>
    </p>
    <div class="row spread">
      <h1>Tarea <span class="mono">{{ task.id }}</span></h1>
      <StatusBadge :status="task.status" />
    </div>
    <div v-if="error" class="alert bad" style="margin: 8px 0">{{ error }}</div>
    <div v-if="task.blocked_reason" class="alert bad" style="margin: 8px 0">{{ task.blocked_reason }}</div>

    <div class="card">
      <dl class="kv">
        <dt>Idea</dt>
        <dd>
          <router-link v-if="task.idea_id" :to="`/ideas/${task.idea_id}`">{{ run?.idea_title || task.idea_id }}</router-link>
          <span v-else class="muted">Sin idea</span>
        </dd>
        <dt>Rama</dt><dd class="mono">{{ task.branch }} · base {{ task.base_ref }}</dd>
        <dt>Commits</dt><dd class="mono">último {{ shortSha(task.last_commit) }}<template v-if="task.green_commit"> · en verde {{ shortSha(task.green_commit) }}</template></dd>
        <template v-if="task.integration"><dt>Integración</dt><dd class="mono">{{ integrationText(task.integration, task.base_ref) }}</dd></template>
        <dt>Ronda</dt><dd>{{ task.round }} de {{ task.max_corrections }} correcciones</dd>
        <dt>Modelo</dt><dd class="mono">{{ task.model || 'predeterminado' }}</dd>
        <dt>Creada · actualizada</dt><dd>{{ dateTime(task.created_at) }} · {{ dateTime(task.updated_at) }}</dd>
      </dl>
    </div>

    <h2>Pasos</h2>
    <p v-if="!executions.length" class="muted">Ningún paso todavía.</p>
    <div v-else class="table-wrap">
      <table>
      <thead>
        <tr><th>Paso</th><th>Ronda</th><th>Estado</th><th>Resultado</th><th>Intento</th><th>Commit</th><th>Inicio · fin</th></tr>
      </thead>
      <tbody>
        <tr v-for="ex in executions" :key="ex.work_item_id">
          <td>{{ ex.step_id }}</td>
          <td>r{{ ex.round }}</td>
          <td>{{ ex.status }}</td>
          <td>{{ ex.outcome || ex.error_kind || '—' }}</td>
          <td>{{ ex.attempt }}</td>
          <td class="mono">{{ shortSha(ex.target_commit) }}</td>
          <td class="small">{{ dateTime(ex.created_at) }} · {{ dateTime(ex.ended_at) }}</td>
        </tr>
      </tbody>
      </table>
    </div>

    <h2>Ejecución</h2>
    <div v-if="!run" class="alert warn">Sin ejecución registrada.</div>
    <template v-else>
      <div class="card">
        <dl class="kv">
          <dt>Estado</dt><dd><StatusBadge :status="run.status" kind="run" /></dd>
          <dt>Duración</dt><dd>{{ runDuration }}</dd>
          <dt>Última actividad</dt><dd>{{ activity }}</dd>
          <dt>Coste · turnos</dt><dd>{{ money(run.cost_usd) }} · {{ run.num_turns ?? '—' }}</dd>
          <dt>Runner</dt><dd>{{ run.runner_id || '—' }} · intento {{ run.attempt }}</dd>
        </dl>
      </div>
      <Transcript :key="run.id" :run-id="run.id" @activity="lastActivity = $event" @done="transcriptDone" />
    </template>
  </template>
</template>
