import assert from 'node:assert/strict'
import test from 'node:test'
import { listedReports, selectReport } from '../src/reportSelect.ts'

// Newest first, as the server lists them: the report of a Task was stored
// after the one of the run.
const reports = [{ id: 'task', task_id: 'api' }, { id: 'run2' }, { id: 'run1' }]
const ids = (list) => list.map((r) => r.id)

test('by default the latest report of a run is shown, never the one of a Task', () => {
  assert.equal(selectReport(reports, '', ''), 'run2')
  assert.deepEqual(ids(listedReports(reports, 'run2')), ['run2', 'run1'])
})

test('while only a Task has been reported there is no implementation report', () => {
  const only = [{ id: 'task', task_id: 'api' }]
  assert.equal(selectReport(only, '', ''), '')
  assert.deepEqual(listedReports(only, ''), [])
})

test('?report= picks any report of the story, also the one of a Task', () => {
  assert.equal(selectReport(reports, 'run1', 'run2'), 'run1')
  assert.equal(selectReport(reports, 'task', ''), 'task')
  assert.deepEqual(ids(listedReports(reports, 'task')), ['task', 'run2', 'run1'])
})

test('a reload keeps the report shown; an unknown one falls back to the latest of a run', () => {
  assert.equal(selectReport(reports, '', 'run1'), 'run1')
  assert.equal(selectReport(reports, 'gone', 'gone'), 'run2')
})
