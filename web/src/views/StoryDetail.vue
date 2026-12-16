<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api, spacesApi } from '../api'
import { useIdempotencyKey } from '../composables/idempotencyKey'
import CallList from '../components/CallList.vue'
import WorkflowSelect from '../components/WorkflowSelect.vue'
import StoryTextTab from '../components/StoryTextTab.vue'
import IntegrationReportTab from '../components/IntegrationReportTab.vue'
import UrgentSwitch from '../components/UrgentSwitch.vue'
import PlanTab from '../components/PlanTab.vue'
import ReportSection from '../components/ReportSection.vue'
import ExecutionPausePanel from '../components/ExecutionPausePanel.vue'
import ExecutionsTab from '../components/ExecutionsTab.vue'
import SpaceBreadcrumb from '../components/SpaceBreadcrumb.vue'
import StatusBadge from '../components/StatusBadge.vue'
import { INTEGRATION_FOCUS, oldestPending, pauseHeaderVisible, pendingKey, pendingNoticeText, type CallFilter } from '../callList'
import { defaultTab, effectiveTab, phaseKey, type StoryTab, type TabChoice } from '../storyPhase'
import { chatAfterRead, pollInterval } from '../elaboration'
import { cleanupLabel, lifecycleLabel, money, modelLabel, shortSha, since } from '../format'
import { canEditStory } from '../storyWrite'
import { useSession } from '../stores/session'
import { phaseTotalsText } from '../trace'
import type { StoryChatView, StoryTraceView, StoryView, RoundMode, SpaceRef, ExecutionView } from '../types'

const props = defineProps<{ id: string }>()
const router = useRouter()
const roundKey = useIdempotencyKey()
const reviewKey = useIdempotencyKey()
const session = useSession()
const cfg = session.config!

const story = ref<StoryView | null>(null)
const error = ref('')
const actionError = ref('')
const acting = ref(false)
const choice = ref<TabChoice | null>(null)
const roundModel = ref('')
const roundMode = ref<RoundMode | ''>('')
const reviewModel = ref('')
const execModel = ref('')
const execUrgent = ref(false)
const execAcceptBase = ref(false)
const task = ref<ExecutionView | null>(null)
const chat = ref<StoryChatView | null>(null)
// Breakdown of the calls of the story; a failed read keeps the previous one.
const trace = ref<StoryTraceView | null>(null)
const executionsHostPause = ref(false)
// Bumped each time an action replaces the conversation, to discard older reads.
let chatGen = 0
const setChat = (c: StoryChatView | null) => { chatGen++; chat.value = c }
const showSettings = ref(false)
const settings = ref({ title: '', model: '', review_model: '', round_mode: 'resume' as RoundMode, max_rounds: 5 })
let timer: number | undefined
// The notebook of the story, for the breadcrumb.
const spacePath = ref<SpaceRef[]>([])
watch(
  () => story.value?.space_id,
  async (id) => {
    spacePath.value = id ? await spacesApi.ancestors(id).catch(() => []) : []
  },
)

// The breakdown is read apart so that a slow trace never delays the page; a
// failed read keeps the previous one, and an answer for another story is dropped.
async function loadTrace() {
  const id = props.id
  const t = await api.storyTrace(id).catch(() => (trace.value?.idea_id === id ? trace.value : null))
  if (id === props.id) trace.value = t
}

async function load() {
  try {
    // Both are assigned together so the phase is never computed from a half-loaded pair.
    const loaded = await api.story(props.id)
    const executionId = loaded.execution_task_id
    const loadedExecution = executionId ? await api.task(executionId).catch(() => null) : null
    task.value = loadedExecution
    // A failed read keeps the conversation shown; a missing one is null.
    const gen = chatGen
    const loadedChat = await api.chat(props.id).catch(() => chat.value)
    chat.value = chatAfterRead(chat.value, loadedChat, gen, chatGen)
    story.value = loaded
    void loadTrace()
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
  window.clearTimeout(timer)
  // Poll fast while a run is active, slowly otherwise.
  timer = window.setTimeout(load, pollInterval(chat.value, !!story.value?.active_run || executionRunning.value))
}
onMounted(load)
onUnmounted(() => window.clearTimeout(timer))
watch(() => props.id, () => {
  setChat(null)
  trace.value = null
  load()
})

let firstLoad = true
watch(story, (v) => {
  if (!v || !firstLoad) return
  firstLoad = false
  roundModel.value = v.model
  execModel.value = v.execution_model || cfg.implement_models_available[0] || v.model
  roundMode.value = v.round_mode
  reviewModel.value = v.review_model ?? ''
})

const phaseInput = computed(() => ({ status: story.value?.status ?? 'DRAFT', plans: story.value?.plans.length ?? 0, hasIntegration: !!task.value?.story_integration, hasChat: !!chat.value }))
// The choice is scoped to the story too: the component is reused across ids.
const phase = computed(() => `${props.id}:${phaseKey(phaseInput.value)}`)
const tab = computed(() => effectiveTab(phase.value, defaultTab(phaseInput.value), choice.value))
const selectTab = (t: StoryTab) => { choice.value = { key: phase.value, tab: t } }

// Where the user arrives from a link: the row to open in Llamadas, the filter
// to apply, the task to open in Tasks. They live while the tab is shown.
let focusSeq = 0
const callFocus = ref<{ key: string; nonce: number } | undefined>()
const callPreset = ref<{ filter: CallFilter; nonce: number } | undefined>()
const executionFocus = ref<{ taskId?: string; executionId?: string; nonce: number } | undefined>()
watch(tab, (t) => {
  if (t !== 'calls') callFocus.value = callPreset.value = undefined
  if (t !== 'tasks') executionFocus.value = undefined
})
function openExecution(target: { taskId?: string; executionId?: string }) {
  executionFocus.value = { taskId: target.taskId, executionId: target.executionId, nonce: ++focusSeq }
  selectTab('tasks')
}
function goPending() {
  const t = trace.value && oldestPending(trace.value.calls, trace.value.pending_summary)
  if (t?.tab === 'tasks') return openExecution(t)
  callPreset.value = undefined
  callFocus.value = t ? { key: pendingKey(t), nonce: ++focusSeq } : undefined
  selectTab('calls')
}
function goIntegrationActions() {
  callPreset.value = undefined
  // Resolved by the list, which knows the row or the box once the trace is there.
  callFocus.value = { key: INTEGRATION_FOCUS, nonce: ++focusSeq }
  selectTab('calls')
}
function goPlanCalls(version: number) {
  callPreset.value = { filter: { planVersion: version }, nonce: ++focusSeq }
  selectTab('calls')
}

const latest = computed(() => story.value?.plans.at(-1))
const nextRound = computed(() => (latest.value?.version ?? 0) + 1)
const active = computed(() => story.value?.active_run)
// Calls that wait for a person, as the server counts them.
const pendingCalls = computed(() => trace.value?.pending_summary?.count ?? 0)
const executionRunning = computed(() => !!task.value && ['IMPLEMENTING', 'TESTING', 'CORRECTING', 'PUBLISHING'].includes(task.value.status))
// The plan loop is closed once the plan is approved, also while and after it
// is implemented.
const approved = computed(() => ['APPROVED', 'IMPLEMENTING', 'PAUSED', 'DELIVERED', 'READY_TO_INTEGRATE', 'INTEGRATING', 'INTEGRATED', 'IMPLEMENTATION_FAILED'].includes(story.value?.status ?? ''))
const canResume = computed(() => task.value?.status === 'BLOCKED_FAILURE' && task.value?.attempts?.at(-1)?.kind === 'agent')
const implFailed = computed(() => story.value?.status === 'IMPLEMENTATION_FAILED')
// An approved plan runs once; a failed implementation may be launched again.
const executable = computed(() => implFailed.value || (story.value?.status === 'APPROVED' && !executionRunning.value && (!task.value || task.value.status.startsWith('BLOCKED'))))
const canExecute = computed(() => executable.value && cfg.implement_models_available.includes(execModel.value))
const statusAlert = computed(() => (story.value?.status === 'FAILED' || implFailed.value ? 'bad' : 'warn'))
const cancelled = computed(() => story.value?.status === 'CANCELLED')
const canCancelStory = computed(() => !!story.value && !active.value && !approved.value && !cancelled.value)
const canDelete = computed(() => !!story.value && !active.value && (story.value.status === 'DRAFT' || cancelled.value))
const canRound = computed(() => !!story.value && !active.value && !approved.value && nextRound.value <= story.value.max_rounds && cfg.plan_models_available.includes(roundModel.value))
const canForce = computed(() => !!latest.value && !active.value && !approved.value && latest.value.status === 'needs_answers' && !latest.value.forced_ready)
const isReady = computed(() => !!latest.value && (latest.value.status === 'plan_ready' || latest.value.forced_ready))
const canApprove = computed(() => isReady.value && !active.value && !approved.value)
const canReview = computed(() => !!latest.value && !active.value && !approved.value && cfg.review_models_available.includes(reviewModel.value))

async function act(fn: () => Promise<unknown>) {
  actionError.value = ''
  acting.value = true
  try {
    await fn()
    await load()
  } catch (e) {
    actionError.value = (e as Error).message
  } finally {
    acting.value = false
  }
}

const startRound = () => act(async () => {
  await api.startRound(props.id, await roundKey.ensure(), { model: roundModel.value || undefined, mode: roundMode.value || undefined })
  await roundKey.refresh()
})
const forceReady = () => act(() => api.forceReady(props.id, latest.value!.version))
const approve = () => {
  if (confirm(`¿Aprobar la versión ${latest.value!.version} del plan? Después no se pueden lanzar más rondas.`)) act(() => api.approve(props.id, latest.value!.version))
}
const resume = () => {
  const failed = task.value?.attempts?.at(-1)
  if (!failed || acting.value) return
  act(() => api.execute(props.id, '', false, failed.work_item_id))
}
const execute = () => {
  if (confirm(`¿Ejecutar ahora el plan v${story.value!.approved_plan_version} con ${modelLabel(execModel.value)}? Un runner lo descargará y lanzará el agente implementador en una rama nueva.`)) act(() => api.execute(props.id, execModel.value, execUrgent.value, undefined, execAcceptBase.value))
}
// The text cannot be edited while an elaboration turn runs.
const elaborating = computed(() => active.value?.kind === 'elaborate' || !!chat.value?.busy)
const canEdit = computed(() => canEditStory({ status: story.value?.status ?? '', readOnly: chat.value?.read_only, activeElaboration: elaborating.value }))
const toggleArchived = () => act(() => (story.value!.archived ? api.unarchiveStory(props.id) : api.archiveStory(props.id)))
const review = () => act(async () => {
  await api.startReview(props.id, await reviewKey.ensure(), latest.value!.version, reviewModel.value)
  await reviewKey.refresh()
  selectTab('calls')
})
const cancel = () => act(() => api.cancelRun(active.value!.id))
const cancelStory = () => {
  if (confirm('¿Cancelar esta historia? Quedará en solo lectura.')) act(() => api.cancelStory(props.id))
}
const deleteStory = () => {
  if (!confirm('¿Borrar esta historia y todo su historial? No se puede deshacer.')) return
  act(async () => {
    await api.deleteStory(props.id)
    window.clearTimeout(timer)
    router.push('/')
  })
}

function openSettings() {
  const v = story.value!
  settings.value = { title: v.title, model: v.model, review_model: v.review_model ?? '', round_mode: v.round_mode, max_rounds: v.max_rounds }
  showSettings.value = true
}
const saveSettings = () => act(async () => {
  await api.updateStory(props.id, settings.value)
  showSettings.value = false
  roundModel.value = settings.value.model
  roundMode.value = settings.value.round_mode
})
</script>

<template>
  <div v-if="error && !story" class="alert bad">{{ error }}</div>
  <p v-else-if="!story" class="muted">Cargando…</p>
  <template v-else>
    <div class="row small">
      <router-link to="/">← Historias</router-link>
      <SpaceBreadcrumb v-if="spacePath.length" :path="spacePath" />
    </div>
    <div class="row spread" style="align-items: flex-start">
      <div class="grow">
        <h1>{{ story.title }}</h1>
        <div class="row small muted">
          <StatusBadge :status="story.status" />
          <span v-if="story.archived" class="badge" :title="`Archivada ${since(story.archived_at)}`">Archivada</span>
          <span class="mono">{{ story.id }}</span>
          <span>ronda {{ latest?.version ?? 0 }} de {{ story.max_rounds }}</span>
          <span>{{ story.model }} · {{ story.round_mode }}</span>
          <span>coste {{ money(story.total_cost_usd) }}</span>
          <button class="link small" @click="openSettings">Ajustes</button>
          <button class="link small" :disabled="acting" @click="toggleArchived">{{ story.archived ? 'Desarchivar' : 'Archivar' }}</button>
        </div>
        <div v-if="story.repo_path" class="small muted mono" style="margin-top: 4px">
          {{ story.repo_path }}<template v-if="story.branch"> · {{ story.branch }}</template> · base {{ shortSha(story.base_commit) }}
        </div>
        <div v-else class="small muted" style="margin-top: 4px">Código: el repositorio source principal del cuaderno<template v-if="story.branch"> (rama {{ story.branch }})</template>, si lo tiene · base {{ shortSha(story.base_commit) }}</div>
      </div>
    </div>

    <WorkflowSelect scope="idea" :id="props.id" style="margin-top: 12px" />

    <div v-if="story.status_reason" class="alert" :class="statusAlert" style="margin-top: 12px">{{ story.status_reason }}</div>
    <div v-if="story.stale" class="alert warn" style="margin-top: 12px">
      La rama avanzó desde el commit base ({{ shortSha(story.base_commit) }} → {{ shortSha(story.branch_head) }}): el plan se hizo sobre código anterior.
    </div>
    <div v-if="error" class="alert bad" style="margin-top: 12px">Actualización fallida: {{ error }}</div>

    <form v-if="showSettings" class="card stack" style="margin-top: 12px" @submit.prevent="saveSettings">
      <h3>Ajustes para las próximas ejecuciones</h3>
      <div class="settings">
        <label class="field">Título<input v-model="settings.title" /></label>
        <label class="field">Modelo<select v-model="settings.model"><option v-for="m in cfg.plan_models" :key="m" :value="m">{{ m }}</option></select></label>
        <label class="field">Modo de ronda<select v-model="settings.round_mode"><option value="resume">resume</option><option value="stateless">stateless</option></select></label>
        <label class="field">Límite de rondas<input v-model.number="settings.max_rounds" type="number" min="1" max="50" /></label>
        <label class="field">Revisor<select v-model="settings.review_model"><option v-for="m in cfg.review_models" :key="m" :value="m">{{ modelLabel(m) }}</option></select></label>
      </div>
      <div class="row"><button class="primary" :disabled="acting">Guardar</button><button type="button" @click="showSettings = false">Cancelar</button></div>
    </form>

    <div v-if="active" class="card active row" style="margin-top: 12px">
      <span class="pulse" />
      <div class="grow">
        <strong>{{ active.kind === 'elaborate' ? 'Turno de elaboración de la historia' : active.kind === 'plan' ? `Ronda ${active.round} del planificador` : active.kind === 'review' ? `Revisión adversaria del plan v${active.plan_version}` : `Implementación #${active.round} del plan v${active.plan_version}` }}</strong>
        <StatusBadge :status="active.status" kind="run" />
        <div class="small muted">
          {{ active.model || 'codex' }}<template v-if="active.mode"> · {{ active.mode }}</template>
          <template v-if="active.runner_id"> · {{ active.runner_id }} · intento {{ active.attempt }}</template>
          · {{ since(active.started_at ?? active.created_at) }}
          <template v-if="active.cancel_requested"> · cancelación solicitada…</template>
        </div>
      </div>
      <router-link v-if="active.kind === 'elaborate'" :to="`/stories/${props.id}/elaborate`" class="button">Abrir la elaboración</router-link>
      <router-link :to="`/runs/${active.id}`" class="button">Ver transcript</router-link>
      <button class="danger" :disabled="acting || active.cancel_requested" @click="cancel">Cancelar</button>
    </div>

    <div v-if="!approved && !cancelled" class="card actions" style="margin-top: 12px">
      <div class="row">
        <div class="row action">
          <button :disabled="!canEdit || acting" :title="elaborating ? 'Hay un turno de elaboración en curso' : ''" @click="router.push(`/stories/${props.id}/edit`)">Editar</button>
          <button class="primary" :disabled="!canRound || acting" @click="startRound">
            {{ latest ? `Ejecutar ronda ${nextRound}` : 'Planificar' }}
          </button>
          <select v-model="roundModel" :disabled="!canRound" title="Modelo para esta ronda">
            <option v-for="m in cfg.plan_models" :key="m" :value="m" :disabled="!cfg.plan_models_available.includes(m)">{{ m }}{{ cfg.plan_models_available.includes(m) ? '' : ' (sin runner)' }}</option>
          </select>
          <select v-model="roundMode" :disabled="!canRound" title="Modo de esta ronda">
            <option value="resume">resume</option>
            <option value="stateless">stateless</option>
          </select>
        </div>
        <div v-if="latest" class="row action">
          <button :disabled="!canReview || acting" @click="review">Revisión adversaria (Codex) de v{{ latest?.version ?? '—' }}</button>
          <select v-model="reviewModel" :disabled="!canReview" title="Modelo del revisor">
            <option v-for="m in cfg.review_models" :key="m" :value="m" :disabled="!cfg.review_models_available.includes(m)">{{ modelLabel(m) }}{{ cfg.review_models_available.includes(m) ? '' : ' (sin runner)' }}</option>
          </select>
        </div>
        <button v-if="canForce" :disabled="acting" @click="forceReady">Dar por bueno v{{ latest!.version }}</button>
        <button v-if="isReady" class="primary" :disabled="!canApprove || acting" @click="approve">Aprobar v{{ latest!.version }}</button>
        <button v-if="canCancelStory" class="danger" :disabled="acting" @click="cancelStory">Cancelar historia</button>
        <button v-if="canDelete" class="danger" :disabled="acting" @click="deleteStory">Borrar</button>
      </div>
      <p v-if="!canRound && !active && latest && nextRound > story.max_rounds" class="small muted">Límite de rondas alcanzado: da el plan por bueno o sube el límite en Ajustes.</p>
      <div v-if="actionError" class="alert bad" style="margin-top: 8px">{{ actionError }}</div>
    </div>
    <div v-else-if="cancelled" class="alert warn row spread" style="margin-top: 12px">
      <span>Historia cancelada: está en solo lectura.</span>
      <button v-if="canDelete" class="danger" :disabled="acting" @click="deleteStory">Borrar</button>
    </div>
    <div v-else class="alert ok" style="margin-top: 12px">
      <div>Plan v{{ story.approved_plan_version }} aprobado {{ since(story.approved_at) }}.</div>
      <div class="row action" style="margin-top: 8px">
        <template v-if="implFailed && canResume">
          <button class="primary" :disabled="acting" @click="resume">Reanudar desde la task fallida</button>
          <p>Conserva la misma ejecución de la historia, rama, commits, tasks terminadas, configuración y cambios parciales. El fallo anterior permanece en el historial. Si se agotó un límite temporal del proveedor, espera a su restablecimiento antes de reanudar; no hay reintentos automáticos.</p>
        </template>
        <button class="primary" :disabled="!canExecute || acting" @click="execute">{{ implFailed ? 'Relanzar desde cero' : 'Ejecutar ahora' }}</button>
        <select v-model="execModel" :disabled="!executable" title="Modelo del agente implementador">
          <option v-for="m in cfg.plan_models" :key="m" :value="m" :disabled="!cfg.implement_models_available.includes(m)">{{ modelLabel(m) }}{{ cfg.implement_models_available.includes(m) ? '' : ' (sin runner)' }}</option>
        </select>
        <label v-if="executable" class="row small" style="gap: 4px; margin-left: 8px">
          <input v-model="execUrgent" type="checkbox" :disabled="!executable" />
          Urgente: omitir pruebas al publicar tasks
        </label>
        <label v-if="executable" class="row small" style="gap: 4px; margin-left: 8px" title="Si la rama base avanzó desde que se escribió el plan, la ejecución se detiene antes de crear la rama de la historia">
          <input v-model="execAcceptBase" type="checkbox" />
          Aceptar cambios de la rama base posteriores al plan
        </label>
      </div>
      <div v-if="task" class="row small" style="margin-top: 8px">
        <StatusBadge :status="task.status" />
        <router-link class="mono" :to="`/executions/${task.id}`" title="Progreso de la ejecución de la historia">{{ task.id }}</router-link>
        <span class="mono">{{ task.branch }}</span>
        <span v-if="task.last_commit" class="mono">{{ shortSha(task.last_commit) }}</span>
        <span v-if="task.model">{{ task.model }}</span>
        <span v-if="task.lifecycle !== 'story_branch_v1'" class="badge" title="Esta ejecución de la historia integra sola, sin rama por historia">{{ lifecycleLabel.legacy_integrate }}</span>
      </div>
      <UrgentSwitch v-if="task" :task="task" style="margin-top: 8px" @changed="(t) => { task = t; load() }" />
      <ExecutionPausePanel v-if="task && pauseHeaderVisible(tab, executionsHostPause)" :task="task" @changed="(t) => { task = t; load() }" />
      <div v-if="task?.blocked_reason" class="small" style="margin-top: 4px">{{ task.blocked_reason }}</div>
      <div v-if="story.last_run_id" class="small" style="margin-top: 4px">
        <router-link :to="`/runs/${story.last_run_id}`">Ver la última ejecución de implementación</router-link>
      </div>
      <div v-if="actionError" class="alert bad" style="margin-top: 8px">{{ actionError }}</div>
    </div>
    <div v-if="story.archived && story.cleanup" class="small muted" style="margin-top: 8px">
      Limpieza de la copia local: {{ cleanupLabel[story.cleanup.state] ?? story.cleanup.state }}<template v-if="story.cleanup.error"> — {{ story.cleanup.error }}</template>
    </div>
    <div v-if="pendingCalls" class="alert bad row spread" style="margin-top: 12px">
      <span>{{ pendingNoticeText(pendingCalls) }}.</span>
      <button @click="goPending">Ir a la más antigua</button>
    </div>
    <div v-if="trace?.by_phase.length" class="small muted" style="margin-top: 12px" title="≈ contenido que entra y sale, no tokens facturados">
      <span v-for="g in trace.by_phase" :key="g.key" style="margin-right: 16px">{{ phaseTotalsText(g) }}</span>
    </div>
    <nav class="tabs" style="margin-top: 20px">
      <button :class="{ active: tab === 'story' }" @click="selectTab('story')">Historia (v{{ story.current_version }})</button>
      <button :class="{ active: tab === 'calls', pending: pendingCalls }" :title="pendingCalls ? pendingNoticeText(pendingCalls) : ''" @click="selectTab('calls')">Llamadas<template v-if="pendingCalls"> ({{ pendingCalls }})</template></button>
      <button :class="{ active: tab === 'plan' }" @click="selectTab('plan')">Plan</button>
      <button :class="{ active: tab === 'tasks' }" @click="selectTab('tasks')">Tasks</button>
      <button :class="{ active: tab === 'impl_report' }" @click="selectTab('impl_report')">Informe de implementación</button>
      <button :class="{ active: tab === 'integration_report' }" @click="selectTab('integration_report')">Informe de integración</button>
    </nav>
    <CallList
      v-if="tab === 'calls'"
      :story="story"
      :trace="trace"
      :chat="chat"
      :busy="!!active"
      :focus="callFocus"
      :preset="callPreset"
      :task="task"
      @chat="setChat"
      @changed="load"
      @finished="selectTab('story')"
      @open-execution="openExecution"
    />
    <PlanTab v-else-if="tab === 'plan'" :story="story" :trace="trace" @changed="load" @go-calls="goPlanCalls" />
    <template v-else-if="tab === 'story'">
      <StoryTextTab :story="story" :chat="chat" />
    </template>
    <ExecutionsTab v-else-if="tab === 'tasks'" :story="story" :trace="trace" :task="task" @hosts-pause="executionsHostPause = $event" @task-changed="(t) => { task = t; load() }" :focus="executionFocus" @go-plan="selectTab('plan')" />
    <template v-else-if="tab === 'impl_report'">
      <ReportSection v-if="approved" :story-id="story.id" :reload-key="`${story.status}:${story.last_run_id ?? ''}`" />
      <p v-else class="muted">Todavía no hay informe de implementación.</p>
    </template>
    <IntegrationReportTab v-else :story="story" :task="task" @go-actions="goIntegrationActions" />
  </template>
</template>

<style scoped>
.settings { display: grid; grid-template-columns: repeat(auto-fit, minmax(200px, 1fr)); gap: 12px; }
.action { gap: 4px; }
.tabs button.pending { color: var(--warn, #b45309); font-weight: 600; }
.active { border-color: var(--accent); }
.pulse { width: 10px; height: 10px; border-radius: 50%; background: var(--accent); animation: pulse 1.4s ease-in-out infinite; }
@keyframes pulse { 50% { opacity: .3; } }
@media (prefers-reduced-motion: reduce) { .pulse { animation: none; } }
</style>
