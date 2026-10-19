import assert from 'node:assert/strict'
import test from 'node:test'
import { isLocked, runNewIdea } from '../src/newIdea.ts'

// Records every call; `fail` names the call that throws once.
function deps(fail = '') {
  const calls = []
  let failed = false
  const call = (name) => {
    calls.push(name)
    if (name === fail && !failed) {
      failed = true
      return Promise.reject(new Error(`${name} failed`))
    }
    return Promise.resolve({})
  }
  return {
    calls,
    createIdea: (input) => call('createIdea').then(() => ({ id: 'i1' })),
    startChat: (id) => call('startChat:' + id),
    startRound: (id) => call('startRound:' + id),
  }
}

test('draft only creates the story', async () => {
  const d = deps()
  const id = await runNewIdea({}, d, {}, 'draft')
  assert.equal(id, 'i1')
  assert.deepEqual(d.calls, ['createIdea'])
})

test('elaborate creates the story and opens the chat without a round', async () => {
  const d = deps()
  await runNewIdea({}, d, {}, 'elaborate')
  assert.deepEqual(d.calls, ['createIdea', 'startChat:i1'])
})

test('plan creates the story and starts round 1', async () => {
  const d = deps()
  await runNewIdea({}, d, {}, 'plan')
  assert.deepEqual(d.calls, ['createIdea', 'startRound:i1'])
})

test('a failed startChat is retried on the same story', async () => {
  const d = deps('startChat:i1')
  const state = {}
  await assert.rejects(runNewIdea(state, d, {}, 'elaborate'), /failed/)
  await runNewIdea(state, d, {}, 'elaborate')
  assert.deepEqual(d.calls, ['createIdea', 'startChat:i1', 'startChat:i1'])
  assert.equal(state.ideaId, 'i1')
})

test('a failed startRound is retried on the same story', async () => {
  const d = deps('startRound:i1')
  const state = {}
  await assert.rejects(runNewIdea(state, d, {}, 'plan'), /failed/)
  await runNewIdea(state, d, {}, 'plan')
  assert.equal(d.calls.filter((c) => c === 'createIdea').length, 1)
  assert.deepEqual(d.calls.slice(-1), ['startRound:i1'])
})

test('a failed createIdea leaves no story id, so the retry creates one', async () => {
  const d = deps('createIdea')
  const state = {}
  await assert.rejects(runNewIdea(state, d, {}, 'draft'), /failed/)
  assert.equal(state.ideaId, undefined)
  await runNewIdea(state, d, {}, 'draft')
  assert.equal(d.calls.filter((c) => c === 'createIdea').length, 2)
})

test('an edited input after a failed follow-up is not sent: the story keeps its first content', async () => {
  const sent = []
  const d = deps('startChat:i1')
  const createIdea = d.createIdea
  d.createIdea = (input) => {
    sent.push(input)
    return createIdea(input)
  }
  const state = {}
  await assert.rejects(runNewIdea(state, d, { title: 'primera' }, 'elaborate'), /failed/)
  await runNewIdea(state, d, { title: 'editada' }, 'elaborate')
  assert.deepEqual(sent, [{ title: 'primera' }])
})

test('a click on draft after a failed startChat still repeats the chat start', async () => {
  const d = deps('startChat:i1')
  const state = {}
  await assert.rejects(runNewIdea(state, d, {}, 'elaborate'), /failed/)
  await runNewIdea(state, d, {}, 'draft')
  assert.deepEqual(d.calls, ['createIdea', 'startChat:i1', 'startChat:i1'])
})

test('a click on another action after a failed startRound repeats the round start only', async () => {
  const d = deps('startRound:i1')
  const state = {}
  await assert.rejects(runNewIdea(state, d, {}, 'plan'), /failed/)
  await runNewIdea(state, d, {}, 'elaborate')
  assert.deepEqual(d.calls, ['createIdea', 'startRound:i1', 'startRound:i1'])
})

test('isLocked is false until the story exists and stays true afterwards', async () => {
  const d = deps('startChat:i1')
  const state = {}
  assert.equal(isLocked(state), false)
  await assert.rejects(runNewIdea(state, d, {}, 'elaborate'), /failed/)
  assert.equal(isLocked(state), true)
  await runNewIdea(state, d, {}, 'elaborate')
  assert.equal(isLocked(state), true)
})

test('a failed createIdea keeps the form unlocked', async () => {
  const d = deps('createIdea')
  const state = {}
  await assert.rejects(runNewIdea(state, d, {}, 'plan'), /failed/)
  assert.equal(isLocked(state), false)
  assert.equal(state.action, undefined)
})
