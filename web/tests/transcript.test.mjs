import assert from 'node:assert/strict'
import test from 'node:test'
import { matchesOrigin, originOf, stepHeader } from '../src/transcript.ts'

const event = (id, stream = 'claude', attempt = 1) => ({ work_item_id: id, stream, attempt })

test('the header shows the work item as is and never interprets its text', () => {
  assert.equal(stepHeader(event('T-a-u11-implement-r0-2', 'claude', 2)), 'T-a-u11-implement-r0-2 · intento 2')
  assert.equal(stepHeader({ work_item_id: undefined, attempt: 1 }), '')
})

test('the origin filter selects by stream', () => {
  const events = [event('a', 'claude'), event('a', 'runner'), event('a', 'tool-stdout'), event('a', 'agent')]
  const filter = (origin) => events.filter(e => matchesOrigin(e, origin))
  assert.deepEqual(filter('llm'), [events[0]])
  assert.deepEqual(filter('runner'), [events[1], events[2]])
  assert.deepEqual(filter('other'), [events[3]])
  assert.equal(filter('all').length, 4)
})

test('colors keep the origin of agent tools, direct tests and recovery coordination', () => {
  assert.equal(originOf(event('x', 'claude')), 'llm')
  assert.equal(originOf(event('x', 'codex')), 'llm')
  for (const stream of ['runner', 'tool-stdout', 'tool-stderr']) assert.equal(originOf(event('x', stream)), 'runner')
  assert.equal(originOf(event('R-plan', 'agent')), 'other')
})
