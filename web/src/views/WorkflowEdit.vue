<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import { ApiError, workflowsApi } from '../api'
import DiffView from '../components/DiffView.vue'
import WorkflowCanvas from '../workflows/WorkflowCanvas.vue'
import {
  autoLayout,
  connect,
  definitionToGraph,
  disconnect,
  freePosition,
  graphToDefinition,
  isStepNode,
  isEditable,
  layoutOf,
  moveToStage,
  newStep,
  removeStep,
  renameStep,
  renameTool,
  stableJSON,
  STAGES,
  stepKindsFor,
  CLOSING_KINDS,
  SCHEMA_VERSION,
  LANE_LABELS,
  type EdgeKind,
  type WorkflowDefinition,
  type WorkflowLayout,
  type WorkflowMeta,
  type GraphEdge,
  type GraphNode,
  type Point,
  type Stage,
  type StepKind,
  type StepNodeData,
  type ToolDef,
} from '../workflows/graph'
import StepPanel from '../workflows/StepPanel.vue'
import GatesPanel from '../workflows/GatesPanel.vue'
import ToolsPanel from '../workflows/ToolsPanel.vue'
import { KIND_ICONS, KIND_LABELS } from '../workflows/view'
import { dateTime } from '../format'
import { useSession } from '../stores/session'
import { policyLabel } from '../format'
import type { WorkflowDetail, WorkflowIssue, WorkflowVersionView, SkillTemplateView, ValidateWorkflowResponse } from '../types'

// Graphical editor of a flow. The draft is editable; published versions are
// immutable and shown read-only, and can be duplicated as a new draft. The
// server is the authority: every change is validated there (live) and the
// issues are drawn on the nodes. Positions go to layout_json, apart from
// the definition.
const props = defineProps<{ id: string }>()
const session = useSession()

const detail = ref<WorkflowDetail | null>(null)
const prompts = ref<SkillTemplateView[]>([])
const error = ref('')
const notice = ref('')
const busy = ref(false)
const tab = ref<'graph' | 'tools' | 'gates' | 'json' | 'diff'>('graph')

const selectedVersion = ref(0)
const version = computed<WorkflowVersionView | undefined>(() => detail.value?.versions.find((v) => v.version === selectedVersion.value))
const draft = computed(() => detail.value?.versions.find((v) => v.status === 'draft'))
const readonly = computed(() => version.value?.status !== 'draft')

// The editor state: the steps live in the nodes, the tools apart.
const nodes = ref<GraphNode[]>([])
const tools = ref<Record<string, ToolDef>>({})
// What the graph does not draw: schema version, policy and checks.
const meta = ref<WorkflowMeta>({ schema_version: SCHEMA_VERSION })
const editable = ref(false) // false for definitions the graph cannot edit (v1)
const rawDefinition = ref<unknown>(null)
const baseline = ref('')
const canvasKey = ref(0)
// Types of the checks the flow declares: the types a gate may select.
const checkTypes = computed(() => [...new Set(Object.values(meta.value.checks ?? {}).map((c) => c.type))].sort())

const selected = ref<string | null>(null)
const selectedEdge = ref<GraphEdge | null>(null)
const addStage = ref<Stage>('unit')

const definition = computed<unknown>(() => (editable.value ? graphToDefinition(nodes.value, tools.value, meta.value) : rawDefinition.value))
const layout = computed<WorkflowLayout | undefined>(() => (editable.value ? layoutOf(nodes.value) : undefined))
const snapshot = () => JSON.stringify({ d: definition.value, l: layout.value })
const dirty = computed(() => !readonly.value && editable.value && snapshot() !== baseline.value)

async function load(pick?: number) {
  try {
    const [d, p] = await Promise.all([workflowsApi.get(props.id), workflowsApi.prompts().catch(() => [])])
    detail.value = d
    prompts.value = p
    error.value = ''
    const want = pick ?? (d.versions.find((v) => v.status === 'draft') ?? d.versions.find((v) => v.version === d.published_version))?.version
    selectVersion(want ?? d.versions[d.versions.length - 1]?.version ?? 0)
  } catch (e) {
    error.value = (e as Error).message
  }
}
onMounted(load)
watch(() => props.id, () => load())

function selectVersion(n: number) {
  selectedVersion.value = n
  const v = version.value
  selected.value = null
  selectedEdge.value = null
  rawDefinition.value = v?.definition ?? null
  const def = v?.definition as WorkflowDefinition | undefined
  editable.value = isEditable(def)
  if (def && editable.value) {
    const g = definitionToGraph(def, v?.layout as WorkflowLayout | undefined)
    nodes.value = g.nodes
    tools.value = g.tools
    meta.value = g.meta
  } else {
    nodes.value = []
    tools.value = {}
    meta.value = { schema_version: SCHEMA_VERSION }
    if (tab.value === 'graph' || tab.value === 'tools') tab.value = 'json'
  }
  baseline.value = snapshot()
  canvasKey.value++
}

function confirmDiscard() {
  return !dirty.value || window.confirm('Hay cambios sin guardar en el borrador. ¿Descartarlos?')
}
function pickVersion(n: number) {
  if (n !== selectedVersion.value && confirmDiscard()) selectVersion(n)
}
onBeforeRouteLeave(() => confirmDiscard())
const beforeUnload = (e: BeforeUnloadEvent) => {
  if (dirty.value) e.preventDefault()
}
window.addEventListener('beforeunload', beforeUnload)
onUnmounted(() => window.removeEventListener('beforeunload', beforeUnload))

// Live validation, debounced, on every change of the definition.
const validation = ref<ValidateWorkflowResponse | null>(null)
let validateTimer: number | undefined
let validateSeq = 0
watch(
  () => JSON.stringify(definition.value),
  () => {
    window.clearTimeout(validateTimer)
    if (!definition.value) return
    validateTimer = window.setTimeout(async () => {
      const seq = ++validateSeq
      try {
        const r = await workflowsApi.validate(definition.value)
        if (seq === validateSeq) validation.value = r
      } catch (e) {
        if (seq === validateSeq) validation.value = { valid: false, has_tests: false, policy: undefined, issues: [{ code: 'validate_failed', detail: (e as Error).message }] }
      }
    }, 400)
  },
)
onUnmounted(() => window.clearTimeout(validateTimer))

const issues = computed<WorkflowIssue[]>(() => validation.value?.issues ?? [])
const issuesByStep = computed(() => {
  const out: Record<string, string[]> = {}
  for (const i of issues.value) if (i.step_id) (out[i.step_id] ??= []).push(`${i.code}: ${i.detail ?? ''}`)
  return out
})
// Issues located on a check, grouped by its id.
const checkIssues = computed(() => issues.value.filter((i) => i.check && !i.step_id))
const schemaVersion = computed(() => (definition.value as { schema_version?: number } | null)?.schema_version)
const toolIssues = computed(() => issues.value.filter((i) => i.tool))
// Issues located on a gate (v4 checkpoints).
const gateIssues = computed(() => issues.value.filter((i) => i.gate))
const workflowIssues = computed(() => issues.value.filter((i) => !i.step_id && !i.tool && !i.check && !i.gate))

const selectedNode = computed(() => nodes.value.filter(isStepNode).find((n) => n.id === selected.value))
const agentsOfStage = computed(() =>
  nodes.value
    .filter(isStepNode)
    .filter((n) => n.data.stage === selectedNode.value?.data.stage && n.data.step.kind === 'agent' && n.id !== selected.value)
    .map((n) => n.id),
)
const usedBy = computed(() => {
  const out: Record<string, string[]> = {}
  for (const n of nodes.value.filter(isStepNode)) if (n.data.step.kind === 'tool' && n.data.step.tool) (out[n.data.step.tool] ??= []).push(n.id)
  return out
})
const models = computed(() => session.config?.implement_models_available ?? [])

// Graph operations. They mutate the steps; the definition, the edges and
// the validation follow from them.
function onSelect(id: string | null) {
  selected.value = id
  selectedEdge.value = null
}
function onSelectEdge(e: GraphEdge) {
  selectedEdge.value = e
  selected.value = null
}
function onConnect(kind: EdgeKind, source: string, target: string) {
  const err = connect(nodes.value, kind, source, target)
  notice.value = err ?? ''
}
function onMove(id: string, p: Point) {
  const n = nodes.value.find((x) => x.id === id)
  if (n) n.position = p
}
function removeEdge() {
  if (selectedEdge.value) disconnect(nodes.value, selectedEdge.value)
  selectedEdge.value = null
}
function addStep(kind: StepKind) {
  const step = newStep(nodes.value, kind, tools.value)
  const stage: Stage = CLOSING_KINDS[kind] ?? addStage.value
  const data: StepNodeData = { stage, step }
  nodes.value.push({ id: step.id, type: kind, position: freePosition(nodes.value, stage), data })
  selected.value = step.id
  selectedEdge.value = null
}
function removeSelected() {
  if (!selected.value) return
  nodes.value = removeStep(nodes.value, selected.value)
  selected.value = null
}
function rename(id: string) {
  if (!selected.value) return
  if (nodes.value.some((n) => n.id === id)) {
    notice.value = `Ya hay un paso «${id}»`
    return
  }
  renameStep(nodes.value, selected.value, id)
  selected.value = id
  notice.value = ''
}
function changeStage(stage: Stage) {
  if (selected.value) moveToStage(nodes.value, selected.value, stage)
}
function relayout() {
  const pos = autoLayout(graphToDefinition(nodes.value, tools.value, meta.value))
  for (const n of nodes.value.filter(isStepNode)) n.position = { ...(pos[n.id] ?? n.position) }
  canvasKey.value++
}
function addTool(name: string) {
  tools.value[name] = { command: '', evaluator: 'exit-code' }
}
function removeTool(name: string) {
  delete tools.value[name]
}
function onRenameTool(from: string, to: string) {
  renameTool(nodes.value, tools.value, from, to)
}

// Server actions.
async function act(fn: () => Promise<number | undefined>, ok: string) {
  busy.value = true
  error.value = ''
  notice.value = ''
  try {
    const pick = await fn()
    await load(pick)
    notice.value = ok
  } catch (e) {
    error.value = (e as Error).message
    if (e instanceof ApiError && e.issues.length) validation.value = { valid: false, has_tests: false, policy: undefined, issues: e.issues }
  } finally {
    busy.value = false
  }
}
const save = () =>
  act(async () => (await workflowsApi.saveDraft(props.id, definition.value, layout.value)).version, 'Borrador guardado.')
const publish = () =>
  act(async () => {
    if (dirty.value) await workflowsApi.saveDraft(props.id, definition.value, layout.value)
    return (await workflowsApi.publish(props.id)).version
  }, 'Versión publicada.')
const duplicate = () =>
  act(async () => (await workflowsApi.duplicate(props.id, selectedVersion.value)).version, 'Borrador creado a partir de la versión.')
function discard() {
  if (!window.confirm('¿Descartar el borrador? Las versiones publicadas no cambian.')) return
  baseline.value = snapshot() // nothing left to protect
  act(async () => {
    await workflowsApi.discardDraft(props.id)
    return undefined
  }, 'Borrador descartado.')
}
async function renameWorkflow() {
  const name = window.prompt('Nuevo nombre del workflow', detail.value?.name ?? '')
  if (!name?.trim() || name.trim() === detail.value?.name) return
  act(async () => {
    await workflowsApi.rename(props.id, name.trim())
    return selectedVersion.value
  }, 'Workflow renombrado.')
}

// JSON and diff between versions (or against the unsaved editor state).
const jsonText = computed(() => JSON.stringify(definition.value, null, 2))
const CURRENT = -1
const diffFrom = ref(0)
const diffTo = ref(CURRENT)
watch(
  () => [detail.value, selectedVersion.value] as const,
  () => {
    const others = (detail.value?.versions ?? []).filter((v) => v.status === 'published' && v.version !== selectedVersion.value)
    diffFrom.value = others[others.length - 1]?.version ?? selectedVersion.value
    diffTo.value = CURRENT
  },
)
const defOf = (n: number) => (n === CURRENT ? definition.value : detail.value?.versions.find((v) => v.version === n)?.definition)
const diffBefore = computed(() => stableJSON(defOf(diffFrom.value) ?? {}))
const diffAfter = computed(() => stableJSON(defOf(diffTo.value) ?? {}))
</script>

<template>
  <div v-if="error" class="alert bad">{{ error }}</div>
  <p v-if="!detail" class="muted">Cargando…</p>
  <template v-else>
    <div class="row spread" style="margin-bottom: 8px">
      <div class="row">
        <router-link to="/workflows" class="small">← Workflows</router-link>
        <h1 style="margin: 0">{{ detail.name }}</h1>
        <button class="link small" @click="renameWorkflow">renombrar</button>
        <span v-if="detail.global_default" class="badge accent">global por defecto</span>
        <span class="badge">{{ detail.space_id ? 'de cuaderno' : 'global' }}</span>
      </div>
      <div class="row">
        <template v-if="!readonly">
          <button :disabled="busy || !dirty" @click="save">Guardar borrador</button>
          <button class="primary" :disabled="busy || (validation ? !validation.valid : false)" @click="publish">Publicar</button>
          <button class="danger" :disabled="busy" @click="discard">Descartar borrador</button>
        </template>
        <button
          v-else
          :disabled="busy || !!draft"
          :title="draft ? `Ya hay un borrador (v${draft.version})` : ''"
          @click="duplicate"
        >Duplicar como borrador</button>
      </div>
    </div>

    <div class="row versions small">
      <span class="muted">Versiones:</span>
      <button
        v-for="v in detail.versions"
        :key="v.version"
        class="small"
        :class="{ primary: v.version === selectedVersion }"
        :title="v.status === 'published' ? 'Publicada ' + dateTime(v.published_at) : 'Borrador'"
        @click="pickVersion(v.version)"
      >v{{ v.version }}{{ v.status === 'draft' ? ' (borrador)' : '' }}</button>
      <span v-if="readonly" class="badge">solo lectura: las versiones publicadas no cambian</span>
      <span v-if="dirty" class="badge warn">cambios sin guardar</span>
      <span v-if="validation" class="badge" :class="validation.valid ? 'ok' : 'bad'">
        {{ validation.valid ? 'válido' : `${validation.issues.length} problema${validation.issues.length === 1 ? '' : 's'}` }}
      </span>
      <span v-if="validation?.policy" class="badge" title="Perfil de entrega del workflow">perfil: {{ policyLabel[validation.policy] ?? validation.policy }}</span>
      <span v-if="validation?.policy === 'untested'" class="badge bad" title="Ninguna comprobación obligatoria: la entrega no se prueba">entrega sin pruebas</span>
      <span v-if="schemaVersion === 3" class="badge warn" title="Las ejecuciones nuevas lo ejecutan con la integración automática heredada; duplícalo como v4 para trabajar con rama por historia">v3: integración heredada</span>
      <span v-else-if="schemaVersion !== undefined && schemaVersion !== SCHEMA_VERSION" class="badge bad" title="Las ejecuciones nuevas rechazan los workflows v1/v2 y no se pueden publicar">v{{ schemaVersion }}: no ejecutable, migrar a v4</span>
    </div>
    <div v-if="notice" class="alert ok small">{{ notice }}</div>
    <ul v-if="checkIssues.length" class="alert bad small issues">
      <li v-for="(i, n) in checkIssues" :key="n">comprobación <code>{{ i.check }}</code>: <code>{{ i.code }}</code> {{ i.detail }}</li>
    </ul>
    <ul v-if="gateIssues.length" class="alert bad small issues">
      <li v-for="(i, n) in gateIssues" :key="n">punto de control <code>{{ i.gate }}</code>: <code>{{ i.code }}</code> {{ i.detail }}</li>
    </ul>
    <ul v-if="workflowIssues.length" class="alert bad small issues">
      <li v-for="(i, n) in workflowIssues" :key="n"><code>{{ i.code }}</code> {{ i.detail }}</li>
    </ul>

    <div class="tabs">
      <button v-if="editable" :class="{ active: tab === 'graph' }" @click="tab = 'graph'">Grafo</button>
      <button v-if="editable" :class="{ active: tab === 'tools' }" @click="tab = 'tools'">
        Herramientas ({{ Object.keys(tools).length }})<span v-if="toolIssues.length" class="err"> ⚠</span>
      </button>
      <button v-if="editable && meta.schema_version === SCHEMA_VERSION" :class="{ active: tab === 'gates' }" @click="tab = 'gates'">Puntos de control</button>
      <button :class="{ active: tab === 'json' }" @click="tab = 'json'">JSON</button>
      <button :class="{ active: tab === 'diff' }" @click="tab = 'diff'">Diff</button>
    </div>
    <div v-if="!editable" class="alert warn small">
      Esta versión usa <code>schema_version: 1</code>: el editor gráfico no la edita. Duplícala y reescríbela o consulta su JSON.
    </div>

    <div v-show="tab === 'graph' && editable" class="editor">
      <div class="stack">
        <div v-if="!readonly" class="row small palette">
          <span class="muted">Añadir en</span>
          <select v-model="addStage">
            <option v-for="s in STAGES" :key="s" :value="s">{{ LANE_LABELS[s] }}</option>
          </select>
          <button v-for="k in stepKindsFor(meta.schema_version)" :key="k" class="small" @click="addStep(k)">{{ KIND_ICONS[k] }} {{ KIND_LABELS[k] }}</button>
          <button class="small link" @click="relayout">Reordenar</button>
        </div>
        <WorkflowCanvas
          :key="canvasKey"
          :nodes="nodes"
          :tools="tools"
          :issues="issuesByStep"
          :readonly="readonly"
          :selected="selected"
          @select="onSelect"
          @select-edge="onSelectEdge"
          @connect="onConnect"
          @move="onMove"
        />
        <p class="small muted legend">
          Arrastra desde el punto derecho de un paso a otro para ordenarlos (<b>after</b>, línea continua). Desde el punto
          inferior de una herramienta o de un adversario hasta el punto superior de un agente para devolverle el feedback
          (línea discontinua, con su tope). Los pasos se ejecutan uno a uno, en orden.
        </p>
      </div>
      <aside class="card side">
        <StepPanel
          v-if="selectedNode"
          :key="selectedNode.id"
          :step="selectedNode.data.step"
          :stage="selectedNode.data.stage"
          :agents="agentsOfStage"
          :tools="Object.keys(tools).sort()"
          :prompts="prompts"
          :models="models"
          :issues="issues.filter((i) => i.step_id === selectedNode?.id)"
          :checks="meta.checks ? Object.keys(meta.checks).sort() : undefined"
          :readonly="readonly"
          @rename="rename"
          @stage="changeStage"
          @remove="removeSelected"
        />
        <div v-else-if="selectedEdge" class="stack">
          <h3>{{ selectedEdge.data.kind === 'after' ? 'Orden (after)' : 'Feedback' }}</h3>
          <p class="small">
            <code>{{ selectedEdge.source }}</code> → <code>{{ selectedEdge.target }}</code>
            <span v-if="selectedEdge.label" class="muted"> · {{ selectedEdge.label }}</span>
          </p>
          <p v-if="selectedEdge.data.kind === 'feedback'" class="small muted">
            Reanuda la sesión de <code>{{ selectedEdge.target }}</code> con un extracto generado por código. El tope se
            cambia en las propiedades de <code>{{ selectedEdge.source }}</code>.
          </p>
          <button v-if="!readonly" class="small danger" @click="removeEdge">Quitar arista</button>
        </div>
        <p v-else class="small muted">Selecciona un paso o una arista para ver sus propiedades.</p>
      </aside>
    </div>

    <ToolsPanel
      v-if="tab === 'tools' && editable"
      :tools="tools"
      :issues="toolIssues"
      :readonly="readonly"
      :used-by="usedBy"
      @add="addTool"
      @remove="removeTool"
      @rename="onRenameTool"
    />

    <GatesPanel
      v-if="tab === 'gates' && editable"
      :gates="meta.gates"
      :available="checkTypes"
      :readonly="readonly"
      @update="(g) => (meta = { ...meta, gates: g })"
    />

    <pre v-if="tab === 'json'" class="json">{{ jsonText }}</pre>

    <div v-if="tab === 'diff'" class="stack">
      <div class="row small">
        <label class="field">Desde
          <select v-model.number="diffFrom">
            <option v-for="v in detail.versions" :key="v.version" :value="v.version">v{{ v.version }} ({{ v.status === 'draft' ? 'borrador guardado' : 'publicada' }})</option>
          </select>
        </label>
        <label class="field">Hasta
          <select v-model.number="diffTo">
            <option :value="CURRENT">v{{ selectedVersion }} en el editor</option>
            <option v-for="v in detail.versions" :key="v.version" :value="v.version">v{{ v.version }} ({{ v.status === 'draft' ? 'borrador guardado' : 'publicada' }})</option>
          </select>
        </label>
      </div>
      <DiffView :before="diffBefore" :after="diffAfter" />
    </div>
  </template>
</template>

<style scoped>
.versions { margin-bottom: 12px; }
.issues { margin: 0 0 12px; padding-left: 28px; }
.editor { display: grid; grid-template-columns: minmax(0, 1fr) 280px; gap: 12px; align-items: start; }
.side { max-height: 640px; overflow: auto; }
.palette select { font-size: 12.5px; }
.legend { margin: 0; }
.err { color: var(--bad); }
@media (max-width: 1100px) {
  .editor { grid-template-columns: 1fr; }
}
</style>
