<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { api } from '../api'
import StatusBadge from '../components/StatusBadge.vue'
import TaskChecks from '../components/TaskChecks.vue'
import TaskPausePanel from '../components/TaskPausePanel.vue'
import TaskSteps from '../components/TaskSteps.vue'
import UrgentSwitch from '../components/UrgentSwitch.vue'
import CallBreakdown from '../components/CallBreakdown.vue'
import Transcript from '../components/Transcript.vue'
import { dateTime, duration, integrationStatusLabel, integrationText, lifecycleLabel, money, shortSha } from '../format'
import { splitByRole, taskPlanView } from '../tasksView'
import { UNTRACKED_TEXT, sortedCalls } from '../trace'
import type { RunListItem, TaskTraceView, TaskView } from '../types'

const props = defineProps<{ id: string }>()
const task = ref<TaskView | null>(null)
// The implementation run of the task (the newest), if it has one.
const run = ref<RunListItem | null>(null)
const trace = ref<TaskTraceView | null>(null)
const loaded = ref(false)
const error = ref('')
const lastActivity = ref('')
const now = ref(Date.now())
let timer: number | undefined
let clock: number | undefined

const taskRunning = computed(() => !!task.value && ['IMPLEMENTING', 'TESTING', 'CORRECTING', 'INTEGRATING', 'PUBLISHING'].includes(task.value.status))
const runActive = computed(() => run.value?.status === 'queued' || run.value?.status === 'running')
const active = computed(() => !loaded.value || taskRunning.value || runActive.value)

// The breakdown is read apart so a slow trace never delays the page; a trace
// of another task is never shown.
async function loadTrace() {
  const id = props.id
  const t = await api.taskTrace(id).catch(() => (trace.value?.task_id === id ? trace.value : null))
  if (id === props.id) trace.value = t
}
watch(() => props.id, () => { trace.value = null })

async function load() {
  try {
    task.value = await api.task(props.id)
    // Tasks without an idea have no run: the list is simply empty.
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

const byRole = computed(() => splitByRole(sortedCalls(trace.value?.calls ?? [])))
const planUnit = computed(() => taskPlanView(trace.value))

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
      <router-link v-if="task.idea_id" :to="`/ideas/${task.idea_id}`">← Historia {{ task.idea_id }}</router-link>
      <router-link v-if="run" :to="`/runs/${run.id}`">Ejecución {{ run.id }}</router-link>
    </p>
    <div class="row spread">
      <h1>Ejecución de la historia <span class="mono">{{ task.id }}</span></h1>
      <span>
        <span v-if="task.lifecycle !== 'idea_branch_v1'" class="badge" title="Esta ejecución de la historia integra sola, sin rama por historia">{{ lifecycleLabel.legacy_integrate }}</span>
        <StatusBadge :status="task.status" />
      </span>
    </div>
    <div v-if="error" class="alert bad" style="margin: 8px 0">{{ error }}</div>
    <div v-if="task.blocked_reason" class="alert bad" style="margin: 8px 0">{{ task.blocked_reason }}</div>

    <TaskPausePanel :task="task" @changed="(t) => { task = t; load() }" />

    <div class="card">
      <dl class="kv">
        <dt>Historia</dt>
        <dd>
          <router-link v-if="task.idea_id" :to="`/ideas/${task.idea_id}`">{{ run?.idea_title || task.idea_id }}</router-link>
          <span v-else class="muted">Sin historia</span>
        </dd>
        <dt>Rama</dt><dd class="mono">{{ task.branch }} · base {{ task.base_ref }}</dd>
        <dt>Commits</dt><dd class="mono">último {{ shortSha(task.last_commit) }}<template v-if="task.green_commit"> · con evidencia vigente {{ shortSha(task.green_commit) }}</template></dd>
        <template v-if="task.lifecycle === 'idea_branch_v1'">
          <dt>Rama de la historia</dt><dd class="mono">{{ task.branch }} · base {{ shortSha(task.idea_base_sha) }} · punta {{ shortSha(task.idea_tip_sha) }}</dd>
          <template v-if="task.idea_integration"><dt>Integración</dt><dd>{{ integrationStatusLabel[task.idea_integration.status] ?? task.idea_integration.status }} en {{ task.idea_integration.target }}</dd></template>
        </template>
        <template v-if="task.integration"><dt>Integración</dt><dd class="mono">{{ integrationText(task.integration, task.base_ref) }}</dd></template>
        <dt>Ronda</dt><dd>{{ task.round }} de {{ task.max_corrections }} correcciones</dd>
        <dt>Modelo</dt><dd class="mono">{{ task.model || 'predeterminado' }}</dd>
        <dt>Creada · actualizada</dt><dd>{{ dateTime(task.created_at) }} · {{ dateTime(task.updated_at) }}</dd>
      </dl>
    </div>

    <UrgentSwitch :task="task" style="margin-bottom: 12px" @changed="(t) => { task = t; load() }" />

    <h2>Pasos</h2>
    <TaskSteps :task="task" />

    <TaskChecks :task="task" />

    <h2>Plan de la tarea</h2>
    <div v-if="planUnit.untracked" class="small muted">{{ UNTRACKED_TEXT }}</div>
    <div v-else class="card">
      <p v-if="planUnit.plan!.summary" class="small">{{ planUnit.plan!.summary }}</p>
      <pre v-if="planUnit.plan!.spec" class="small" style="white-space: pre-wrap">{{ planUnit.plan!.spec }}</pre>
      <template v-if="planUnit.unit">
        <strong>{{ planUnit.unit.title }}</strong>
        <p v-if="planUnit.unit.goal" class="small">{{ planUnit.unit.goal }}</p>
        <pre v-if="planUnit.unit.scope_md" class="small" style="white-space: pre-wrap">{{ planUnit.unit.scope_md }}</pre>
      </template>
    </div>

    <h2>Llamadas</h2>
    <h3>Ejecutor</h3>
    <CallBreakdown :calls="byRole.executor" :commands="trace?.commands ?? []" />
    <h3>Adversario</h3>
    <p class="small muted">El adversario no ejecuta comandos: los comandos son del ejecutor.</p>
    <CallBreakdown :calls="byRole.adversary" empty-text="Sin llamadas del adversario" />
    <template v-if="byRole.resolver.length">
      <h3>Resolutor</h3>
      <CallBreakdown :calls="byRole.resolver" />
    </template>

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
