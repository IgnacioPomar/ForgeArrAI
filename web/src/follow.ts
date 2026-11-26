import type { ProgressCurrent, StepAttemptView } from './types'

// «Seguir ejecución»: while active, the Tasks tab opens the current task,
// step and attempt. A story that is already integrated has nothing to follow.
export function canFollow(status: string): boolean {
  return status !== 'INTEGRATED' && status !== 'DELIVERED'
}

// Whether following is active on entering, or after a status change.
export function followOnEntry(status: string): boolean {
  return canFollow(status)
}

// Follow state after the user turns it on, or navigates by hand.
export function turnOn(status: string): boolean {
  return canFollow(status)
}

// The current point sits in this scope (a task id, or '' for the final stage).
export function isCurrentStep(current: ProgressCurrent | undefined, scope: string, stepId: string): boolean {
  return !!current && current.stage !== 'integration' && current.step_id === stepId && (current.task_id ?? '') === scope
}

// Whether an attempt is the one to follow: the current attempt of the current
// step. Undefined when this step is not the followed one (use the default).
export function followedAttempt(current: ProgressCurrent | undefined, scope: string, stepId: string, attemptId: number): boolean | undefined {
  if (!isCurrentStep(current, scope, stepId) || current?.attempt_id == null) return undefined
  return current.attempt_id === attemptId
}

// Open decisions. Without following, what the user did not touch stays closed,
// so the view does not move on its own.
export function executionOpenFollow(isCurrent: boolean, manual: boolean | undefined, following: boolean): boolean {
  return manual ?? (following && isCurrent)
}

export function stepOpenFollow(
  current: ProgressCurrent | undefined, scope: string, stepId: string, manual: Record<string, boolean>, following: boolean,
): boolean {
  return manual[stepId] ?? (following && isCurrentStep(current, scope, stepId))
}

// `fallback` is the plain default (running attempt, else the last).
export function attemptOpenFollow(
  current: ProgressCurrent | undefined, scope: string, stepId: string, attemptId: number,
  manual: boolean | undefined, following: boolean, fallback: boolean,
): boolean {
  if (manual != null) return manual
  const followed = following ? followedAttempt(current, scope, stepId, attemptId) : undefined
  return followed ?? fallback
}

interface FrozenStep { id: string; attempts?: StepAttemptView[] }

interface Frozen {
  tasks: { id: string; current: boolean; steps: FrozenStep[] }[]
  final?: { steps: FrozenStep[] }
  current?: ProgressCurrent
}

// On the first manual choice, turn what following had open into explicit
// choices (defaultOf: the plain default attempt, executionsView.defaultAttempt), so that turning following off closes nothing by itself.
export function freezeOpen(
  p: Frozen, openExecutions: Record<string, boolean>, openSteps: Record<string, Record<string, boolean>>,
  openAttempts: Record<number, boolean>,
  defaultOf: (attempts: StepAttemptView[]) => StepAttemptView | undefined,
): void {
  const scopes = [...p.tasks.map((t) => ({ scope: t.id, steps: t.steps, task: t })), { scope: '', steps: p.final?.steps ?? [], task: undefined }]
  for (const s of scopes) {
    if (s.task) openExecutions[s.scope] ??= executionOpenFollow(s.task.current, undefined, true)
    for (const st of s.steps) {
      const m = (openSteps[s.scope] ??= {})
      m[st.id] ??= stepOpenFollow(p.current, s.scope, st.id, {}, true)
      if (m[st.id] && isCurrentStep(p.current, s.scope, st.id)) {
        // Every attempt of the followed step: the current one open, the rest closed.
        const list = st.attempts ?? []
        const fallback = defaultOf(list)?.id
        for (const a of list) openAttempts[a.id] ??= attemptOpenFollow(p.current, s.scope, st.id, a.id, undefined, true, a.id === fallback)
      }
    }
  }
}
