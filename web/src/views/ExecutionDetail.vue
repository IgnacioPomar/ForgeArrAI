<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { api } from '../api'
import StatusBadge from '../components/StatusBadge.vue'
import ExecutionChecks from '../components/ExecutionChecks.vue'
import ExecutionPausePanel from '../components/ExecutionPausePanel.vue'
import ExecutionSteps from '../components/ExecutionSteps.vue'
import UrgentSwitch from '../components/UrgentSwitch.vue'
import ExecutionCallList from '../components/ExecutionCallList.vue'
import Transcript from '../components/Transcript.vue'
import { pauseHosted } from '../callList'
import { dateTime, duration, integrationStatusLabel, integrationText, lifecycleLabel, money, shortSha } from '../format'
import { executionPlanView } from '../executionsView'
import { UNTRACKED_TEXT, sortedCalls } from '../trace'
import type { RunListItem, ExecutionTraceView, ExecutionView } from '../types'

const props = defineProps<{ id: string }>()
const task = ref<ExecutionView | null>(null)
// The implementation run of the task (the newest), if it has one.
const run = ref<RunListItem | null>(null)
const trace = ref<ExecutionTraceView | null>(null)
const loaded = ref(false)
const error = ref('')
const lastActivity = ref('')
const now = ref(Date.now())
let timer: number | undefined
let clock: number | undefined

const executionRunning = computed(() => !!task.value && ['IMPLEMENTING', 'TESTING', 'CORRECTING', 'INTEGRATING', 'PUBLISHING'].includes(task.value.status))
const runActive = computed(() => run.value?.status === 'queued' || run.value?.status === 'running')
const active = computed(() => !loaded.value || executionRunning.value || runActive.value)

// The breakdown is read apart so a slow trace never delays the page; a trace
// of another task is never shown.
async function loadTrace() {
  const id = props.id
  const t = await api.executionTrace(id).catch(() => (trace.value?.task_id === id ? trace.value : null))
  if (id === props.id) trace.value = t
}
watch(() => props.id, () => { trace.value = null })

async function load() {
  try {
    task.value = await api.task(props.id)
    // Tasks without a story have no run: the list is simply empty.
    const runs = await api.runs('implementation', '', props.id)
    run.value = runs[0] ?? null
    void loadTrace()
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

const planTask = computed(() => executionPlanView(trace.value))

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
      <router-link v-if="task.story_id" :to="`/stories/${task.story_id}`">← Historia {{ task.story_id }}</router-link>
      <router-link v-if="run" :to="`/runs/${run.id}`">Ejecución {{ run.id }}</router-link>
    </p>
    <div class="row spread">
      <h1>Ejecución de la historia <span class="mono">{{ task.id }}</span></h1>
      <span>
        <span v-if="task.lifecycle !== 'story_branch_v1'" class="badge" title="Esta ejecución de la historia integra sola, sin rama por historia">{{ lifecycleLabel.legacy_integrate }}</span>
        <StatusBadge :status="task.status" />
      </span>
    </div>
    <div v-if="error" class="alert bad" style="margin: 8px 0">{{ error }}</div>
    <div v-if="task.blocked_reason" class="alert bad" style="margin: 8px 0">{{ task.blocked_reason }}</div>

    <ExecutionPausePanel v-if="!pauseHosted(trace?.calls ?? [])" :task="task" @changed="(t) => { task = t; load() }" />

    <div class="card">
      <dl class="kv">
        <dt>Historia</dt>
        <dd>
          <router-link v-if="task.story_id" :to="`/stories/${task.story_id}`">{{ run?.idea_title || task.story_id }}</router-link>
          <span v-else class="muted">Sin historia</span>
        </dd>
        <dt>Rama</dt><dd class="mono">{{ task.branch }} · base {{ task.base_ref }}</dd>
        <dt>Commits</dt><dd class="mono">último {{ shortSha(task.last_commit) }}<template v-if="task.green_commit"> · con evidencia vigente {{ shortSha(task.green_commit) }}</template></dd>
        <template v-if="task.lifecycle === 'story_branch_v1'">
          <dt>Rama de la historia</dt><dd class="mono">{{ task.branch }} · base {{ shortSha(task.story_base_sha) }} · punta {{ shortSha(task.story_tip_sha) }}</dd>
          <template v-if="task.story_integration"><dt>Integración</dt><dd>{{ integrationStatusLabel[task.story_integration.status] ?? task.story_integration.status }} en {{ task.story_integration.target }}</dd></template>
        </template>
        <template v-if="task.integration"><dt>Integración</dt><dd class="mono">{{ integrationText(task.integration, task.base_ref) }}</dd></template>
        <dt>Ronda</dt><dd>{{ task.round }} de {{ task.max_corrections }} correcciones</dd>
        <dt>Modelo</dt><dd class="mono">{{ task.model || 'predeterminado' }}</dd>
        <dt>Creada · actualizada</dt><dd>{{ dateTime(task.created_at) }} · {{ dateTime(task.updated_at) }}</dd>
      </dl>
    </div>

    <UrgentSwitch :task="task" style="margin-bottom: 12px" @changed="(t) => { task = t; load() }" />

    <h2>Pasos</h2>
    <ExecutionSteps :task="task" @changed="load" />

    <ExecutionChecks :task="task" />

    <h2>Plan de la ejecución</h2>
    <div v-if="planTask.untracked" class="small muted">{{ UNTRACKED_TEXT }}</div>
    <div v-else class="card">
      <p v-if="planTask.plan!.summary" class="small">{{ planTask.plan!.summary }}</p>
      <pre v-if="planTask.plan!.spec" class="small" style="white-space: pre-wrap">{{ planTask.plan!.spec }}</pre>
      <template v-if="planTask.unit">
        <strong>{{ planTask.unit.title }}</strong>
        <p v-if="planTask.unit.goal" class="small">{{ planTask.unit.goal }}</p>
        <pre v-if="planTask.unit.scope_md" class="small" style="white-space: pre-wrap">{{ planTask.unit.scope_md }}</pre>
      </template>
    </div>

    <h2>Llamadas</h2>
    <ExecutionCallList :calls="sortedCalls(trace?.calls ?? [])" :commands="trace?.commands ?? []" :task="task" @task-changed="(t) => { task = t; load() }" />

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
