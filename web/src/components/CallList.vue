<script setup lang="ts">
import { computed, nextTick, reactive, ref, watch } from 'vue'
import {
  callKey, clearedFilter, distinctOf, filterCalls, focusRowKey, focusUnhandled, INTEGRATION_FOCUS, integrationBoxVisible, integrationHostKey, integrationNeedsAttention, needsLooseQuestions, pendingNoticeText, storyTimeline, type CallFilter, type ExecutionBlock,
} from '../callList'
import { dateTime } from '../format'
import { UNTRACKED_TEXT, costText, phaseLabel, roleLabel } from '../trace'
import type { StoryChatView, StoryTraceView, StoryView, ExecutionView } from '../types'
import CallChatComposer from './CallChatComposer.vue'
import CallFindings from './CallFindings.vue'
import CallIntegrationActions from './CallIntegrationActions.vue'
import CallQuestions from './CallQuestions.vue'
import CallRow from './CallRow.vue'

// The calls to a model of a story, in order: elaboration, plan, review and
// integration. The calls that execute a task come as one block per task that
// leads to Tasks, where they are listed.
const props = defineProps<{
  story: StoryView
  trace: StoryTraceView | null
  chat: StoryChatView | null
  busy: boolean
  // The execution of the story: the integration it holds is acted on from its call.
  task?: ExecutionView | null
  // Row to open and scroll to; the nonce makes the same row work twice.
  focus?: { key: string; nonce: number }
  // Filter to apply from outside (a link from the plan).
  preset?: { filter: CallFilter; nonce: number }
}>()
const emit = defineEmits<{
  changed: []
  chat: [StoryChatView]
  finished: []
  'open-execution': [target: { executionId: string; taskId?: string }]
}>()

const filter = reactive<CallFilter>(clearedFilter())
watch(() => props.preset?.nonce, () => {
  clear()
  Object.assign(filter, props.preset?.filter)
}, { immediate: true })
// A row to open must be on the list: arriving at it drops the filters.
watch(() => props.focus?.nonce, (n) => { if (n) clear() })

const calls = computed(() => props.trace?.calls ?? [])
const filtered = computed(() => filterCalls(calls.value, filter))
const shown = computed(() => storyTimeline(filtered.value))
const phases = computed(() => distinctOf(calls.value, 'phase'))
const roles = computed(() => distinctOf(calls.value, 'role'))
const tasks = computed(() => distinctOf(calls.value, 'task_id'))
const filtering = computed(() => !!(filter.phase || filter.role || filter.executionId || filter.pending || filter.planVersion))
function clear() {
  Object.assign(filter, clearedFilter())
}
const pendingCount = computed(() => props.trace?.pending_summary?.count ?? 0)

// A story without a call for what it asks (it predates the traceability)
// still has to be answered: the questions and findings come apart.
const latestPlan = computed(() => props.story.plans.at(-1)?.version ?? 0)
// Also when the latest plan has no call, so that its notes have a place.
const looseQuestions = computed(() => !!props.trace && needsLooseQuestions(calls.value, props.story))
const looseReviews = computed(() =>
  props.trace
    ? props.story.reviews.filter((r) => r.findings.some((f) => f.triage === 'pending') && !calls.value.some((c) => c.run_id === r.run_id))
    : [],
)

// The conversation has a call row when it waits for the user; otherwise (no
// call yet, a failed turn, a finished story) its box stays at the end.
const chatHosted = computed(() => shown.value.some((e) => e.kind === 'call' && e.call.pending?.kind === 'chat'))
const showChat = ref(false)
watch(() => props.chat?.id ?? props.story.id, () => { showChat.value = props.story.status === 'DRAFT' }, { immediate: true })

// The actions of the integration live in the row of its operation. Without a
// row (no operation yet, or the trace has not got it) they come in a box of their own.
const integrationHost = computed(() => integrationHostKey(calls.value, props.task?.story_integration?.operation_id))
const integrationBox = computed(() => integrationBoxVisible(calls.value, filtered.value, props.task, props.story.status))
const integrationOpen = computed(() => integrationNeedsAttention(props.task, props.story.status))

const blockTitle = (b: ExecutionBlock) => `Ejecución ${b.taskId ?? b.executionId}`
// The focus is applied once (see focusUnhandled): the row or the box that acts on it says so.
let handledFocus = 0
const focusOf = (key: string) => (focusRowKey(props.focus?.key, integrationHost.value) === key ? focusUnhandled(props.focus?.nonce, handledFocus) : 0)
// A focus on the integration that finds no row goes to its box, also when the
// trace arrives after the tab is shown (the box is there before the row).
const boxEl = ref<HTMLElement>()
const boxFocus = computed(() => (props.focus?.key === INTEGRATION_FOCUS && integrationBox.value ? focusUnhandled(props.focus.nonce, handledFocus) : 0))
watch(boxFocus, async (n) => {
  if (!n) return
  handledFocus = n
  await nextTick()
  boxEl.value?.scrollIntoView({ block: 'center', behavior: 'smooth' })
}, { immediate: true, flush: 'post' })
</script>

<template>
  <div class="stack">
    <div v-if="pendingCount" class="alert bad small">{{ pendingNoticeText(pendingCount) }}.</div>

    <div v-if="calls.length" class="row filters small">
      <label>Fase
        <select v-model="filter.phase"><option value="">todas</option><option v-for="p in phases" :key="p" :value="p">{{ phaseLabel(p) }}</option></select>
      </label>
      <label>Rol
        <select v-model="filter.role"><option value="">todos</option><option v-for="r in roles" :key="r" :value="r">{{ roleLabel(r) }}</option></select>
      </label>
      <label>Ejecución
        <select v-model="filter.executionId"><option value="">todas</option><option v-for="t in tasks" :key="t" :value="t">{{ t }}</option></select>
      </label>
      <label class="row" style="gap: 4px"><input v-model="filter.pending" type="checkbox" /> Pendientes</label>
      <span v-if="filter.planVersion" class="badge accent">plan v{{ filter.planVersion }}</span>
      <button v-if="filtering" class="small" @click="clear">Quitar filtros</button>
    </div>

    <div v-if="looseQuestions" class="card stack">
      <strong>Preguntas del planificador</strong>
      <CallQuestions :story="story" :busy="busy" :round="latestPlan" :editable="true" :current="true" @changed="emit('changed')" />
    </div>
    <div v-for="r in looseReviews" :key="r.run_id" class="card stack">
      <strong>Revisión del plan v{{ r.plan_version }}</strong>
      <CallFindings :story="story" :review="r" :busy="busy" :editable="true" @changed="emit('changed')" />
    </div>

    <p v-if="!trace" class="muted">Cargando…</p>
    <p v-else-if="!shown.length" class="small muted">{{ filtering ? 'Ninguna llamada cumple los filtros.' : calls.length ? '' : UNTRACKED_TEXT }}</p>
    <ul v-else class="calls">
      <template v-for="e in shown" :key="e.kind === 'call' ? callKey(e.call) : `t${e.block.executionId}`">
        <CallRow
          v-if="e.kind === 'call'"
          :call="e.call"
          :story="story"
          :chat="chat"
          :busy="busy"
          :focus-nonce="focusOf(callKey(e.call))"
          :task="task"
          :hosts-integration="callKey(e.call) === integrationHost"
          :integration-open="integrationOpen"
          @focused="handledFocus = $event"
          @changed="emit('changed')"
          @chat="emit('chat', $event)"
          @finished="emit('finished')"
        />
        <li v-else class="call task-block">
          <div class="row head">
            <span>⚙</span>
            <strong>{{ blockTitle(e.block) }}</strong>
            <span class="small muted">{{ dateTime(e.block.startedAt) }}</span>
            <span class="small">{{ e.block.calls.length }} {{ e.block.calls.length === 1 ? 'llamada' : 'llamadas' }} · {{ costText(e.block.cost) }}</span>
            <span v-if="e.block.running" class="badge accent">en curso</span>
            <span v-if="e.block.pending" class="badge bad">{{ e.block.pending }} pendiente{{ e.block.pending === 1 ? '' : 's' }}</span>
            <button class="small" @click="emit('open-execution', { executionId: e.block.executionId, taskId: e.block.taskId })">Abrir en Tasks</button>
          </div>
        </li>
      </template>
    </ul>

    <div v-if="task && integrationBox" ref="boxEl" class="card stack">
      <strong>Integración en {{ task.base_ref || 'el destino' }}</strong>
      <CallIntegrationActions :story="story" :task="task" @changed="emit('changed')" />
    </div>

    <div v-if="chat && !chatHosted" class="card stack">
      <button class="link" @click="showChat = !showChat">{{ showChat ? '▾' : '▸' }} Conversación de elaboración</button>
      <CallChatComposer v-if="showChat" :story="story" :chat="chat" @chat="emit('chat', $event)" @changed="emit('changed')" @finished="emit('finished')" />
    </div>
  </div>
</template>

<style scoped>
.calls { list-style: none; padding: 0; margin: 0; }
.filters { gap: 12px; flex-wrap: wrap; align-items: center; }
.task-block { margin-bottom: 8px; }
.task-block .head { gap: 8px; flex-wrap: wrap; align-items: center; }
</style>
