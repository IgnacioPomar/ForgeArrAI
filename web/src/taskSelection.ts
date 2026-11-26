// Pure helpers of the per-unit selection UI (plan tab, task steps, budget).
import type { BudgetPause, ExecutionTask, PlanTask, TaskBudgetEvent, TaskBudgetView, TaskScores, TaskSelection } from './types'

export const FACTORS = ['uncertainty', 'coupling', 'coordination', 'verification'] as const
export type Factor = (typeof FACTORS)[number]
export const FACTOR_LABEL: Record<Factor, string> = {
  uncertainty: 'Incertidumbre',
  coupling: 'Acoplamiento',
  coordination: 'Coordinación',
  verification: 'Verificación',
}

export const STATUS_LABEL: Record<string, string> = {
  ready: 'lista',
  unscored: 'sin puntuar',
  invalid: 'inválida',
  exception_pending: 'excepción pendiente',
  exception_rejected: 'excepción rechazada',
  legacy: 'legacy (sin política)',
}
export const STATUS_CLASS: Record<string, string> = {
  ready: 'ok',
  legacy: 'accent',
  unscored: 'warn',
  exception_pending: 'warn',
  invalid: 'bad',
  exception_rejected: 'bad',
}

// A unit runs only when it is ready (or legacy, which the policy allows).
export function runnable(status: string): boolean {
  return status === 'ready' || status === 'legacy'
}

// Scores that differ from the ones shown, as the changes the API takes.
export function scoreChanges(before: TaskScores, edited: Record<Factor, number | null>): { factor: string; points: number }[] {
  const out: { factor: string; points: number }[] = []
  for (const f of FACTORS) {
    const v = edited[f]
    if (v != null && v !== before[f]?.points) out.push({ factor: f, points: v })
  }
  return out
}

export function scoreProblems(changes: { points: number }[], reason: string): string[] {
  const out: string[] = []
  if (!changes.length) out.push('no hay ninguna puntuación cambiada')
  if (changes.some((c) => !Number.isInteger(c.points) || c.points < 0 || c.points > 2)) out.push('los puntos van de 0 a 2')
  if (!reason.trim()) out.push('el motivo es obligatorio')
  return out
}

// The pending request of an exception a person can still decide on.
export function canDecide(sel: TaskSelection): boolean {
  return sel.status === 'exception_pending' && !!sel.exception && !sel.exception.decision
}

export interface BudgetBarData {
  dimension: 'cost' | 'time'
  label: string
  spent: number
  limit: number
  fraction: number
  level: 'ok' | 'warn' | 'bad'
  marks: number[]
}

export const DEFAULT_THRESHOLDS = [0.5, 0.8, 1.0]

export function budgetFraction(spent: number, limit?: number): number {
  return limit && limit > 0 ? Math.max(spent, 0) / limit : 0
}

// Bars of the dimensions that have a limit (zero is no limit). Marks are the
// thresholds the circuit emits events at.
export function budgetBars(b: TaskBudgetView | undefined): BudgetBarData[] {
  if (!b) return []
  const marks = b.thresholds?.length ? b.thresholds : DEFAULT_THRESHOLDS
  const out: BudgetBarData[] = []
  const add = (dimension: 'cost' | 'time', label: string, spent: number, limit: number) => {
    const fraction = budgetFraction(spent, limit)
    const level = fraction >= 1 ? 'bad' : fraction >= Math.min(...marks.filter((m) => m >= 0.5 && m < 1), 0.8) ? 'warn' : 'ok'
    out.push({ dimension, label, spent, limit, fraction, level, marks })
  }
  if (b.limit_usd) add('cost', 'Coste (estimación del proveedor)', b.spent_usd, b.limit_usd)
  if (b.limit_minutes) add('time', 'Tiempo', b.elapsed_ms / 60000, b.limit_minutes)
  return out
}

// Minimum to add to a limit so that it leaves a balance: the last turn can
// overshoot the limit, so it is more than zero.
export function minExtensionFor(p: BudgetPause, dim: 'cost' | 'time'): number {
  const over = dim === 'cost' ? p.spent_usd - (p.limit_usd ?? 0) : p.elapsed_ms / 60000 - (p.limit_minutes ?? 0)
  return Math.max(over, 0)
}

// Same for the limit that ran out.
export function minExtension(p: BudgetPause): number {
  return minExtensionFor(p, p.dimension)
}

// Extension a person must give to resume a budget pause. The server needs a
// balance in every limit after it (limit + extra > spent), so each limit that
// is at or over its spending, and the one that paused, needs an extra. Minutes
// are checked rounded, as they are sent.
export function extensionProblems(p: BudgetPause | undefined, usd: number, minutes: number): string[] {
  if (!p) return []
  const out: string[] = []
  const dims: { dim: 'cost' | 'time'; limit: number | undefined; v: number; unit: string; digits: number }[] = [
    { dim: 'cost', limit: p.limit_usd, v: usd > 0 ? usd : 0, unit: 'USD', digits: 2 },
    { dim: 'time', limit: p.limit_minutes, v: minutes > 0 ? Math.round(minutes) : 0, unit: 'min', digits: 1 },
  ]
  for (const d of dims) {
    const need = minExtensionFor(p, d.dim)
    const exhausted = d.dim === p.dimension || (!!d.limit && spentOf(p, d.dim) >= d.limit)
    if (!exhausted) continue
    if (!(d.v > 0)) out.push(`indica cuántos ${d.unit} se añaden${d.dim === p.dimension ? '' : ' (el límite también está agotado)'}`)
    else if (d.v - need <= 1e-9) out.push(`la ampliación de ${d.unit} debe superar ${need.toFixed(d.digits)} ${d.unit}, lo gastado por encima del límite`)
  }
  return out
}

function spentOf(p: BudgetPause, dim: 'cost' | 'time'): number {
  return dim === 'cost' ? p.spent_usd : p.elapsed_ms / 60000
}

export function extensionBody(usd: number, minutes: number): { extra_usd?: number; extra_minutes?: number } {
  const out: { extra_usd?: number; extra_minutes?: number } = {}
  if (usd > 0) out.extra_usd = usd
  if (minutes > 0) out.extra_minutes = Math.round(minutes)
  return out
}

// Response that resumes a budget pause with its extension.
export function retryResponse(usd: number, minutes: number): { decision: 'retry'; budget: { extra_usd?: number; extra_minutes?: number } } {
  return { decision: 'retry', budget: extensionBody(usd, minutes) }
}

// Violations of the selection among the budget events of a task.
export function violationEvents(events: TaskBudgetEvent[] | null | undefined): TaskBudgetEvent[] {
  return (events ?? []).filter((e) => e.kind === 'violation')
}

// A unit runs outside the policy: one of a task that predates it or run as planned.
export function isLegacyTask(u: { legacy?: boolean; selection?: { legacy?: boolean } } | undefined): boolean {
  return !!(u?.legacy || u?.selection?.legacy)
}

// Line of the pinned selection of a unit; empty for legacy units and units without one.
export function snapshotSummary(u: Pick<ExecutionTask, 'selection' | 'legacy'> | undefined): string {
  const s = u?.selection
  if (!u || !s || isLegacyTask(u)) return ''
  const parts = [`Selección fijada · política v${s.policy_version}`, `total ${s.total}`, `${s.model ?? ''} · ${s.effort ?? ''}`]
  if (s.risk?.level) parts.push(`riesgo ${s.risk.level}`)
  if (s.exception?.decision?.approved) parts.push(`excepción aprobada por ${s.exception.decision.approver}`)
  return parts.join(' · ')
}

// A row of the table of the plan: a task or one of its subtasks, numbered
// "2" and "2.1". The leaves are the rows that run and carry a selection; a
// task with subtasks is only the heading of its subtasks.
export interface PlanRow {
  task: PlanTask
  number: string
  depth: 0 | 1
  leaf: boolean
}

export function planRows(tasks: PlanTask[] | null | undefined): PlanRow[] {
  const out: PlanRow[] = []
  ;(tasks ?? []).forEach((t, i) => {
    const subtasks = t.subtasks ?? []
    out.push({ task: t, number: String(i + 1), depth: 0, leaf: subtasks.length === 0 })
    subtasks.forEach((s, j) => out.push({ task: s, number: `${i + 1}.${j + 1}`, depth: 1, leaf: true }))
  })
  return out
}

// Tasks to show with the first `limit` rows: a task is never cut from its subtasks.
export function foldRows(rows: PlanRow[], limit: number): PlanRow[] {
  if (rows.length <= limit) return rows
  let end = limit
  while (end < rows.length && rows[end].depth === 1) end++
  return rows.slice(0, end)
}
