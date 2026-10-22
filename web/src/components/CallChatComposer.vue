<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { api } from '../api'
import { useIdempotencyKey } from '../composables/idempotencyKey'
import {
  activeTurn,
  elaborationMessage,
  adjustPrefix,
  canRunWith,
  canUpdateSkill,
  isLongHistory,
  skillSourceLabel,
  retryable,
  sendBlock,
} from '../elaboration'
import { dateTime } from '../format'
import { useSession } from '../stores/session'
import type { StoryChatView, StoryView } from '../types'
import ElaborationDraft from './ElaborationDraft.vue'
import MarkdownEditor from './MarkdownEditor.vue'
import ModelPicker from './ModelPicker.vue'

// The next message of the conversation: the prompt in force, the draft of the
// story and the box that sends the next call.
const props = defineProps<{ story: StoryView; chat: StoryChatView }>()
// Every call answers with the whole conversation.
const emit = defineEmits<{ chat: [StoryChatView]; changed: []; finished: [] }>()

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
const showSkill = ref(false)
const overrideText = ref('')
const editingOverride = ref(false)

// The picker follows the conversation until the user changes it.
watch(() => [props.chat.tool, props.chat.model] as const, ([t, m]) => { tool.value = t; model.value = m })

const systemMessages = computed(() => props.chat.messages.filter((m) => m.role === 'system'))
const turn = computed(() => activeTurn(props.chat))
const failed = computed(() => retryable(props.chat))
const switching = computed(() => tool.value !== props.chat.tool || model.value !== props.chat.model)
// A plan or review run shares the checkout; the turn itself is not one.
const otherRun = computed(() => !!props.story.active_run && props.story.active_run.kind !== 'elaborate')
const block = computed(() =>
  sendBlock({ chat: props.chat, text: text.value, runnable: canRunWith(cfg, tool.value, model.value), otherRunActive: otherRun.value }),
)

async function act(fn: () => Promise<StoryChatView>) {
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
  const v = await api.postChatMessage(props.story.id, await sendKey.ensure(), { content_md: elaborationMessage(text.value, mode.value), tool: tool.value, model: model.value })
  text.value = ''
  await sendKey.refresh()
  return v
})
const retry = () => act(async () => {
  const v = await api.retryChatMessage(props.story.id, failed.value!.id, await retryKey.ensure(), { tool: tool.value, model: model.value })
  await retryKey.refresh()
  return v
})
const cancel = () => act(() => api.cancelChatMessage(props.story.id, turn.value!.id))
const updateSkill = () => act(() => api.setChatSkill(props.story.id, { update_to_version: props.chat.prompt.latest_version }))
const clearOverride = () => act(() => api.setChatSkill(props.story.id, { clear_override: true }))
const saveOverride = () => act(async () => {
  const v = await api.setChatSkill(props.story.id, { override_md: overrideText.value })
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
          <span class="muted"> · {{ skillSourceLabel[chat.prompt.source] ?? chat.prompt.source }}</span>
          <span v-if="chat.prompt.overridden" class="badge warn" style="margin-left: 6px">sustituto</span>
        </div>
        <div class="row">
          <button v-if="canUpdateSkill(chat)" class="small" :disabled="acting" @click="updateSkill">Actualizar a v{{ chat.prompt.latest_version }}</button>
          <button class="small link" @click="showSkill = !showSkill">{{ showSkill ? 'Ocultar prompt' : 'Ver prompt' }}</button>
        </div>
      </div>
      <template v-if="showSkill">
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
    <details v-if="systemMessages.length" class="small muted">
      <summary>Avisos de la conversación ({{ systemMessages.length }})</summary>
      <div v-for="m in systemMessages" :key="m.id">{{ m.content_md }} · {{ dateTime(m.created_at) }}</div>
    </details>

    <ElaborationDraft ref="draftEditor" v-if="chat.draft || !chat.read_only" :story="story" :chat="chat" @chat="emit('chat', $event)" @changed="emit('changed')" @adjust="askAdjust" @finished="emit('finished')" />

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
.prompt { max-height: 320px; overflow: auto; white-space: pre-wrap; }
textarea { width: 100%; box-sizing: border-box; }
</style>
