import assert from 'node:assert/strict'
import test from 'node:test'
import { selectionRoutes } from '../src/selectionRoutes.ts'
import { foldRows, isLegacyTask, minExtension, planRows, retryResponse, snapshotSummary, violationEvents, budgetBars, budgetFraction, canDecide, extensionBody, extensionProblems, runnable, scoreChanges, scoreProblems } from '../src/taskSelection.ts'

const sc = (a, b, c, d) => ({ uncertainty: { points: a, reason: '' }, coupling: { points: b, reason: '' }, coordination: { points: c, reason: '' }, verification: { points: d, reason: '' } })

test('only changed scores are sent; reason and range are required', () => {
  const ch = scoreChanges(sc(0, 1, null, 2), { uncertainty: 0, coupling: 2, coordination: 1, verification: null })
  assert.deepEqual(ch, [{ factor: 'coupling', points: 2 }, { factor: 'coordination', points: 1 }])
  assert.deepEqual(scoreProblems(ch, 'x'), [])
  assert.equal(scoreProblems(ch, ' ').length, 1)
  assert.equal(scoreProblems([], 'x').length, 1)
  assert.match(scoreProblems([{ points: 3 }], 'x').join(), /0 a 2/)
})

test('runnable and exception decisions', () => {
  assert.ok(runnable('ready') && runnable('legacy'))
  assert.ok(!runnable('unscored') && !runnable('invalid') && !runnable('exception_pending'))
  const req = { model: 'm' }
  assert.ok(canDecide({ status: 'exception_pending', exception: { request: req } }))
  assert.ok(!canDecide({ status: 'exception_pending', exception: { request: req, decision: { approved: true } } }))
  assert.ok(!canDecide({ status: 'ready' }))
})

test('budget bars: fractions, levels and unlimited dimensions', () => {
  assert.equal(budgetFraction(1, 4), 0.25)
  assert.equal(budgetFraction(1, 0), 0)
  const bars = budgetBars({ spent_usd: 3, elapsed_ms: 60000, limit_usd: 3, limit_minutes: 0, enforced: true })
  assert.equal(bars.length, 1)
  assert.equal(bars[0].level, 'bad')
  assert.deepEqual(bars[0].marks, [0.5, 0.8, 1])
  assert.equal(budgetBars({ spent_usd: 2.5, elapsed_ms: 0, limit_usd: 3, enforced: true })[0].level, 'warn')
  assert.equal(budgetBars({ spent_usd: 1, elapsed_ms: 0, limit_usd: 3, enforced: true })[0].level, 'ok')
  assert.deepEqual(budgetBars(undefined), [])
})

test('a budget pause needs an extension of the exhausted limit that leaves a balance', () => {
  const p = { dimension: 'cost', spent_usd: 3, limit_usd: 3, elapsed_ms: 0 }
  assert.equal(extensionProblems(p, 0, 10).length, 1)
  assert.deepEqual(extensionProblems(p, 2, 0), [])
  assert.equal(extensionProblems({ ...p, dimension: 'time' }, 5, 0).length, 1)
  assert.deepEqual(extensionBody(2, 0), { extra_usd: 2 })
  assert.deepEqual(extensionBody(0, 10.4), { extra_minutes: 10 })
})

test('an overshoot needs more than what was spent above the limit', () => {
  const p = { dimension: 'cost', spent_usd: 3.4, limit_usd: 3, elapsed_ms: 0 }
  assert.ok(Math.abs(minExtension(p) - 0.4) < 1e-9)
  assert.match(extensionProblems(p, 0.3, 0).join(), /0\.40/)
  assert.equal(extensionProblems(p, 0.4, 0).length, 1)
  assert.deepEqual(extensionProblems(p, 0.5, 0), [])
  const t = { dimension: 'time', spent_usd: 0, elapsed_ms: 65 * 60000, limit_minutes: 60 }
  assert.equal(extensionProblems(t, 0, 5).length, 1)
  assert.deepEqual(extensionProblems(t, 0, 6), [])
  assert.deepEqual(retryResponse(0.5, 0), { decision: 'retry', budget: { extra_usd: 0.5 } })
})

test('violations, legacy and snapshot summary', () => {
  const ev = [{ kind: 'threshold', seq: 1 }, { kind: 'violation', seq: 2 }, { kind: 'paused', seq: 3 }]
  assert.deepEqual(violationEvents(ev).map((e) => e.seq), [2])
  assert.deepEqual(violationEvents(undefined), [])
  assert.ok(isLegacyTask({ legacy: true }) && isLegacyTask({ selection: { legacy: true } }))
  assert.ok(!isLegacyTask({ selection: {} }) && !isLegacyTask(undefined))
  const u = { id: 'u', selection: { policy_version: 2, total: 5, model: 'm', effort: 'high', risk: { level: 'R2' }, exception: { decision: { approved: true, approver: 'ana' } } } }
  assert.equal(snapshotSummary(u), 'Selección fijada · política v2 · total 5 · m · high · riesgo R2 · excepción aprobada por ana')
  assert.equal(snapshotSummary({ ...u, legacy: true }), '')
  assert.equal(snapshotSummary({ id: 'u' }), '')
})

test('selection routes and bodies', () => {
  const body = { scores: [{ factor: 'coupling', points: 2 }], reason: 'r' }
  assert.deepEqual(selectionRoutes.units('i1', 3), { method: 'GET', path: '/api/v1/stories/i1/units/selection?version=3' })
  assert.deepEqual(selectionRoutes.editScores('i1', 3, 'u1', body), { method: 'PATCH', path: '/api/v1/stories/i1/plans/3/units/u1/scores', body })
  const d = { approved: true, reason: 'ok' }
  assert.deepEqual(selectionRoutes.decideException('i1', 3, 'u1', d), { method: 'POST', path: '/api/v1/stories/i1/plans/3/units/u1/exception', body: d })
})

test('minutes are validated rounded, as they are sent', () => {
  const t = { dimension: 'time', spent_usd: 0, elapsed_ms: 66 * 60000, limit_minutes: 60 }
  assert.equal(extensionProblems(t, 0, 6.4).length, 1) // sends 6, needs more than 6
  assert.deepEqual(extensionProblems(t, 0, 6.6), [])
})

test('every exhausted limit needs an extension', () => {
  const p = { dimension: 'cost', spent_usd: 3, limit_usd: 3, elapsed_ms: 65 * 60000, limit_minutes: 60 }
  assert.match(extensionProblems(p, 1, 0).join(), /min/)
  assert.equal(extensionProblems(p, 1, 5).length, 1)
  assert.deepEqual(extensionProblems(p, 1, 6), [])
  // A limit with balance, or without limit, needs nothing.
  const q = { dimension: 'cost', spent_usd: 3, limit_usd: 3, elapsed_ms: 10 * 60000, limit_minutes: 60 }
  assert.deepEqual(extensionProblems(q, 1, 0), [])
  assert.deepEqual(extensionProblems({ dimension: 'cost', spent_usd: 3, limit_usd: 3, elapsed_ms: 0 }, 1, 0), [])
})

const leafOf = (id, subtasks) => ({ id, title: id, goal: '', scope_md: '', complexity: '', complexity_reason: '', model: '', effort: '', subtasks })

test('the rows of the plan number tasks and subtasks; only leaves run', () => {
  const rows = planRows([leafOf('a'), leafOf('b', [leafOf('b1'), leafOf('b2')]), leafOf('c', [])])
  assert.deepEqual(rows.map((r) => [r.number, r.task.id, r.depth, r.leaf]), [
    ['1', 'a', 0, true],
    ['2', 'b', 0, false],
    ['2.1', 'b1', 1, true],
    ['2.2', 'b2', 1, true],
    ['3', 'c', 0, true],
  ])
  assert.deepEqual(planRows(null), [])
})

test('folding the rows never cuts a task from its subtasks', () => {
  const rows = planRows([leafOf('a'), leafOf('b', [leafOf('b1'), leafOf('b2')]), leafOf('c')])
  assert.deepEqual(foldRows(rows, 2).map((r) => r.number), ['1', '2', '2.1', '2.2'])
  assert.deepEqual(foldRows(rows, 1).map((r) => r.number), ['1'])
  assert.equal(foldRows(rows, 10).length, 5)
})
