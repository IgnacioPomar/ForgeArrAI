import assert from 'node:assert/strict'
import test from 'node:test'
import { matchesTranscriptFilters, originOf, stepHeader, unitOf } from '../src/transcript.ts'

const event = (id, stream = 'claude', attempt = 1) => ({ work_item_id: id, stream, attempt })

test('recovery and repeated recoveries retain their unit, step and distinct headers', () => {
  const first = event('T-51cedc4b-u11-implement-r0')
  const retry = event('T-51cedc4b-u11-implement-r0-2')
  const later = event('T-51cedc4b-u11-implement-r0-12', 'claude', 2)
  for (const e of [first, retry, later]) assert.equal(unitOf(e), '11')
  assert.equal(stepHeader(first), 'Unidad 11 · implement · r0 · intento 1')
  assert.equal(stepHeader(retry), 'Unidad 11 · implement · r0 · intento 1 · repetición 2')
  assert.equal(stepHeader(later), 'Unidad 11 · implement · r0 · intento 2 · repetición 12')
})

test('unit and origin filters intersect for original and recovered messages', () => {
  const events = [
    event('T-a-u11-implement-r0'),
    event('T-a-u11-implement-r0-2'),
    event('T-a-u11-implement-r0-2', 'runner'),
    event('T-a-u11-tests-r0-3', 'tool-stdout'),
    event('T-a-u10-implement-r0', 'codex'),
    event('T-a-integrate-r0-2', 'runner'),
  ]
  const filter = (unit, origin) => events.filter(e => matchesTranscriptFilters(e, unit, origin))
  assert.deepEqual(filter('11', 'llm'), events.slice(0, 2))
  assert.deepEqual(filter('11', 'runner'), events.slice(2, 4))
  assert.deepEqual(filter('11', 'all'), events.slice(0, 4))
  assert.deepEqual(filter('all', 'runner'), [events[2], events[3], events[5]])
  assert.deepEqual(filter('', 'all'), [events[5]])
  assert.deepEqual(filter('10', 'runner'), [])
  assert.equal(filter('all', 'all').length, events.length)
})

test('colors keep the origin of agent tools, direct tests and recovery coordination', () => {
  assert.equal(originOf(event('T-a-u11-implement-r0-2', 'claude')), 'llm')
  assert.equal(originOf(event('T-a-u11-implement-r0-2', 'codex')), 'llm')
  for (const stream of ['runner', 'tool-stdout', 'tool-stderr']) {
    assert.equal(originOf(event('T-a-u11-tests-r0-2', stream)), 'runner')
  }
  assert.equal(originOf(event('R-plan', 'agent')), 'other')
})

test('general and design events do not acquire a spurious unit', () => {
  assert.equal(unitOf(event('T-a-integrate-r1-2')), '')
  assert.equal(stepHeader(event('T-a-integrate-r1-2')), 'integrate · r1 · intento 1 · repetición 2')
  for (const work_item_id of ['R-plan', undefined, 'T-a-u11-implement-r0-invalid']) {
    assert.equal(unitOf({ work_item_id }), '')
    assert.equal(stepHeader({ work_item_id, attempt: 1 }), '')
  }
})
