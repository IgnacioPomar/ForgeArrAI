<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { api } from '../api'
import { useIdempotencyKey } from '../composables/idempotencyKey'
import { canAddNote } from '../callList'
import type { StoryView, Question } from '../types'

// What a planner call asked and was given: the questions of its round (to
// answer, with a free note, while the call is the one that waits; fixed
// otherwise) and the answers and notes it received.
// editable: the answers can still be given. current: the call is the one of the
// latest plan, which still takes notes and the next round once all is answered.
const props = defineProps<{ story: StoryView; busy: boolean; round: number; editable: boolean; current: boolean }>()
const answerKey = useIdempotencyKey()
const roundKey = useIdempotencyKey()
const emit = defineEmits<{ changed: [] }>()

interface Draft {
  selected: string[]
  free: string
}
const drafts = reactive<Record<string, Draft>>({})
const error = ref('')
const note = ref('')
const sending = ref(false)

const latestRound = computed(() => props.story.plans.at(-1)?.version ?? 0)
const asked = computed(() => props.story.questions.filter((q) => q.round === props.round))
const open = computed(() => (props.editable ? asked.value.filter((q) => q.status === 'open') : []))
const fixed = computed(() => (props.editable ? asked.value.filter((q) => q.status !== 'open') : asked.value))
const received = computed(() => props.story.questions.filter((q) => q.answer?.used_in_round === props.round))
const receivedNotes = computed(() => props.story.notes.filter((n) => n.used_in_round === props.round))
const pendingNotes = computed(() => (props.current ? props.story.notes.filter((n) => n.used_in_round == null) : []))
const canAnswer = computed(() => !props.busy && props.story.status !== 'APPROVED' && props.story.status !== 'PLANNING')
const canNote = computed(() => props.current && canAnswer.value && canAddNote(props.story.status, props.story.plans.length))
const noteText = computed(() => note.value.trim())
const visible = computed(() => asked.value.length || received.value.length || receivedNotes.value.length || pendingNotes.value.length || canNote.value)

watch(open, (qs) => {
  for (const q of qs) drafts[q.id] ??= { selected: [], free: '' }
}, { immediate: true })

function toggle(q: Question, id: string) {
  const d = drafts[q.id]!
  if (q.multi_select) d.selected = d.selected.includes(id) ? d.selected.filter((x) => x !== id) : [...d.selected, id]
  else d.selected = d.selected[0] === id ? [] : [id]
}

function useRecommended() {
  for (const q of open.value) if (q.recommended && !drafts[q.id]!.selected.length && !drafts[q.id]!.free) drafts[q.id]!.selected = [q.recommended]
}

const filled = computed(() => open.value.filter((q) => drafts[q.id] && (drafts[q.id]!.selected.length || drafts[q.id]!.free.trim())))

async function send(next: boolean) {
  error.value = ''
  sending.value = true
  try {
    const answers = filled.value.map((q) => ({ question_id: q.id, selected: drafts[q.id]!.selected, free_text: drafts[q.id]!.free.trim() || undefined }))
    const notes = canNote.value && noteText.value ? [noteText.value] : []
    if (answers.length || notes.length) await api.answer(props.story.id, await answerKey.ensure(), latestRound.value, answers, next, notes)
    else if (next) await api.startRound(props.story.id, await roundKey.ensure())
    await Promise.all([answerKey.refresh(), roundKey.refresh()])
    for (const q of filled.value) delete drafts[q.id]
    note.value = ''
    emit('changed')
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    sending.value = false
  }
}

function answerText(q: Question): string {
  if (!q.answer) return q.status === 'open' ? 'sin responder' : ''
  const labels = q.answer.selected.map((id) => q.options.find((o) => o.id === id)?.label ?? id)
  const parts = [...labels, ...(q.answer.free_text ? [`«${q.answer.free_text}»`] : [])]
  return parts.join('; ') || 'sin respuesta: el planificador decide'
}
const statusLabel: Record<string, string> = { open: 'abierta', answered: 'respondida', assumed: 'asumida por defecto', obsolete: 'obsoleta' }
</script>

<template>
  <div v-if="visible" class="stack">
    <template v-if="received.length || receivedNotes.length">
      <h4>Respuestas y notas que recibió</h4>
      <ul class="small plain">
        <li v-for="q in received" :key="q.id">{{ q.text }} → {{ answerText(q) }}</li>
        <li v-for="n in receivedNotes" :key="`n${n.id}`" style="white-space: pre-wrap">Nota: {{ n.text }}</li>
      </ul>
    </template>

    <template v-if="open.length">
      <div class="row spread">
        <h4>Preguntas abiertas · ronda {{ round }}</h4>
        <button class="small" :disabled="!canAnswer" @click="useRecommended">Usar las recomendadas</button>
      </div>
      <div v-for="q in open" :key="q.id" class="card question">
        <div class="row">
          <strong class="grow">{{ q.text }}</strong>
          <span v-if="q.blocking" class="badge warn">bloqueante</span>
          <span class="small muted mono">{{ q.id }}</span>
        </div>
        <p v-if="q.why" class="small muted">{{ q.why }}</p>
        <div class="options">
          <label v-for="o in q.options" :key="o.id" class="option" :class="{ chosen: drafts[q.id]?.selected.includes(o.id) }">
            <input
              :type="q.multi_select ? 'checkbox' : 'radio'"
              :name="q.id"
              :checked="drafts[q.id]?.selected.includes(o.id)"
              :disabled="!canAnswer"
              @click.prevent="toggle(q, o.id)"
            />
            <span>
              {{ o.label }} <span v-if="q.recommended === o.id" class="badge accent">recomendada</span>
              <span v-if="o.description" class="small muted"><br />{{ o.description }}</span>
            </span>
          </label>
        </div>
        <textarea v-if="q.allow_free_text && drafts[q.id]" v-model="drafts[q.id]!.free" rows="2" placeholder="Respuesta libre (opcional)" :disabled="!canAnswer" />
      </div>
      <p class="small muted">Las preguntas que no respondas se registran como «asumidas»: la siguiente ronda aplica la opción recomendada o decide el planificador.</p>
    </template>
    <div v-else-if="current && asked.length && story.status === 'AWAITING_ANSWERS'" class="alert ok">Preguntas de la ronda {{ round }} respondidas. Ejecuta la siguiente ronda.</div>

    <template v-if="fixed.length">
      <h4>Preguntas de la ronda {{ round }}</h4>
      <ul class="small plain">
        <li v-for="q in fixed" :key="q.id">
          {{ q.text }} → {{ answerText(q) }}
          <span class="badge" :class="q.status === 'answered' ? 'ok' : q.status === 'assumed' ? 'warn' : ''">{{ statusLabel[q.status] }}</span>
        </li>
      </ul>
    </template>

    <template v-if="pendingNotes.length">
      <h4>Notas pendientes de enviar</h4>
      <ul class="small plain">
        <li v-for="n in pendingNotes" :key="n.id" style="white-space: pre-wrap">{{ n.text }}</li>
      </ul>
    </template>

    <div v-if="canNote" class="card stack">
      <h4>Añadir una nota</h4>
      <textarea v-model="note" rows="3" maxlength="10000" placeholder="Escribe una duda o un cambio para el plan" :disabled="sending" />
      <p class="small muted">Una duda o un cambio que quieras que el planificador tenga en cuenta en la siguiente ronda. Las notas no se pueden editar ni borrar una vez guardadas.</p>
      <div v-if="!open.length" class="row">
        <button class="primary" :disabled="sending || !noteText" @click="send(true)">Enviar nota y ejecutar nueva ronda</button>
        <button :disabled="sending || !noteText" @click="send(false)">Solo guardar</button>
      </div>
    </div>

    <template v-if="open.length">
      <div v-if="error" class="alert bad">{{ error }}</div>
      <div class="row">
        <button class="primary" :disabled="!canAnswer || sending" @click="send(true)">Enviar y ejecutar la siguiente ronda</button>
        <button :disabled="!canAnswer || sending || (!filled.length && !(canNote && noteText))" @click="send(false)">Solo guardar ({{ filled.length }}/{{ open.length }})</button>
      </div>
    </template>
    <div v-else-if="error" class="alert bad">{{ error }}</div>
  </div>
</template>

<style scoped>
.options { display: flex; flex-direction: column; gap: 6px; margin: 8px 0; }
.option { display: flex; gap: 8px; align-items: flex-start; padding: 8px 10px; border: 1px solid var(--border); border-radius: 6px; cursor: pointer; }
.option.chosen { border-color: var(--accent); background: var(--accent-soft); }
.option input { margin-top: 3px; }
.plain { margin: 0; padding-left: 18px; }
h4 { margin: 0; }
textarea { width: 100%; box-sizing: border-box; }
</style>
