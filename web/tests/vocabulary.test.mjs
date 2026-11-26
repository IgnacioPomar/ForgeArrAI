import assert from 'node:assert/strict'
import { readdirSync, readFileSync } from 'node:fs'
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

// The sources of the interface (components and views included) speak the new
// vocabulary too. The wire values the server still sends (source and kind
// 'idea', scope of the workflow assignment) and the routes that keep the word
// «prompt» are the only exceptions.
test('web sources use the new vocabulary', () => {
  const root = new URL('../src/', import.meta.url)
  const files = []
  const walk = (dir) => {
    for (const e of readdirSync(dir, { withFileTypes: true })) {
      const p = new URL(e.name + (e.isDirectory() ? '/' : ''), dir)
      if (e.isDirectory()) walk(p)
      else if (/\.(ts|vue)$/.test(e.name)) files.push(p)
    }
  }
  walk(root)
  const old = /\b(ideas?|unidad(es)?|flujos?|tareas?)\b/i
  const wire = /'idea'|"idea"|\bidea_id\b|\bidea_\w+/
  for (const f of files) {
    readFileSync(f, 'utf8').split('\n').forEach((line, i) => {
      if (wire.test(line)) return
      assert.doesNotMatch(line, old, `${f.pathname.split('/src/')[1]}:${i + 1}: ${line.trim()}`)
    })
  }
})
