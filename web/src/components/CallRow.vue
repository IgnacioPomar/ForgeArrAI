<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { api } from '../api'
import {
  askFlags, callKey, callTitle, integrationRowOpen, chatTurn, findingsEditable, pendingText, phaseIcon, skillText, readOnlyBadge, resultText, sourceText, statusText, statusTone, turnSeqOf,
} from '../callList'
import { dateTime } from '../format'
import {
  costText, durationText, phaseLabel, skillBlobSha, refEntries, roleLabel, tokensText, transcriptTarget,
} from '../trace'
import type { StoryChatView, StoryView, SkillBlobView, ExecutionView, TraceCall } from '../types'
import CallChatComposer from './CallChatComposer.vue'
import CallChatTurn from './CallChatTurn.vue'
import CallFindings from './CallFindings.vue'
import CallIntegrationActions from './CallIntegrationActions.vue'
import CallQuestions from './CallQuestions.vue'
import ExecutionPausePanel from './ExecutionPausePanel.vue'
import Transcript from './Transcript.vue'

// One call of the list: closed, a line with what it cost; open, what it was
// sent, what it produced and, while it waits for a person, the actions.
// Without a story (the page of a task) only the calls of a task can be shown; the task
// lets a pause be answered from its call. The row that hosts the integration
// of the story (its latest call or operation) carries its actions.
const props = defineProps<{ call: TraceCall; story?: StoryView; chat: StoryChatView | null; busy: boolean; focusNonce?: number; task?: ExecutionView | null; hostsIntegration?: boolean; integrationOpen?: boolean }>()
const emit = defineEmits<{ changed: []; chat: [StoryChatView]; finished: []; 'task-changed': [task: ExecutionView]; focused: [nonce: number] }>()

const c = computed(() => props.call)
const manual = ref<boolean | null>(null)
// Pending and running calls come open: they are what the user looks for.
const open = computed(() => integrationRowOpen(c.value, manual.value, !!props.hostsIntegration, !!props.integrationOpen))
const el = ref<HTMLElement>()
const showTranscript = ref(false)
const prompt = ref<SkillBlobView | string>()

watch(() => props.focusNonce, async (n) => {
  if (!n) return
  manual.value = true
  emit('focused', n)
  await nextTick()
  el.value?.scrollIntoView({ block: 'center', behavior: 'smooth' })
}, { immediate: true })

const latestPlan = computed(() => props.story?.plans.at(-1)?.version ?? 0)
const isOperation = computed(() => c.value.kind === 'operation')
const turn = computed(() => (c.value.phase === 'elaboration' ? chatTurn(props.chat?.messages ?? [], turnSeqOf(c.value)) : []))
const askRound = computed(() => (c.value.phase === 'plan' && c.value.role === 'planner' ? c.value.round : undefined))
// The answers freeze with the call; notes and the next round stay with the latest plan.
const ask = computed(() => askFlags(c.value, latestPlan.value))
const reviews = computed(() => {
  const mine = (props.story?.reviews ?? []).filter((r) => (c.value.role === 'reviewer' ? r.id === c.value.result?.id || r.run_id === c.value.run_id : r.source === 'policy' && r.run_id === c.value.run_id))
  // Triage can change until the finding goes in a round; only older versions are fixed.
  return mine.map((r) => ({ review: r, editable: findingsEditable(r, latestPlan.value) }))
})
const hosts = computed(() => c.value.pending?.kind === 'chat' && !!props.chat)
const live = computed(() => c.value.status === 'running' || showTranscript.value)
const target = computed(() => transcriptTarget(c.value))
const refs = computed(() => refEntries(c.value.input_refs))
const template = computed(() => skillBlobSha(c.value.links?.prompt))
const roleClass = computed(() => (c.value.role === 'adversary' ? 'warn' : c.value.role === 'resolver' ? 'info' : ''))

async function toggleSkill() {
  if (prompt.value) {
    prompt.value = undefined
    return
  }
  prompt.value = 'cargando…'
  try {
    prompt.value = await api.skillBlob(template.value)
  } catch (e) {
    prompt.value = e instanceof Error ? e.message : String(e)
  }
}
</script>

<template>
  <li ref="el" class="call" :class="{ pending: !!c.pending }" :data-call="callKey(c)">
    <div class="row head" @click="manual = !open">
      <span class="muted">{{ open ? '▾' : '▸' }}</span>
      <span :title="phaseLabel(c.phase)">{{ phaseIcon(c.phase) }}</span>
      <span class="badge" :class="roleClass">{{ roleLabel(c.role) }}</span>
      <span class="small mono">{{ c.model || c.provider || '—' }}</span>
      <span class="small muted">{{ dateTime(c.started_at) }}</span>
      <span class="badge" :class="statusTone(c)">{{ statusText(c) }}<template v-if="c.error_kind && c.status !== 'succeeded'"> · {{ c.error_kind }}</template></span>
      <template v-if="!isOperation">
        <span class="small">{{ costText(c.cost_usd) }}</span>
        <span class="small" :title="'≈ contenido que entra y sale (método ' + (c.est_method || '—') + '), no tokens facturados'">{{ tokensText(c.tokens) }}</span>
        <span class="small muted">{{ durationText(c.duration_ms) }}<template v-if="c.num_turns != null"> · {{ c.num_turns }} turnos</template></span>
      </template>
      <span v-if="c.pending" class="badge bad" :title="pendingText(c.pending)">pendiente</span>
    </div>

    <div v-if="open" class="card stack body">
      <div class="row spread">
        <strong>{{ callTitle(c) }}</strong>
        <span v-if="readOnlyBadge(c, !!hostsIntegration)" class="badge" title="Respondida o superada: las respuestas y notas no se editan">solo lectura</span>
      </div>
      <div v-if="c.pending" class="alert bad small">Espera a una persona: {{ pendingText(c.pending) }}.</div>

      <dl v-if="!isOperation" class="kv small">
        <dt>Prompt</dt>
        <dd>
          <span class="mono">{{ skillText(c) }}</span>
          <template v-if="template"> · <a href="#" @click.prevent="toggleSkill">plantilla {{ template.slice(0, 10) }}</a></template>
        </dd>
        <template v-if="c.skill_ref"><dt>Skill</dt><dd class="mono">{{ c.skill_ref }}</dd></template>
        <template v-if="c.source"><dt>Origen</dt><dd>{{ sourceText(c) }}</dd></template>
        <template v-if="c.session"><dt>Sesión</dt><dd class="mono">{{ c.session }}<template v-if="c.fallback"> · cayó a sesión nueva</template></dd></template>
        <template v-if="resultText(c.result)"><dt>Resultado</dt><dd>{{ resultText(c.result) }}</dd></template>
        <template v-if="c.round != null"><dt>Ronda</dt><dd>{{ c.round }}</dd></template>
      </dl>
      <template v-if="prompt">
        <pre v-if="typeof prompt === 'string'" class="small">{{ prompt }}</pre>
        <pre v-else class="mono small prompt">{{ prompt.content }}</pre>
      </template>
      <div v-if="c.cli_reported" class="small muted">caché: {{ c.tokens.cache_read_tokens }} leídos · {{ c.tokens.cache_creation_tokens }} creados</div>
      <dl v-if="refs.length" class="small">
        <template v-for="r in refs" :key="r.key">
          <dt class="muted" style="display: inline">{{ r.key }}:</dt>
          <dd class="mono" style="display: inline; margin: 0 8px 0 4px">{{ r.value }}</dd>
        </template>
      </dl>

      <CallIntegrationActions v-if="story && task && hostsIntegration" :story="story" :task="task" @changed="emit('changed')" />

      <ExecutionPausePanel v-if="c.pending?.kind === 'task_pause' && task" :task="task" @changed="emit('task-changed', $event)" />

      <CallChatTurn v-if="turn.length" :messages="turn" />
      <CallChatComposer v-if="story && hosts" :story="story" :chat="chat!" @chat="emit('chat', $event)" @changed="emit('changed')" @finished="emit('finished')" />

      <CallQuestions v-if="story && askRound != null" :story="story" :busy="busy" :round="askRound" :editable="ask.editable" :current="ask.current" @changed="emit('changed')" />
      <div v-for="r in story ? reviews : []" :key="r.review.run_id + (r.review.id ?? '')" class="stack">
        <h4>{{ r.review.source === 'policy' ? 'Política de selección del plan' : 'Revisión del plan' }} v{{ r.review.plan_version }}</h4>
        <CallFindings :story="story!" :review="r.review" :busy="busy" :editable="r.editable" @changed="emit('changed')" />
      </div>

      <div v-if="c.run_id" class="small"><router-link :to="`/runs/${c.run_id}`">Ejecución {{ c.run_id }}</router-link></div>
      <template v-if="!isOperation">
        <Transcript v-if="live && target.attempt" :attempt="target.attempt" />
        <Transcript v-else-if="live && c.run_id" :run-id="c.run_id" />
        <div v-else-if="c.run_id || target.attempt"><button class="small" @click="showTranscript = true">Ver la transcripción</button></div>
      </template>
    </div>
  </li>
</template>

<style scoped>
.call { margin-bottom: 8px; list-style: none; }
.head { gap: 8px; flex-wrap: wrap; align-items: center; cursor: pointer; }
.call.pending > .head { font-weight: 600; }
.body { margin-top: 4px; }
.prompt { white-space: pre-wrap; max-height: 20em; overflow: auto; }
h4 { margin: 0; }
</style>
