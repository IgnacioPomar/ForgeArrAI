import assert from 'node:assert/strict'
import test from 'node:test'
import {
  askFlags, findingsEditable, needsLooseQuestions, callKey, canAddNote, chatTurn, clearedFilter, findFocusExecution, pendingKey, pendingText, phaseIcon, resultText, statusText, statusTone, turnSeqOf,
  callTitle, callOpen, focusUnhandled, focusRowKey, INTEGRATION_FOCUS, integrationBoxVisible, integrationRowOpen, readOnlyBadge, integrationHasActions, integrationHostKey, integrationNeedsAttention, distinctOf, hostsPause, liveAttemptIds, pauseForcesOpen, pauseHeaderVisible, pauseHosted, executionCalls, executionCommands, filterCalls, isExecutionCall, oldestPending, pendingNoticeText, skillText, roundsOfExecution, sourceText, storyTimeline,
} from '../src/callList.ts'

const at = n => `2026-01-01T00:00:${String(n).padStart(2, '0')}Z`
const call = (id, extra = {}) => ({ kind: 'call', id, started_at: at(id), phase: 'plan', role: 'planner', status: 'done', resumed: false, fallback: false, read_only: false, ...extra })
const cmd = (id, extra = {}) => ({ id, started_at: at(id), step_attempt_id: 1, command: 'go test', outcome: 'ok', ...extra })
const exec = (id, task, extra = {}) => call(id, { phase: 'implementation', role: 'executor', task_id: task, ...extra })

test('storyTimeline orders by instant and collapses execution calls into one block per task', () => {
  const calls = [exec(5, 'T-1'), call(1, { phase: 'elaboration', role: 'elaborator' }), exec(3, 'T-1', { cost_usd: 0.5, status: 'running' }), exec(4, 'T-2', { pending: { kind: 'task_pause', count: 1 } }), call(9, { phase: 'integration', role: 'resolver', task_id: 'T-1' })]
  const t = storyTimeline(calls)
  assert.deepEqual(t.map(e => (e.kind === 'call' ? `c${e.call.id}` : `t${e.block.executionId}`)), ['c1', 'tT-1', 'tT-2', 'c9'])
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

test('roundsOfExecution groups calls and commands by round, commands taking the round of their attempt or the last call', () => {
  const calls = [exec(1, 'T', { round: 1, step_attempt_id: 1 }), exec(4, 'T', { round: 2, step_attempt_id: 2 }), exec(6, 'T')]
  const commands = [cmd(2, { step_attempt_id: 1 }), cmd(5, { step_attempt_id: 9 })]
  const g = roundsOfExecution(calls, commands)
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

test('skillText and sourceText say what was not sent', () => {
  assert.equal(skillText(call(1, { prompt_sent: 'full', prompt_ref: 'plan@3' })), 'plan@3')
  assert.equal(skillText(call(1, { prompt_sent: 'delta', prompt_ref: 'plan@3' })), 'no reenviado')
  assert.equal(skillText(call(1)), '—')
  assert.equal(sourceText(call(1, { source: { kind: 'plan', version: 2, sent: true } })), 'plan v2')
  assert.equal(sourceText(call(1, { source: { kind: 'idea', version: 1, sent: true } })), 'historia v1')
  assert.equal(sourceText(call(1, { source: { kind: 'plan', version: 2, sent: false } })), 'no enviado')
})

test('filterCalls combines phase, role, task and pending', () => {
  const calls = [call(1), exec(2, 'T-1', { pending: { kind: 'task_pause', count: 1 } }), exec(3, 'T-1', { role: 'adversary' }), exec(4, 'T-2')]
  assert.equal(filterCalls(calls, {}).length, 4)
  assert.deepEqual(filterCalls(calls, { executionId: 'T-1' }).map(c => c.id), [2, 3])
  assert.deepEqual(filterCalls(calls, { executionId: 'T-1', role: 'adversary' }).map(c => c.id), [3])
  assert.deepEqual(filterCalls(calls, { phase: 'plan' }).map(c => c.id), [1])
  assert.deepEqual(filterCalls(calls, { pending: true }).map(c => c.id), [2])
  assert.deepEqual(distinctOf(calls, 'task_id'), ['T-1', 'T-2'])
})

test('oldestPending follows the summary, falls back to the list, and sends task calls to Tasks', () => {
  const calls = [call(7, { pending: { kind: 'questions', count: 2 } }), exec(3, 'T-1', { pending: { kind: 'task_pause', count: 1 } })]
  assert.deepEqual(oldestPending(calls, { count: 2, oldest_call_id: 3 }), { callId: 3, executionId: 'T-1', tab: 'tasks' })
  assert.deepEqual(oldestPending(calls, { count: 2, oldest_call_id: 7 }), { callId: 7, tab: 'calls' })
  assert.deepEqual(oldestPending(calls), { callId: 3, executionId: 'T-1', tab: 'tasks' })
  const op = call(0, { kind: 'operation', operation_id: 'OP-1', phase: 'integration', pending: { kind: 'integration', count: 1 } })
  assert.deepEqual(oldestPending([op], { count: 1, oldest_operation_id: 'OP-1' }), { operationId: 'OP-1', tab: 'calls' })
  assert.equal(oldestPending([call(1)], { count: 0 }), undefined)
})

test('pendingNoticeText agrees in number', () => {
  assert.equal(pendingNoticeText(1), '1 llamada espera respuesta')
  assert.equal(pendingNoticeText(3), '3 llamadas esperan respuesta')
})

test('filterCalls by plan version takes plan and review calls of that version', () => {
  const calls = [
    call(1, { result: { kind: 'plan', version: 1 } }),
    call(2, { phase: 'review', role: 'reviewer', result: { kind: 'review', version: 1 } }),
    call(3, { input_refs: { plan_version: 2 } }),
    call(4, { phase: 'elaboration', role: 'elaborator', input_refs: { plan_version: 1 } }),
  ]
  assert.deepEqual(filterCalls(calls, { planVersion: 1 }).map(c => c.id), [1, 2])
  assert.deepEqual(filterCalls(calls, { planVersion: 2 }).map(c => c.id), [3])
  assert.deepEqual(filterCalls(calls, { planVersion: 1, phase: 'review' }).map(c => c.id), [2])
})

test('oldestPending gives the unit of a task call, and pendingKey the row to open', () => {
  const calls = [exec(3, 'T-1', { unit_id: 'u1', pending: { kind: 'task_pause', count: 1 } })]
  assert.deepEqual(oldestPending(calls), { callId: 3, executionId: 'T-1', taskId: 'u1', tab: 'tasks' })
  assert.equal(pendingKey({ callId: 7, tab: 'calls' }), 'c7')
  assert.equal(pendingKey({ operationId: 'OP-1', tab: 'calls' }), 'op:OP-1')
  assert.equal(callKey(call(7)), 'c7')
  assert.equal(callKey(call(0, { kind: 'operation', operation_id: 'OP-1' })), 'op:OP-1')
  assert.equal(storyTimeline(calls)[0].block.taskId, 'u1')
})

test('row texts: status, pending, result and phase', () => {
  assert.equal(statusText(call(1, { status: 'running' })), 'en curso')
  assert.equal(statusTone(call(1, { status: 'failed' })), 'bad')
  assert.equal(statusTone(call(1, { status: 'running' })), 'accent')
  assert.equal(pendingText({ kind: 'questions', count: 2 }), '2 preguntas sin responder')
  assert.equal(pendingText({ kind: 'chat', count: 1 }), 'espera tu mensaje')
  assert.equal(resultText({ kind: 'plan', version: 3 }), 'Plan v3')
  assert.equal(resultText({ kind: 'review', version: 2 }), 'Revisión del plan v2')
  assert.equal(resultText(undefined), '')
  assert.equal(phaseIcon('plan'), '▤')
  assert.equal(phaseIcon('x'), '•')
})

test('chatTurn picks the answer of a turn and the user message before it', () => {
  const msgs = [{ seq: 1, role: 'user' }, { seq: 2, role: 'assistant' }, { seq: 3, role: 'system' }, { seq: 4, role: 'assistant' }]
  assert.deepEqual(chatTurn(msgs, 2).map(m => m.seq), [1, 2])
  assert.deepEqual(chatTurn(msgs, 4).map(m => m.seq), [4])
  assert.deepEqual(chatTurn(msgs, 9), [])
  assert.deepEqual(chatTurn(msgs, undefined), [])
  assert.equal(turnSeqOf(call(1, { input_refs: { message_seq: 2 } })), 2)
  assert.equal(turnSeqOf(call(1)), undefined)
})

test('findFocusExecution falls back from the unit to the attempt task to the running one', () => {
  const t = (id, status, executionId, current = false) => ({ id, status, current, steps: executionId ? [{ attempts: [{ task_id: executionId }] }] : [] })
  const tasks = [t('u1', 'done', 'T-1'), t('u2', 'waiting', 'T-2'), t('u3', 'pending')]
  assert.equal(findFocusExecution(tasks, 'u3', 'T-1').id, 'u3')
  assert.equal(findFocusExecution(tasks, undefined, 'T-1').id, 'u1')
  assert.equal(findFocusExecution(tasks, 'nope', 'nope'), undefined)
  assert.equal(findFocusExecution(tasks, 'nope', 'T-2').id, 'u2')
  assert.equal(findFocusExecution(tasks).id, 'u2')
  assert.equal(findFocusExecution([t('a', 'done'), t('b', 'pending', undefined, true)]).id, 'b')
  assert.equal(findFocusExecution([t('a', 'done')]), undefined)
})

test('clearedFilter shows every call, also those a filter hid', () => {
  const calls = [call(1), exec(2, 'T-1', { pending: { kind: 'task_pause', count: 1 } })]
  assert.equal(filterCalls(calls, { phase: 'plan', planVersion: 2 }).length, 0)
  assert.equal(filterCalls(calls, clearedFilter()).length, 2)
})

test('canAddNote needs a plan and a story still in planning', () => {
  assert.equal(canAddNote('PLAN_READY', 1), true)
  assert.equal(canAddNote('AWAITING_ANSWERS', 2), true)
  assert.equal(canAddNote('PLAN_READY', 0), false)
  assert.equal(canAddNote('APPROVED', 1), true)
  assert.equal(canAddNote('IMPLEMENTING', 1), false)
  assert.equal(canAddNote('CANCELLED', 1), false)
})

test('askFlags freezes the answers with the call but keeps notes on the latest plan', () => {
  const plan = (v, extra = {}) => call(v, { result: { kind: 'plan', version: v }, ...extra })
  assert.deepEqual(askFlags(plan(2, { pending: { kind: 'questions', count: 1 } }), 2), { editable: true, current: true })
  // all answered: the server marks it read-only, but it is still the latest plan
  assert.deepEqual(askFlags(plan(2, { read_only: true }), 2), { editable: false, current: true })
  assert.deepEqual(askFlags(plan(1, { read_only: true }), 2), { editable: false, current: false })
  assert.deepEqual(askFlags(call(3), 2), { editable: false, current: false })
})

test('findingsEditable only closes the reviews of older plans', () => {
  assert.equal(findingsEditable({ plan_version: 2 }, 2), true)
  assert.equal(findingsEditable({ plan_version: 1 }, 2), false)
})

test('needsLooseQuestions: open questions nobody carries, or a latest plan without call that takes notes', () => {
  const idea = (status, extra = {}) => ({ status, plans: [{ version: 1 }, { version: 2 }], questions: [], ...extra })
  const planCall = v => call(v, { result: { kind: 'plan', version: v } })
  // the latest plan has its call: nothing apart
  assert.equal(needsLooseQuestions([planCall(1), planCall(2)], idea('PLAN_READY')), false)
  // plan without call (predates the traceability) in planning: notes need a place
  assert.equal(needsLooseQuestions([planCall(1)], idea('PLAN_READY')), true)
  assert.equal(needsLooseQuestions([], idea('AWAITING_ANSWERS')), true)
  // closed story: no notes, so nothing apart
  assert.equal(needsLooseQuestions([], idea('IMPLEMENTING')), false)
  assert.equal(needsLooseQuestions([], idea('CANCELLED')), false)
  // no plan at all
  assert.equal(needsLooseQuestions([], idea('DRAFT', { plans: [] })), false)
  // open questions of the latest round that no call carries, even if the story is closed to notes
  const open = { questions: [{ round: 2, status: 'open' }] }
  assert.equal(needsLooseQuestions([planCall(2)], idea('PLAN_READY', open)), true)
  assert.equal(needsLooseQuestions([planCall(2), call(9, { pending: { kind: 'questions', count: 1 } })], idea('PLAN_READY', open)), false)
  // open questions of an older round do not count
  assert.equal(needsLooseQuestions([planCall(2)], idea('PLAN_READY', { questions: [{ round: 1, status: 'open' }] })), false)
})

const steps = [{ id: 'implement', attempts: [{ id: 10 }, { id: 11 }] }, { id: 'test', attempts: [{ id: 12 }] }]

test('executionCalls takes the calls of the attempts and the unit calls without attempt, not another unit', () => {
  const calls = [
    exec(1, 'T', { step_attempt_id: 10 }),
    exec(2, 'T', { step_attempt_id: 99 }),
    exec(3, 'T', { unit_id: 'u1' }),
    exec(4, 'T', { unit_id: 'u2' }),
  ]
  assert.deepEqual(executionCalls(calls, steps, 'u1', 'T').map(c => c.id), [1, 3])
  assert.deepEqual(executionCalls(calls, steps).map(c => c.id), [1])
})

test('executionCommands keeps the commands of the attempts of the task', () => {
  const cmds = [cmd(1, { step_attempt_id: 12 }), cmd(2, { step_attempt_id: 7 })]
  assert.deepEqual(executionCommands(cmds, steps).map(k => k.id), [1])
})

test('pauseHosted is true only when a call holds a task pause', () => {
  assert.equal(pauseHosted([exec(1, 'T'), exec(2, 'T', { pending: { kind: 'task_pause', count: 1 } })]), true)
  assert.equal(pauseHosted([exec(1, 'T', { pending: { kind: 'questions', count: 1 } })]), false)
  assert.equal(pauseHosted([]), false)
})

test('hostsPause counts the listed tasks and the final stage only if it is shown', () => {
  const paused = [exec(1, 'T', { pending: { kind: 'task_pause', count: 1 } })]
  assert.equal(hostsPause([[], paused], [], false), true)
  assert.equal(hostsPause([[]], paused, true), true)
  assert.equal(hostsPause([[]], paused, false), false)
  assert.equal(hostsPause([], [], true), false)
})

test('pauseHeaderVisible hides the header panel only on Tasks with a hosting call', () => {
  assert.equal(pauseHeaderVisible('tasks', true), false)
  assert.equal(pauseHeaderVisible('tasks', false), true)
  assert.equal(pauseHeaderVisible('calls', true), true)
})

test('pauseForcesOpen and liveAttemptIds and callOpen', () => {
  assert.equal(pauseForcesOpen([exec(1, 'T', { pending: { kind: 'task_pause', count: 1 } })]), true)
  assert.equal(pauseForcesOpen([exec(1, 'T')]), false)
  const run = exec(2, 'T', { status: 'running', step_attempt_id: 5 })
  assert.deepEqual([...liveAttemptIds([run, exec(3, 'T', { step_attempt_id: 6 }), exec(4, 'T', { status: 'running' })])], [5])
  assert.equal(callOpen(run, false), true)
  assert.equal(callOpen(exec(3, 'T'), null), false)
  assert.equal(callOpen(exec(3, 'T', { pending: { kind: 'questions', count: 1 } }), null), true)
  assert.equal(callOpen(exec(3, 'T', { pending: { kind: 'questions', count: 1 } }), false), false)
})

test('integrationHostKey puts the actions of an operation on its latest call, or on its own row', () => {
  const calls = [
    call(3, { phase: 'integration', role: 'resolver', operation_id: 'OP-1' }),
    call(7, { phase: 'integration', role: 'resolver', operation_id: 'OP-1' }),
    call(9, { phase: 'integration', role: 'resolver', operation_id: 'OP-2' }),
    call(0, { kind: 'operation', operation_id: 'OP-3', phase: 'integration' }),
  ]
  assert.equal(integrationHostKey(calls, 'OP-1'), 'c7')
  assert.equal(integrationHostKey(calls, 'OP-3'), 'op:OP-3')
  assert.equal(integrationHostKey(calls, 'OP-9'), undefined)
  assert.equal(integrationHostKey(calls, undefined), undefined)
})

test('integrationHostKey takes the greatest id whatever the order of the list', () => {
  const calls = [call(12, { operation_id: 'OP-1' }), call(9, { operation_id: 'OP-1' }), call(10, { operation_id: 'OP-1' })]
  assert.equal(integrationHostKey(calls, 'OP-1'), 'c12')
  // A call beats the row of an operation that also has one.
  assert.equal(integrationHostKey([call(0, { kind: 'operation', operation_id: 'OP-1' }), call(2, { operation_id: 'OP-1' })], 'OP-1'), 'c2')
})

const itask = (status, extra = {}) => ({ lifecycle: 'story_branch_v1', story_integration: status ? { operation_id: 'OP-1', status } : undefined, ...extra })

test('integrationBoxVisible shows the actions in a box only when no row of the list holds them', () => {
  const withCall = [call(4, { phase: 'integration', role: 'resolver', operation_id: 'OP-1' })]
  const withRow = [call(0, { kind: 'operation', operation_id: 'OP-1', phase: 'integration' })]
  // No trace yet (no calls): the actions do not go missing.
  assert.equal(integrationBoxVisible([], [], itask('ready'), 'READY_TO_INTEGRATE'), true)
  // No operation yet, story ready to integrate.
  assert.equal(integrationBoxVisible([], [], itask(), 'READY_TO_INTEGRATE'), true)
  // The task has the operation and the trace is behind: no row for it.
  assert.equal(integrationBoxVisible([call(1)], [call(1)], itask('ready'), 'READY_TO_INTEGRATE'), true)
  // An operation with a call, and a git-only operation (its own row): the row holds them.
  assert.equal(integrationBoxVisible(withCall, withCall, itask('failed'), 'READY_TO_INTEGRATE'), false)
  assert.equal(integrationBoxVisible(withRow, withRow, itask('ready'), 'READY_TO_INTEGRATE'), false)
  // Nothing to act on: not ready, no operation; no task; another lifecycle.
  assert.equal(integrationBoxVisible([], [], itask(), 'APPROVED'), false)
  assert.equal(integrationBoxVisible([], [], null, 'READY_TO_INTEGRATE'), false)
  assert.equal(integrationBoxVisible([], [], itask('ready', { lifecycle: 'legacy_integrate' }), 'READY_TO_INTEGRATE'), false)
  // Integrated: the operation stays, its comments too.
  assert.equal(integrationHasActions(itask('integrated'), 'INTEGRATED'), true)
})

test('integrationNeedsAttention opens the row of an operation the person acts on, pending or not', () => {
  for (const s of ['failed', 'stale', 'cancelled', 'ready', 'resolving']) assert.equal(integrationNeedsAttention(itask(s), 'READY_TO_INTEGRATE'), true, s)
  for (const s of ['preparing', 'publishing', 'integrated']) assert.equal(integrationNeedsAttention(itask(s), 'READY_TO_INTEGRATE'), false, s)
  assert.equal(integrationNeedsAttention(itask('failed'), 'INTEGRATING'), false)
  assert.equal(integrationNeedsAttention(itask(), 'READY_TO_INTEGRATE'), false)
})

test('integrationBoxVisible brings the box back when a filter hides the host row', () => {
  const host = call(4, { phase: 'integration', role: 'resolver', operation_id: 'OP-1' })
  const other = call(1)
  const calls = [other, host]
  assert.equal(integrationBoxVisible(calls, calls, itask('failed'), 'READY_TO_INTEGRATE'), false)
  assert.equal(integrationBoxVisible(calls, filterCalls(calls, { ...clearedFilter(), pending: true }), itask('failed'), 'READY_TO_INTEGRATE'), true)
  assert.equal(integrationBoxVisible(calls, filterCalls(calls, { ...clearedFilter(), role: 'resolver' }), itask('failed'), 'READY_TO_INTEGRATE'), false)
})

test('focusRowKey resolves the integration focus to the host row, or to nothing', () => {
  assert.equal(focusRowKey(INTEGRATION_FOCUS, 'c7'), 'c7')
  assert.equal(focusRowKey(INTEGRATION_FOCUS, undefined), undefined)
  assert.equal(focusRowKey('c3', 'c7'), 'c3')
  assert.equal(focusRowKey(undefined, 'c7'), undefined)
})

test('integrationRowOpen opens the host row that needs attention, unless the person closed it', () => {
  const c = call(5, { status: 'failed' })
  assert.equal(integrationRowOpen(c, null, true, true), true)
  assert.equal(integrationRowOpen(c, false, true, true), false)
  assert.equal(integrationRowOpen(c, true, false, false), true)
  assert.equal(integrationRowOpen(c, null, false, true), false, 'a row that does not host the integration is unaffected')
  assert.equal(integrationRowOpen(c, null, true, false), false)
  assert.equal(integrationRowOpen(call(6, { status: 'running' }), false, false, false), true, 'a running call stays open')
  assert.equal(integrationRowOpen(call(7, { pending: { kind: 'questions', count: 1 } }), null, false, false), true)
})

test('readOnlyBadge is not shown on the row that holds the actions', () => {
  assert.equal(readOnlyBadge(call(1, { read_only: true }), false), true)
  assert.equal(readOnlyBadge(call(1, { read_only: true }), true), false)
  assert.equal(readOnlyBadge(call(1), false), false)
})

test('focusUnhandled applies a focus once, even if the row remounts or the box reappears', () => {
  assert.equal(focusUnhandled(3, 0), 3)
  assert.equal(focusUnhandled(3, 3), 0, 'already handled')
  assert.equal(focusUnhandled(3, 5), 0)
  assert.equal(focusUnhandled(4, 3), 4, 'a newer focus is applied')
  assert.equal(focusUnhandled(undefined, 0), 0)
  assert.equal(focusUnhandled(0, 0), 0)
})
