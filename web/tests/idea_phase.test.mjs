import assert from 'node:assert/strict'
import test from 'node:test'
import { defaultTab, effectiveTab, phaseKey } from '../src/ideaPhase.ts'

const d = (status, plans = 1, hasIntegration = false) => defaultTab({ status, plans, hasIntegration })

test('default tab per phase', () => {
  assert.equal(d('DRAFT', 0), 'idea')
  assert.equal(d('DRAFT', 1), 'plan')
  assert.equal(d('CANCELLED', 0), 'idea')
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
  const choice = { key: 'S:PLANNING', tab: 'reviews' }
  assert.equal(effectiveTab('S:PLANNING', 'plan', choice), 'reviews')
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

test('a draft with a conversation and no plans opens the elaboration tab', () => {
  const t = (status, plans, hasChat) => defaultTab({ status, plans, hasIntegration: false, hasChat })
  assert.equal(t('DRAFT', 0, true), 'elaboration')
  assert.equal(t('DRAFT', 0, false), 'idea')
  assert.equal(t('DRAFT', 1, true), 'plan')
  assert.equal(t('PLANNING', 1, true), 'plan')
  assert.equal(t('CANCELLED', 0, true), 'idea')
})

test('creating the conversation changes the phase of an empty draft', () => {
  const k = (hasChat) => phaseKey({ status: 'DRAFT', plans: 0, hasIntegration: false, hasChat })
  assert.notEqual(k(true), k(false))
  assert.equal(k(undefined), k(false))
})

test('conversation does not change the other phases', () => {
  const k = (status, plans, hasChat) => phaseKey({ status, plans, hasIntegration: false, hasChat })
  assert.notEqual(k('CANCELLED', 0, true), k('CANCELLED', 0, false))
  assert.equal(k('DRAFT', 2, true), k('DRAFT', 2, false))
  assert.equal(k('PLANNING', 1, true), k('PLANNING', 1, false))
  assert.equal(defaultTab({ status: 'DRAFT', plans: 2, hasIntegration: false, hasChat: true }), 'plan')
})
