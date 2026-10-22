import assert from 'node:assert/strict'
import test from 'node:test'
import * as format from '../src/format.ts'
import * as taskSelection from '../src/taskSelection.ts'
import * as elaboration from '../src/elaboration.ts'

// Interface vocabulary: «Historia» (not idea), «Task» (not unidad de desarrollo)
// and «Ejecución de la historia» (not tarea).
const banned = /\b(ideas?|unidad(es)?|tareas?|flujos?)\b/i

function strings(v, out = []) {
  if (typeof v === 'string') out.push(v)
  else if (Array.isArray(v)) v.forEach((x) => strings(x, out))
  else if (v && typeof v === 'object') Object.values(v).forEach((x) => strings(x, out))
  return out
}

for (const [name, mod] of [['format', format], ['taskSelection', taskSelection], ['elaboration', elaboration]]) {
  test(`${name} labels use the new vocabulary`, () => {
    for (const [key, value] of Object.entries(mod)) {
      if (typeof value === 'function') continue
      for (const s of strings(value)) assert.doesNotMatch(s, banned, `${name}.${key}: ${s}`)
    }
  })
}

test('formatters use the new vocabulary', () => {
  assert.doesNotMatch(taskSelection.snapshotSummary(undefined), banned)
  assert.doesNotMatch(taskSelection.snapshotSummary({ id: 'u1', title: 't' }), banned)
})
