<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { api } from '../api'
import { useIdempotencyKey } from '../composables/idempotencyKey'
import {
  activeTurn,
  elaborationMessage,
  adjustPrefix,
  canRunWith,
  canUpdatePrompt,
  isLongHistory,
  messageStatusLabel,
  promptSourceLabel,
  referenceText,
  retryable,
  sendBlock,
  toolLabel,
  verificationLabel,
} from '../elaboration'
import { dateTime, modelLabel } from '../format'
import { useSession } from '../stores/session'
import { forTurn } from '../trace'
import type { IdeaChatView, IdeaTraceView, IdeaView } from '../types'
import CallBreakdown from './CallBreakdown.vue'
import ElaborationDraft from './ElaborationDraft.vue'
import Markdown from './Markdown.vue'
import MarkdownEditor from './MarkdownEditor.vue'
import ModelPicker from './ModelPicker.vue'

const props = defineProps<{ idea: IdeaView; chat: IdeaChatView; trace?: IdeaTraceView | null }>()
const shownCalls = ref<Record<string, boolean>>({})
const turnCalls = (seq: number) => forTurn(props.trace?.calls ?? [], seq)
// Every call answers with the whole conversation.
const emit = defineEmits<{ chat: [IdeaChatView]; changed: []; finished: [] }>()

const cfg = useSession().config!
const sendKey = useIdempotencyKey()
const retryKey = useIdempotencyKey()
const text = ref('')
const mode = ref<'reply' | 'improve'>('improve')
const draftEditor = ref<InstanceType<typeof ElaborationDraft>>()
const tool = ref(props.chat.tool)
const model = ref(props.chat.model)
const error = ref('')
const acting = ref(false)
const showPrompt = ref(false)
const overrideText = ref('')
const editingOverride = ref(false)

// The picker follows the conversation until the user changes it.
watch(() => [props.chat.tool, props.chat.model] as const, ([t, m]) => { tool.value = t; model.value = m })

const turn = computed(() => activeTurn(props.chat))
const failed = computed(() => retryable(props.chat))
const switching = computed(() => tool.value !== props.chat.tool || model.value !== props.chat.model)
// A plan or review run shares the checkout; the turn itself is not one.
const otherRun = computed(() => !!props.idea.active_run && props.idea.active_run.kind !== 'elaborate')
const block = computed(() =>
  sendBlock({ chat: props.chat, text: text.value, runnable: canRunWith(cfg, tool.value, model.value), otherRunActive: otherRun.value }),
)

async function act(fn: () => Promise<IdeaChatView>) {
  error.value = ''
  acting.value = true
  try {
    emit('chat', await fn())
    emit('changed')
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    acting.value = false
  }
}

const send = () => act(async () => {
  await draftEditor.value?.ensureDraft()
  const v = await api.postChatMessage(props.idea.id, await sendKey.ensure(), { content_md: elaborationMessage(text.value, mode.value), tool: tool.value, model: model.value })
  text.value = ''
  await sendKey.refresh()
  return v
})
const retry = () => act(async () => {
  const v = await api.retryChatMessage(props.idea.id, failed.value!.id, await retryKey.ensure(), { tool: tool.value, model: model.value })
  await retryKey.refresh()
  return v
})
const cancel = () => act(() => api.cancelChatMessage(props.idea.id, turn.value!.id))
const updatePrompt = () => act(() => api.setChatPrompt(props.idea.id, { update_to_version: props.chat.prompt.latest_version }))
const clearOverride = () => act(() => api.setChatPrompt(props.idea.id, { clear_override: true }))
const saveOverride = () => act(async () => {
  const v = await api.setChatPrompt(props.idea.id, { override_md: overrideText.value })
  editingOverride.value = false
  return v
})
const messageBox = ref<HTMLTextAreaElement>()
// Leads the user to the message box, ready to say what to adjust.
async function askAdjust() {
  mode.value = 'improve'
  if (!text.value.includes(adjustPrefix)) text.value = text.value.trim() ? `${text.value.trimEnd()}\n\n${adjustPrefix}` : adjustPrefix
  await nextTick()
  messageBox.value?.scrollIntoView({ block: 'center', behavior: 'smooth' })
  messageBox.value?.focus()
  messageBox.value?.setSelectionRange(text.value.length, text.value.length)
}
function startOverride() {
  overrideText.value = props.chat.prompt.content
  editingOverride.value = true
}
</script>

<template>
  <div class="stack">
    <div class="card stack">
      <div class="row spread">
        <div class="small">
          Prompt: <span class="mono">{{ chat.prompt.key }}@v{{ chat.prompt.version }}</span>
          <span class="muted"> · {{ promptSourceLabel[chat.prompt.source] ?? chat.prompt.source }}</span>
          <span v-if="chat.prompt.overridden" class="badge warn" style="margin-left: 6px">sustituto</span>
        </div>
        <div class="row">
          <button v-if="canUpdatePrompt(chat)" class="small" :disabled="acting" @click="updatePrompt">Actualizar a v{{ chat.prompt.latest_version }}</button>
          <button class="small link" @click="showPrompt = !showPrompt">{{ showPrompt ? 'Ocultar prompt' : 'Ver prompt' }}</button>
        </div>
      </div>
      <template v-if="showPrompt">
        <template v-if="editingOverride">
          <p class="small muted">El texto sustituye al prompt fijado solo en esta historia; las demás no cambian.</p>
          <MarkdownEditor v-model="overrideText" :rows="14" />
          <div class="row">
            <button class="primary" :disabled="acting || !overrideText.trim()" @click="saveOverride">Guardar sustituto</button>
            <button @click="editingOverride = false">Cancelar</button>
          </div>
        </template>
        <template v-else>
          <pre class="json prompt">{{ chat.prompt.content }}</pre>
          <div v-if="!chat.read_only" class="row">
            <button class="small" :disabled="acting" @click="startOverride">Sustituir para esta historia</button>
            <button v-if="chat.prompt.overridden" class="small" :disabled="acting" @click="clearOverride">Quitar sustituto</button>
          </div>
        </template>
      </template>
    </div>

    <div v-if="!chat.has_code" class="alert warn">Esta historia no tiene repositorio: el asistente no puede contrastarla con el código y lo indicará.</div>
    <div v-if="isLongHistory(chat)" class="alert warn">La conversación es larga: cada turno sin sesión reenvía el historial completo y cuesta más.</div>
    <div v-if="chat.read_only" class="alert warn">La historia está cerrada: la conversación es de solo lectura.</div>

    <p v-if="!chat.messages.length" class="muted">La IA usará el cuerpo de la historia que aparece abajo. Escribe solo lo que quieres que desarrolle, mejore o responda.</p>
    <div v-for="m in chat.messages" :key="m.id" class="msg" :class="m.role">
      <template v-if="m.role === 'system'">
        <div class="small muted">{{ m.content_md }} · {{ dateTime(m.created_at) }}</div>
      </template>
      <div v-else class="card stack">
        <div class="row spread small muted">
          <span><strong>{{ m.role === 'user' ? 'Tú' : 'Asistente' }}</strong> · {{ dateTime(m.created_at) }}</span>
          <span v-if="m.role === 'assistant'" class="row">
            <span>{{ toolLabel[m.tool ?? ''] ?? m.tool }} · {{ modelLabel(m.model_used || m.model_requested) }}</span>
            <span class="badge" :class="{ ok: m.status === 'done', bad: m.status === 'failed', warn: m.status === 'cancelled' }">{{ messageStatusLabel[m.status] ?? m.status }}</span>
            <router-link v-if="m.run_id" :to="`/runs/${m.run_id}`">Ver transcript</router-link>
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
          <div v-if="m.output.draft_md" class="small muted">Incluye una propuesta de redacción de la historia.</div>
        </template>
        <div v-else-if="m.status === 'pending' || m.status === 'running'" class="row small"><span class="pulse" /> {{ m.status === 'pending' ? 'Esperando a un runner…' : 'El asistente está leyendo el código y respondiendo…' }}</div>
        <div v-if="m.error" class="alert bad small">{{ m.error }}</div>
        <div v-if="m.role === 'assistant' && trace && m.status !== 'pending'" class="small">
          <button class="small link" @click="shownCalls[m.id] = !shownCalls[m.id]">{{ shownCalls[m.id] ? '▾' : '▸' }} Llamada del turno</button>
          <CallBreakdown v-if="shownCalls[m.id]" :calls="turnCalls(m.seq)" />
        </div>
      </div>
    </div>

    <ElaborationDraft ref="draftEditor" v-if="chat.draft || !chat.read_only" :idea="idea" :chat="chat" @chat="emit('chat', $event)" @changed="emit('changed')" @adjust="askAdjust" @finished="emit('finished')" />

    <div v-if="error" class="alert bad">{{ error }}</div>

    <div v-if="!chat.read_only" class="card stack">
      <label class="field">Qué quieres pedir a la IA
        <select v-model="mode" :disabled="acting || chat.busy">
          <option value="improve">Desarrollar o mejorar el borrador</option>
          <option value="reply">Responder sin cambiar el borrador</option>
        </select>
      </label>
      <p class="small muted">Se enviará el cuerpo del editor junto con tu mensaje. Los cambios del editor se guardan antes de enviarlo.</p>
      <textarea ref="messageBox" v-model="text" rows="4" placeholder="Indica qué desarrollar, qué cambiar o qué quieres preguntar…" :disabled="acting || chat.busy" />
      <div class="row spread">
        <div class="row">
          <ModelPicker v-model:tool="tool" v-model:model="model" :config="cfg" :disabled="chat.busy" />
          <span v-if="switching" class="small muted" title="El contexto viaja en el prompt; se pierde la sesión del proveedor">cambia de modelo: se reenvía el historial</span>
        </div>
        <div class="row">
          <button v-if="turn" class="danger" :disabled="acting" @click="cancel">Cancelar turno</button>
          <button v-if="failed && !turn" :disabled="acting || !canRunWith(cfg, tool, model) || otherRun" @click="retry">Reintentar</button>
          <button class="primary" :disabled="acting || !!block" :title="block" @click="send">Enviar</button>
        </div>
      </div>
      <div v-if="block && text.trim()" class="small muted">{{ block }}</div>
    </div>
  </div>
</template>

<style scoped>
.msg.user .card { border-left: 3px solid var(--accent); }
.refs, .classes ul { margin: 4px 0; padding-left: 18px; }
.classes { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 12px; }
.prompt { max-height: 320px; overflow: auto; white-space: pre-wrap; }
textarea { width: 100%; box-sizing: border-box; }
.pulse { width: 10px; height: 10px; border-radius: 50%; background: var(--accent); animation: pulse 1.4s ease-in-out infinite; }
@keyframes pulse { 50% { opacity: .3; } }
@media (prefers-reduced-motion: reduce) { .pulse { animation: none; } }
</style>
