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
  assert.equal(el.canUpdatePrompt(chat([], { prompt: { version: 1, latest_version: 2 } })), true)
  assert.equal(el.canUpdatePrompt(chat([], { prompt: { version: 2, latest_version: 2 } })), false)
  assert.equal(el.canUpdatePrompt(chat([], { read_only: true, prompt: { version: 1, latest_version: 2 } })), false)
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
