import assert from 'node:assert/strict'
import test from 'node:test'
import { canFollow, followOnEntry, turnOn, isCurrentStep, followedAttempt } from '../src/follow.ts'

test('following is active on entry unless the story is integrated or delivered', () => {
  for (const s of ['IMPLEMENTING', 'PAUSED', 'IMPLEMENTATION_FAILED', 'READY_TO_INTEGRATE', 'INTEGRATING', 'APPROVED']) {
    assert.equal(followOnEntry(s), true, s)
  }
  for (const s of ['INTEGRATED', 'DELIVERED']) {
    assert.equal(followOnEntry(s), false, s)
    assert.equal(canFollow(s), false, s)
    assert.equal(turnOn(s), false, s)
  }
})

test('the current step is matched by scope and step id', () => {
  const cur = { stage: 'unit', task_id: 'u1', step_id: 'review', attempt_id: 7, attention: 'paused' }
  assert.equal(isCurrentStep(cur, 'u1', 'review'), true)
  assert.equal(isCurrentStep(cur, '', 'review'), false)
  assert.equal(isCurrentStep(cur, 'u2', 'review'), false)
  assert.equal(isCurrentStep(undefined, 'u1', 'review'), false)
  assert.equal(isCurrentStep({ stage: 'final', step_id: 'review', attention: 'none' }, '', 'review'), true)
  assert.equal(isCurrentStep({ stage: 'integration', step_id: 'review', attention: 'none' }, '', 'review'), false)
})

test('only the current attempt of the current step is forced', () => {
  const cur = { stage: 'unit', task_id: 'u1', step_id: 'review', attempt_id: 7, attention: 'failed' }
  assert.equal(followedAttempt(cur, 'u1', 'review', 7), true)
  assert.equal(followedAttempt(cur, 'u1', 'review', 6), false)
  assert.equal(followedAttempt(cur, 'u1', 'other', 7), undefined)
  assert.equal(followedAttempt({ ...cur, attempt_id: undefined }, 'u1', 'review', 7), undefined)
})

import { executionOpenFollow, stepOpenFollow, attemptOpenFollow, freezeOpen } from '../src/follow.ts'
import { defaultAttempt } from '../src/executionsView.ts'

test('without following nothing opens by itself; manual choices always win', () => {
  assert.equal(executionOpenFollow(true, undefined, true), true)
  assert.equal(executionOpenFollow(true, undefined, false), false)
  assert.equal(executionOpenFollow(true, false, true), false)
  assert.equal(executionOpenFollow(false, true, false), true)
  const cur = { stage: 'unit', task_id: 'u1', step_id: 'review', attention: 'paused' }
  assert.equal(stepOpenFollow(cur, 'u1', 'review', {}, true), true)
  assert.equal(stepOpenFollow(cur, 'u1', 'review', {}, false), false)
  assert.equal(stepOpenFollow(cur, 'u1', 'review', { review: false }, true), false)
  assert.equal(stepOpenFollow(cur, 'u2', 'review', {}, true), false)
})

test('attempts: followed one wins only while following', () => {
  const cur = { stage: 'unit', task_id: 'u1', step_id: 'review', attempt_id: 7, attention: 'failed' }
  assert.equal(attemptOpenFollow(cur, 'u1', 'review', 7, undefined, true, false), true)
  assert.equal(attemptOpenFollow(cur, 'u1', 'review', 6, undefined, true, true), false)
  assert.equal(attemptOpenFollow(cur, 'u1', 'review', 6, undefined, false, true), true)
  assert.equal(attemptOpenFollow(cur, 'u1', 'review', 7, false, true, true), false)
})

test('freezing keeps what following had open', () => {
  const p = {
    tasks: [{ id: 'u1', current: false, steps: [{ id: 'a' }] }, { id: 'u2', current: true, steps: [{ id: "a" }, { id: "b", attempts: [{ id: 8, ended_at: "x" }, { id: 9 }] }] }],
    final: { steps: [{ id: 'a' }] },
    current: { stage: 'unit', task_id: 'u2', step_id: 'b', attempt_id: 9, attention: 'none' },
  }
  const t = {}, s = {}, a = {}
  freezeOpen(p, t, s, a, defaultAttempt)
  assert.deepEqual(t, { u1: false, u2: true })
  assert.deepEqual(s.u2, { a: false, b: true })
  assert.equal(s.u1.a, false)
  assert.equal(s[''].a, false)
  assert.deepEqual(a, { 8: false, 9: true })
  // a later choice does not override frozen ones
  t.u1 = true
  freezeOpen(p, t, s, a, defaultAttempt)
  assert.equal(t.u1, true)
})

test('freezing closes the other attempts of the followed step', () => {
  const p = {
    tasks: [{ id: 'u1', current: true, steps: [{ id: 'a', attempts: [{ id: 1, ended_at: 'x' }, { id: 2, ended_at: 'x' }, { id: 3 }] }] }],
    current: { stage: 'unit', task_id: 'u1', step_id: 'a', attempt_id: 1, attention: 'failed' },
  }
  const a = {}
  freezeOpen(p, {}, {}, a, defaultAttempt)
  assert.deepEqual(a, { 1: true, 2: false, 3: false })
})
