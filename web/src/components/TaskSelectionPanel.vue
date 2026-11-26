<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { selectionApi } from '../api'
import { FACTORS, FACTOR_LABEL, STATUS_CLASS, STATUS_LABEL, canDecide, scoreChanges, scoreProblems, type Factor } from '../taskSelection'
import type { TaskSelectionView } from '../types'

const props = defineProps<{ storyId: string; version: number; view: TaskSelectionView }>()
const emit = defineEmits<{ updated: [view: TaskSelectionView] }>()

const sel = computed(() => props.view.selection)
const editing = ref(false)
const edited = reactive<Record<Factor, number | null>>({ uncertainty: null, coupling: null, coordination: null, verification: null })
const reason = ref('')
const decisionReason = ref('')
const busy = ref(false)
const error = ref('')

function resetEditor() {
  reason.value = ''
  error.value = ''
  for (const f of FACTORS) edited[f] = sel.value.scores?.[f]?.points ?? null
}
function openEditor() {
  resetEditor()
  editing.value = true
}
function cancelEditor() {
  resetEditor()
  editing.value = false
}

watch(() => props.view.updated_at, () => {
  editing.value = false
  decisionReason.value = ''
  resetEditor()
}, { immediate: true })

const changes = computed(() => scoreChanges(sel.value.scores, edited))
const problems = computed(() => scoreProblems(changes.value, reason.value))

async function save() {
  if (problems.value.length) return
  busy.value = true
  error.value = ''
  try {
    emit('updated', await selectionApi.editScores(props.storyId, props.version, props.view.unit_id, { scores: changes.value, reason: reason.value.trim() }))
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}

async function decide(approved: boolean) {
  if (!decisionReason.value.trim()) {
    error.value = 'el motivo es obligatorio'
    return
  }
  busy.value = true
  error.value = ''
  try {
    emit('updated', await selectionApi.decideException(props.storyId, props.version, props.view.unit_id, { approved, reason: decisionReason.value.trim() }))
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="stack sel">
    <div class="row" style="flex-wrap: wrap">
      <span class="badge" :class="STATUS_CLASS[sel.status]">{{ STATUS_LABEL[sel.status] ?? sel.status }}</span>
      <span class="small muted">política v{{ sel.policy_version }}<template v-if="view.assessed_policy_version && view.assessed_policy_version !== sel.policy_version"> (evaluada con v{{ view.assessed_policy_version }})</template></span>
      <span v-if="sel.risk?.level" class="badge" :class="sel.risk.level === 'R0' || sel.risk.level === 'R1' ? 'ok' : 'warn'" :title="sel.risk.reason">riesgo {{ sel.risk.level }}</span>
    </div>
    <ul v-if="sel.problems?.length" class="small"><li v-for="p in sel.problems" :key="p">{{ p }}</li></ul>
    <table class="small scores">
      <tbody>
        <tr v-for="f in FACTORS" :key="f">
          <td>{{ FACTOR_LABEL[f] }}</td>
          <td>
            <select v-if="editing" v-model.number="edited[f]" :disabled="busy">
              <option :value="null">—</option>
              <option v-for="n in [0, 1, 2]" :key="n" :value="n">{{ n }}</option>
            </select>
            <template v-else>{{ sel.scores?.[f]?.points ?? '—' }}</template>
          </td>
          <td class="muted">{{ sel.scores?.[f]?.reason }}</td>
        </tr>
      </tbody>
    </table>
    <div class="small">
      Total <strong>{{ sel.status === 'unscored' ? '—' : sel.total }}</strong>
      <template v-if="sel.model"> · modelo <code>{{ sel.model }}</code> · esfuerzo {{ sel.effort }}</template>
      <template v-if="sel.budget?.max_cost_usd"> · presupuesto ${{ sel.budget.max_cost_usd }} / {{ sel.budget.max_minutes }} min</template>
      <span v-if="sel.band?.warn" class="badge warn">{{ sel.band.warn }}</span>
    </div>
    <div v-if="sel.required_checks?.length" class="small">Salvaguardas: <span v-for="c in sel.required_checks" :key="c" class="badge">{{ c }}</span></div>
    <div v-if="view.proposed_ignored" class="small muted">
      El planificador propuso {{ view.proposed_ignored.model }} {{ view.proposed_ignored.effort }}; el servidor lo ignora.
    </div>
    <details v-if="sel.edits?.length">
      <summary class="small">Correcciones ({{ sel.edits.length }})</summary>
      <ul class="small"><li v-for="(e, i) in sel.edits" :key="i">{{ e.author }}: {{ e.factor }} → {{ e.points }} · {{ e.reason }}</li></ul>
    </details>

    <div v-if="sel.exception" class="small excp">
      <strong>Excepción solicitada:</strong> {{ sel.exception.request.model }} / {{ sel.exception.request.effort }}
      <template v-if="sel.exception.request.extra_budget_usd"> · +${{ sel.exception.request.extra_budget_usd }}</template>
      <div>Problema: {{ sel.exception.request.problem }}</div>
      <div>Por qué no basta high: {{ sel.exception.request.why_high_insufficient }}</div>
      <div>Resultado esperado: {{ sel.exception.request.expected_result }}</div>
      <div v-if="sel.exception.decision">
        {{ sel.exception.decision.approved ? 'Aprobada' : 'Rechazada' }} por {{ sel.exception.decision.approver }}: {{ sel.exception.decision.reason }}
      </div>
    </div>
    <div v-if="canDecide(sel)" class="row" style="flex-wrap: wrap">
      <input v-model="decisionReason" placeholder="Motivo de la decisión" :disabled="busy" style="flex: 1; min-width: 200px" />
      <button class="primary small" :disabled="busy" @click="decide(true)">Aprobar excepción</button>
      <button class="small" :disabled="busy" @click="decide(false)">Rechazar</button>
    </div>

    <div v-if="editing" class="stack">
      <input v-model="reason" placeholder="Motivo de la corrección (obligatorio)" :disabled="busy" />
      <div class="row">
        <button class="primary small" :disabled="busy || problems.length > 0" :title="problems.join('; ')" @click="save">Guardar y recalcular</button>
        <button class="small" :disabled="busy" @click="cancelEditor">Cancelar</button>
      </div>
    </div>
    <div v-else><button class="small" @click="openEditor">Corregir puntuaciones</button></div>
    <div v-if="error" class="alert bad">{{ error }}</div>
  </div>
</template>

<style scoped>
.scores td { padding: 2px 8px 2px 0; }
.excp { border-left: 3px solid var(--warn, #d9a21b); padding-left: 8px; }
</style>
