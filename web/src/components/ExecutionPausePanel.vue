<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api'
import type { ExecutionHumanResponse, ExecutionView } from '../types'
import { extensionProblems, minExtension, retryResponse } from '../taskSelection'
import { money } from '../format'

const props = defineProps<{ task: ExecutionView }>()
const emit = defineEmits<{ changed: [task: ExecutionView] }>()

const pause = computed(() => (props.task.status === 'WAITING_HUMAN' ? props.task.pause : undefined))
const answers = ref<string[]>([])
const note = ref('')
const extraUsd = ref(0)
const extraMinutes = ref(0)
const busy = ref(false)
const error = ref('')

watch(
  () => pause.value?.created_at,
  () => {
    answers.value = (pause.value?.questions ?? []).map(() => '')
    note.value = ''
    extraUsd.value = 0
    extraMinutes.value = 0
    error.value = ''
  },
  { immediate: true },
)

const titles: Record<string, string> = {
  questions: 'El agente necesita respuestas',
  redesign: 'El agente propone un rediseño',
  limit: 'Se agotó un tope del workflow',
  gate: 'Puerta humana del workflow',
}
const canAnswer = computed(() => answers.value.length > 0 && answers.value.every((a) => a.trim()))

const budgetPause = computed(() => (pause.value?.reason === 'limit' ? pause.value.budget : undefined))
const extProblems = computed(() => extensionProblems(budgetPause.value, extraUsd.value, extraMinutes.value))

async function send(resp: ExecutionHumanResponse, confirmText?: string) {
  if (confirmText && !confirm(confirmText)) return
  busy.value = true
  error.value = ''
  try {
    const t = await api.respondExecution(props.task.id, { ...resp, note: note.value.trim() || undefined })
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
    <strong>{{ titles[pause.reason] ?? 'Ejecución de la historia en pausa' }}</strong>
    <span class="small muted"> · paso {{ pause.step_id }}<template v-if="pause.task"> · task {{ pause.task }}</template></span>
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
      <div v-if="budgetPause" class="card" style="margin: 8px 0">
        <strong>Presupuesto de la task agotado ({{ budgetPause.dimension === 'cost' ? 'coste' : 'tiempo' }})</strong>
        <p class="small">
          Gastado {{ money(budgetPause.spent_usd) }} de {{ money(budgetPause.limit_usd) }} (estimación del proveedor, no el cargo facturado)
          · {{ (budgetPause.elapsed_ms / 60000).toFixed(1) }} de {{ budgetPause.limit_minutes ?? '—' }} min.
          El trabajo se guardó en un commit WIP. Para reanudar hay que ampliar el límite agotado y que quede saldo (mínimo por encima de {{ minExtension(budgetPause).toFixed(2) }}).
        </p>
        <div class="row" style="flex-wrap: wrap">
          <label class="small">Añadir USD <input v-model.number="extraUsd" type="number" min="0" step="0.5" :disabled="busy" /></label>
          <label class="small">Añadir minutos <input v-model.number="extraMinutes" type="number" min="0" step="5" :disabled="busy" /></label>
        </div>
      </div>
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
        <button class="primary" :disabled="busy" title="Nueva ronda de planificación; se conservan las tasks hechas"
          @click="send({ decision: 'continue' }, '¿Aceptar y continuar desde la task afectada? Se abrirá una ronda de planificación.')">Continuar desde la task</button>
        <button :disabled="busy" title="La ejecución de la historia se cierra y se crea una nueva sobre la rama base"
          @click="send({ decision: 'restart' }, '¿Aceptar y reiniciar la ejecución de la historia? Se abrirá una ronda de planificación y la ejecución de la historia actual se cerrará.')">Reiniciar la ejecución de la historia</button>
      </template>
      <template v-else-if="pause.reason === 'limit'">
        <div v-if="budgetPause && extProblems.length" class="small" style="color: var(--bad); width: 100%">{{ extProblems.join('; ') }}</div>
        <button v-if="budgetPause" class="primary" :disabled="busy || extProblems.length > 0" :title="extProblems.join('; ')"
          @click="send(retryResponse(extraUsd, extraMinutes))">Ampliar y reanudar</button>
        <button v-else class="primary" :disabled="busy" @click="send({ decision: 'retry' })">Reintentar</button>
      </template>
      <template v-else>
        <button class="primary" :disabled="busy" @click="send({ decision: 'approve' })">Aprobar</button>
        <button :disabled="busy" @click="send({ decision: 'reject' })">Rechazar</button>
      </template>
      <button class="danger" :disabled="busy" @click="send({ decision: 'stop' }, '¿Detener la ejecución de la historia?')">Detener</button>
    </div>
    <div v-if="error" class="alert bad" style="margin-top: 8px">{{ error }}</div>
  </div>
</template>
