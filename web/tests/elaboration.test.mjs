import assert from 'node:assert/strict'
import test from 'node:test'
import * as el from '../src/elaboration.ts'

const cfg = {
  elaborate_models: { claude: ['haiku', 'sonnet'], codex: ['', 'gpt-x'] },
  elaborate_models_available: { claude: ['sonnet'], codex: [] },
  default_elaborate_models: { claude: 'haiku', codex: '' },
}
const msg = (role, status, extra = {}) => ({ id: `${role}${status}${Math.random()}`, seq: 1, role, status, content_md: 'x', created_at: '', ...extra })
const chat = (messages = [], extra = {}) => ({ tool: 'claude', model: 'sonnet', messages, busy: false, read_only: false, prompt: { version: 1, latest_version: 1 }, ...extra })

test('model options flag the ones without runner', () => {
  const o = el.modelOptions(cfg, 'claude')
  assert.deepEqual(o.map((x) => x.available), [false, true])
  assert.match(o[0].label, /sin runner/)
  assert.match(el.modelOptions(cfg, 'codex')[0].label, /predeterminado del CLI/)
  assert.deepEqual(el.modelOptions(cfg, 'nope'), [])
})

test('tool availability and default model fall back to a runnable one', () => {
  assert.equal(el.toolAvailable(cfg, 'claude'), true)
  assert.equal(el.toolAvailable(cfg, 'codex'), false)
  assert.equal(el.defaultModel(cfg, 'claude'), 'sonnet') // haiku has no runner
  assert.equal(el.defaultModel(cfg, 'codex'), '') // nothing runnable: the configured default
  assert.equal(el.canRunWith(cfg, 'claude', 'sonnet'), true)
  assert.equal(el.canRunWith(cfg, 'claude', 'haiku'), false)
  assert.equal(el.canRunWith(cfg, 'codex', ''), false)
})

test('active turn and retryable turn', () => {
  assert.equal(el.activeTurn(null), undefined)
  const running = msg('assistant', 'running')
  assert.equal(el.activeTurn(chat([msg('user', 'done'), running])), running)
  assert.equal(el.activeTurn(chat([msg('user', 'pending')])), undefined)
  const failed = msg('assistant', 'failed')
  assert.equal(el.retryable(chat([msg('user', 'done'), failed])), failed)
  assert.equal(el.retryable(chat([failed, msg('assistant', 'done')])), undefined)
  assert.equal(el.retryable(chat([msg('assistant', 'cancelled'), msg('user', 'done')])).status, 'cancelled')
})

test('sendBlock explains why a message cannot go', () => {
  const ok = { chat: chat(), text: 'hola', runnable: true, otherRunActive: false }
  assert.equal(el.sendBlock(ok), '')
  assert.match(el.sendBlock({ ...ok, chat: chat([], { read_only: true }) }), /cerrada/)
  assert.match(el.sendBlock({ ...ok, chat: chat([], { busy: true }) }), /turno en curso/)
  assert.match(el.sendBlock({ ...ok, otherRunActive: true }), /checkout/)
  assert.match(el.sendBlock({ ...ok, runnable: false }), /runner/)
  assert.match(el.sendBlock({ ...ok, text: '  ' }), /mensaje/)
})

test('polling is fast while something runs', () => {
  assert.equal(el.pollInterval(chat([], { busy: true }), false), 2000)
  assert.equal(el.pollInterval(chat(), true), 2000)
  assert.equal(el.pollInterval(chat(), false), 10000)
  assert.equal(el.pollInterval(null, false), 10000)
})

test('long history, references and prompt update', () => {
  assert.equal(el.isLongHistory(chat(Array(el.longHistoryMessages - 1).fill(msg('user', 'done')))), false)
  assert.equal(el.isLongHistory(chat(Array(el.longHistoryMessages).fill(msg('user', 'done')))), true)
  assert.equal(el.referenceText({ path: 'a.go', lines: '3-5' }), 'a.go:3-5')
  assert.equal(el.referenceText({ path: 'a.go', lines: '' }), 'a.go')
  assert.equal(el.canUpdateSkill(chat([], { prompt: { version: 1, latest_version: 2 } })), true)
  assert.equal(el.canUpdateSkill(chat([], { prompt: { version: 2, latest_version: 2 } })), false)
  assert.equal(el.canUpdateSkill(chat([], { read_only: true, prompt: { version: 1, latest_version: 2 } })), false)
})

test('a missing conversation is null, other errors propagate', async () => {
  assert.equal(await el.chatOrNull(async () => { throw Object.assign(new Error('nf'), { status: 404 }) }), null)
  assert.deepEqual(await el.chatOrNull(async () => ({ id: 'c' })), { id: 'c' })
  await assert.rejects(el.chatOrNull(async () => { throw Object.assign(new Error('boom'), { status: 500 }) }), /boom/)
  await assert.rejects(el.chatOrNull(async () => { throw new Error('network') }), /network/)
})

test('a read older than an action does not overwrite its conversation', () => {
  assert.equal(el.chatAfterRead('action', 'read', 3, 4), 'action')
  assert.equal(el.chatAfterRead('old', 'read', 4, 4), 'read')
  assert.equal(el.chatAfterRead('action', null, 3, 4), 'action')
  assert.equal(el.chatAfterRead('old', null, 4, 4), null)
})

test('draft state ignores line endings and surrounding blanks', () => {
  const s = el.draftState('a\nb', 'a\nb\nc', 'a\r\nb\n')
  assert.equal(s.changesStory, false)
  assert.equal(s.unsaved, true)
  assert.equal(el.draftState('a', undefined, 'a').unsaved, true)
  assert.equal(el.draftState('a', 'b', 'b ').unsaved, false)
  assert.equal(el.draftState('a', 'b', 'b').changesStory, true)
})

test('draft block explains why it cannot be applied', () => {
  const changed = el.draftState('a', 'b', 'b')
  assert.equal(el.draftBlock(chat(), 'b', changed), '')
  assert.match(el.draftBlock(chat([], { read_only: true }), 'b', changed), /cerrada/)
  assert.match(el.draftBlock(chat([], { busy: true }), 'b', changed), /turno/)
  assert.match(el.draftBlock(chat(), ' ', changed), /vacía/)
  assert.match(el.draftBlock(chat(), 'a', el.draftState('a', 'b', 'a')), /igual/)
})

test('a new draft loads unless the editor has edits of its own', () => {
  assert.equal(el.incomingDraftAction(undefined, '', 'first'), 'load') // first draft, empty editor
  assert.equal(el.incomingDraftAction(undefined, '  \n', 'first'), 'load')
  assert.equal(el.incomingDraftAction(undefined, 'typed', 'first'), 'ask')
  assert.equal(el.incomingDraftAction('old', 'old', 'new'), 'load') // untouched
  assert.equal(el.incomingDraftAction('old', 'old edited', 'new'), 'ask')
  assert.equal(el.incomingDraftAction('old', 'old\r\n', 'new'), 'load') // only blanks or CRLF
  assert.equal(el.incomingDraftAction('a\nb', 'a\r\nb ', 'new'), 'load')
  assert.equal(el.incomingDraftAction('old', 'new', 'new'), 'load') // our own save came back
})

test('improving a saved draft only needs additional instructions', () => {
  const message = el.elaborationMessage('  Añade criterios de aceptación.  ', 'improve')
  assert.match(message, /borrador actual/)
  assert.match(message, /cuerpo completo actualizado en draft_md/)
  assert.ok(message.endsWith('\n\nAñade criterios de aceptación.'))
})

test('asking a question explicitly preserves the working draft', () => {
  const message = el.elaborationMessage('¿Qué falta por aclarar?', 'reply')
  assert.match(message, /sin modificarlo/)
  assert.match(message, /draft_md como null/)
  assert.ok(message.endsWith('\n\n¿Qué falta por aclarar?'))
})

const cfg2 = {
  elaborate_models: { claude: ['', 'sonnet'], codex: ['gpt-x'] },
  elaborate_models_available: { claude: ['sonnet'], codex: ['gpt-x'] },
  default_elaborate_models: { claude: 'sonnet', codex: 'gpt-x' },
}

test('combined model list joins tool and model and flags missing runners', () => {
  const o = el.toolModelOptions(cfg2)
  assert.deepEqual(o.map((x) => x.value), ['claude|', 'claude|sonnet', 'codex|gpt-x'])
  assert.equal(o[1].label, 'Claude · sonnet')
  assert.equal(o[0].available, false)
  assert.match(o[0].label, /sin runner/)
})

test('default combined model: conversation, then Claude default, then first available', () => {
  assert.equal(el.defaultToolModel(cfg2, { tool: 'codex', model: 'gpt-x' }), 'codex|gpt-x')
  assert.equal(el.defaultToolModel(cfg2, { tool: 'codex', model: 'gone' }), 'claude|sonnet')
  assert.equal(el.defaultToolModel(cfg2, null), 'claude|sonnet')
  const noClaude = { ...cfg2, elaborate_models_available: { claude: [], codex: ['gpt-x'] } }
  assert.equal(el.defaultToolModel(noClaude, null), 'codex|gpt-x')
  assert.equal(el.defaultToolModel({ ...cfg2, elaborate_models_available: {} }, null), '')
})

test('default skill is the remembered one, else the notebook one', () => {
  assert.equal(el.defaultSkillKey({ prompt: { key: 'a' } }, 'b'), 'a')
  assert.equal(el.defaultSkillKey(null, 'b'), 'b')
})

test('first message asks for the full text in draft_md', () => {
  assert.match(el.firstElaborationMessage, /draft_md/)
})

function deps(over = {}) {
  const calls = []
  const c = (tool) => ({ id: 'c', tool, messages: [] })
  return {
    calls,
    startChat: async (r) => { calls.push(['start', r]); return c(r.tool) },
    setChatSkill: async (r) => { calls.push(['skill', r]); return c('claude') },
    postChatMessage: async (k, r) => { calls.push(['post', k, r]); return c(r.tool) },
    ...over,
  }
}
const input = { skillKey: 's', tool: 'claude', model: 'sonnet', idempotencyKey: 'k1' }

test('launch without conversation starts it with skill, tool and model, then posts', async () => {
  const d = deps()
  await el.launchElaboration(d, { chat: null }, input)
  assert.deepEqual(d.calls.map((x) => x[0]), ['start', 'post'])
  assert.deepEqual(d.calls[0][1], { skill_key: 's', tool: 'claude', model: 'sonnet' })
  assert.equal(d.calls[1][1], 'k1')
  assert.equal(d.calls[1][2].content_md, el.firstElaborationMessage)
})

test('launch with a conversation only sets the skill', async () => {
  const d = deps()
  await el.launchElaboration(d, { chat: { id: 'c' } }, input)
  assert.deepEqual(d.calls.map((x) => x[0]), ['skill', 'post'])
  assert.deepEqual(d.calls[0][1], { skill_key: 's' })
})

test('a retry after a failed post does not open another conversation', async () => {
  let fail = true
  const d = deps({ postChatMessage: async (k, r) => { d.calls.push(['post', k, r]); if (fail) { fail = false; throw new Error('x') } return { id: 'c' } } })
  const state = { chat: null }
  await assert.rejects(el.launchElaboration(d, state, input))
  await el.launchElaboration(d, state, input)
  assert.deepEqual(d.calls.map((x) => x[0]), ['start', 'post', 'post'])
  assert.equal(d.calls[1][1], d.calls[2][1])
})

test('a failed startChat is retried with startChat', async () => {
  let fail = true
  const d = deps({ startChat: async (r) => { d.calls.push(['start', r]); if (fail) { fail = false; throw new Error('x') } return { id: 'c' } } })
  const state = { chat: null }
  await assert.rejects(el.launchElaboration(d, state, input))
  await el.launchElaboration(d, state, input)
  assert.deepEqual(d.calls.map((x) => x[0]), ['start', 'start', 'post'])
})

test('a failed setChatSkill is retried; a successful one is not repeated', async () => {
  let fail = true
  const d = deps({ setChatSkill: async (r) => { d.calls.push(['skill', r]); if (fail) { fail = false; throw new Error('x') } return { id: 'c' } } })
  const state = { chat: { id: 'c' } }
  await assert.rejects(el.launchElaboration(d, state, input))
  assert.equal(state.skillKey, undefined)
  await el.launchElaboration(d, state, input)
  await el.launchElaboration(d, state, input)
  assert.deepEqual(d.calls.map((x) => x[0]), ['skill', 'skill', 'post', 'post'])
})

test('a skill changed before a retry is sent again', async () => {
  let fail = true
  const d = deps({ postChatMessage: async (k, r) => { d.calls.push(['post', k, r]); if (fail) { fail = false; throw new Error('x') } return { id: 'c' } } })
  const state = { chat: null }
  await assert.rejects(el.launchElaboration(d, state, input))
  await el.launchElaboration(d, state, { ...input, skillKey: 'other' })
  assert.deepEqual(d.calls.map((x) => x[0]), ['start', 'post', 'skill', 'post'])
  assert.deepEqual(d.calls[2][1], { skill_key: 'other' })
})

test('requestText drops the fixed instruction', () => {
  assert.equal(el.requestText(el.elaborationMessage('  añade casos  ', 'improve')), 'añade casos')
  assert.equal(el.requestText(el.elaborationMessage('qué dudas', 'reply')), 'qué dudas')
  assert.equal(el.requestText(el.firstElaborationMessage), '')
  assert.equal(el.requestText('texto libre'), 'texto libre')
})

test('buildTurns pairs requests, drafts and saved versions', () => {
  const versions = [
    { version: 1, body_md: 'a' },
    { version: 2, body_md: 'b' },
  ]
  const c = {
    messages: [
      { id: 'u1', seq: 1, role: 'user', content_md: 'x' },
      { id: 'a1', seq: 2, role: 'assistant', content_md: '', output: { classification: { open_questions: ['¿q?'] } } },
      { id: 'u2', seq: 3, role: 'user', content_md: 'y' },
      { id: 'a2', seq: 4, role: 'assistant', content_md: '' },
    ],
    drafts: [{ id: 'd1', message_id: 'a1', applied_version: 2 }],
  }
  const t = el.buildTurns(c, versions)
  assert.equal(t.length, 2)
  assert.equal(t[0].request.id, 'u1')
  assert.equal(t[0].version, 2)
  assert.equal(t[0].before, 'a')
  assert.equal(t[0].after, 'b')
  assert.deepEqual(t[0].questions, ['¿q?'])
  assert.equal(t[1].version, undefined)
  assert.deepEqual(t[1].questions, [])
})

test('buildTurns edge cases', () => {
  const am = (id, seq, extra = {}) => ({ id, seq, role: 'assistant', content_md: '', status: 'done', ...extra })
  const um = (id, seq) => ({ id, seq, role: 'user', content_md: 'x' })
  // Version 1 has no previous text.
  let t = el.buildTurns({ messages: [am('a', 1)], drafts: [{ id: 'd', message_id: 'a', applied_version: 1 }] }, [{ version: 1, body_md: 'one' }])
  assert.equal(t[0].before, '')
  assert.equal(t[0].after, 'one')
  // The cited version is not loaded yet.
  t = el.buildTurns({ messages: [am('a', 1)], drafts: [{ id: 'd', message_id: 'a', applied_version: 3 }] }, [{ version: 1, body_md: 'one' }])
  assert.equal(t[0].version, 3)
  assert.equal(t[0].after, '')
  // Messages out of order, and a turn without a request (initial).
  t = el.buildTurns({ messages: [am('a2', 4), um('u2', 3), am('a1', 2), um('u1', 1)], drafts: [] }, [])
  assert.deepEqual(t.map((x) => [x.request?.id, x.reply.id]), [['u1', 'a1'], ['u2', 'a2']])
  t = el.buildTurns({ messages: [am('a', 1)], drafts: [] }, [])
  assert.equal(t[0].request, undefined)
  // applied_version 0 or absent: no version.
  t = el.buildTurns({ messages: [am('a', 1), am('b', 2)], drafts: [{ id: 'd', message_id: 'a', applied_version: 0 }, { id: 'e', message_id: 'b' }] }, [])
  assert.deepEqual(t.map((x) => x.version), [undefined, undefined])
  // Failed and cancelled replies are still turns.
  t = el.buildTurns({ messages: [um('u', 1), am('a', 2, { status: 'failed' }), am('b', 3, { status: 'cancelled' })], drafts: [] }, [])
  assert.deepEqual(t.map((x) => x.reply.status), ['failed', 'cancelled'])
})

test('requestText with the instruction alone', () => {
  assert.equal(el.requestText(el.improveInstruction), '')
  assert.equal(el.requestText(el.replyInstruction), '')
  assert.equal(el.requestText(el.improveInstruction + '\n\n'), '')
})
