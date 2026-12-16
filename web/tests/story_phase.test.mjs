import assert from 'node:assert/strict'
import test from 'node:test'
import { defaultTab, effectiveTab, phaseKey } from '../src/storyPhase.ts'

const d = (status, plans = 1, hasIntegration = false) => defaultTab({ status, plans, hasIntegration })

test('default tab per phase', () => {
  assert.equal(d('DRAFT', 0), 'story')
  assert.equal(d('DRAFT', 1), 'plan')
  assert.equal(d('CANCELLED', 0), 'story')
  assert.equal(d('CANCELLED', 2), 'plan')
  for (const s of ['PLANNING', 'AWAITING_ANSWERS', 'PLAN_READY', 'ROUND_LIMIT', 'FAILED']) assert.equal(d(s), 'plan')
  for (const s of ['APPROVED', 'IMPLEMENTING', 'PAUSED', 'IMPLEMENTATION_FAILED']) assert.equal(d(s), 'tasks')
  assert.equal(d('READY_TO_INTEGRATE'), 'impl_report')
  assert.equal(d('READY_TO_INTEGRATE', 1, true), 'integration_report')
  assert.equal(d('DELIVERED'), 'impl_report')
  assert.equal(d('INTEGRATING'), 'integration_report')
  assert.equal(d('INTEGRATED'), 'integration_report')
})

test('manual choice survives polling but not a phase change', () => {
  const choice = { key: 'S:PLANNING', tab: 'calls' }
  assert.equal(effectiveTab('S:PLANNING', 'plan', choice), 'calls')
  assert.equal(effectiveTab('S:PLAN_READY', 'plan', choice), 'plan')
  assert.equal(effectiveTab('S:PLANNING', 'plan', null), 'plan')
})

test('phase key changes with status even when the default tab does not', () => {
  const k = (status, plans = 1, hasIntegration = false) => phaseKey({ status, plans, hasIntegration })
  assert.notEqual(k('PLANNING'), k('PLAN_READY'))
  assert.notEqual(k('APPROVED'), k('IMPLEMENTING'))
  assert.notEqual(k('READY_TO_INTEGRATE'), k('READY_TO_INTEGRATE', 1, true))
  assert.notEqual(k('DRAFT', 0), k('DRAFT', 1))
  assert.equal(k('PLANNING', 1), k('PLANNING', 3))
})

test('a draft without plans always opens the story tab', () => {
  const t = (status, plans) => defaultTab({ status, plans, hasIntegration: false })
  assert.equal(t('DRAFT', 0), 'story')
  assert.equal(t('DRAFT', 1), 'plan')
  assert.equal(t('PLANNING', 1), 'plan')
  assert.equal(t('CANCELLED', 0), 'story')
})
