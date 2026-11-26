import assert from 'node:assert/strict'
import test from 'node:test'
import {
  commandFailed, commandResultText, forAttempt, forPlanVersion, failedAfterVersion, sortedCalls, groupByAttempt, groupByRound, groupByTurn, groupByExecution,
  skillBlobSha, refEntries, tokensText, tokenText, transcriptTarget, costText, durationText,
} from '../src/trace.ts'

const tokens = (input, output, estimated = 0) => ({ input_tokens: input, output_tokens: output, estimated_calls: estimated })
const call = (id, extra = {}) => ({ id, started_at: `2026-01-01T00:00:${String(id).padStart(2, '0')}Z`, phase: 'plan', role: 'planner', run_id: `R-${id}`, ...extra })

test('estimated tokens carry ≈ and exact ones do not', () => {
  assert.equal(tokenText(1234, true), '≈1.2k')
  assert.equal(tokenText(950, false), '950')
  assert.equal(tokenText(12_000, false), '12k')
  assert.equal(tokenText(2_500_000, false), '2.5M')
  assert.equal(tokensText(tokens(1000, 200)), '1k entrada · 200 salida')
  assert.equal(tokensText(tokens(1000, 200, 1)), '≈1k entrada · ≈200 salida')
  assert.equal(tokensText(tokens(1000, 200, 2), 5), '≈1k entrada · ≈200 salida (2 de 5 llamadas estimadas)')
  assert.equal(tokensText(tokens(0, 0)), '—')
})

test('money and duration', () => {
  assert.equal(costText(undefined), '—')
  assert.equal(costText(0.004), '<$0.01')
  assert.equal(costText(1.234), '$1.23')
  assert.equal(durationText(65_000), '1m 5s')
})

test('calls are grouped by round in order, calls without round last', () => {
  const groups = groupByRound([call(1, { round: 2 }), call(2), call(3, { round: 1 }), call(4, { round: 2 })])
  assert.deepEqual(groups.map(g => [g.label, g.items.map(c => c.id)]), [['ronda 1', [3]], ['ronda 2', [1, 4]], ['sin ronda', [2]]])
})

test('elaboration calls are grouped by chat turn', () => {
  const groups = groupByTurn([
    call(1, { phase: 'elaboration', input_refs: { message_seq: 2 } }),
    call(2, { phase: 'elaboration', input_refs: { message_seq: 1 } }),
    call(3, { phase: 'elaboration' }),
    call(4, { phase: 'plan', input_refs: { message_seq: 1 } }),
  ])
  assert.deepEqual(groups.map(g => [g.label, g.items.map(c => c.id)]), [['turno 1', [2]], ['turno 2', [1]], ['sin turno', [3]]])
})

test('attempts and tasks group calls and commands', () => {
  const calls = [call(2, { step_attempt_id: 7, task_id: 'T-a' }), call(1, { step_attempt_id: 7, task_id: 'T-a' }), call(3, { task_id: 'T-b' })]
  assert.deepEqual(groupByAttempt(calls).map(g => [g.key, g.items.map(c => c.id)]), [['7', [1, 2]], ['', [3]]])
  assert.deepEqual(groupByExecution(calls).map(g => [g.label, g.items.length]), [['T-a', 2], ['T-b', 1]])
  assert.deepEqual(forAttempt(calls, 7).map(c => c.id), [1, 2])
  assert.deepEqual(forAttempt(calls, 9), [])
})

test('plan versions collect their plan and review calls', () => {
  const calls = [
    call(1, { input_refs: { plan_version: 1 }, phase: 'review', role: 'reviewer' }),
    call(2, { input_refs: { previous_plan_version: 1 } }),
    call(3, { input_refs: { plan_version: 2 } }),
    call(4, { input_refs: { plan_version: 1 }, phase: 'implementation' }),
  ]
  assert.deepEqual(forPlanVersion(calls, 1).map(c => c.id), [1])
  assert.deepEqual(forPlanVersion(calls, 2).map(c => c.id), [3])
  assert.deepEqual(failedAfterVersion(calls, 1).map(c => c.id), [2])
})

test('references are listed without empty values', () => {
  assert.deepEqual(refEntries({ round: 0, mode: '', answer_ids: [1, 2], note_rounds: [], x: null, o: { a: 1 } }), [
    { key: 'round', value: '0' },
    { key: 'answer_ids', value: '1, 2' },
    { key: 'o', value: '{"a":1}' },
  ])
  assert.deepEqual(refEntries(undefined), [])
})

test('commands: failure and result text', () => {
  assert.equal(commandFailed({ exit_code: 127, outcome: 'execution_error' }), true)
  assert.equal(commandFailed({ exit_code: 0, outcome: 'passed' }), false)
  assert.equal(commandFailed({ outcome: 'tests_failed' }), true)
  assert.equal(commandResultText({ exit_code: 127, outcome: 'execution_error', classification: 'start_failed' }), 'exit 127 · start_failed')
  assert.equal(commandResultText({ outcome: 'timeout' }), 'timeout')
})

test('links: blob sha and transcript target', () => {
  assert.equal(skillBlobSha('/api/v1/skill-blobs/abc'), 'abc')
  assert.equal(skillBlobSha(undefined), '')
  assert.deepEqual(transcriptTarget(call(1, { step_attempt_id: 5, task_id: 'T-a' })), { attempt: { executionId: 'T-a', attemptId: 5 } })
  assert.deepEqual(transcriptTarget(call(2)), { runId: 'R-2' })
})

test('calls are ordered by instant, with mixed fractions and offsets', () => {
  const at = (id, started_at) => ({ id, started_at })
  const calls = [at(1, '2026-01-01T00:00:05Z'), at(2, '2026-01-01T00:00:05.5Z'), at(3, '2026-01-01T00:00:04.9Z'), at(4, '2026-01-01T01:00:04+01:00')]
  assert.deepEqual(sortedCalls(calls).map(c => c.id), [4, 3, 1, 2])
})

test('turn and round filters keep their phase and order', async () => {
  const { forTurn, callsOfVersion, questionsAskedIn, answeredIn, notesUsedIn, phaseTotalsText } = await import('../src/trace.ts')
  const calls = [
    call(3, { phase: 'elaboration', input_refs: { message_seq: 2 } }),
    call(1, { phase: 'elaboration', input_refs: { message_seq: 2 } }),
    call(2, { phase: 'plan', input_refs: { message_seq: 2 } }),
    call(4, { phase: 'review', round: 2 }),
    call(5, { round: 2 }),
    call(6, { round: 1 }),
  ]
  assert.deepEqual(forTurn(calls, 2).map(c => c.id), [1, 3])
  assert.deepEqual(forTurn(calls, 1), [])
  const qs = [{ round: 1, answer: { used_in_round: 2 } }, { round: 2 }, { round: 1 }]
  assert.deepEqual(questionsAskedIn(qs, 1), [qs[0], qs[2]])
  assert.deepEqual(answeredIn(qs, 2), [qs[0]])
  assert.deepEqual(answeredIn(qs, 1), [])
  assert.deepEqual(notesUsedIn([{ used_in_round: 2 }, {}], 2).length, 1)
  assert.equal(phaseTotalsText({ key: 'plan', cost_usd: 1.2, calls: 1, tokens: tokens(1000, 200) }), 'Plan: $1.20 · 1 llamada · 1k entrada · 200 salida')
})

test('a plan version lists its calls and the failed ones that started from it, once', async () => {
  const { callsOfVersion } = await import('../src/trace.ts')
  const calls = [
    call(5, { input_refs: { previous_plan_version: 1 } }), // failed revision of v1
    call(1, { input_refs: { plan_version: 1 } }),
    call(2, { phase: 'review', role: 'reviewer', input_refs: { plan_version: 1 } }),
    call(3, { phase: 'review', role: 'reviewer', input_refs: { plan_version: 2 } }),
    call(4, { input_refs: { plan_version: 2, previous_plan_version: 1 } }), // produced v2: not a failure of v1
    call(6, { phase: 'implementation', input_refs: { plan_version: 1 } }),
  ]
  assert.deepEqual(callsOfVersion(calls, 1).map(c => c.id), [1, 2, 5])
  assert.deepEqual(callsOfVersion(calls, 2).map(c => c.id), [3, 4])
  assert.deepEqual(callsOfVersion(calls, 3), [])
})

test('answers and notes belong to the round that used them, questions to the one that asked', async () => {
  const { questionsAskedIn, answeredIn, notesUsedIn } = await import('../src/trace.ts')
  const q = (id, round, used) => ({ id, round, answer: used === undefined ? undefined : { used_in_round: used } })
  const qs = [q('a', 1, 2), q('b', 1), q('c', 2, 3), q('d', 2, 3)]
  assert.deepEqual(questionsAskedIn(qs, 2).map(x => x.id), ['c', 'd'])
  assert.deepEqual(answeredIn(qs, 2).map(x => x.id), ['a'])
  assert.deepEqual(answeredIn(qs, 3).map(x => x.id), ['c', 'd'])
  const notes = [{ id: 1, round: 1, used_in_round: 2 }, { id: 2, round: 2 }, { id: 3, round: 1, used_in_round: 3 }]
  assert.deepEqual(notesUsedIn(notes, 2).map(n => n.id), [1])
  assert.deepEqual(notesUsedIn(notes, 1), [])
})
