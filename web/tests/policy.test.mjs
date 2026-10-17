import assert from 'node:assert/strict'
import test from 'node:test'
import { bandProblems, newBand, parseList, parseThresholds, simAssessment } from '../src/policyEdit.ts'

const b = (min, max, model = 'm', effort = 'low') => ({ min, max, model, effort, budget: { max_cost_usd: 1, max_minutes: 10 } })

test('contiguous bands covering 0..8 have no problems', () => {
  assert.deepEqual(bandProblems([b(0, 2), b(3, 4), b(5, 8)], ['m']), [])
})

test('gaps, overlaps and short coverage are reported', () => {
  assert.match(bandProblems([b(0, 2), b(4, 8)], ['m']).join(), /hueco: 3/)
  assert.match(bandProblems([b(0, 4), b(3, 8)], ['m']).join(), /solape en 3/)
  assert.match(bandProblems([b(0, 6)], ['m']).join(), /hueco: 7–8/)
})

test('model, effort and budget rules of a band', () => {
  const p = bandProblems([{ ...b(0, 8, 'claude-fable-5-1', 'xhigh'), budget: { max_cost_usd: 0, max_minutes: 5 } }], ['m'])
  assert.equal(p.length, 3)
  assert.match(bandProblems([b(0, 8, 'zzz')], ['m']).join(), /no registrado/)
})

test('helpers', () => {
  assert.deepEqual(parseList('a, b\n c,,'), ['a', 'b', 'c'])
  assert.deepEqual(parseThresholds('0.5, x, 1'), [0.5, 1])
  assert.equal(newBand([b(0, 2)], 'm').min, 3)
  const a = simAssessment([0, 1, null, 2], 'R2')
  assert.equal(a.scores.coordination.points, null)
  assert.equal(a.risk.level, 'R2')
})
