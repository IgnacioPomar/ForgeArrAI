import assert from 'node:assert/strict'
import test from 'node:test'
import {
  callTitle, distinctOf, filterCalls, isExecutionCall, oldestPending, pendingNoticeText, promptText, roundsOfTask, sourceText, storyTimeline,
} from '../src/callList.ts'

const at = n => `2026-01-01T00:00:${String(n).padStart(2, '0')}Z`
const call = (id, extra = {}) => ({ kind: 'call', id, started_at: at(id), phase: 'plan', role: 'planner', status: 'done', resumed: false, fallback: false, read_only: false, ...extra })
const cmd = (id, extra = {}) => ({ id, started_at: at(id), step_attempt_id: 1, command: 'go test', outcome: 'ok', ...extra })
const exec = (id, task, extra = {}) => call(id, { phase: 'implementation', role: 'executor', task_id: task, ...extra })

test('storyTimeline orders by instant and collapses execution calls into one block per task', () => {
  const calls = [exec(5, 'T-1'), call(1, { phase: 'elaboration', role: 'elaborator' }), exec(3, 'T-1', { cost_usd: 0.5, status: 'running' }), exec(4, 'T-2', { pending: { kind: 'task_pause', count: 1 } }), call(9, { phase: 'integration', role: 'resolver', task_id: 'T-1' })]
  const t = storyTimeline(calls)
  assert.deepEqual(t.map(e => (e.kind === 'call' ? `c${e.call.id}` : `t${e.block.taskId}`)), ['c1', 'tT-1', 'tT-2', 'c9'])
  const b1 = t[1].block
  assert.equal(b1.calls.length, 2)
  assert.equal(b1.startedAt, at(3))
  assert.equal(b1.running, true)
  assert.equal(b1.cost, 0.5)
  assert.equal(t[2].block.pending, 1)
})

test('isExecutionCall excludes story-level calls, even with a task, and operations', () => {
  assert.equal(isExecutionCall(exec(1, 'T')), true)
  assert.equal(isExecutionCall(call(2, { phase: 'integration', task_id: 'T' })), false)
  assert.equal(isExecutionCall(exec(3, 'T', { kind: 'operation' })), false)
})

test('roundsOfTask groups calls and commands by round, commands taking the round of their attempt or the last call', () => {
  const calls = [exec(1, 'T', { round: 1, step_attempt_id: 1 }), exec(4, 'T', { round: 2, step_attempt_id: 2 }), exec(6, 'T')]
  const commands = [cmd(2, { step_attempt_id: 1 }), cmd(5, { step_attempt_id: 9 })]
  const g = roundsOfTask(calls, commands)
  assert.deepEqual(g.map(x => x.label), ['ronda 1', 'ronda 2', 'sin ronda'])
  assert.deepEqual(g[0].entries.map(e => e.kind), ['call', 'command'])
  assert.deepEqual(g[1].entries.map(e => e.kind), ['call', 'command'])
  assert.equal(g[2].entries.length, 1)
})

test('callTitle distinguishes a new call from a resumed one', () => {
  assert.equal(callTitle(call(1)), 'Nueva llamada a Planificador')
  assert.equal(callTitle(call(2, { resumed: true, session: 'abcd-1234' })), 'Retomamos llamada a agente ABCD (Planificador)')
  assert.equal(callTitle(call(3, { resumed: true })), 'Nueva llamada a Planificador')
  assert.equal(callTitle(call(0, { kind: 'operation', operation_id: 'OP-1' })), 'Operación de integración OP-1')
})

test('promptText and sourceText say what was not sent', () => {
  assert.equal(promptText(call(1, { prompt_sent: 'full', prompt_ref: 'plan@3' })), 'plan@3')
  assert.equal(promptText(call(1, { prompt_sent: 'delta', prompt_ref: 'plan@3' })), 'no reenviado')
  assert.equal(promptText(call(1)), '—')
  assert.equal(sourceText(call(1, { source: { kind: 'plan', version: 2, sent: true } })), 'plan v2')
  assert.equal(sourceText(call(1, { source: { kind: 'idea', version: 1, sent: true } })), 'historia v1')
  assert.equal(sourceText(call(1, { source: { kind: 'plan', version: 2, sent: false } })), 'no enviado')
})

test('filterCalls combines phase, role, task and pending', () => {
  const calls = [call(1), exec(2, 'T-1', { pending: { kind: 'task_pause', count: 1 } }), exec(3, 'T-1', { role: 'adversary' }), exec(4, 'T-2')]
  assert.equal(filterCalls(calls, {}).length, 4)
  assert.deepEqual(filterCalls(calls, { taskId: 'T-1' }).map(c => c.id), [2, 3])
  assert.deepEqual(filterCalls(calls, { taskId: 'T-1', role: 'adversary' }).map(c => c.id), [3])
  assert.deepEqual(filterCalls(calls, { phase: 'plan' }).map(c => c.id), [1])
  assert.deepEqual(filterCalls(calls, { pending: true }).map(c => c.id), [2])
  assert.deepEqual(distinctOf(calls, 'task_id'), ['T-1', 'T-2'])
})

test('oldestPending follows the summary, falls back to the list, and sends task calls to Tasks', () => {
  const calls = [call(7, { pending: { kind: 'questions', count: 2 } }), exec(3, 'T-1', { pending: { kind: 'task_pause', count: 1 } })]
  assert.deepEqual(oldestPending(calls, { count: 2, oldest_call_id: 3 }), { callId: 3, taskId: 'T-1', tab: 'tasks' })
  assert.deepEqual(oldestPending(calls, { count: 2, oldest_call_id: 7 }), { callId: 7, tab: 'calls' })
  assert.deepEqual(oldestPending(calls), { callId: 3, taskId: 'T-1', tab: 'tasks' })
  const op = call(0, { kind: 'operation', operation_id: 'OP-1', phase: 'integration', pending: { kind: 'integration', count: 1 } })
  assert.deepEqual(oldestPending([op], { count: 1, oldest_operation_id: 'OP-1' }), { operationId: 'OP-1', tab: 'calls' })
  assert.equal(oldestPending([call(1)], { count: 0 }), undefined)
})

test('pendingNoticeText agrees in number', () => {
  assert.equal(pendingNoticeText(1), '1 llamada espera respuesta')
  assert.equal(pendingNoticeText(3), '3 llamadas esperan respuesta')
})
