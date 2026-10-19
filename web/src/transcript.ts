import type { RunEvent } from './types'

export type Origin = 'llm' | 'runner' | 'other'

export function originOf(e: Pick<RunEvent, 'stream'>): Origin {
  if (e.stream === 'claude' || e.stream === 'codex') return 'llm'
  if (['runner', 'tool-stdout', 'tool-stderr'].includes(e.stream)) return 'runner'
  return 'other'
}

// Header of a run of lines of the same lease of a work item. The identity
// comes from the server; the work item id is shown as is, never interpreted.
export function stepHeader(e: Pick<RunEvent, 'work_item_id' | 'attempt'>): string {
  return e.work_item_id ? `${e.work_item_id} · intento ${e.attempt}` : ''
}

export function matchesOrigin(e: Pick<RunEvent, 'stream'>, origin: string): boolean {
  return origin === 'all' || originOf(e) === origin
}
