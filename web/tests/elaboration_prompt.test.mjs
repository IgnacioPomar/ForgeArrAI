import assert from 'node:assert/strict'
import test from 'node:test'
import * as ep from '../src/elaborationSkill.ts'

const tpl = (key, name, role, published) => ({ key, name, role, published_version: published, has_draft: false, created_at: '' })
const templates = [
  tpl('idea-elaboration', 'Elaboración de historias', 'elaborator', 1),
  tpl('plan-old', 'Plan antiguo', 'planner', 2),
  tpl('elab-draft', 'Borrador', 'elaborator', 0),
  tpl('elab-retired', 'Retirado', 'elaborator', 3),
]
const view = (key, source = 'global') => ({
  key,
  effective: { key: key ?? 'idea-elaboration', version: 1, sha256: 'x', source, ...(source === 'space' ? { source_space_id: 's1' } : {}) },
})

test('the select shows the notebook own choice, or inherit when it has none', () => {
  assert.equal(ep.ownChoice(view(null)), '')
  assert.equal(ep.ownChoice(view('elab-retired', 'space')), 'elab-retired')
})

test('options are the published elaborator templates only', () => {
  const opts = ep.skillOptions(templates, '')
  assert.deepEqual(opts.map((o) => o.key), ['idea-elaboration', 'elab-retired'])
  assert.ok(opts.every((o) => !o.disabled))
  assert.equal(opts[0].label, 'Elaboración de historias v1')
})

test('an own key that is no longer offered stays selectable as disabled, not as inherit', () => {
  const gone = [tpl('idea-elaboration', 'Elaboración de historias', 'elaborator', 1)]
  const opts = ep.skillOptions(gone, 'elab-gone')
  const own = opts.find((o) => o.key === 'elab-gone')
  assert.ok(own, 'the own key is in the list')
  assert.equal(own.disabled, true)
  assert.equal(own.label, 'elab-gone (no publicada)')
  // A key whose template is still known keeps its name.
  const named = ep.skillOptions(templates.map((t) => (t.key === 'elab-draft' ? { ...t, published_version: 0 } : t)), 'elab-draft')
  assert.equal(named.find((o) => o.key === 'elab-draft').label, 'Borrador (no publicada)')
})

test('an own key that is offered is not duplicated', () => {
  const opts = ep.skillOptions(templates, 'idea-elaboration')
  assert.equal(opts.filter((o) => o.key === 'idea-elaboration').length, 1)
})

test('source labels name where the effective prompt comes from', () => {
  assert.equal(ep.sourceLabel.space, 'un cuaderno')
  assert.equal(ep.sourceLabel.global, 'el global por defecto')
})

const sView = (key, source = 'global', sourceSpace) => ({
  key,
  effective: { key: key ?? 'idea-elaboration', version: 1, sha256: 'x', source, ...(sourceSpace ? { source_space_id: sourceSpace } : {}) },
})

test('a loaded state carries the view, the choice and the options of the same load', () => {
  const s = ep.loadedState('s1', sView(null), templates)
  assert.equal(s.id, 's1')
  assert.equal(s.choice, '')
  assert.equal(s.error, '')
  assert.deepEqual(s.options.map((o) => o.key), ['idea-elaboration', 'elab-retired'])
  assert.equal(s.view.effective.key, 'idea-elaboration')
})

test('a failed reload drops the view and options of the earlier notebook', () => {
  const failed = ep.failedState('s2', 'boom')
  assert.equal(failed.view, null)
  assert.deepEqual(failed.options, [])
  assert.equal(failed.choice, '')
  assert.equal(failed.error, 'boom')
})

test('a state loaded for another notebook is never shown', () => {
  const s1 = ep.loadedState('s1', sView('elab-retired', 'space', 'parent'), templates)
  const shown = ep.visibleState(s1, 's2')
  assert.equal(shown.id, 's2')
  assert.equal(shown.view, null)
  assert.deepEqual(shown.options, [])
  assert.equal(shown.choice, '')
  assert.equal(ep.visibleState(s1, 's1'), s1)
})

test('a rejected save keeps the server view and shows the error', () => {
  // The component reloads after a rejected save: the reload gives the server's
  // choice, and the error is shown on top of it.
  const reloaded = ep.loadedState('s1', sView('idea-elaboration'), templates)
  const shown = ep.withError(reloaded, 'prompt "x" has role "planner"')
  assert.equal(shown.choice, 'idea-elaboration')
  assert.equal(shown.view.effective.key, 'idea-elaboration')
  assert.equal(shown.error, 'prompt "x" has role "planner"')
})

test('an inherited prompt from another notebook keeps its origin id', () => {
  const s = ep.loadedState('s1', sView('idea-elaboration', 'space', 'parent'), templates)
  assert.equal(s.view.effective.source, 'space')
  assert.equal(s.view.effective.source_space_id, 'parent')
})

test('only the latest load of the notebook on screen may write the state', () => {
  // A slow response from an earlier load (ticket 1) must not replace the newer one (ticket 2).
  assert.equal(ep.mayApply(1, 2, 's1', 's1'), false)
  assert.equal(ep.mayApply(2, 2, 's1', 's1'), true)
  // A response for a notebook that is no longer on screen is dropped.
  assert.equal(ep.mayApply(3, 3, 's1', 's2'), false)
})

test('a failed reload of the same notebook keeps the choice the server last confirmed', () => {
  const confirmed = ep.loadedState('s1', sView('elab-retired', 'space', 'parent'), templates)
  const failed = ep.failedState('s1', 'network down', confirmed)
  assert.equal(failed.choice, 'elab-retired')
  assert.equal(failed.view.effective.key, 'elab-retired')
  assert.equal(failed.view.effective.source, 'space')
  assert.equal(failed.error, 'network down')
  assert.ok(failed.options.some((o) => o.key === 'elab-retired'))
})

test('a failed reload with no confirmed view of the notebook shows no choice', () => {
  const failed = ep.failedState('s1', 'boom', ep.emptySkillState('s1'))
  assert.equal(failed.view, null)
  assert.equal(failed.choice, '')
  assert.equal(failed.error, 'boom')
})

test('a failed reload never keeps the choice of another notebook', () => {
  const other = ep.loadedState('s1', sView('elab-retired', 'space', 'parent'), templates)
  const failed = ep.failedState('s2', 'boom', other)
  assert.equal(failed.id, 's2')
  assert.equal(failed.view, null)
  assert.equal(failed.choice, '')
})

test('elección no confirmada tras guardado fallido y recarga fallida', () => {
  // The user picked elab-new, the save was rejected, and the reload failed:
  // the server still keeps elab-retired, so that is the choice to show.
  const confirmed = ep.loadedState('s1', sView('elab-retired', 'space', 'parent'), templates)
  const optimistic = { ...confirmed, choice: 'elab-new' }
  const failed = ep.failedState('s1', 'boom', optimistic)
  assert.equal(failed.choice, 'elab-retired')
  assert.equal(failed.view.effective.key, 'elab-retired')
  assert.equal(failed.error, 'boom')
})

test('dos cambios seguidos: solo el último guardado recarga', () => {
  // Two saves queued: ticket 1 of 2 must not reload, ticket 2 must.
  assert.equal(ep.reloadsAfter(1, 2), false)
  assert.equal(ep.reloadsAfter(2, 2), true)
})

test('un fallo intermedio no se pierde ni se borra al llegar el último guardado', () => {
  // The first save failed; the second succeeded. The reload still shows the first error.
  const outcomes = [{ id: 's1', error: 'rechazado' }]
  assert.equal(ep.errorToShow(outcomes, 's1'), 'rechazado')
})

test('un cambio de cuaderno no muestra el error de otro', () => {
  const outcomes = [{ id: 's1', error: 'rechazado' }]
  assert.equal(ep.errorToShow(outcomes, 's2'), '')
  assert.equal(ep.errorToShow([], 's1'), '')
})

test('el primer error del cuaderno en pantalla es el que se muestra', () => {
  const outcomes = [{ id: 's1', error: 'primero' }, { id: 's1', error: 'segundo' }]
  assert.equal(ep.errorToShow(outcomes, 's1'), 'primero')
})

test('el error de guardado de un cuaderno nunca se escribe sobre otro', () => {
  const s2 = ep.loadedState('s2', sView('idea-elaboration'), templates)
  // The user switched to s2 while the reload of s1 was in flight.
  assert.equal(ep.errorFor(s2, 's1', 'rechazado en s1'), s2)
  assert.equal(ep.errorFor(s2, 's1', 'rechazado en s1').error, '')
})

test('el error de guardado se muestra en su cuaderno y sobre el error de la recarga', () => {
  const s1 = ep.loadedState('s1', sView('idea-elaboration'), templates)
  const shown = ep.errorFor(ep.failedState('s1', 'recarga caída', s1), 's1', 'rechazado')
  assert.equal(shown.error, 'rechazado')
  assert.equal(shown.choice, 'idea-elaboration')
})

test('sin error de guardado el estado queda como lo dejó la recarga', () => {
  const failed = ep.failedState('s1', 'recarga caída', ep.loadedState('s1', sView('idea-elaboration'), templates))
  assert.equal(ep.errorFor(failed, 's1', ''), failed)
  assert.equal(ep.errorFor(failed, 's1', '').error, 'recarga caída')
})

import * as skillMod from '../src/elaborationSkill.ts'

test('launch is blocked for unpublished or missing skills', () => {
  const opts = [{ key: 'a', label: 'A', disabled: false }, { key: 'b', label: 'B', disabled: true }]
  assert.equal(skillMod.skillLaunchBlock(opts, 'a'), '')
  assert.match(skillMod.skillLaunchBlock(opts, 'b'), /no está publicada/)
  assert.match(skillMod.skillLaunchBlock(opts, ''), /Elige/)
  assert.match(skillMod.skillLaunchBlock([], 'a'), /ninguna skill/)
  assert.equal(skillMod.launchableKey(opts, 'b'), 'a')
  assert.equal(skillMod.launchableKey(opts, 'a'), 'a')
})
