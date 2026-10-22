<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { WorkflowIssue, SkillTemplateView } from '../types'
import {
  COMPLEXITY_LEVELS,
  DEFAULT_FEEDBACK_ATTEMPTS,
  DEFAULT_SEVERITIES,
  LANE_LABELS,
  PLAIN_PREDICATES,
  SEVERITIES,
  STAGES,
  CLOSING_KINDS,
  type WorkflowStep,
  type Stage,
} from './graph'
import { KIND_ICONS, KIND_LABELS } from './view'

// Properties of the selected step. It edits the step in place and tells the
// editor through "change"; renaming and moving between lanes go through the
// editor because they touch other steps.
const props = defineProps<{
  step: WorkflowStep
  stage: Stage
  // Agent steps of the same lane that feedback may go back to.
  agents: string[]
  tools: string[]
  prompts: SkillTemplateView[]
  models: string[]
  issues: WorkflowIssue[]
  // Ids of the checks the definition declares (v3 and v4), undefined in v2.
  checks?: string[]
  readonly: boolean
}>()
const emit = defineEmits<{ change: []; rename: [id: string]; stage: [stage: Stage]; remove: [] }>()

const idInput = ref(props.step.id)
watch(
  () => props.step.id,
  (id) => (idInput.value = id),
)
function commitId() {
  const id = idInput.value.trim()
  if (id && id !== props.step.id) emit('rename', id)
  else idInput.value = props.step.id
}

const changed = () => emit('change')
// A closing step (integrate, publish_unit, finalize_idea) stays in its lane;
// publish_unit and finalize_idea always run, so they take no condition.
const closing = computed(() => !!CLOSING_KINDS[props.step.kind])
const conditional = computed(() => !closing.value || props.step.kind === 'integrate')
function setCheck(e: Event) {
  const v = (e.target as HTMLSelectElement).value
  if (v) props.step.check = v
  else delete props.step.check
  changed()
}

const whenSuggestions = [
  ...PLAIN_PREDICATES,
  'risk:low',
  'risk:medium',
  'risk:high',
  'complexity:low',
  'complexity:medium',
  'complexity:high',
  'changed_files_match:*.go',
]
const skillOptions = computed(() =>
  props.prompts.filter((p) => p.published_version > 0).map((p) => `${p.key}@${p.published_version}`),
)

type ModelMode = 'unit' | 'fixed' | 'complexity'
const modelMode = computed<ModelMode>({
  get: () => {
    if (Object.keys(props.step.model_by_complexity ?? {}).length) return 'complexity'
    if (props.step.model && props.step.model !== 'unit') return 'fixed'
    return 'unit'
  },
  set: (m) => {
    delete props.step.model
    delete props.step.model_by_complexity
    if (m === 'fixed') props.step.model = props.models[0] ?? ''
    if (m === 'complexity') props.step.model_by_complexity = Object.fromEntries(COMPLEXITY_LEVELS.map((l) => [l, 'unit']))
    changed()
  },
})

// feedback is on_fail for a tool and on_findings for an adversary.
const feedback = computed(() => (props.step.kind === 'tool' ? props.step.on_fail : props.step.on_findings))
const feedbackTarget = computed({
  get: () => feedback.value?.feedback_to ?? '',
  set: (target: string) => {
    const s = props.step
    if (!target) {
      delete s.on_fail
      delete s.on_findings
    } else if (s.kind === 'tool') {
      s.on_fail = { feedback_to: target, max_attempts: s.on_fail?.max_attempts ?? DEFAULT_FEEDBACK_ATTEMPTS }
    } else {
      s.on_findings = { ...s.on_findings, feedback_to: target, max_attempts: s.on_findings?.max_attempts ?? DEFAULT_FEEDBACK_ATTEMPTS }
    }
    changed()
  },
})
function setAttempts(e: Event) {
  const n = Number((e.target as HTMLInputElement).value)
  if (feedback.value) feedback.value.max_attempts = Number.isFinite(n) ? n : 0
  changed()
}
const severities = computed(() => props.step.on_findings?.severity ?? DEFAULT_SEVERITIES)
function toggleSeverity(sev: string) {
  const f = props.step.on_findings
  if (!f) return
  const cur = new Set(severities.value)
  if (cur.has(sev)) cur.delete(sev)
  else cur.add(sev)
  f.severity = SEVERITIES.filter((x) => cur.has(x))
  changed()
}
function setOutput(e: Event) {
  const v = (e.target as HTMLSelectElement).value
  if (v) props.step.output = v
  else {
    delete props.step.output
    delete props.step.on_findings
  }
  changed()
}
</script>

<template>
  <fieldset class="panel stack" :disabled="readonly">
    <div class="row spread">
      <h3>{{ KIND_ICONS[step.kind] }} {{ KIND_LABELS[step.kind] }}</h3>
      <button v-if="!readonly" class="small danger" type="button" @click="emit('remove')">Quitar paso</button>
    </div>
    <ul v-if="issues.length" class="issues small">
      <li v-for="(i, n) in issues" :key="n"><code>{{ i.code }}</code> {{ i.detail }}</li>
    </ul>

    <label class="field">
      <span>Id</span>
      <input v-model="idInput" class="mono" @change="commitId" @keydown.enter.prevent="commitId" />
    </label>
    <label class="field">
      <span>Carril</span>
      <select :value="stage" :disabled="closing" @change="emit('stage', ($event.target as HTMLSelectElement).value as Stage)">
        <option v-for="s in STAGES" :key="s" :value="s">{{ LANE_LABELS[s] }}</option>
      </select>
    </label>

    <template v-if="step.kind === 'agent'">
      <label class="field">
        <span>Prompt (clave@versión)</span>
        <input v-model="step.prompt" class="mono" list="flow-prompt-options" placeholder="implementer@1" @input="changed" />
        <datalist id="flow-prompt-options">
          <option v-for="p in skillOptions" :key="p" :value="p" />
        </datalist>
      </label>
      <label class="field">
        <span>Sesión</span>
        <select :value="step.session ?? 'new'" @change="step.session = ($event.target as HTMLSelectElement).value; changed()">
          <option value="unit">De la task (compartida)</option>
          <option value="new">Nueva</option>
        </select>
      </label>
      <label class="field">
        <span>Salida</span>
        <select :value="step.output ?? ''" @change="setOutput">
          <option value="">Implementación</option>
          <option value="findings">Hallazgos (adversario)</option>
        </select>
      </label>
      <label class="field">
        <span>Modelo</span>
        <select v-model="modelMode">
          <option value="unit">El aprobado en el plan para la task</option>
          <option value="fixed">Fijo</option>
          <option value="complexity">Según la complejidad</option>
        </select>
      </label>
      <label v-if="modelMode === 'fixed'" class="field">
        <span>Modelo fijo</span>
        <input v-model="step.model" class="mono" list="flow-model-options" @input="changed" />
      </label>
      <template v-if="modelMode === 'complexity' && step.model_by_complexity">
        <label v-for="l in COMPLEXITY_LEVELS" :key="l" class="field">
          <span>Complejidad {{ l }}</span>
          <input v-model="step.model_by_complexity[l]" class="mono" list="flow-model-options" @input="changed" />
        </label>
      </template>
      <datalist id="flow-model-options">
        <option value="unit" />
        <option v-for="m in models" :key="m" :value="m" />
      </datalist>
    </template>

    <label v-if="step.kind === 'tool'" class="field">
      <span>Herramienta</span>
      <select v-model="step.tool" @change="changed">
        <option v-for="t in tools" :key="t" :value="t">{{ t }}</option>
      </select>
    </label>

    <template v-if="step.kind === 'tool' || step.output === 'findings'">
      <label class="field">
        <span>{{ step.kind === 'tool' ? 'Si falla, devolver el extracto a' : 'Devolver los hallazgos a' }}</span>
        <select v-model="feedbackTarget">
          <option value="">(sin feedback)</option>
          <option v-for="a in agents" :key="a" :value="a">{{ a }}</option>
        </select>
      </label>
      <label v-if="feedback" class="field">
        <span>Tope de intentos</span>
        <input type="number" min="1" :value="feedback.max_attempts" @change="setAttempts" />
      </label>
      <div v-if="step.on_findings" class="field">
        <span>Severidades que vuelven</span>
        <label v-for="sev in SEVERITIES" :key="sev" class="check">
          <input type="checkbox" :checked="severities.includes(sev)" @change="toggleSeverity(sev)" /> {{ sev }}
        </label>
      </div>
    </template>

    <label v-if="checks && !closing" class="field">
      <span>Produce la comprobación</span>
      <select :value="step.check ?? ''" @change="setCheck">
        <option value="">(ninguna)</option>
        <option v-for="c in checks" :key="c" :value="c">{{ c }}</option>
      </select>
    </label>
    <p v-if="step.kind === 'publish_unit'" class="small muted">
      Publica la task aprobada en la rama de la historia como un solo commit con el título de la task. Se ejecuta siempre,
      después de todos los pasos de la task.
    </p>
    <p v-if="step.kind === 'finalize_idea'" class="small muted">
      Deja la historia lista para integrar cuando las comprobaciones finales están vigentes. No toca la rama destino: la
      integración se prepara y se publica aparte.
    </p>

    <label v-if="conditional" class="field">
      <span>Condición (when)</span>
      <input v-model="step.when" class="mono" list="flow-when-options" placeholder="siempre" @input="changed" />
      <datalist id="flow-when-options">
        <option v-for="w in whenSuggestions" :key="w" :value="w" />
      </datalist>
    </label>
    <label v-if="!closing" class="check">
      <input v-model="step.optional" type="checkbox" @change="changed" /> Opcional (si falla no detiene el workflow)
    </label>
    <p v-if="step.after?.length" class="small muted">
      Después de: <code v-for="a in step.after" :key="a">{{ a }} </code>
    </p>
  </fieldset>
</template>

<style scoped>
.panel { border: 0; padding: 0; margin: 0; min-width: 0; }
.panel h3 { margin: 0; }
.issues { margin: 0; padding: 8px 8px 8px 22px; background: var(--bad-soft); color: var(--bad); border-radius: 6px; }
div.field { display: flex; flex-direction: column; gap: 4px; font-size: 12.5px; color: var(--muted); }
.check { display: flex; gap: 6px; align-items: center; font-size: 12.5px; }
</style>
