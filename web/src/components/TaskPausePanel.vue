<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api'
import type { PauseDecision, TaskView } from '../types'

const props = defineProps<{ task: TaskView }>()
const emit = defineEmits<{ changed: [task: TaskView] }>()

const pause = computed(() => (props.task.status === 'WAITING_HUMAN' ? props.task.pause : undefined))
const answers = ref<string[]>([])
const note = ref('')
const busy = ref(false)
const error = ref('')

watch(
  () => pause.value?.created_at,
  () => {
    answers.value = (pause.value?.questions ?? []).map(() => '')
    note.value = ''
    error.value = ''
  },
  { immediate: true },
)

const titles: Record<string, string> = {
  questions: 'El agente necesita respuestas',
  redesign: 'El agente propone un rediseño',
  limit: 'Se agotó un tope del flujo',
  gate: 'Puerta humana del flujo',
}
const canAnswer = computed(() => answers.value.length > 0 && answers.value.every((a) => a.trim()))

async function send(resp: { answers?: string[]; decision?: PauseDecision }, confirmText?: string) {
  if (confirmText && !confirm(confirmText)) return
  busy.value = true
  error.value = ''
  try {
    const t = await api.respondTask(props.task.id, { ...resp, note: note.value.trim() || undefined })
    emit('changed', t)
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div v-if="pause" class="alert warn" style="margin: 8px 0">
    <strong>{{ titles[pause.reason] ?? 'Tarea en pausa' }}</strong>
    <span class="small muted"> · paso {{ pause.step_id }}<template v-if="pause.unit"> · unidad {{ pause.unit }}</template></span>
    <p v-if="pause.message" style="white-space: pre-wrap">{{ pause.message }}</p>

    <template v-if="pause.reason === 'questions'">
      <div v-for="(q, i) in pause.questions ?? []" :key="i" class="stack" style="margin: 8px 0">
        <label>{{ i + 1 }}. {{ q }}
          <textarea v-model="answers[i]" rows="2" :disabled="busy" style="width: 100%" />
        </label>
      </div>
    </template>

    <template v-else-if="pause.reason === 'redesign' && pause.redesign_request">
      <div class="card" style="margin: 8px 0">
        <div><strong>Motivo</strong></div>
        <p style="white-space: pre-wrap">{{ pause.redesign_request.reason }}</p>
        <div><strong>Propuesta</strong></div>
        <p style="white-space: pre-wrap">{{ pause.redesign_request.proposal }}</p>
      </div>
    </template>

    <template v-else>
      <details v-if="pause.diagnostics" open>
        <summary class="small">Diagnóstico</summary>
        <pre class="mono small" style="white-space: pre-wrap">{{ pause.diagnostics }}</pre>
      </details>
      <details v-if="pause.findings">
        <summary class="small">Hallazgos</summary>
        <pre class="mono small" style="white-space: pre-wrap">{{ pause.findings }}</pre>
      </details>
    </template>

    <label class="small">Nota (opcional)
      <input v-model="note" :disabled="busy" style="width: 100%" />
    </label>

    <div class="row action" style="margin-top: 8px; flex-wrap: wrap">
      <template v-if="pause.reason === 'questions'">
        <button class="primary" :disabled="busy || !canAnswer" @click="send({ answers })">Responder y reanudar</button>
      </template>
      <template v-else-if="pause.reason === 'redesign'">
        <button :disabled="busy" title="Se reanuda la sesión con la decisión" @click="send({ decision: 'reject' })">Rechazar</button>
        <button class="primary" :disabled="busy" title="Nueva ronda de planificación; se conservan las unidades hechas"
          @click="send({ decision: 'continue' }, '¿Aceptar y continuar desde la unidad afectada? Se abrirá una ronda de planificación.')">Continuar desde la unidad</button>
        <button :disabled="busy" title="La tarea se cierra y se crea una nueva sobre la rama base"
          @click="send({ decision: 'restart' }, '¿Aceptar y reiniciar la tarea? Se abrirá una ronda de planificación y la tarea actual se cerrará.')">Reiniciar la tarea</button>
      </template>
      <template v-else-if="pause.reason === 'limit'">
        <button class="primary" :disabled="busy" @click="send({ decision: 'retry' })">Reintentar</button>
      </template>
      <template v-else>
        <button class="primary" :disabled="busy" @click="send({ decision: 'approve' })">Aprobar</button>
        <button :disabled="busy" @click="send({ decision: 'reject' })">Rechazar</button>
      </template>
      <button class="danger" :disabled="busy" @click="send({ decision: 'stop' }, '¿Detener la tarea?')">Detener</button>
    </div>
    <div v-if="error" class="alert bad" style="margin-top: 8px">{{ error }}</div>
  </div>
</template>
