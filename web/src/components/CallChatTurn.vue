<script setup lang="ts">
import { draftNote, messageStatusLabel, referenceText, toolLabel, verificationLabel } from '../elaboration'
import { dateTime, modelLabel } from '../format'
import type { ChatDraftView, ChatMessageView } from '../types'
import Markdown from './Markdown.vue'

// The messages of one turn of the elaboration: what the user asked and what
// the assistant answered, as the call of the turn received and produced them.
const props = defineProps<{ messages: ChatMessageView[]; drafts?: ChatDraftView[] }>()

// Version a message's proposal was saved as; old drafts have none.
const noteOf = (id: string) => draftNote(props.drafts, id)
</script>

<template>
  <div class="stack">
    <div v-for="m in messages" :key="m.id" class="msg" :class="m.role">
      <div class="card stack">
        <div class="row spread small muted">
          <span><strong>{{ m.role === 'user' ? 'Tú' : 'Asistente' }}</strong> · {{ dateTime(m.created_at) }}</span>
          <span v-if="m.role === 'assistant'" class="row">
            <span>{{ toolLabel[m.tool ?? ''] ?? m.tool }} · {{ modelLabel(m.model_used || m.model_requested) }}</span>
            <span class="badge" :class="{ ok: m.status === 'done', bad: m.status === 'failed', warn: m.status === 'cancelled' }">{{ messageStatusLabel[m.status] ?? m.status }}</span>
          </span>
        </div>
        <template v-if="m.role === 'user'"><Markdown :source="m.content_md" /></template>
        <template v-else-if="m.output">
          <Markdown :source="m.output.reply_md" />
          <div class="small">
            <span class="badge" :class="{ ok: m.output.verification.status === 'verified', warn: m.output.verification.status === 'partial', bad: m.output.verification.status === 'not_possible' }">{{ verificationLabel[m.output.verification.status] }}</span>
            <span v-if="m.output.verification.note" class="muted"> {{ m.output.verification.note }}</span>
          </div>
          <ul v-if="m.output.references.length" class="small refs">
            <li v-for="(r, i) in m.output.references" :key="i"><span class="badge">{{ r.kind }}</span> <span class="mono">{{ referenceText(r) }}</span><span v-if="r.note" class="muted"> — {{ r.note }}</span></li>
          </ul>
          <div class="classes small">
            <div v-if="m.output.classification.confirmed.length"><strong>Confirmado</strong><ul><li v-for="(c, i) in m.output.classification.confirmed" :key="i">{{ c }}</li></ul></div>
            <div v-if="m.output.classification.suggestions.length"><strong>Sugerencias</strong><ul><li v-for="(c, i) in m.output.classification.suggestions" :key="i">{{ c }}</li></ul></div>
            <div v-if="m.output.classification.open_questions.length"><strong>Preguntas abiertas</strong><ul><li v-for="(c, i) in m.output.classification.open_questions" :key="i">{{ c }}</li></ul></div>
          </div>
          <template v-if="m.output.draft_md">
            <div v-if="noteOf(m.id).kind === 'saved'" class="small muted">Guardada como v{{ (noteOf(m.id) as { version: number }).version }}</div>
            <details v-else class="small"><summary class="muted">Propuesta de redacción sin aplicar</summary><Markdown :source="m.output.draft_md" /></details>
          </template>
        </template>
        <div v-else-if="m.status === 'pending' || m.status === 'running'" class="row small"><span class="pulse" /> {{ m.status === 'pending' ? 'Esperando a un runner…' : 'El asistente está leyendo el código y respondiendo…' }}</div>
        <div v-if="m.error" class="alert bad small">{{ m.error }}</div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.msg.user .card { border-left: 3px solid var(--accent); }
.refs, .classes ul { margin: 4px 0; padding-left: 18px; }
.classes { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 12px; }
.pulse { width: 10px; height: 10px; border-radius: 50%; background: var(--accent); animation: pulse 1.4s ease-in-out infinite; }
@keyframes pulse { 50% { opacity: .3; } }
@media (prefers-reduced-motion: reduce) { .pulse { animation: none; } }
</style>
