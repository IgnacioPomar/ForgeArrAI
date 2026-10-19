import type { ProgressCurrent, ProgressStepStatus, ProgressStepView, StepAttemptView } from './types'

export const stepStatusLabel: Record<ProgressStepStatus, string> = {
  pending: 'pendiente',
  running: 'en ejecución',
  done: 'completado',
  failed: 'fallido',
  skipped: 'omitido',
  waiting: 'en espera',
}

export const stepStatusClass: Record<ProgressStepStatus, string> = {
  pending: '',
  running: 'accent',
  done: 'ok',
  failed: 'bad',
  skipped: 'muted',
  waiting: 'warn',
}

// The attempt that opens by itself: the one in progress or, if none, the last.
export function defaultAttempt(attempts: StepAttemptView[]): StepAttemptView | undefined {
  return attempts.find((a) => !a.ended_at) ?? attempts[attempts.length - 1]
}

export function attemptOpen(attempt: StepAttemptView, attempts: StepAttemptView[], manual: Record<number, boolean>): boolean {
  return manual[attempt.id] ?? defaultAttempt(attempts)?.id === attempt.id
}

// What an open attempt shows: the transcript of its step, or why there is none.
export function attemptBody(step: ProgressStepView): { transcript: boolean; text: string } {
  return step.has_transcript ? { transcript: true, text: '' } : { transcript: false, text: 'Este paso no genera transcript' }
}

// What an open step shows when it has no attempts.
export function stepEmptyText(step: ProgressStepView): string {
  return step.attempts.length ? '' : 'Todavía no se ha ejecutado'
}

// Whether a step is open: the manual choice or, by default, the current step
// of that scope (a task id, or '' for the final stage; the same step id can
// exist in both).
export function stepOpen(step: ProgressStepView, scope: string, current: ProgressCurrent | undefined, manual: Record<string, boolean>): boolean {
  return manual[step.id] ?? (!!current && current.step_id === step.id && (current.task_id ?? '') === scope)
}

// Integration steps: which ones to open after a load. A step is opened when it
// is new or its status changed to one that needs attention; steps whose status
// did not change keep whatever the person chose. `seen` is updated in place.
export function integrationStepsToOpen(seen: Record<string, ProgressStepStatus>, steps: ProgressStepView[]): string[] {
  const open: string[] = []
  for (const s of steps) {
    if (seen[s.id] !== s.status && (s.status === 'running' || s.status === 'failed' || s.status === 'waiting')) open.push(s.id)
    seen[s.id] = s.status
  }
  return open
}

// The legacy transcript of the operation is the fallback when no step has recorded attempts.
export function showLegacyTranscript(hasOperation: boolean, steps: ProgressStepView[]): boolean {
  return hasOperation && !steps.some((s) => s.attempts.length > 0)
}

export interface IntegrationSeed {
  key: string
  seen: Record<string, ProgressStepStatus>
}

// Applies a load of the integration to the open choices. A different operation
// (or story) starts the bookkeeping again: its choices are cleared and its
// steps count as new, so a failed one opens again.
export function seedIntegration(
  state: IntegrationSeed, ideaId: string, operationId: string, steps: ProgressStepView[],
  openSteps: Record<string, Record<string, boolean>>, openAttempts: Record<number, boolean>,
): void {
  const key = `${ideaId}:${operationId}`
  if (key !== state.key) {
    state.key = key
    state.seen = {}
    for (const k of Object.keys(openSteps)) delete openSteps[k]
    for (const k of Object.keys(openAttempts)) delete openAttempts[Number(k)]
  }
  const m = (openSteps[''] ??= {})
  for (const id of integrationStepsToOpen(state.seen, steps)) m[id] = true
}

// A load answer is stale when the view is gone, a newer load started, or the story changed.
export function isStaleLoad(disposed: boolean, mine: number, latest: number, loadedFor: string, currentIdea: string): boolean {
  return disposed || mine !== latest || loadedFor !== currentIdea
}
