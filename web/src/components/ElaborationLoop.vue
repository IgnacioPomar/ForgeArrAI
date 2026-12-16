<script setup lang="ts">
import { computed, ref } from 'vue'
import { api } from '../api'
import { useIdempotencyKey } from '../composables/idempotencyKey'
import { activeTurn, buildTurns, canRunWith, elaborationMessage, messageStatusLabel, requestText, retryable, sendBlock } from '../elaboration'
import { useSession } from '../stores/session'
import type { StoryChatView, StoryView } from '../types'
import DiffView from './DiffView.vue'
import Markdown from './Markdown.vue'

// The loop of proposals: each finished turn with the version it was saved as,
// its differences and its questions, and the box that asks for the next one.
const props = defineProps<{ story: StoryView; chat: StoryChatView }>()
// Every call answers with the whole conversation.
const emit = defineEmits<{ chat: [StoryChatView]; changed: [] }>()

const cfg = useSession().config!
const sendKey = useIdempotencyKey()
const retryKey = useIdempotencyKey()
const text = ref('')
const error = ref('')
const acting = ref(false)

const turns = computed(() => buildTurns(props.chat, props.story.versions))
const running = computed(() => activeTurn(props.chat))
const failed = computed(() => retryable(props.chat))
const otherRun = computed(() => !!props.story.active_run && props.story.active_run.kind !== 'elaborate')
const block = computed(() =>
  sendBlock({ chat: props.chat, text: text.value, runnable: canRunWith(cfg, props.chat.tool, props.chat.model), otherRunActive: otherRun.value }),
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

const send = () => {
  if (block.value || acting.value) return
  return act(async () => {
    const v = await api.postChatMessage(props.story.id, await sendKey.ensure(), {
      content_md: elaborationMessage(text.value, 'improve'),
      tool: props.chat.tool,
      model: props.chat.model,
    })
    text.value = ''
    await sendKey.refresh()
    return v
  })
}
const retry = () => act(async () => {
  const v = await api.retryChatMessage(props.story.id, failed.value!.id, await retryKey.ensure(), { tool: props.chat.tool, model: props.chat.model })
  await retryKey.refresh()
  return v
})
const cancel = () => act(() => api.cancelChatMessage(props.story.id, running.value!.id))
</script>

<template>
  <div class="stack">
    <div v-if="chat.read_only" class="alert warn">La historia está cerrada: la conversación es de solo lectura.</div>

    <details v-for="(t, i) in turns" :key="t.reply.id" class="card turn" :open="i === turns.length - 1">
      <summary>
        <strong>{{ requestText(t.request?.content_md ?? '') || 'Elaboración inicial' }}</strong>
        <span class="muted small"> · {{ messageStatusLabel[t.reply.status] ?? t.reply.status }}</span>
        <span v-if="t.version" class="badge" style="margin-left: 6px">v{{ t.version }}</span>
      </summary>
      <div class="stack">
        <Markdown v-if="t.reply.output?.reply_md" :source="t.reply.output.reply_md" />
        <template v-if="t.reply.status === 'done'">
          <template v-if="t.version">
            <p class="small">Guardada como v{{ t.version }}</p>
            <DiffView :before="t.before" :after="t.after" />
          </template>
          <p v-else class="muted">No ha propuesto cambios en el texto.</p>
          <div v-if="t.questions.length">
            <h4>Preguntas</h4>
            <ol>
              <li v-for="(q, j) in t.questions" :key="j">{{ q }}</li>
            </ol>
          </div>
        </template>
        <p v-else-if="t.reply.status === 'pending' || t.reply.status === 'running'" class="muted">Trabajando en la propuesta…</p>
        <div v-else class="alert bad">
          {{ messageStatusLabel[t.reply.status] }}<template v-if="t.reply.error">: {{ t.reply.error }}</template>
        </div>
      </div>
    </details>

    <div v-if="error" class="alert bad">{{ error }}</div>

    <div class="card stack">
      <textarea v-model="text" rows="4" :disabled="chat.read_only" placeholder="Indica qué desarrollar, qué cambiar o qué quieres preguntar…" />
      <div class="row spread">
        <router-link :to="`/stories/${story.id}`">Volver a la historia</router-link>
        <div class="row">
          <span v-if="running" class="muted small">Turno en curso…</span>
          <button v-if="running" class="danger" :disabled="acting" @click="cancel">Cancelar turno</button>
          <button v-if="failed && !running && !chat.read_only" :disabled="acting || otherRun || !canRunWith(cfg, chat.tool, chat.model)" @click="retry">Reintentar</button>
          <button v-if="!chat.read_only" class="primary" :disabled="acting || !!block" :title="block" @click="send">Enviar</button>
        </div>
      </div>
      <div v-if="block && text.trim()" class="small muted">{{ block }}</div>
    </div>
  </div>
</template>

<style scoped>
textarea { width: 100%; box-sizing: border-box; }
summary { cursor: pointer; }
</style>
