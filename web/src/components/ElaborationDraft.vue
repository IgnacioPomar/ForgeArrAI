<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api'
import { draftBlock, draftState, incomingDraftAction } from '../elaboration'
import { dateTime } from '../format'
import type { StoryChatView, StoryView } from '../types'
import DiffView from './DiffView.vue'
import MarkdownEditor from './MarkdownEditor.vue'

const props = defineProps<{ story: StoryView; chat: StoryChatView }>()
// adjust: ask the assistant to rework the draft; finished: the story was saved.
const emit = defineEmits<{ chat: [StoryChatView]; changed: []; adjust: []; finished: [] }>()

const storyText = computed(() => props.story.versions.find((v) => v.version === props.story.current_version)?.body_md ?? '')
const edited = ref(props.chat.draft?.content_md ?? storyText.value)
const showDiff = ref(true)
const acting = ref(false)
const error = ref('')
const notice = ref('')

// The draft the editor was last loaded from. A new draft (the assistant's or
// another save) replaces the editor only if it holds no edits of its own;
// otherwise the user chooses.
let loaded = props.chat.draft?.content_md ?? storyText.value
const incoming = ref<string | null>(null)
function load(text: string) {
  loaded = text
  edited.value = text
  incoming.value = null
}
watch(() => [props.chat.draft?.id, storyText.value], () => {
  const next = props.chat.draft?.content_md ?? storyText.value
  if (incomingDraftAction(loaded, edited.value, next) === 'load') load(next)
  else incoming.value = next
})

const state = computed(() => draftState(storyText.value, props.chat.draft?.content_md, edited.value))
const block = computed(() => draftBlock(props.chat, edited.value, state.value))

// The id of the draft that holds the edited text, saving it if needed.
async function ensureDraft(): Promise<string> {
  if (!edited.value.trim()) throw new Error('La redacción está vacía.')
  if (!state.value.unsaved && props.chat.draft) return props.chat.draft.id
  const v = await api.saveChatDraft(props.story.id, edited.value)
  emit('chat', v)
  return v.draft!.id
}

async function act(fn: () => Promise<void>) {
  error.value = ''
  notice.value = ''
  acting.value = true
  try {
    await fn()
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    acting.value = false
  }
}

async function apply(): Promise<void> {
  const id = await ensureDraft()
  const v = await api.applyChatDraft(props.story.id, id, props.story.current_version)
  notice.value = `Aplicada como versión ${v.current_version}. Las versiones anteriores se conservan y no se ha planificado nada.`
  emit('changed')
}
const applyDraft = () => act(apply)
// Applies the text if it differs from the story and leaves the story as a
// draft: planning stays a separate action.
const saveStory = () => act(async () => {
  if (state.value.changesStory) await apply()
  emit('finished')
})
const adjust = () => act(async () => {
  await ensureDraft()
  emit('adjust')
})
const saveDraft = () => act(async () => {
  await ensureDraft()
  notice.value = 'Borrador guardado.'
})
defineExpose({ ensureDraft })
</script>

<template>
  <div class="card stack">
    <div class="row spread">
      <strong>Redacción de la historia</strong>
      <span v-if="chat.draft" class="small muted">
        {{ chat.draft.source === 'ai' ? 'propuesta del asistente' : 'editada por ti' }} · {{ dateTime(chat.draft.created_at) }}
        <template v-if="chat.draft.applied_version"> · aplicada como v{{ chat.draft.applied_version }}</template>
      </span>
    </div>
    <p v-if="!chat.draft && chat.read_only" class="muted">La conversación no llegó a proponer una redacción.</p>
    <p v-else-if="!chat.draft" class="small muted">Este es el cuerpo guardado de la historia. Puedes editarlo o pedir a la IA que lo desarrolle con las indicaciones de tu mensaje.</p>
    <template v-if="!chat.read_only || chat.draft">
      <MarkdownEditor v-model="edited" :rows="14" placeholder="Texto completo de la historia" />
      <div class="row">
        <label class="small row"><input v-model="showDiff" type="checkbox" /> Ver cambios respecto a v{{ story.current_version }}</label>
      </div>
      <DiffView v-if="showDiff && state.changesStory" :before="storyText" :after="edited" />
      <p v-else-if="showDiff" class="small muted">Sin cambios respecto a la versión actual.</p>
    </template>
    <div v-if="incoming !== null" class="alert warn small stack">
      <span>Hay una redacción nueva y tienes cambios sin guardar en el editor.</span>
      <span class="row">
        <button class="small" @click="load(incoming!)">Usar la nueva</button>
        <button class="small" @click="incoming = null">Conservar la mía</button>
      </span>
    </div>
    <div v-if="error" class="alert bad">{{ error }}</div>
    <div v-if="notice" class="alert ok small">{{ notice }}</div>
    <div v-if="!chat.read_only" class="row">
      <button :disabled="acting || chat.busy || !edited.trim()" @click="saveDraft">Guardar borrador</button>
      <button :disabled="acting || chat.busy || !edited.trim()" @click="adjust">Pedir ajustes</button>
      <button :disabled="acting || !!block" :title="block" @click="applyDraft">Aplicar como nueva versión</button>
      <button class="primary" :disabled="acting || chat.busy || !edited.trim()" title="Aplica la redacción si cambia la historia y la deja en borrador, sin planificar" @click="saveStory">Guardar historia elaborada</button>
    </div>
    <div v-if="!chat.read_only && block && edited.trim()" class="small muted">{{ block }}</div>
  </div>
</template>
