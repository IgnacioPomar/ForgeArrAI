import assert from 'node:assert/strict'
import test from 'node:test'
import { executionRows, stepGroups, orphanCalls, attemptBody, attemptOpen, stepOpen, defaultAttempt, stepEmptyText, summarizeCalls, splitByRole, executionPlanView } from '../src/executionsView.ts'

const at = (id, ended) => ({ id, ended_at: ended })

test('the attempt in progress opens by default, otherwise the last one', () => {
  const running = [at(1, 'x'), at(2), at(3, 'x')]
  assert.equal(defaultAttempt(running).id, 2)
  const closed = [at(1, 'x'), at(2, 'x')]
  assert.equal(defaultAttempt(closed).id, 2)
  assert.equal(defaultAttempt([]), undefined)
})

test('a manual choice overrides the default', () => {
  const list = [at(1, 'x'), at(2, 'x')]
  assert.equal(attemptOpen(list[1], list, {}), true)
  assert.equal(attemptOpen(list[0], list, {}), false)
  assert.equal(attemptOpen(list[1], list, { 2: false }), false)
  assert.equal(attemptOpen(list[0], list, { 1: true }), true)
})

test('a skipped step with no attempts says it has not run', () => {
  assert.equal(stepEmptyText({ id: 'x', status: 'skipped', attempts: [], has_transcript: true }), 'Todavía no se ha ejecutado')
  assert.equal(stepEmptyText({ id: 'x', status: 'done', attempts: [at(1)], has_transcript: true }), '')
})

test('a step without transcript never mounts it, even with a running attempt', () => {
  const step = { id: 'publish_unit', status: 'running', attempts: [at(1)], has_transcript: false }
  assert.equal(defaultAttempt(step.attempts).id, 1)
  assert.deepEqual(attemptBody(step), { transcript: false, text: 'Este paso no genera transcript' })
  assert.deepEqual(attemptBody({ ...step, has_transcript: true }), { transcript: true, text: '' })
})

test('the current step opens by default only in its own scope', () => {
  const step = { id: 'integrate', status: 'running', attempts: [], has_transcript: true }
  const inExecution = { stage: 'unit', task_id: 'a', step_id: 'integrate', attention: 'none' }
  const inFinal = { stage: 'final', step_id: 'integrate', attention: 'none' }
  assert.equal(stepOpen(step, 'a', inExecution, {}), true)
  assert.equal(stepOpen(step, '', inExecution, {}), false)
  assert.equal(stepOpen(step, '', inFinal, {}), true)
  assert.equal(stepOpen(step, 'a', inFinal, {}), false)
  assert.equal(stepOpen(step, 'b', inExecution, {}), false)
  assert.equal(stepOpen(step, 'a', undefined, {}), false)
})

test('a manual choice on a step overrides the current point', () => {
  const step = { id: 'x', status: 'running', attempts: [], has_transcript: true }
  const cur = { stage: 'unit', task_id: 'a', step_id: 'x', attention: 'none' }
  assert.equal(stepOpen(step, 'a', cur, { x: false }), false)
  assert.equal(stepOpen(step, 'a', undefined, { x: true }), true)
})

import { integrationStepsToOpen, showLegacyTranscript } from '../src/executionsView.ts'

const istep = (id, status, n = 0) => ({ id, status, has_transcript: true, attempts: Array.from({ length: n }, (_, i) => ({ id: i + 1 })) })

test('integrationStepsToOpen abre los pasos que cambian a un estado de atención y respeta el resto', () => {
  const seen = {}
  assert.deepEqual(integrationStepsToOpen(seen, [istep('a', 'done'), istep('b', 'running'), istep('c', 'pending')]), ['b'])
  // Sin cambios no se vuelve a abrir (la persona pudo cerrarlo).
  assert.deepEqual(integrationStepsToOpen(seen, [istep('a', 'done'), istep('b', 'running'), istep('c', 'pending')]), [])
  // Un paso que empieza o falla después se abre.
  assert.deepEqual(integrationStepsToOpen(seen, [istep('a', 'done'), istep('b', 'done'), istep('c', 'failed')]), ['c'])
  assert.deepEqual(integrationStepsToOpen({}, []), [])
})

test('showLegacyTranscript solo sin intentos y con operación', () => {
  assert.equal(showLegacyTranscript(true, []), true)
  assert.equal(showLegacyTranscript(true, [istep('a', 'done', 0)]), true)
  assert.equal(showLegacyTranscript(true, [istep('a', 'done', 1)]), false)
  assert.equal(showLegacyTranscript(false, []), false)
})

import { seedIntegration, isStaleLoad } from '../src/executionsView.ts'

test('seedIntegration reinicia al cambiar de operación y reabre el paso fallido', () => {
  const state = { key: '', seen: {} }
  const openSteps = {}
  const openAttempts = {}
  seedIntegration(state, 'i1', 'op1', [istep('a', 'failed')], openSteps, openAttempts)
  assert.deepEqual(openSteps, { '': { a: true } })
  // La persona lo cierra y una nueva carga no lo reabre.
  openSteps[''].a = false
  openAttempts[5] = true
  seedIntegration(state, 'i1', 'op1', [istep('a', 'failed')], openSteps, openAttempts)
  assert.equal(openSteps[''].a, false)
  // Otra operación: se limpia todo y el paso fallido vuelve a abrirse.
  seedIntegration(state, 'i1', 'op2', [istep('a', 'failed')], openSteps, openAttempts)
  assert.deepEqual(openSteps, { '': { a: true } })
  assert.deepEqual(openAttempts, {})
  // Otra historia con la misma operación también reinicia.
  openSteps[''].a = false
  seedIntegration(state, 'i2', 'op2', [istep('a', 'failed')], openSteps, openAttempts)
  assert.equal(openSteps[''].a, true)
})

test('isStaleLoad descarta respuestas de componentes desmontados, antiguas o de otra historia', () => {
  assert.equal(isStaleLoad(false, 2, 2, 'i1', 'i1'), false)
  assert.equal(isStaleLoad(true, 2, 2, 'i1', 'i1'), true)
  assert.equal(isStaleLoad(false, 1, 2, 'i1', 'i1'), true)
  assert.equal(isStaleLoad(false, 2, 2, 'i1', 'i2'), true)
})

const call = (id, attempt, role, cost, input, estimated = 0) => ({
  id, step_attempt_id: attempt, role, phase: 'implementation', cost_usd: cost,
  tokens: { input_tokens: input, output_tokens: 1, estimated_calls: estimated },
})
const steps = [{ attempts: [{ id: 1, task_id: 'T1' }, { id: 2, task_id: 'T1' }] }, { attempts: [{ id: 3, task_id: 'T1' }] }]

test('the header of a task adds up only the calls of its attempts', () => {
  const s = summarizeCalls([call(1, 1, 'executor', 0.5, 10), call(2, 3, 'adversary', 0.25, 5, 1), call(3, 9, 'executor', 9, 9)], steps)
  assert.equal(s.calls, 2)
  assert.equal(s.cost_usd, 0.75)
  assert.equal(s.tokens.input_tokens, 15)
  assert.equal(s.tokens.estimated_calls, 1)
})

test('a task without calls has no summary', () => {
  assert.equal(summarizeCalls([], steps), undefined)
  assert.equal(summarizeCalls([call(1, 9, 'executor', 1, 1)], steps), undefined)
})

test('calls are split by role, unknown roles count as executor', () => {
  const r = splitByRole([call(1, 1, 'executor'), call(2, 1, 'adversary'), call(3, 1, 'resolver'), call(4, 1, 'other')])
  assert.deepEqual([r.executor.length, r.adversary.length, r.resolver.length], [2, 1, 1])
})

test('the header counts the calls of the unit that have no attempt', () => {
  const orphan = { ...call(4, undefined, 'executor', 1, 7), unit_id: 'U1' }
  const other = { ...call(5, undefined, 'executor', 3, 7), unit_id: 'U2' }
  const s = summarizeCalls([call(1, 1, 'executor', 0.5, 10), orphan, other], steps, 'U1')
  assert.equal(s.calls, 2)
  assert.equal(s.cost_usd, 1.5)
  assert.equal(summarizeCalls([orphan], steps), undefined)
})

test('the plan of a task: unit named by its calls, the only unit, spec, none', () => {
  const units = [{ id: 'U1', title: 'a' }, { id: 'U2', title: 'b' }]
  const named = executionPlanView({ plan: { summary: 's', units }, calls: [{ unit_id: 'U2' }] })
  assert.equal(named.unit.id, 'U2')
  assert.equal(named.untracked, false)
  assert.equal(executionPlanView({ plan: { units: [units[0]] }, calls: [] }).unit.id, 'U1')
  assert.equal(executionPlanView({ plan: { units }, calls: [] }).untracked, true)
  const direct = executionPlanView({ plan: { spec: 'do it' }, calls: [] })
  assert.equal(direct.untracked, false)
  assert.equal(direct.unit, undefined)
  assert.equal(executionPlanView({ calls: [] }).untracked, true)
  assert.equal(executionPlanView(null).untracked, true)
})

test('orphan calls of the same unit id from another task are not counted', () => {
  const mine = { ...call(4, undefined, 'executor', 1, 7), unit_id: 'U1', task_id: 'T1' }
  const foreign = { ...call(5, undefined, 'executor', 5, 7), unit_id: 'U1', task_id: 'T2' }
  const s = summarizeCalls([mine, foreign], steps, 'U1')
  assert.equal(s.calls, 1)
  assert.equal(s.cost_usd, 1)
  assert.deepEqual(orphanCalls([mine, foreign], steps, 'U1').map((c) => c.id), [4])
})

test('orphan calls of a task without attempts are scoped by the task id', () => {
  const none = [{ attempts: [] }]
  const mine = { ...call(4, undefined, 'executor', 1, 7), unit_id: 'U1', task_id: 'T1' }
  const foreign = { ...call(5, undefined, 'executor', 5, 7), unit_id: 'U1', task_id: 'T2' }
  assert.deepEqual(orphanCalls([mine, foreign], none, 'U1', 'T1').map((c) => c.id), [4])
  assert.equal(summarizeCalls([mine, foreign], none, 'U1', 'T1').cost_usd, 1)
})

// An execution as the API writes it after the agile vocabulary: attempts,
// tasks, task, task_branch (no units, executions or unit).
const newView = {
  id: 'T-1',
  story_id: 'I-1',
  lifecycle: 'story_branch_v1',
  story_branch_id: 'IB-1',
  story_tip_sha: 'abc',
  tasks: [{ id: 'U1', title: 'Primera', status: 'done', round: 1, task_branch: 'agent_1', squash_commit: 'c1' }],
  current_task: 0,
  attempts: [
    { work_item_id: 'W1', step_id: 'implement', task: 'U1', kind: 'agent', round: 1, status: 'done', attempt: 1 },
    { work_item_id: 'W2', step_id: 'implement', task: 'U1', kind: 'agent', round: 2, status: 'done', attempt: 1 },
    { work_item_id: 'W3', step_id: 'finalize', kind: 'tool', round: 1, status: 'done', attempt: 1 },
  ],
}

test('the steps of an execution are grouped by task with the names the API writes', () => {
  const groups = stepGroups(newView)
  assert.deepEqual(groups.map((g) => [g.key, g.title]), [['U1', 'Primera'], ['', 'Etapa final']])
  assert.equal(groups[0].unit.task_branch, 'agent_1')
  assert.deepEqual(groups[0].steps.map((s) => [s.id, s.attempts, s.last.work_item_id]), [['implement', 2, 'W2']])
  assert.equal(groups[1].steps[0].id, 'finalize')
})

test('an execution with the old names has no steps to group', () => {
  assert.deepEqual(stepGroups({ units: [{ id: 'U1', title: 'x' }], executions: [{ step_id: 'a', unit: 'U1' }] }), [])
})

test('the Subtasks of a Task are nested under its header and numbered after it', () => {
  const leaf = (id, parent) => ({ id, title: id, status: 'pending', current: false, steps: [], ...(parent ? { parent_task_id: parent } : {}) })
  const rows = executionRows([leaf('a'), leaf('b1', 'b'), leaf('b2', 'b'), leaf('c')], [{ id: 'b', title: 'Task B', status: 'open', branch: 'forge/x-task-b' }])
  assert.deepEqual(rows.map((r) => (r.kind === 'parent' ? `parent ${r.label} ${r.parent.title}` : `leaf ${r.label} ${r.nested ? 'nested' : 'top'} ${r.task.id}`)), [
    'leaf 1 top a',
    'parent 2 Task B',
    'leaf 2.1 nested b1',
    'leaf 2.2 nested b2',
    'leaf 3 top c',
  ])
  assert.equal(executionRows([leaf('x', 'p')])[0].parent.title, 'p', 'a Task nobody described is shown by its id')
  assert.deepEqual(executionRows([]), [])
})
