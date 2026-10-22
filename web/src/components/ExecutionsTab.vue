<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { api } from '../api'
import { shortSha } from '../format'
import { canFollow, followOnEntry, freezeOpen, executionOpenFollow, turnOn } from '../follow'
import { findFocusExecution, hostsPause, liveAttemptIds, pauseForcesOpen, executionCalls, executionCommands } from '../callList'
import { defaultAttempt, summarizeCalls } from '../executionsView'
import { costText, tokensText } from '../trace'
import type { StoryProgressView, StoryTraceView, StoryView, ProgressExecutionView, ExecutionView } from '../types'
import { STATUS_LABEL, snapshotSummary } from '../taskSelection'
import BudgetBar from './BudgetBar.vue'
import StepList from './StepList.vue'
import ExecutionCallList from './ExecutionCallList.vue'

// focus opens a task (by its unit) when the user arrives from a call that waits there.
const props = defineProps<{ story: StoryView; trace?: StoryTraceView | null; task?: ExecutionView | null; focus?: { taskId?: string; executionId?: string; nonce: number } }>()
const emit = defineEmits<{ 'go-plan': []; 'task-changed': [task: ExecutionView]; 'hosts-pause': [hosted: boolean] }>()

const progress = ref<StoryProgressView | null>(null)
const error = ref('')
// Manual choices; what is not here follows the defaults.
const openExecutions = reactive<Record<string, boolean>>({})
const openSteps = reactive<Record<string, Record<string, boolean>>>({})
const openAttempts = reactive<Record<number, boolean>>({})
const following = ref(followOnEntry(props.story.status))
let timer: number | undefined

async function load() {
  try {
    progress.value = await api.storyProgress(props.story.id)
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
  window.clearTimeout(timer)
  if (props.story.status === 'IMPLEMENTING') timer = window.setTimeout(load, 3000)
}
onMounted(load)
onUnmounted(() => window.clearTimeout(timer))
watch(() => [props.story.id, props.story.status, props.story.updated_at], load)
// A story that gets integrated cannot be followed any more.
watch(() => props.story.status, (st) => { if (!canFollow(st)) manual() })
watch(() => props.story.id, () => { clearManual(); following.value = followOnEntry(props.story.status) })

let focused = 0
function applyFocus() {
  const f = props.focus
  if (!f?.nonce || f.nonce === focused || !progress.value) return
  focused = f.nonce
  const t = findFocusExecution(progress.value.tasks, f.taskId, f.executionId)
  if (!t) return
  manual()
  openExecutions[t.id] = true
  void nextTick(() => document.getElementById(`task-${t.id}`)?.scrollIntoView({ block: 'start', behavior: 'smooth' }))
}
watch(() => [props.focus?.nonce, progress.value] as const, applyFocus, { immediate: true })

function clearManual() {
  for (const m of [openExecutions, openSteps, openAttempts] as Record<string | number, unknown>[]) for (const k of Object.keys(m)) delete m[k]
}
// Called before the manual change is applied: keep what following had open.
function manual() {
  if (following.value && progress.value) freezeOpen(progress.value, openExecutions, openSteps, openAttempts, defaultAttempt)
  following.value = false
}
function backToCurrent() {
  clearManual()
  following.value = turnOn(props.story.status)
}

// A task that waits for a person is pinned open: its call holds the actions.
function pinned(t: ProgressExecutionView): boolean {
  return pauseForcesOpen(calls(t))
}
function toggleExecution(t: ProgressExecutionView) {
  if (pinned(t)) return
  manual()
  openExecutions[t.id] = !executionOpen(t)
}
function executionOpen(t: ProgressExecutionView): boolean {
  if (pinned(t)) return true
  return executionOpenFollow(t.current, openExecutions[t.id], following.value)
}
const executionStatusLabel: Record<string, string> = {
  pending: 'pendiente', implementing: 'implementando', testing: 'tests', correcting: 'corrigiendo', publishing: 'publicando', waiting: 'en pausa', done: 'hecha', failed: 'fallida',
}
function calls(t: ProgressExecutionView) {
  return executionCalls(props.trace?.calls ?? [], t.steps, t.id, progress.value?.task_id)
}
function commands(t: ProgressExecutionView) {
  return executionCommands(props.trace?.commands ?? [], t.steps)
}
// Attempts whose running call row already streams the transcript.
const liveAttempts = computed(() => liveAttemptIds(props.trace?.calls ?? []))
const finalCalls = computed(() => executionCalls(props.trace?.calls ?? [], progress.value?.final?.steps ?? []))
const finalCommands = computed(() => executionCommands(props.trace?.commands ?? [], progress.value?.final?.steps ?? []))
function executionSummary(t: ProgressExecutionView) {
  return summarizeCalls(props.trace?.calls ?? [], t.steps, t.id, progress.value?.task_id)
}
const hasExecutions = computed(() => !!progress.value?.has_tasks && progress.value.tasks.length > 0)
// Tells the page whether its own pause panel is needed.
const hosted = computed(() => hostsPause(hasExecutions.value ? (progress.value?.tasks ?? []).map(t => calls(t)) : [], finalCalls.value, !!progress.value?.final?.steps.length))
watch(hosted, (h) => emit('hosts-pause', h), { immediate: true })
onUnmounted(() => emit('hosts-pause', false))
</script>

<template>
  <div v-if="error" class="alert bad">{{ error }}</div>
  <p v-else-if="!progress" class="muted">Cargando…</p>
  <template v-else>
    <p v-if="!progress.flow.pinned" class="small muted">Workflow previsto; se fijará al ejecutar</p>
    <p v-if="!hasExecutions" class="muted">
      Esta historia no tiene tasks definidas. <a href="#" @click.prevent="$emit('go-plan')">Ver el plan</a>
    </p>
    <template v-else>
      <div class="row spread">
        <strong>{{ progress.summary.done }} de {{ progress.summary.total }} tasks completadas</strong>
        <span v-if="following" class="badge accent">Siguiendo la ejecución</span>
        <button v-else-if="canFollow(story.status)" class="small" @click="backToCurrent">Volver al punto actual</button>
      </div>
      <div class="card stack" style="padding: 0">
        <div v-for="(t, i) in progress.tasks" :id="`task-${t.id}`" :key="t.id" class="task">
          <div class="row spread task-head" :class="{ clickable: !pinned(t) }" :title="pinned(t) ? 'Espera a una persona: no se pliega hasta responder' : undefined" @click="toggleExecution(t)">
            <span>
              {{ pinned(t) ? '▾' : executionOpen(t) ? '▾' : '▸' }} {{ i + 1 }}. {{ t.title }}
              <span v-if="t.current" class="badge accent">actual</span>
              <span v-if="t.legacy" class="badge accent">{{ STATUS_LABEL.legacy }}</span>
            </span>
            <span class="row" style="gap: 8px">
            <span v-if="executionSummary(t)" class="small muted" title="≈ contenido que entra y sale, no tokens facturados">{{ costText(executionSummary(t)!.cost_usd) }} · {{ tokensText(executionSummary(t)!.tokens, executionSummary(t)!.calls) }}</span>
            <span class="badge" :class="t.status === 'done' ? 'ok' : t.status === 'failed' ? 'bad' : t.status === 'pending' ? '' : 'accent'">{{ executionStatusLabel[t.status] ?? t.status }}</span>
            </span>
          </div>
          <div v-if="executionOpen(t)" class="task-body">
            <dl class="kv small">
              <dt>Modelo</dt><dd class="mono">{{ t.model || 'predeterminado' }}</dd>
              <dt>Esfuerzo</dt><dd>{{ t.effort || 'por defecto' }}</dd>
              <dt>Commit</dt><dd class="mono">{{ t.commit ? shortSha(t.commit) : '—' }}</dd>
              <template v-if="t.round"><dt>Correcciones</dt><dd>{{ t.round }}</dd></template>
              <template v-if="snapshotSummary(t)"><dt>Selección</dt><dd>{{ snapshotSummary(t) }}</dd></template>
              <template v-if="t.budget"><dt>Presupuesto</dt><dd><BudgetBar :budget="t.budget" /></dd></template>
            </dl>
            <StepList :steps="t.steps" :scope="t.id" :current="progress.current" :following="following" :open-steps="openSteps" :open-attempts="openAttempts" :live-attempts="liveAttempts" @manual="manual" />
            <h4 class="small muted">Llamadas</h4>
            <ExecutionCallList :calls="calls(t)" :commands="commands(t)" :task="task" @task-changed="emit('task-changed', $event)" />
          </div>
        </div>
      </div>
    </template>
    <template v-if="progress.final?.steps.length">
      <h3>Etapa final</h3>
      <div class="card stack">
        <StepList :steps="progress.final.steps" scope="" :current="progress.current" :following="following" :open-steps="openSteps" :open-attempts="openAttempts" :live-attempts="liveAttempts" @manual="manual" />
        <ExecutionCallList v-if="finalCalls.length || finalCommands.length" :calls="finalCalls" :commands="finalCommands" :task="task" @task-changed="emit('task-changed', $event)" />
      </div>
    </template>
  </template>
</template>

<style scoped>
.task { border-bottom: 1px solid var(--border); }
.task-head { padding: 10px 14px; }
.task-body { padding: 0 14px 12px; }
</style>
