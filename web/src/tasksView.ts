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
