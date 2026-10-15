import type { RunEvent } from './types'

export type Origin = 'llm' | 'runner' | 'other'

export function originOf(e: Pick<RunEvent, 'stream'>): Origin {
  if (e.stream === 'claude' || e.stream === 'codex') return 'llm'
  if (['runner', 'tool-stdout', 'tool-stderr'].includes(e.stream)) return 'runner'
  return 'other'
}

// Repeating a step in the same round appends -2, -3, etc. This includes
// manual recovery; the suffix must not hide its unit or step header.
const stepPattern = /-(?:u(\d+)-)?([a-z][a-z0-9_]*)-r(\d+)(?:-(\d+))?$/

export function unitOf(e: Pick<RunEvent, 'work_item_id'>): string {
  return stepPattern.exec(e.work_item_id ?? '')?.[1] ?? ''
}

export function matchesTranscriptFilters(e: Pick<RunEvent, 'work_item_id' | 'stream'>, unit: string, origin: string): boolean {
  return (unit === 'all' || unitOf(e) === unit)
    && (origin === 'all' || originOf(e) === origin)
}

export function stepHeader(e: Pick<RunEvent, 'work_item_id' | 'attempt'>): string {
  const m = stepPattern.exec(e.work_item_id ?? '')
  return m ? `${m[1] ? `Unidad ${m[1]} · ` : ''}${m[2]} · r${m[3]} · intento ${e.attempt}${m[4] ? ` · repetición ${m[4]}` : ''}` : ''
}
