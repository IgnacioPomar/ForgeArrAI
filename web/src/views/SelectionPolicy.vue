<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { api, ApiError, policyApi } from '../api'
import { since } from '../format'
import {
  BAND_EFFORTS, CHECK_IDS, CONTROLS, EXCEPTION_EFFORTS, FABLE, RISK_LEVELS,
  bandProblems, clonePolicy, newBand, parseList, parseThresholds, simAssessment,
} from '../policyEdit'
import type { SelectionPolicy, SelectionPolicyPreviewResponse, SelectionPolicyVersionView } from '../types'

const active = ref<SelectionPolicyVersionView | null>(null)
const versions = ref<SelectionPolicyVersionView[]>([])
const hasDraft = ref(false)
const edit = ref<SelectionPolicy | null>(null)
const models = ref<string[]>([])
const error = ref('')
const problems = ref<string[]>([])
const info = ref('')
const busy = ref(false)
const author = ref('')
// Version shown read-only, or null for the editable draft.
const viewing = ref<number | null>(null)

const thresholdsText = ref('')
const subagentModelsText = ref('')
// The inputs show the viewed version when there is one, else the draft's text.
const thresholdsModel = computed({
  get: () => (shown.value ? shown.value.policy.budget.thresholds.join(', ') : thresholdsText.value),
  set: (v: string) => { thresholdsText.value = v },
})
const subagentsModel = computed({
  get: () => (shown.value ? (shown.value.policy.delegation.allowed_subagent_models ?? []).join(', ') : subagentModelsText.value),
  set: (v: string) => { subagentModelsText.value = v },
})

const published = computed(() => versions.value.filter((v) => v.status === 'published').sort((a, b) => b.version - a.version))
const shown = computed(() => (viewing.value == null ? null : (versions.value.find((v) => v.version === viewing.value) ?? null)))
const readOnly = computed(() => viewing.value != null || !hasDraft.value)
// The policy rendered in the form: the draft, or the version being viewed.
const policy = computed<SelectionPolicy | null>(() => (shown.value ? shown.value.policy : edit.value))
const local = computed(() => (policy.value ? bandProblems(policy.value.bands, models.value) : []))
// Fable is never offered for a band; it is an approved exception only.
const bandModels = computed(() => models.value.filter((m) => m !== FABLE))
const exceptionModels = computed(() => Array.from(new Set([...models.value, FABLE])))

function fill(p: SelectionPolicy) {
  const c = clonePolicy(p)
  c.risk ??= {}
  c.exceptions.models ??= []
  c.exceptions.efforts ??= []
  c.delegation.allowed_subagent_models ??= []
  c.budget.thresholds ??= []
  edit.value = c
  thresholdsText.value = c.budget.thresholds.join(', ')
  subagentModelsText.value = c.delegation.allowed_subagent_models.join(', ')
}

async function load() {
  try {
    const [cfg, act, vs] = await Promise.all([api.config(), policyApi.active(), policyApi.versions()])
    models.value = Array.from(new Set([...cfg.plan_models, ...cfg.plan_models_available]))
    active.value = act
    versions.value = vs
    try {
      const d = await policyApi.draft()
      hasDraft.value = true
      fill(d.policy)
      problems.value = d.problems ?? []
    } catch (e) {
      if (!(e instanceof ApiError) || e.status !== 404) throw e
      hasDraft.value = false
      fill(act.policy)
      problems.value = []
    }
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
}
onMounted(load)

function sync() {
  const p = edit.value
  if (!p) return
  p.budget.thresholds = parseThresholds(thresholdsText.value)
  p.delegation.allowed_subagent_models = parseList(subagentModelsText.value)
}

// fn may return the message to show instead of done.
async function run(fn: () => Promise<unknown>, done = '') {
  busy.value = true
  info.value = ''
  try {
    const msg = await fn()
    error.value = ''
    problems.value = []
    await load()
    info.value = typeof msg === 'string' ? msg : done
  } catch (e) {
    error.value = (e as Error).message
    problems.value = e instanceof ApiError ? e.problems : []
  } finally {
    busy.value = false
  }
}
const authorOrUndefined = () => author.value.trim() || undefined
const save = () => run(async () => {
  sync()
  await policyApi.saveDraft(edit.value as SelectionPolicy, authorOrUndefined())
}, 'Borrador guardado.')
const publish = () => run(async () => {
  sync()
  await policyApi.saveDraft(edit.value as SelectionPolicy, authorOrUndefined())
  const v = await policyApi.publish(authorOrUndefined())
  viewing.value = null
  return `Publicada la versión ${v.version}. Solo afecta a las ejecuciones que empiecen desde ahora.`
})
const discard = () => run(() => policyApi.discardDraft(), 'Borrador descartado.')
const fromVersion = (v: SelectionPolicyVersionView) => run(async () => {
  await policyApi.saveDraft(v.policy, authorOrUndefined())
  viewing.value = null
}, `Borrador creado desde la versión ${v.version}.`)

function addBand() {
  if (edit.value) edit.value.bands.push(newBand(edit.value.bands, bandModels.value[0] ?? ''))
}
function toggle(list: string[], v: string) {
  const i = list.indexOf(v)
  if (i >= 0) list.splice(i, 1)
  else list.push(v)
}
function checksOf(level: string): string[] {
  const p = edit.value
  if (!p) return []
  p.risk ??= {}
  return (p.risk[level] ??= { required_checks: [] }).required_checks
}
const checkText = (level: string) => (policy.value?.risk?.[level]?.required_checks ?? []).join(', ') || '—'

// Simulator: scores -> assignment with the draft being edited (or the version viewed).
const sim = ref<Array<number | null>>([1, 1, 1, 1])
const simRisk = ref('R1')
const simResult = ref<SelectionPolicyPreviewResponse | null>(null)
const simError = ref('')
const FACTORS = ['Incertidumbre', 'Acoplamiento', 'Coordinación', 'Verificación']
async function simulate() {
  try {
    if (!shown.value) sync()
    simResult.value = await policyApi.preview(simAssessment(sim.value, simRisk.value), policy.value ?? undefined)
    simError.value = ''
  } catch (e) {
    simResult.value = null
    simError.value = (e as Error).message
  }
}
const pct = (n: number) => `${Math.round(n * 100)} %`
</script>

<template>
  <h1>Política de selección</h1>
  <p class="small muted">
    El planificador solo puntúa; el servidor asigna modelo, esfuerzo y presupuesto con la versión publicada de esta política.
    Cada ejecución de la historia fija la versión al empezar: publicar una nueva no cambia las ejecuciones de la historia en curso.
  </p>
  <div v-if="error" class="alert bad">{{ error }}</div>
  <ul v-if="problems.length" class="alert bad small">
    <li v-for="p in problems" :key="p">{{ p }}</li>
  </ul>
  <div v-if="info" class="alert ok">{{ info }}</div>
  <p v-if="!policy" class="muted">Cargando…</p>
  <template v-else>
    <div class="tabs">
      <button :class="{ active: viewing == null }" @click="viewing = null">Borrador{{ hasDraft ? '' : ' (sin crear)' }}</button>
      <button v-for="v in published" :key="v.version" :class="{ active: viewing === v.version }" @click="viewing = v.version">
        v{{ v.version }}{{ v.version === active?.version ? ' · vigente' : '' }}
      </button>
    </div>

    <div v-if="shown" class="row small">
      <span class="muted">
        v{{ shown.version }} publicada {{ shown.published_at ? since(shown.published_at) : '' }}
        <template v-if="shown.published_by"> por {{ shown.published_by }}</template> — inmutable
      </span>
      <button :disabled="busy" @click="fromVersion(shown)">Duplicar como borrador</button>
    </div>
    <div v-else-if="!hasDraft" class="row">
      <span class="muted">No hay borrador; se muestra la versión vigente (v{{ active?.version }}).</span>
      <button v-if="active" :disabled="busy" @click="fromVersion(active)">Crear borrador desde v{{ active.version }}</button>
    </div>

    <fieldset :disabled="readOnly || busy" class="card stack" style="border: 0">
      <h2>Bandas</h2>
      <p class="small muted">El total (0–8) de los cuatro factores decide la banda. Las bandas no pueden usar xhigh ni max ni {{ FABLE }}. Los presupuestos son valores iniciales a calibrar.</p>
      <table class="small">
        <thead><tr><th>Mín.</th><th>Máx.</th><th>Modelo</th><th>Esfuerzo</th><th>Coste máx. (USD)</th><th>Minutos máx.</th><th>Aviso</th><th /></tr></thead>
        <tbody>
          <tr v-for="(b, i) in policy.bands" :key="i">
            <td><input v-model.number="b.min" type="number" min="0" max="8" style="width: 4em" /></td>
            <td><input v-model.number="b.max" type="number" min="0" max="8" style="width: 4em" /></td>
            <td>
              <select v-model="b.model">
                <option v-for="m in (bandModels.includes(b.model) ? bandModels : [...bandModels, b.model])" :key="m" :value="m">{{ m }}</option>
              </select>
            </td>
            <td><select v-model="b.effort"><option v-for="e in BAND_EFFORTS" :key="e" :value="e">{{ e }}</option></select></td>
            <td><input v-model.number="b.budget.max_cost_usd" type="number" min="0" step="0.5" style="width: 6em" /></td>
            <td><input v-model.number="b.budget.max_minutes" type="number" min="0" style="width: 5em" /></td>
            <td><input v-model="b.warn" /></td>
            <td><button @click="policy.bands.splice(i, 1)">Quitar</button></td>
          </tr>
        </tbody>
      </table>
      <div><button @click="addBand">Añadir banda</button></div>
      <ul v-if="local.length" class="small" style="color: var(--warn)">
        <li v-for="p in local" :key="p">{{ p }}</li>
      </ul>

      <h2>Excepciones</h2>
      <p class="small muted">Lo que una task puede pedir fuera de las bandas. El LLM no elige: solo solicita, y queda bloqueada hasta que una persona la apruebe.</p>
      <div class="row small">
        <strong>Modelos</strong>
        <label v-for="m in exceptionModels" :key="m"><input type="checkbox" :checked="policy.exceptions.models.includes(m)" @change="toggle(policy.exceptions.models, m)" /> {{ m }}</label>
      </div>
      <div class="row small">
        <strong>Esfuerzos</strong>
        <label v-for="e in EXCEPTION_EFFORTS" :key="e"><input type="checkbox" :checked="policy.exceptions.efforts.includes(e)" @change="toggle(policy.exceptions.efforts, e)" /> {{ e }}</label>
      </div>
      <label class="small"><input v-model="policy.exceptions.require_approval" type="checkbox" /> Exigir aprobación de una persona</label>

      <h2>Riesgo</h2>
      <p class="small muted">El riesgo solo añade salvaguardas; nunca cambia el modelo ni el esfuerzo.</p>
      <div v-for="lvl in RISK_LEVELS" :key="lvl" class="row small">
        <strong>{{ lvl }}</strong>
        <template v-if="readOnly"><span>{{ checkText(lvl) }}</span></template>
        <template v-else>
          <label v-for="c in CHECK_IDS" :key="c"><input type="checkbox" :checked="checksOf(lvl).includes(c)" @change="toggle(checksOf(lvl), c)" /> {{ c }}</label>
        </template>
      </div>

      <h2>Delegación</h2>
      <label class="small"><input v-model="policy.delegation.allow_subagents" type="checkbox" /> Permitir subagentes</label>
      <label class="field small">Modelos permitidos para subagentes (separados por comas; vacío = solo el modelo de la task)
        <input v-model="subagentsModel" :disabled="!policy.delegation.allow_subagents" @change="sync" />
      </label>
      <label class="small"><input v-model="policy.delegation.shared_budget" type="checkbox" /> Presupuesto compartido con los subagentes</label>
      <p class="small muted">
        Prohibir subagentes se impone (<code>--disallowedTools</code>). Los modelos de los subagentes solo se detectan después de la
        ejecución y generan una violación; el presupuesto no se reparte por subagente.
      </p>

      <h2>Presupuesto</h2>
      <label class="small"><input v-model="policy.budget.enforce" type="checkbox" /> Cortar al 100 % del presupuesto (pausa con commit WIP)</label>
      <label class="field small">Umbrales de aviso (fracciones, separadas por comas)
        <input v-model="thresholdsModel" @change="sync" />
      </label>
      <p v-if="readOnly" class="small muted">Umbrales: {{ policy.budget.thresholds.map(pct).join(', ') || '—' }}</p>

      <h2>Planes sin puntuar</h2>
      <label class="field small">Comportamiento
        <select v-model="policy.legacy">
          <option value="require_scoring">require_scoring — hay que puntuarlos o replanificar</option>
          <option value="run_as_planned">run_as_planned — se ejecutan como se planificaron (solo modelos registrados, sin xhigh ni max)</option>
        </select>
      </label>
    </fieldset>

    <div v-if="!readOnly" class="row">
      <input v-model="author" placeholder="Tu nombre (auditoría)" style="width: 14em" />
      <button :disabled="busy" @click="save">Guardar borrador</button>
      <button class="primary" :disabled="busy || local.length > 0" @click="publish">Publicar</button>
      <button :disabled="busy" @click="discard">Descartar borrador</button>
    </div>

    <h2>Simulador</h2>
    <div class="card stack">
      <p class="small muted">Puntuación → asignación con {{ shown ? `la versión ${shown.version}` : 'el borrador actual' }}.</p>
      <div class="row small">
        <label v-for="(f, i) in FACTORS" :key="f">{{ f }}
          <select v-model="sim[i]">
            <option :value="null">sin puntuar</option>
            <option :value="0">0</option><option :value="1">1</option><option :value="2">2</option>
          </select>
        </label>
        <label>Riesgo <select v-model="simRisk"><option v-for="r in ['R0', 'R1', 'R2', 'R3']" :key="r" :value="r">{{ r }}</option></select></label>
        <button @click="simulate">Simular</button>
      </div>
      <div v-if="simError" class="alert bad">{{ simError }}</div>
      <div v-if="simResult" class="small">
        <p>
          Total {{ simResult.selection.total }} · estado <code>{{ simResult.selection.status }}</code>
          <template v-if="simResult.complexity"> · complejidad {{ simResult.complexity }}</template>
        </p>
        <p v-if="simResult.selection.model">
          Modelo <code>{{ simResult.selection.model }}</code> · esfuerzo <code>{{ simResult.selection.effort }}</code> ·
          presupuesto {{ simResult.selection.budget.max_cost_usd }} USD / {{ simResult.selection.budget.max_minutes }} min
          <template v-if="simResult.selection.band?.warn"> · aviso: {{ simResult.selection.band.warn }}</template>
        </p>
        <p v-if="simResult.selection.required_checks?.length">Salvaguardas: {{ simResult.selection.required_checks.join(', ') }}</p>
        <ul v-if="simResult.selection.problems?.length"><li v-for="p in simResult.selection.problems" :key="p">{{ p }}</li></ul>
      </div>
    </div>

    <h2>Historial</h2>
    <table class="small">
      <thead><tr><th>Versión</th><th>Estado</th><th>Publicada</th><th>Autor</th><th /></tr></thead>
      <tbody>
        <tr v-for="v in versions" :key="v.version">
          <td>v{{ v.version }}<template v-if="v.version === active?.version"> · vigente</template></td>
          <td>{{ v.status }}</td>
          <td>{{ v.published_at ? since(v.published_at) : '—' }}</td>
          <td>{{ v.published_by || v.created_by || '—' }}</td>
          <td><button v-if="v.status === 'published'" @click="viewing = v.version">Ver</button></td>
        </tr>
      </tbody>
    </table>

    <h2>Qué se impone realmente</h2>
    <table class="small">
      <thead><tr><th>Control</th><th>Mecanismo</th><th>Efectivo</th></tr></thead>
      <tbody>
        <tr v-for="c in CONTROLS" :key="c.control"><td>{{ c.control }}</td><td>{{ c.mechanism }}</td><td>{{ c.effective }}</td></tr>
      </tbody>
    </table>
    <p class="small muted">Lo que el prompt dice al agente sobre presupuesto o delegación es solo informativo.</p>
  </template>
</template>
