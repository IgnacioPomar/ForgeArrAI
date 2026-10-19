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

import { integrationStepsToOpen, showLegacyTranscript } from '../src/tasksView.ts'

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

import { seedIntegration, isStaleLoad } from '../src/tasksView.ts'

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
