<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { api } from '../api'
import { useIdempotencyKey } from '../composables/idempotencyKey'
import type { IdeaView, Question } from '../types'

const props = defineProps<{ idea: IdeaView; busy: boolean }>()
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

const closedStatuses = ['CANCELLED', 'IMPLEMENTING', 'PAUSED', 'DELIVERED', 'READY_TO_INTEGRATE', 'INTEGRATING', 'INTEGRATED', 'IMPLEMENTATION_FAILED']
const latestRound = computed(() => props.idea.plans.at(-1)?.version ?? 0)
const open = computed(() => props.idea.questions.filter((q) => q.round === latestRound.value && q.status === 'open'))
const answeredNow = computed(() => props.idea.questions.filter((q) => q.round === latestRound.value && q.status === 'answered'))
const history = computed(() => props.idea.questions.filter((q) => !(q.round === latestRound.value && q.status === 'open')))
const canAnswer = computed(() => !props.busy && props.idea.status !== 'APPROVED' && props.idea.status !== 'PLANNING')
// A note needs a plan to refer to and an idea still in planning.
const canNote = computed(() => canAnswer.value && latestRound.value > 0 && !closedStatuses.includes(props.idea.status))
const noteText = computed(() => note.value.trim())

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
    if (answers.length || notes.length) await api.answer(props.idea.id, await answerKey.ensure(), latestRound.value, answers, next, notes)
    else if (next) await api.startRound(props.idea.id, await roundKey.ensure())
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
  if (!q.answer) return ''
  const labels = q.answer.selected.map((id) => q.options.find((o) => o.id === id)?.label ?? id)
  const parts = [...labels, ...(q.answer.free_text ? [`«${q.answer.free_text}»`] : [])]
  return parts.join('; ') || 'sin respuesta: el planificador decide'
}
const statusLabel: Record<string, string> = { open: 'abierta', answered: 'respondida', assumed: 'asumida por defecto', obsolete: 'obsoleta' }
</script>

<template>
  <div class="stack">
    <div v-if="!idea.questions.length && !idea.notes.length" class="muted">El planificador no ha hecho preguntas.</div>

    <template v-if="open.length">
      <div class="row spread">
        <h2>Preguntas abiertas · ronda {{ latestRound }}</h2>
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
    <div v-else-if="answeredNow.length && idea.status === 'AWAITING_ANSWERS'" class="alert ok">Preguntas de la ronda {{ latestRound }} respondidas. Ejecuta la siguiente ronda.</div>

    <div v-if="canNote" class="card stack">
      <h2>Añadir una nota</h2>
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

    <template v-if="history.length">
      <h2>Historial</h2>
      <div class="card table-wrap" style="padding: 0">
        <table>
          <thead><tr><th>Pregunta</th><th>Respuesta</th><th class="hide-sm">Estado</th><th class="hide-sm">Rondas</th></tr></thead>
          <tbody>
            <tr v-for="q in history" :key="q.id">
              <td>{{ q.text }}<div class="small muted mono">{{ q.id }}</div></td>
              <td>{{ answerText(q) }}</td>
              <td class="hide-sm"><span class="badge" :class="q.status === 'answered' ? 'ok' : q.status === 'assumed' ? 'warn' : ''">{{ statusLabel[q.status] }}</span></td>
              <td class="hide-sm small muted nowrap">
                preguntada en {{ q.first_round === q.round ? q.round : `${q.first_round}–${q.round}` }}
                <template v-if="q.answer?.used_in_round"><br />usada en {{ q.answer.used_in_round }}</template>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>

    <template v-if="idea.notes.length">
      <h2>Tus notas</h2>
      <div class="card table-wrap" style="padding: 0">
        <table>
          <thead><tr><th>Nota</th><th>Rondas</th></tr></thead>
          <tbody>
            <tr v-for="n in idea.notes" :key="n.id">
              <td style="white-space: pre-wrap">{{ n.text }}</td>
              <td class="small muted nowrap">
                escrita tras la ronda {{ n.round }}<br />
                <template v-if="n.used_in_round">usada en la ronda {{ n.used_in_round }}</template>
                <span v-else class="badge warn">pendiente</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
  </div>
</template>

<style scoped>
.options { display: flex; flex-direction: column; gap: 6px; margin: 8px 0; }
.option { display: flex; gap: 8px; align-items: flex-start; padding: 8px 10px; border: 1px solid var(--border); border-radius: 6px; cursor: pointer; }
.option.chosen { border-color: var(--accent); background: var(--accent-soft); }
.option input { margin-top: 3px; }
</style>
