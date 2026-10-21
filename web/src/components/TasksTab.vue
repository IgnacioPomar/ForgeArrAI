<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { api } from '../api'
import { shortSha } from '../format'
import { canFollow, followOnEntry, freezeOpen, taskOpenFollow, turnOn } from '../follow'
import { findFocusTask, hostsPause, liveAttemptIds, pauseForcesOpen, taskCalls, taskCommands } from '../callList'
import { defaultAttempt, summarizeCalls } from '../tasksView'
import { costText, tokensText } from '../trace'
import type { IdeaProgressView, IdeaTraceView, IdeaView, ProgressTaskView, TaskView } from '../types'
import { STATUS_LABEL, snapshotSummary } from '../unitSelection'
import BudgetBar from './BudgetBar.vue'
import StepList from './StepList.vue'
import TaskCallList from './TaskCallList.vue'

// focus opens a task (by its unit) when the user arrives from a call that waits there.
const props = defineProps<{ idea: IdeaView; trace?: IdeaTraceView | null; task?: TaskView | null; focus?: { unitId?: string; taskId?: string; nonce: number } }>()
const emit = defineEmits<{ 'go-plan': []; 'task-changed': [task: TaskView]; 'hosts-pause': [hosted: boolean] }>()

const progress = ref<IdeaProgressView | null>(null)
const error = ref('')
// Manual choices; what is not here follows the defaults.
const openTasks = reactive<Record<string, boolean>>({})
const openSteps = reactive<Record<string, Record<string, boolean>>>({})
const openAttempts = reactive<Record<number, boolean>>({})
const following = ref(followOnEntry(props.idea.status))
let timer: number | undefined

async function load() {
  try {
    progress.value = await api.ideaProgress(props.idea.id)
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
  window.clearTimeout(timer)
  if (props.idea.status === 'IMPLEMENTING') timer = window.setTimeout(load, 3000)
}
onMounted(load)
onUnmounted(() => window.clearTimeout(timer))
watch(() => [props.idea.id, props.idea.status, props.idea.updated_at], load)
// A story that gets integrated cannot be followed any more.
watch(() => props.idea.status, (st) => { if (!canFollow(st)) manual() })
watch(() => props.idea.id, () => { clearManual(); following.value = followOnEntry(props.idea.status) })

let focused = 0
function applyFocus() {
  const f = props.focus
  if (!f?.nonce || f.nonce === focused || !progress.value) return
  focused = f.nonce
  const t = findFocusTask(progress.value.tasks, f.unitId, f.taskId)
  if (!t) return
  manual()
  openTasks[t.id] = true
  void nextTick(() => document.getElementById(`task-${t.id}`)?.scrollIntoView({ block: 'start', behavior: 'smooth' }))
}
watch(() => [props.focus?.nonce, progress.value] as const, applyFocus, { immediate: true })

function clearManual() {
  for (const m of [openTasks, openSteps, openAttempts] as Record<string | number, unknown>[]) for (const k of Object.keys(m)) delete m[k]
}
// Called before the manual change is applied: keep what following had open.
function manual() {
  if (following.value && progress.value) freezeOpen(progress.value, openTasks, openSteps, openAttempts, defaultAttempt)
  following.value = false
}
function backToCurrent() {
  clearManual()
  following.value = turnOn(props.idea.status)
}

// A task that waits for a person is pinned open: its call holds the actions.
function pinned(t: ProgressTaskView): boolean {
  return pauseForcesOpen(calls(t))
}
function toggleTask(t: ProgressTaskView) {
  if (pinned(t)) return
  manual()
  openTasks[t.id] = !taskOpen(t)
}
function taskOpen(t: ProgressTaskView): boolean {
  if (pinned(t)) return true
  return taskOpenFollow(t.current, openTasks[t.id], following.value)
}
const taskStatusLabel: Record<string, string> = {
  pending: 'pendiente', implementing: 'implementando', testing: 'tests', correcting: 'corrigiendo', publishing: 'publicando', waiting: 'en pausa', done: 'hecha', failed: 'fallida',
}
function calls(t: ProgressTaskView) {
  return taskCalls(props.trace?.calls ?? [], t.steps, t.id, progress.value?.task_id)
}
function commands(t: ProgressTaskView) {
  return taskCommands(props.trace?.commands ?? [], t.steps)
}
// Attempts whose running call row already streams the transcript.
const liveAttempts = computed(() => liveAttemptIds(props.trace?.calls ?? []))
const finalCalls = computed(() => taskCalls(props.trace?.calls ?? [], progress.value?.final?.steps ?? []))
const finalCommands = computed(() => taskCommands(props.trace?.commands ?? [], progress.value?.final?.steps ?? []))
function taskSummary(t: ProgressTaskView) {
  return summarizeCalls(props.trace?.calls ?? [], t.steps, t.id, progress.value?.task_id)
}
const hasTasks = computed(() => !!progress.value?.has_tasks && progress.value.tasks.length > 0)
// Tells the page whether its own pause panel is needed.
const hosted = computed(() => hostsPause(hasTasks.value ? (progress.value?.tasks ?? []).map(t => calls(t)) : [], finalCalls.value, !!progress.value?.final?.steps.length))
watch(hosted, (h) => emit('hosts-pause', h), { immediate: true })
onUnmounted(() => emit('hosts-pause', false))
</script>

<template>
  <div v-if="error" class="alert bad">{{ error }}</div>
  <p v-else-if="!progress" class="muted">Cargando…</p>
  <template v-else>
    <p v-if="!progress.flow.pinned" class="small muted">Flujo previsto; se fijará al ejecutar</p>
    <p v-if="!hasTasks" class="muted">
      Esta historia no tiene tasks definidas. <a href="#" @click.prevent="$emit('go-plan')">Ver el plan</a>
    </p>
    <template v-else>
      <div class="row spread">
        <strong>{{ progress.summary.done }} de {{ progress.summary.total }} tasks completadas</strong>
        <span v-if="following" class="badge accent">Siguiendo la ejecución</span>
        <button v-else-if="canFollow(idea.status)" class="small" @click="backToCurrent">Volver al punto actual</button>
      </div>
      <div class="card stack" style="padding: 0">
        <div v-for="(t, i) in progress.tasks" :id="`task-${t.id}`" :key="t.id" class="task">
          <div class="row spread task-head" :class="{ clickable: !pinned(t) }" :title="pinned(t) ? 'Espera a una persona: no se pliega hasta responder' : undefined" @click="toggleTask(t)">
            <span>
              {{ pinned(t) ? '▾' : taskOpen(t) ? '▾' : '▸' }} {{ i + 1 }}. {{ t.title }}
              <span v-if="t.current" class="badge accent">actual</span>
              <span v-if="t.legacy" class="badge accent">{{ STATUS_LABEL.legacy }}</span>
            </span>
            <span class="row" style="gap: 8px">
            <span v-if="taskSummary(t)" class="small muted" title="≈ contenido que entra y sale, no tokens facturados">{{ costText(taskSummary(t)!.cost_usd) }} · {{ tokensText(taskSummary(t)!.tokens, taskSummary(t)!.calls) }}</span>
            <span class="badge" :class="t.status === 'done' ? 'ok' : t.status === 'failed' ? 'bad' : t.status === 'pending' ? '' : 'accent'">{{ taskStatusLabel[t.status] ?? t.status }}</span>
            </span>
          </div>
          <div v-if="taskOpen(t)" class="task-body">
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
            <TaskCallList :calls="calls(t)" :commands="commands(t)" :task="task" @task-changed="emit('task-changed', $event)" />
          </div>
        </div>
      </div>
    </template>
    <template v-if="progress.final?.steps.length">
      <h3>Etapa final</h3>
      <div class="card stack">
        <StepList :steps="progress.final.steps" scope="" :current="progress.current" :following="following" :open-steps="openSteps" :open-attempts="openAttempts" :live-attempts="liveAttempts" @manual="manual" />
        <TaskCallList v-if="finalCalls.length || finalCommands.length" :calls="finalCalls" :commands="finalCommands" :task="task" @task-changed="emit('task-changed', $event)" />
      </div>
    </template>
  </template>
</template>

<style scoped>
.task { border-bottom: 1px solid var(--border); }
.task-head { padding: 10px 14px; }
.task-body { padding: 0 14px 12px; }
</style>
