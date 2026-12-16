import assert from 'node:assert/strict'
import test from 'node:test'
import { blockedReason, canEditStory, canRestoreVersion, newStoryLink, proposedVersions, saveStory, stateOf } from '../src/storyWrite.ts'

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
    return Promise.resolve({ id: 's1' })
  }
  return {
    calls,
    createStory: () => call('create'),
    updateStory: (id, req) => call('update:' + req.title),
    addVersion: (id, body) => call('version:' + body),
  }
}

test('without a story it only creates it', async () => {
  const d = deps()
  assert.equal(await saveStory({}, d, { title: 't', body: 'b' }), 's1')
  assert.deepEqual(d.calls, ['create'])
})

test('editing the text adds a version and keeps the title call out', async () => {
  const d = deps()
  await saveStory(stateOf({ id: 's1', title: 't', body: 'a' }), d, { title: 't', body: 'b' })
  assert.deepEqual(d.calls, ['version:b'])
})

test('a changed title only updates the title, without a version', async () => {
  const d = deps()
  await saveStory(stateOf({ id: 's1', title: 't', body: 'a' }), d, { title: 'nuevo', body: 'a' })
  assert.deepEqual(d.calls, ['update:nuevo'])
})

test('an empty title is not sent', async () => {
  const d = deps()
  await saveStory(stateOf({ id: 's1', title: 't', body: 'a' }), d, { title: '  ', body: 'a' })
  assert.deepEqual(d.calls, [])
})

test('unchanged input (up to whitespace) calls nothing', async () => {
  const d = deps()
  await saveStory(stateOf({ id: 's1', title: 't', body: 'a' }), d, { title: 't ', body: 'a\n' })
  assert.deepEqual(d.calls, [])
})

test('a failed create leaves no story, so the retry creates one', async () => {
  const d = deps('create')
  const state = {}
  await assert.rejects(saveStory(state, d, { title: 't', body: 'b' }), /failed/)
  assert.equal(state.storyId, undefined)
  await saveStory(state, d, { title: 't', body: 'b' })
  assert.deepEqual(d.calls, ['create', 'create'])
})

test('after a failed step the retry continues on the same story and repeats only that step', async () => {
  const d = deps('version:b')
  const state = stateOf({ id: 's1', title: 't', body: 'a' })
  await assert.rejects(saveStory(state, d, { title: 'nuevo', body: 'b' }), /failed/)
  await saveStory(state, d, { title: 'nuevo', body: 'b' })
  assert.deepEqual(d.calls, ['update:nuevo', 'version:b', 'version:b'])
})

test('saving twice after a create never creates a second story', async () => {
  const d = deps()
  const state = {}
  await saveStory(state, d, { title: 't', body: 'b' })
  await saveStory(state, d, { title: 't', body: 'b2' })
  assert.deepEqual(d.calls, ['create', 'version:b2'])
})

test('blockedReason explains closed stories and running turns', () => {
  assert.equal(blockedReason({ status: 'DRAFT' }), '')
  assert.match(blockedReason({ status: 'APPROVED' }), /cerrada/)
  assert.match(blockedReason({ status: 'DRAFT', readOnly: true }), /cerrada/)
  assert.match(blockedReason({ status: 'DRAFT', busy: true }), /elaboración en curso/)
  assert.match(blockedReason({ status: 'DRAFT', activeElaboration: true }), /elaboración en curso/)
})

test('proposedVersions keeps only ai drafts with an applied version', () => {
  const chat = { drafts: [
    { source: 'ai', applied_version: 2 },
    { source: 'user', applied_version: 3 },
    { source: 'ai' },
    { source: 'ai', applied_version: 5 },
  ] }
  assert.deepEqual([...proposedVersions(chat)], [2, 5])
  assert.equal(proposedVersions(null).size, 0)
  assert.equal(proposedVersions({}).size, 0)
})

test('canEditStory: open and idle only', () => {
  assert.equal(canEditStory({ status: 'DRAFT' }), true)
  assert.equal(canEditStory({ status: 'DRAFT', busy: true }), false)
  assert.equal(canEditStory({ status: 'DRAFT', activeElaboration: true }), false)
  assert.equal(canEditStory({ status: 'CANCELLED' }), false)
})

test('newStoryLink carries ?space= only when there is a notebook', () => {
  assert.deepEqual(newStoryLink('e1'), { path: '/stories/new', query: { space: 'e1' } })
  assert.deepEqual(newStoryLink(''), { path: '/stories/new', query: {} })
})

test('restoring is offered for an older version of an open story, outside a turn', () => {
  const open = { status: 'DRAFT', version: 1, current: 3 }
  assert.equal(canRestoreVersion(open), true)
  assert.equal(canRestoreVersion({ ...open, version: 3 }), false)
  assert.equal(canRestoreVersion({ ...open, status: 'APPROVED' }), false)
  assert.equal(canRestoreVersion({ ...open, readOnly: true }), false)
  assert.equal(canRestoreVersion({ ...open, busy: true }), false)
  assert.equal(canRestoreVersion({ ...open, activeElaboration: true }), false)
})
