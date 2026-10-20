<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api, selectionApi } from '../api'
import { dateTime } from '../format'
import { answeredIn, callsOfVersion, notesUsedIn, questionsAskedIn } from '../trace'
import type { IdeaTraceView, IdeaView, SplitSuggestion, UnitSelectionView } from '../types'
import { STATUS_CLASS, STATUS_LABEL } from '../unitSelection'
import CallBreakdown from './CallBreakdown.vue'
import DiffView from './DiffView.vue'
import Markdown from './Markdown.vue'
import UnitSelectionPanel from './UnitSelectionPanel.vue'

const props = defineProps<{ idea: IdeaView; trace?: IdeaTraceView | null }>()
const emit = defineEmits<{ changed: [] }>()
const selected = ref(0)
const compare = ref(false)

const latest = computed(() => props.idea.plans.at(-1)?.version ?? 0)
watch(latest, (v, old) => {
  // Follow the newest version unless the user is looking at an older one.
  if (selected.value === 0 || selected.value === old) selected.value = v
}, { immediate: true })
const plan = computed(() => props.idea.plans.find((p) => p.version === selected.value))
const previous = computed(() => props.idea.plans.find((p) => p.version === selected.value - 1))

// Calls of the version (plan and review) and what it asked and was given.
// Versions older than the traceability show no breakdown.
const showCalls = ref(false)
watch(selected, () => { showCalls.value = false })
const versionCalls = computed(() => callsOfVersion(props.trace?.calls ?? [], selected.value))
const versionQuestions = computed(() => questionsAskedIn(props.idea.questions, selected.value))
const versionAnswers = computed(() => answeredIn(props.idea.questions, selected.value))
const versionNotes = computed(() => notesUsedIn(props.idea.notes, selected.value))

// NOTE: the title/branch proposal piggybacks on the planner round for now.
// If ideas are restructured (e.g. an idea tree), move it to wherever ideas
// are created or reorganized.
const canAdoptTitle = computed(() =>
  !!plan.value?.proposed_title && plan.value.proposed_title !== props.idea.title && props.idea.status !== 'CANCELLED')
const adopting = ref(false)
const error = ref('')

// Units of development: a compact table, folded beyond UNITS_FOLD rows.
const UNITS_FOLD = 10
const units = computed(() => plan.value?.units ?? [])
const showAllUnits = ref(false)
watch(selected, () => { showAllUnits.value = false })
const visibleUnits = computed(() => (showAllUnits.value ? units.value : units.value.slice(0, UNITS_FOLD)))
const complexityLabel: Record<string, string> = { low: 'baja', medium: 'media', high: 'alta' }
const complexityClass: Record<string, string> = { low: 'ok', medium: 'warn', high: 'bad' }

// Selection the active policy gives each unit, by unit id.
const selections = ref<Record<string, UnitSelectionView>>({})
watch(
  () => [props.idea.id, selected.value, props.idea.updated_at, units.value.length] as const,
  async ([id, version]) => {
    if (!version || !units.value.length) {
      selections.value = {}
      return
    }
    try {
      const r = await selectionApi.units(id, version)
      selections.value = Object.fromEntries(r.units.map((v) => [v.unit_id, v]))
    } catch {
      selections.value = {}
    }
  },
  { immediate: true },
)
function selectionUpdated(v: UnitSelectionView) {
  selections.value = { ...selections.value, [v.unit_id]: v }
  emit('changed')
}

// Parts unrelated to the rest become ideas only when the user creates them:
// a DRAFT in the same notebook and repository. Each one is created once.
const splits = computed(() => plan.value?.split_suggestions ?? [])
const creating = ref<Record<string, boolean>>({})
const created = ref<Record<string, string>>({}) // suggestion key -> new idea id
const splitKey = (s: SplitSuggestion) => `${selected.value}:${s.title}`

async function createSplit(s: SplitSuggestion) {
  const k = splitKey(s)
  if (creating.value[k] || created.value[k]) return
  creating.value[k] = true
  error.value = ''
  try {
    const idea = await api.createIdea({
      title: s.title,
      body_md: s.body_md,
      space_id: props.idea.space_id || undefined,
      repo_path: props.idea.repo_path || undefined,
      branch: props.idea.branch || undefined,
      model: props.idea.model,
      review_model: props.idea.review_model,
      round_mode: props.idea.round_mode,
      max_rounds: props.idea.max_rounds,
    })
    created.value[k] = idea.id
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    creating.value[k] = false
  }
}

async function adoptTitle() {
  adopting.value = true
  error.value = ''
  try {
    await api.updateIdea(props.idea.id, { title: plan.value!.proposed_title })
    emit('changed')
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    adopting.value = false
  }
}
</script>

<template>
  <div v-if="!idea.plans.length" class="muted">Todavía no hay plan. Lanza la primera ronda del planificador.</div>
  <div v-else class="stack">
    <div class="row spread">
      <div class="row versions">
        <span class="small muted">Versión</span>
        <button
          v-for="p in idea.plans"
          :key="p.version"
          class="small"
          :class="{ primary: p.version === selected }"
          @click="selected = p.version"
        >v{{ p.version }}</button>
      </div>
      <label v-if="previous" class="row small"><input v-model="compare" type="checkbox" /> comparar con v{{ previous.version }}</label>
    </div>
    <div v-if="plan" class="card stack">
      <div class="row">
        <span class="badge" :class="plan.status === 'plan_ready' ? 'ok' : 'warn'">{{ plan.status === 'plan_ready' ? 'plan listo' : 'necesita respuestas' }}</span>
        <span v-if="plan.forced_ready" class="badge accent">dado por bueno por el usuario</span>
        <span v-if="plan.base_changed" class="badge warn" title="El código de la rama base cambió desde la ronda anterior; este plan se escribió ya sobre el nuevo">la rama base cambió desde la ronda anterior</span>
        <span v-if="idea.approved_plan_version === plan.version" class="badge ok">aprobado</span>
        <span class="small muted">ronda {{ plan.version }} · historia v{{ plan.idea_version }} · {{ dateTime(plan.created_at) }} ·
          <router-link :to="`/runs/${plan.run_id}`">ejecución</router-link></span>
      </div>
      <div>
        <button class="small link" :title="'Llamadas, preguntas, respuestas y notas de la versión'" @click="showCalls = !showCalls">{{ showCalls ? '▾' : '▸' }} Llamadas de v{{ plan.version }} ({{ versionCalls.length }})</button>
        <div v-if="showCalls" class="stack" style="margin-top: 6px">
          <CallBreakdown :calls="versionCalls" />
          <div v-if="versionQuestions.length" class="small">
            <strong>Preguntas</strong>
            <ul><li v-for="q in versionQuestions" :key="q.id">{{ q.text }}</li></ul>
          </div>
          <div v-if="versionAnswers.length" class="small">
            <strong>Respuestas usadas</strong>
            <ul><li v-for="q in versionAnswers" :key="q.id">{{ q.text }} → {{ [...(q.answer?.selected ?? []), q.answer?.free_text].filter(Boolean).join(', ') || (q.answer?.assumed ? 'supuesto' : '—') }}</li></ul>
          </div>
          <div v-if="versionNotes.length" class="small">
            <strong>Notas usadas</strong>
            <ul><li v-for="n in versionNotes" :key="n.id">{{ n.text }}</li></ul>
          </div>
        </div>
      </div>
      <p v-if="plan.summary"><strong>Resumen:</strong> {{ plan.summary }}</p>
      <div v-if="plan.proposed_title" class="row">
        <span><strong>Título propuesto:</strong> {{ plan.proposed_title }}</span>
        <button v-if="canAdoptTitle" class="small" :disabled="adopting" @click="adoptTitle">Usar este título</button>
      </div>
      <p v-if="plan.proposed_branch" class="small muted">Rama prevista: <code>forge/{{ plan.proposed_branch }}</code></p>
      <div v-if="error" class="alert bad">{{ error }}</div>
      <details v-if="plan.assumptions.length">
        <summary>Supuestos ({{ plan.assumptions.length }})</summary>
        <ul><li v-for="(a, i) in plan.assumptions" :key="i">{{ a }}</li></ul>
      </details>
    </div>
    <div v-if="plan && units.length" class="card stack" style="padding: 0">
      <div class="row spread units-head">
        <strong>Tasks ({{ units.length }})</strong>
        <span class="small muted">un commit por task, en orden</span>
      </div>
      <div class="table-wrap">
        <table class="units">
          <thead>
            <tr><th>N.º</th><th>Task</th><th>Complejidad</th><th>Modelo</th><th>Esfuerzo</th></tr>
          </thead>
          <tbody>
            <tr v-for="(u, i) in visibleUnits" :key="u.id">
              <td class="small muted">{{ i + 1 }}</td>
              <td>
                <details>
                  <summary>{{ u.title }}</summary>
                  <p v-if="u.goal" class="small">{{ u.goal }}</p>
                  <Markdown v-if="u.scope_md" :source="u.scope_md" />
                  <UnitSelectionPanel v-if="selections[u.id]" :idea-id="idea.id" :version="selected" :view="selections[u.id]" @updated="selectionUpdated" />
                </details>
              </td>
              <td>
                <span v-if="u.complexity" class="badge" :class="complexityClass[u.complexity]" :title="u.complexity_reason">{{ complexityLabel[u.complexity] }}</span>
                <span v-else class="muted">—</span>
                <div v-if="u.complexity_reason" class="small muted">{{ u.complexity_reason }}</div>
              </td>
              <td class="small mono">
                {{ selections[u.id]?.selection.model || u.model || (u.assessment ? 'sin asignar (bloqueada por la política)' : 'el de la ejecución') }}
                <div v-if="selections[u.id]" class="badge" :class="STATUS_CLASS[selections[u.id].selection.status]">{{ STATUS_LABEL[selections[u.id].selection.status] ?? selections[u.id].selection.status }}</div>
              </td>
              <td class="small">{{ selections[u.id]?.selection.effort || u.effort || (u.assessment ? 'sin asignar' : 'por defecto') }}</td>
            </tr>
          </tbody>
        </table>
      </div>
      <div v-if="units.length > UNITS_FOLD" class="units-head">
        <button class="small" @click="showAllUnits = !showAllUnits">
          {{ showAllUnits ? 'Mostrar menos' : `Mostrar las ${units.length} tasks` }}
        </button>
      </div>
    </div>
    <div v-if="plan && splits.length" class="card stack">
      <strong>Propuestas de historias separadas ({{ splits.length }})</strong>
      <p class="small muted">Partes sin relación con el resto del plan. No se crean solas: cada una se crea como historia en borrador en este mismo cuaderno.</p>
      <div v-for="s in splits" :key="s.title" class="split stack">
        <div class="row spread">
          <strong>{{ s.title }}</strong>
          <router-link v-if="created[splitKey(s)]" :to="`/ideas/${created[splitKey(s)]}`">Historia creada</router-link>
          <button v-else class="small" :disabled="creating[splitKey(s)]" @click="createSplit(s)">Crear historia</button>
        </div>
        <p v-if="s.reason" class="small muted">{{ s.reason }}</p>
        <details>
          <summary class="small">Texto de la historia</summary>
          <Markdown :source="s.body_md" />
        </details>
      </div>
    </div>
    <div v-if="plan" class="card">
      <DiffView v-if="compare && previous" :before="previous.plan_md" :after="plan.plan_md" />
      <Markdown v-else :source="plan.plan_md" />
    </div>
  </div>
</template>

<style scoped>
.versions { gap: 4px; }
.units-head { padding: 10px 14px; }
.units td { vertical-align: top; }
.units summary { cursor: pointer; }
.split { border-top: 1px solid var(--border, #ddd); padding-top: 8px; }
</style>
