// Pure conversion between a v2, v3 or v4 flow definition (definition_json,
// mirrors internal/workflowdef) and the graph the editor draws. It holds no
// state: the steps live in the nodes, the edges are derived from "after" and
// from on_fail / on_findings, and the node positions go to layout_json, never
// to the definition. The rest of the definition (schema version, policy,
// checks and gates) travels untouched beside the graph as its WorkflowMeta. The
// server validates whatever this produces.

export type StepKind = 'agent' | 'tool' | 'human' | 'integrate' | 'publish_unit' | 'finalize_idea'
export type Stage = 'unit' | 'final'

// SCHEMA_VERSION is the schema new flows are written in: v4, a branch per
// story where each unit is published into it and the story is finalized; the
// integration into the target branch is not a step.
export const SCHEMA_VERSION = 4

export const STAGES: Stage[] = ['unit', 'final']
// STEP_KINDS are the kinds of a v4 flow; v2 and v3 flows use
// LEGACY_STEP_KINDS, with integrate. The canvas draws ALL_STEP_KINDS.
export const STEP_KINDS: StepKind[] = ['agent', 'tool', 'human', 'publish_unit', 'finalize_idea']
export const LEGACY_STEP_KINDS: StepKind[] = ['agent', 'tool', 'human', 'integrate']
export const ALL_STEP_KINDS: StepKind[] = ['agent', 'tool', 'human', 'integrate', 'publish_unit', 'finalize_idea']
// CLOSING_KINDS close a stage: they always run, last, in the stage given.
export const CLOSING_KINDS: Partial<Record<StepKind, Stage>> = { integrate: 'final', publish_unit: 'unit', finalize_idea: 'final' }

// stepKindsFor is the palette of a schema version.
export function stepKindsFor(schemaVersion: number | undefined): StepKind[] {
  return schemaVersion === SCHEMA_VERSION ? STEP_KINDS : LEGACY_STEP_KINDS
}
export const SEVERITIES = ['blocker', 'should', 'nit']
export const DEFAULT_SEVERITIES = ['blocker', 'should']
export const COMPLEXITY_LEVELS = ['low', 'medium', 'high']
export const EVALUATORS = ['exit-code', 'go-test-json']
export const PLAIN_PREDICATES = [
  'previous_failed',
  'blocking_questions_open',
  'questions_answered',
  'dependencies_done',
  'required_tests_green',
  'required_tests_failed',
]
export const DEFAULT_FEEDBACK_ATTEMPTS = 3

export interface OnFail {
  feedback_to: string
  max_attempts: number
}

export interface OnFindings {
  feedback_to: string
  max_attempts: number
  severity?: string[]
}

export interface WorkflowStep {
  id: string
  kind: StepKind
  tool?: string
  after?: string[]
  when?: string
  max_attempts?: number
  prompt?: string
  session?: string
  output?: string
  model?: string
  model_by_complexity?: Record<string, string>
  optional?: boolean
  on_fail?: OnFail
  on_findings?: OnFindings
  // v3 and v4: the id of the check the step produces.
  check?: string
}

export interface ToolDef {
  command: string
  evaluator?: string
  timeout_seconds?: number
  commit?: boolean
}

export interface CheckDef {
  type: string
  scope: string
  required: boolean
  required_when?: string
}

// GateDef mirrors workflow.Gate: the checks a checkpoint of the story branch
// lifecycle runs again on its candidate (v4).
export interface GateDef {
  check_types: string[]
  skip_if_tree_tested?: boolean
  allow_urgent_skip?: boolean
}

export interface WorkflowGates {
  publish_unit?: GateDef
  finalize_idea?: GateDef
  integration?: GateDef
}

export interface WorkflowDefinition {
  schema_version: number
  unit?: WorkflowStep[]
  final?: WorkflowStep[]
  tools?: Record<string, ToolDef>
  // v3 and v4: the delivery profile and the quality checks.
  policy?: string
  checks?: Record<string, CheckDef>
  // v4: the checks run at each checkpoint; an omitted gate takes its default.
  gates?: WorkflowGates
  // v1 only; the graphical editor does not edit v1 definitions.
  phase_type?: string
  steps?: unknown[]
}

// WorkflowMeta is what the graph does not draw: the schema version, the policy
// and checks of v3 and v4, and the gates of v4.
export type WorkflowMeta = Omit<WorkflowDefinition, 'unit' | 'final' | 'tools' | 'phase_type' | 'steps'>

export interface Point {
  x: number
  y: number
}

// WorkflowLayout is layout_json: node positions by step id.
export interface WorkflowLayout {
  nodes: Record<string, Point>
}

export interface StepNodeData {
  stage: Stage
  step: WorkflowStep
}

export interface LaneNodeData {
  stage: Stage
  label: string
}

export interface GraphNode {
  id: string
  type: StepKind | 'lane'
  position: Point
  data: StepNodeData | LaneNodeData
  draggable?: boolean
  selectable?: boolean
  connectable?: boolean
  zIndex?: number
  style?: Record<string, string>
}

export type EdgeKind = 'after' | 'feedback'

export interface GraphEdge {
  id: string
  source: string
  target: string
  sourceHandle?: string
  targetHandle?: string
  label?: string
  data: { kind: EdgeKind }
  animated?: boolean
  class?: string
}

export interface WorkflowGraph {
  // Step nodes in declaration order: unit first, then final.
  nodes: GraphNode[]
  edges: GraphEdge[]
  tools: Record<string, ToolDef>
  meta: WorkflowMeta
}

// Geometry of the auto-layout and of the lanes.
export const NODE_W = 180
export const NODE_H = 64
const COL = 230
const ROW = 96
const LANE_PAD = 36
const LANE_GAP = 60

// isEditable tells whether the graph edits a definition: v2, v3 and v4 (v1
// has no stages).
export function isEditable(def: WorkflowDefinition | null | undefined): boolean {
  return !!def && [2, 3, SCHEMA_VERSION].includes(def.schema_version)
}

export function stageSteps(def: WorkflowDefinition, stage: Stage): WorkflowStep[] {
  return (stage === 'unit' ? def.unit : def.final) ?? []
}

export function isStepNode(n: GraphNode): n is GraphNode & { data: StepNodeData } {
  return n.type !== 'lane'
}

const clone = <T>(v: T): T => JSON.parse(JSON.stringify(v)) as T

// definitionToGraph builds the nodes (one per step, positioned by layout or
// by the auto-layout) and the edges of a definition, and keeps the rest of it
// as the meta.
export function definitionToGraph(def: WorkflowDefinition, layout?: WorkflowLayout | null): WorkflowGraph {
  const auto = autoLayout(def)
  const nodes: GraphNode[] = []
  for (const stage of STAGES) {
    for (const s of stageSteps(def, stage)) {
      const step = clone(s)
      nodes.push({
        id: step.id,
        type: step.kind,
        position: { ...(layout?.nodes?.[step.id] ?? auto[step.id] ?? { x: 0, y: 0 }) },
        data: { stage, step },
      })
    }
  }
  return { nodes, edges: edgesOf(nodes), tools: clone(def.tools ?? {}), meta: metaOf(def) }
}

// metaOf is the part of a definition the graph does not draw.
export function metaOf(def: WorkflowDefinition): WorkflowMeta {
  const meta: WorkflowMeta = { schema_version: def.schema_version }
  if (def.policy !== undefined) meta.policy = def.policy
  if (def.checks !== undefined) meta.checks = clone(def.checks)
  if (def.gates !== undefined) meta.gates = clone(def.gates)
  return meta
}

// graphToDefinition collects the steps of the nodes per stage over the meta.
// Each stage is sorted so a step follows the steps it depends on, keeping
// the editor's order otherwise (the circuit runs steps in declaration order).
export function graphToDefinition(nodes: GraphNode[], tools: Record<string, ToolDef>, meta: WorkflowMeta): WorkflowDefinition {
  const def: WorkflowDefinition = { ...clone(meta), unit: [], final: [] }
  for (const stage of STAGES) {
    const steps = nodes.filter(isStepNode).filter((n) => n.data.stage === stage).map((n) => cleanStep(n.data.step))
    def[stage] = stableTopoSort(steps)
  }
  const t: Record<string, ToolDef> = {}
  for (const name of Object.keys(tools).sort()) t[name] = cleanTool(tools[name])
  if (Object.keys(t).length) def.tools = t
  return def
}

// layoutOf is layout_json for the current positions of the step nodes.
export function layoutOf(nodes: GraphNode[]): WorkflowLayout {
  const out: WorkflowLayout = { nodes: {} }
  for (const n of nodes.filter(isStepNode)) out.nodes[n.id] = { x: Math.round(n.position.x), y: Math.round(n.position.y) }
  return out
}

// edgesOf derives the edges from the steps: solid "after" edges and dashed
// feedback edges, labelled with their limit, from a tool or adversary to
// the agent whose session they resume.
export function edgesOf(nodes: GraphNode[]): GraphEdge[] {
  const edges: GraphEdge[] = []
  for (const n of nodes.filter(isStepNode)) {
    const s = n.data.step
    for (const dep of s.after ?? []) {
      edges.push({ id: afterEdgeId(dep, s.id), source: dep, target: s.id, sourceHandle: 'out', targetHandle: 'in', data: { kind: 'after' } })
    }
    const fb = feedbackOf(s)
    if (fb) {
      edges.push({
        id: feedbackEdgeId(s.id),
        source: s.id,
        target: fb.feedback_to,
        sourceHandle: 'feedback',
        targetHandle: 'feedback-in',
        label: `${s.kind === 'tool' ? 'fallo' : 'hallazgos'} ×${fb.max_attempts}`,
        data: { kind: 'feedback' },
        animated: true,
        class: 'feedback',
      })
    }
  }
  return edges
}

export const afterEdgeId = (source: string, target: string) => `after:${source}->${target}`
export const feedbackEdgeId = (source: string) => `feedback:${source}`

export function feedbackOf(s: WorkflowStep): OnFail | OnFindings | undefined {
  return s.kind === 'tool' ? s.on_fail : s.on_findings
}

// canGiveFeedback tells whether a step may send feedback: a tool (on_fail)
// or an agent whose output is findings (on_findings).
export function canGiveFeedback(s: WorkflowStep): boolean {
  return s.kind === 'tool' || (s.kind === 'agent' && s.output === 'findings')
}

// connect applies a new edge to the steps: "after" adds a dependency of
// target on source; "feedback" points source's on_fail / on_findings at
// target. It returns an error message when the edge makes no sense; the
// server still validates the rest (stages, order).
export function connect(nodes: GraphNode[], kind: EdgeKind, source: string, target: string): string | null {
  const from = stepNode(nodes, source)
  const to = stepNode(nodes, target)
  if (!from || !to) return 'Paso desconocido'
  if (source === target) return 'Un paso no puede apuntarse a sí mismo'
  if (from.data.stage !== to.data.stage) return 'Las aristas no cruzan de carril'
  if (kind === 'after') {
    const after = to.data.step.after ?? []
    if (!after.includes(source)) to.data.step.after = [...after, source]
    return null
  }
  if (!canGiveFeedback(from.data.step)) return 'Solo una herramienta o un agente con salida «findings» devuelve feedback'
  if (to.data.step.kind !== 'agent') return 'El feedback vuelve a un paso agent'
  const s = from.data.step
  if (s.kind === 'tool') s.on_fail = { feedback_to: target, max_attempts: s.on_fail?.max_attempts ?? DEFAULT_FEEDBACK_ATTEMPTS }
  else s.on_findings = { ...s.on_findings, feedback_to: target, max_attempts: s.on_findings?.max_attempts ?? DEFAULT_FEEDBACK_ATTEMPTS }
  return null
}

// disconnect removes what an edge stands for.
export function disconnect(nodes: GraphNode[], edge: Pick<GraphEdge, 'source' | 'target' | 'data'>) {
  if (edge.data.kind === 'after') {
    const to = stepNode(nodes, edge.target)
    if (to) to.data.step.after = (to.data.step.after ?? []).filter((d) => d !== edge.source)
    return
  }
  const from = stepNode(nodes, edge.source)
  if (!from) return
  delete from.data.step.on_fail
  delete from.data.step.on_findings
}

// renameStep changes a step id and every reference to it.
export function renameStep(nodes: GraphNode[], from: string, to: string) {
  for (const n of nodes.filter(isStepNode)) {
    const s = n.data.step
    if (n.id === from) {
      n.id = to
      s.id = to
    }
    if (s.after) s.after = s.after.map((d) => (d === from ? to : d))
    if (s.on_fail?.feedback_to === from) s.on_fail.feedback_to = to
    if (s.on_findings?.feedback_to === from) s.on_findings.feedback_to = to
  }
}

// removeStep drops a step and the references to it.
export function removeStep(nodes: GraphNode[], id: string): GraphNode[] {
  const rest = nodes.filter((n) => n.id !== id)
  for (const n of rest.filter(isStepNode)) {
    const s = n.data.step
    if (s.after) s.after = s.after.filter((d) => d !== id)
    if (s.on_fail?.feedback_to === id) delete s.on_fail
    if (s.on_findings?.feedback_to === id) delete s.on_findings
  }
  return rest
}

// newStep is a fresh step of a kind with a free id and sensible defaults.
export function newStep(nodes: GraphNode[], kind: StepKind, tools: Record<string, ToolDef>): WorkflowStep {
  const taken = new Set(nodes.map((n) => n.id))
  let id: string = kind
  for (let i = 2; taken.has(id); i++) id = `${kind}_${i}`
  const s: WorkflowStep = { id, kind }
  if (kind === 'agent') s.session = 'new'
  if (kind === 'tool') s.tool = Object.keys(tools).sort()[0] ?? ''
  return s
}

// freePosition places a new node at the end of its lane.
export function freePosition(nodes: GraphNode[], stage: Stage): Point {
  const lanes = laneBoxes(nodes)
  const box = lanes[stage]
  const same = nodes.filter(isStepNode).filter((n) => n.data.stage === stage)
  if (!same.length) return { x: box.x + LANE_PAD, y: box.y + LANE_PAD }
  const right = Math.max(...same.map((n) => n.position.x))
  const top = Math.min(...same.map((n) => n.position.y))
  return { x: right + COL, y: top }
}

export interface Box {
  x: number
  y: number
  width: number
  height: number
}

// laneBoxes are the rectangles of the Task and Final lanes: the bounding
// box of their nodes plus a margin; an empty lane keeps a default size.
export function laneBoxes(nodes: GraphNode[]): Record<Stage, Box> {
  const steps = nodes.filter(isStepNode)
  const bounds = (stage: Stage): Box | null => {
    const ns = steps.filter((n) => n.data.stage === stage)
    if (!ns.length) return null
    const x0 = Math.min(...ns.map((n) => n.position.x)) - LANE_PAD
    const y0 = Math.min(...ns.map((n) => n.position.y)) - LANE_PAD
    const x1 = Math.max(...ns.map((n) => n.position.x + NODE_W)) + LANE_PAD
    const y1 = Math.max(...ns.map((n) => n.position.y + NODE_H)) + LANE_PAD
    return { x: x0, y: y0, width: x1 - x0, height: y1 - y0 }
  }
  const unit = bounds('unit') ?? { x: -LANE_PAD, y: -LANE_PAD, width: NODE_W + 2 * LANE_PAD, height: NODE_H + 2 * LANE_PAD }
  const final = bounds('final') ?? {
    x: unit.x,
    y: unit.y + unit.height + LANE_GAP,
    width: NODE_W + 2 * LANE_PAD,
    height: NODE_H + 2 * LANE_PAD,
  }
  // Both lanes share left edge and width so they read as two rows.
  const x = Math.min(unit.x, final.x)
  const right = Math.max(unit.x + unit.width, final.x + final.width)
  return {
    unit: { ...unit, x, width: right - x },
    final: { ...final, x, width: right - x },
  }
}

export const LANE_LABELS: Record<Stage, string> = { unit: 'Task (por cada task)', final: 'Final (una vez)' }

// laneNodes are the background nodes that draw the lanes.
export function laneNodes(nodes: GraphNode[]): GraphNode[] {
  const boxes = laneBoxes(nodes)
  return STAGES.map((stage) => ({
    id: `lane:${stage}`,
    type: 'lane',
    position: { x: boxes[stage].x, y: boxes[stage].y },
    data: { stage, label: LANE_LABELS[stage] },
    draggable: false,
    selectable: false,
    connectable: false,
    zIndex: -1,
    style: { width: `${boxes[stage].width}px`, height: `${boxes[stage].height}px` },
  }))
}

// autoLayout places each stage in its lane: columns by depth of "after",
// rows in declaration order within a column; the final lane goes below.
export function autoLayout(def: WorkflowDefinition): Record<string, Point> {
  const out: Record<string, Point> = {}
  let top = 0
  for (const stage of STAGES) {
    const steps = stageSteps(def, stage)
    const depth = depths(steps)
    const rows: Record<number, number> = {}
    let maxRow = 0
    for (const s of steps) {
      const d = depth[s.id] ?? 0
      const r = rows[d] ?? 0
      rows[d] = r + 1
      maxRow = Math.max(maxRow, r)
      out[s.id] = { x: d * COL, y: top + r * ROW }
    }
    top += (maxRow + 1) * ROW - (ROW - NODE_H) + 2 * LANE_PAD + LANE_GAP
  }
  return out
}

// depths is the longest chain of "after" before each step (cycles and
// unknown references count as depth 0; the server reports them).
function depths(steps: WorkflowStep[]): Record<string, number> {
  const byId = new Map(steps.map((s) => [s.id, s]))
  const memo: Record<string, number> = {}
  const visit = (id: string, path: Set<string>): number => {
    if (memo[id] !== undefined) return memo[id]
    const s = byId.get(id)
    if (!s || path.has(id)) return 0
    path.add(id)
    let d = 0
    for (const dep of s.after ?? []) if (byId.has(dep) && !path.has(dep)) d = Math.max(d, visit(dep, path) + 1)
    path.delete(id)
    memo[id] = d
    return d
  }
  for (const s of steps) visit(s.id, new Set())
  return memo
}

// stableTopoSort orders steps so dependencies come first, otherwise keeping
// the given order. Steps in a cycle keep their place (the server rejects it).
export function stableTopoSort(steps: WorkflowStep[]): WorkflowStep[] {
  const ids = new Set(steps.map((s) => s.id))
  const placed = new Set<string>()
  const out: WorkflowStep[] = []
  let rest = [...steps]
  while (rest.length) {
    const i = rest.findIndex((s) => (s.after ?? []).every((d) => !ids.has(d) || placed.has(d)))
    const next = i >= 0 ? rest[i] : rest[0]
    out.push(next)
    placed.add(next.id)
    rest = rest.filter((s) => s !== next)
  }
  return out
}

// cleanStep drops empty fields and those the kind does not use, so the
// strict parser of the server gets only meaningful settings.
export function cleanStep(s: WorkflowStep): WorkflowStep {
  const out: WorkflowStep = { id: s.id.trim(), kind: s.kind }
  const closing = !!CLOSING_KINDS[s.kind]
  if (s.kind === 'tool' && s.tool) out.tool = s.tool
  if (s.after?.length) out.after = [...s.after]
  // integrate keeps its condition (v2 and v3 accept it); the v4 closing
  // steps always run.
  if (s.when?.trim() && (s.kind === 'integrate' || !closing)) out.when = s.when.trim()
  if (s.max_attempts) out.max_attempts = s.max_attempts
  if (s.kind === 'agent') {
    if (s.prompt?.trim()) out.prompt = s.prompt.trim()
    if (s.session) out.session = s.session
    if (s.output) out.output = s.output
    if (s.model?.trim()) out.model = s.model.trim()
    const mbc = Object.entries(s.model_by_complexity ?? {}).filter(([, m]) => m?.trim())
    if (mbc.length) out.model_by_complexity = Object.fromEntries(mbc.map(([k, m]) => [k, m.trim()]))
    if (s.on_findings) {
      out.on_findings = { feedback_to: s.on_findings.feedback_to, max_attempts: s.on_findings.max_attempts }
      if (s.on_findings.severity?.length) out.on_findings.severity = [...s.on_findings.severity]
    }
  }
  if (s.kind === 'tool' && s.on_fail) out.on_fail = { feedback_to: s.on_fail.feedback_to, max_attempts: s.on_fail.max_attempts }
  if (s.optional && !closing) out.optional = true
  if (s.check?.trim()) out.check = s.check.trim()
  return out
}

export function cleanTool(t: ToolDef): ToolDef {
  const out: ToolDef = { command: t.command.trim() }
  if (t.evaluator) out.evaluator = t.evaluator
  if (t.timeout_seconds) out.timeout_seconds = t.timeout_seconds
  if (t.commit) out.commit = true
  return out
}

function stepNode(nodes: GraphNode[], id: string) {
  return nodes.filter(isStepNode).find((n) => n.id === id)
}

// SEED_DEFINITION starts a new flow (v4, development profile): implement,
// unit tests and an adversarial review with feedback to the same session,
// publish the unit into the story branch, and finalize the story. Integrating
// into the target branch is an explicit operation, not a step. Its gates are
// the defaults written out (the seed 00015 of the default flow).
export const SEED_DEFINITION: WorkflowDefinition = {
  schema_version: SCHEMA_VERSION,
  policy: 'development',
  checks: {
    'unit-tests': { type: 'unit', scope: 'unit', required: true },
    review: { type: 'review', scope: 'unit', required: true },
  },
  gates: {
    publish_unit: { check_types: ['unit'], skip_if_tree_tested: true, allow_urgent_skip: true },
    finalize_idea: { check_types: [], skip_if_tree_tested: true },
    integration: { check_types: ['unit', 'review'], skip_if_tree_tested: true },
  },
  unit: [
    { id: 'implement', kind: 'agent', prompt: 'implementer@1', session: 'unit' },
    {
      id: 'unit_tests',
      kind: 'tool',
      tool: 'unit-tests',
      after: ['implement'],
      check: 'unit-tests',
      on_fail: { feedback_to: 'implement', max_attempts: 3 },
    },
    {
      id: 'review',
      kind: 'agent',
      prompt: 'adversary@1',
      output: 'findings',
      after: ['unit_tests'],
      check: 'review',
      on_findings: { feedback_to: 'implement', max_attempts: 3 },
    },
    { id: 'publish', kind: 'publish_unit', after: ['review'] },
  ],
  final: [{ id: 'finalize', kind: 'finalize_idea' }],
  tools: { 'unit-tests': { command: 'go test -json ./...', evaluator: 'go-test-json', timeout_seconds: 600 } },
}

// stableJSON pretty-prints with sorted object keys, for diffs and the JSON tab.
export function stableJSON(v: unknown): string {
  const sort = (x: unknown): unknown => {
    if (Array.isArray(x)) return x.map(sort)
    if (x && typeof x === 'object') {
      const o = x as Record<string, unknown>
      return Object.fromEntries(Object.keys(o).sort().map((k) => [k, sort(o[k])]))
    }
    return x
  }
  return JSON.stringify(sort(v), null, 2)
}

// moveToStage changes the lane of a step. Its links to the other lane are
// dropped (they would not validate) and it goes to the end of the new lane.
export function moveToStage(nodes: GraphNode[], id: string, stage: Stage) {
  const n = stepNode(nodes, id)
  if (!n || n.data.stage === stage) return
  const pos = freePosition(nodes, stage)
  for (const o of nodes.filter(isStepNode)) {
    if (o === n) continue
    const s = o.data.step
    if (s.after) s.after = s.after.filter((d) => d !== id)
    if (s.on_fail?.feedback_to === id) delete s.on_fail
    if (s.on_findings?.feedback_to === id) delete s.on_findings
  }
  delete n.data.step.after
  delete n.data.step.on_fail
  delete n.data.step.on_findings
  n.data.stage = stage
  n.position = pos
}

// renameTool renames an entry of "tools" and the steps that run it.
export function renameTool(nodes: GraphNode[], tools: Record<string, ToolDef>, from: string, to: string) {
  if (from === to || !tools[from] || tools[to]) return
  tools[to] = tools[from]
  delete tools[from]
  for (const n of nodes.filter(isStepNode)) if (n.data.step.tool === from) n.data.step.tool = to
}
