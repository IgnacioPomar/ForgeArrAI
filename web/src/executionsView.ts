import type { ExecutionExecution, ExecutionTask, ExecutionView, ProgressCurrent, ProgressExecutionView, ProgressParentView, ProgressStepStatus, ProgressStepView, StepAttemptView, TraceCall, TracePlan, TracePlanTask, TraceTokens } from './types'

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
  state: IntegrationSeed, storyId: string, operationId: string, steps: ProgressStepView[],
  openSteps: Record<string, Record<string, boolean>>, openAttempts: Record<number, boolean>,
): void {
  const key = `${storyId}:${operationId}`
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
export function isStaleLoad(disposed: boolean, mine: number, latest: number, loadedFor: string, currentStory: string): boolean {
  return disposed || mine !== latest || loadedFor !== currentStory
}

// attemptIds lists the step attempts of the steps of a task.
export function attemptIds(steps: ProgressStepView[]): Set<number> {
  return new Set(steps.flatMap((s) => s.attempts.map((a) => a.id)))
}

export interface CallSummary {
  calls: number
  cost_usd: number
  tokens: TraceTokens
}

// orphanCalls are the calls of the unit of a task that have no step attempt
// (their transcript is the one of the run). They are scoped to the tasks of
// the task (its own id, plus the ones of the attempts of the unit), so that another task reusing the unit id does not
// add to it; they are listed apart in the body and counted in the header.
export function orphanCalls(calls: TraceCall[], steps: ProgressStepView[], taskId = '', executionId = ''): TraceCall[] {
  if (taskId === '') return []
  const executionIds = new Set(steps.flatMap((s) => s.attempts.map((a) => a.task_id)))
  if (executionId) executionIds.add(executionId)
  return calls.filter((c) => c.step_attempt_id == null && c.unit_id === taskId && (!c.task_id || executionIds.has(c.task_id)))
}

// summarizeCalls adds up the calls of the attempts of a task and its orphan calls.
// With no calls the task predates the traceability: there is no summary.
export function summarizeCalls(calls: TraceCall[], steps: ProgressStepView[], taskId = '', executionId = ''): CallSummary | undefined {
  const ids = attemptIds(steps)
  const mine = [...calls.filter((c) => c.step_attempt_id != null && ids.has(c.step_attempt_id)), ...orphanCalls(calls, steps, taskId, executionId)]
  if (!mine.length) return undefined
  const t: TraceTokens = {
    cli_input_tokens: 0, cli_output_tokens: 0, cache_read_tokens: 0, cache_creation_tokens: 0,
    est_input_tokens: 0, est_output_tokens: 0, input_tokens: 0, output_tokens: 0, estimated_calls: 0,
  }
  let cost = 0
  for (const c of mine) {
    cost += c.cost_usd ?? 0
    for (const k of Object.keys(t) as (keyof TraceTokens)[]) t[k] += c.tokens?.[k] ?? 0
  }
  return { calls: mine.length, cost_usd: cost, tokens: t }
}

// splitByRole separates the calls of the executor, the adversary and the
// resolver, so that each one is shown on its own.
export function splitByRole(calls: TraceCall[]): { executor: TraceCall[]; adversary: TraceCall[]; resolver: TraceCall[] } {
  const out = { executor: [] as TraceCall[], adversary: [] as TraceCall[], resolver: [] as TraceCall[] }
  for (const c of calls) {
    if (c.role === 'adversary') out.adversary.push(c)
    else if (c.role === 'resolver') out.resolver.push(c)
    else out.executor.push(c)
  }
  return out
}

// executionPlanView picks what the plan section of a task shows: the plan summary
// or the spec of a direct task, and the unit of the task: the one its calls
// name or, failing that, the only one of the plan. Without plan, or with
// nothing to show, the task is untracked.
export function executionPlanView(trace: { plan?: TracePlan; calls: TraceCall[] } | null | undefined): { plan?: TracePlan; unit?: TracePlanTask; untracked: boolean } {
  const p = trace?.plan
  if (!p) return { untracked: true }
  const taskId = trace?.calls.find((c) => c.unit_id)?.unit_id
  const units = p.units ?? []
  const unit = units.find((u) => u.id === taskId) ?? (units.length === 1 ? units[0] : undefined)
  return { plan: p, unit, untracked: !p.summary && !p.spec && !unit }
}

// Steps of the flow of an execution grouped by task (the final stage and the
// steps without a task last), with the attempts each step took and the latest
// outcome. It reads the view as the API writes it: attempts, tasks, task.
export function stepGroups(view: Pick<ExecutionView, 'attempts' | 'tasks'>): { key: string; title: string; unit?: ExecutionTask; steps: { id: string; attempts: number; last: ExecutionExecution }[] }[] {
  const order: string[] = []
  const byExecution = new Map<string, ExecutionExecution[]>()
  for (const ex of view.attempts ?? []) {
    const key = ex.task ?? ''
    if (!byExecution.has(key)) {
      byExecution.set(key, [])
      order.push(key)
    }
    byExecution.get(key)!.push(ex)
  }
  return order.map((key) => {
    const steps = new Map<string, { id: string; attempts: number; last: ExecutionExecution }>()
    for (const ex of byExecution.get(key)!) {
      const s = steps.get(ex.step_id)
      steps.set(ex.step_id, { id: ex.step_id, attempts: (s?.attempts ?? 0) + 1, last: ex })
    }
    const unit = view.tasks?.find((u) => u.id === key)
    const title = key ? (unit?.title ?? key) : 'Etapa final'
    return { key, title, unit, steps: [...steps.values()] }
  })
}

// A row of the progress of a story: a Task split into Subtasks (its header) or
// a leaf, a Task without Subtasks or a Subtask. `label` numbers Tasks 1, 2, …
// and their Subtasks 2.1, 2.2, …
export type ExecutionRow =
  | { kind: 'parent'; parent: ProgressParentView; label: string }
  | { kind: 'leaf'; task: ProgressExecutionView; label: string; nested: boolean }

// executionRows lays the leaves out as a tree of two levels: each Task with
// Subtasks gets a header row before its first Subtask. A leaf whose Task is not
// in `parents` is shown with the id as its title.
export function executionRows(tasks: ProgressExecutionView[], parents: ProgressParentView[] = []): ExecutionRow[] {
  const rows: ExecutionRow[] = []
  let number = 0
  let sub = 0
  let open = ''
  for (const t of tasks) {
    const parentId = t.parent_task_id ?? ''
    if (parentId === '') {
      number++
      open = ''
      rows.push({ kind: 'leaf', task: t, label: String(number), nested: false })
      continue
    }
    if (parentId !== open) {
      number++
      sub = 0
      open = parentId
      rows.push({ kind: 'parent', parent: parents.find((p) => p.id === parentId) ?? { id: parentId, title: parentId, status: 'pending' }, label: String(number) })
    }
    sub++
    rows.push({ kind: 'leaf', task: t, label: `${number}.${sub}`, nested: true })
  }
  return rows
}
