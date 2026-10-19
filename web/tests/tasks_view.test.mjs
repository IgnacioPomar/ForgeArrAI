import assert from 'node:assert/strict'
import test from 'node:test'
import { attemptBody, attemptOpen, stepOpen, defaultAttempt, stepEmptyText } from '../src/tasksView.ts'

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
  const inTask = { stage: 'unit', task_id: 'a', step_id: 'integrate', attention: 'none' }
  const inFinal = { stage: 'final', step_id: 'integrate', attention: 'none' }
  assert.equal(stepOpen(step, 'a', inTask, {}), true)
  assert.equal(stepOpen(step, '', inTask, {}), false)
  assert.equal(stepOpen(step, '', inFinal, {}), true)
  assert.equal(stepOpen(step, 'a', inFinal, {}), false)
  assert.equal(stepOpen(step, 'b', inTask, {}), false)
  assert.equal(stepOpen(step, 'a', undefined, {}), false)
})

test('a manual choice on a step overrides the current point', () => {
  const step = { id: 'x', status: 'running', attempts: [], has_transcript: true }
  const cur = { stage: 'unit', task_id: 'a', step_id: 'x', attention: 'none' }
  assert.equal(stepOpen(step, 'a', cur, { x: false }), false)
  assert.equal(stepOpen(step, 'a', undefined, { x: true }), true)
})
