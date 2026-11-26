import type { IntegrateOutput } from './types'

export function money(usd?: number | null): string {
  if (usd == null) return '—'
  return usd < 0.01 && usd > 0 ? '<$0.01' : `$${usd.toFixed(2)}`
}

export function duration(ms?: number | null): string {
  if (ms == null) return '—'
  const s = Math.round(ms / 1000)
  if (s < 60) return `${s}s`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m}m ${s % 60}s`
  return `${Math.floor(m / 60)}h ${m % 60}m`
}

export function since(iso?: string): string {
  if (!iso) return '—'
  const diff = (Date.now() - new Date(iso).getTime()) / 1000
  if (diff < 60) return 'hace un momento'
  if (diff < 3600) return `hace ${Math.floor(diff / 60)} min`
  if (diff < 86400) return `hace ${Math.floor(diff / 3600)} h`
  return new Date(iso).toLocaleString()
}

export function dateTime(iso?: string): string {
  return iso ? new Date(iso).toLocaleString() : '—'
}

export function shortSha(sha?: string): string {
  return sha ? sha.slice(0, 10) : '—'
}

// integrationText tells how a delivery was integrated: its commit on the local
// base branch, or the branch left with its commits and the reason.
export function integrationText(i: IntegrateOutput | undefined, base?: string): string {
  if (!i) return '—'
  if (i.mode === 'commit') return `commit en ${base || 'la rama base'} (local) · ${shortSha(i.commit)}`
  const text = `rama ${i.branch} con ${i.commits} commits (local) · ${shortSha(i.commit)}`
  return i.reason ? `${text} — ${i.reason}` : text
}

export const storyStatusLabel: Record<string, string> = {
  DRAFT: 'Borrador',
  PLANNING: 'Planificando',
  AWAITING_ANSWERS: 'Esperando respuestas',
  PLAN_READY: 'Plan listo',
  ROUND_LIMIT: 'Límite de rondas',
  FAILED: 'Fallo técnico',
  APPROVED: 'Aprobado',
  CANCELLED: 'Cancelada',
  IMPLEMENTING: 'Implementando',
  PAUSED: 'En pausa',
  WAITING_HUMAN: 'Esperando a una persona',
  BLOCKED_HUMAN_STEP: 'Detenida por una persona',
  AWAITING_PLAN: 'Esperando el nuevo plan',
  SUPERSEDED: 'Sustituida',
  TESTING: 'Probando',
  CORRECTING: 'Corrigiendo',
  INTEGRATING: 'Integrando',
  PUBLISHING: 'Publicando la task',
  TESTS_GREEN: 'Tests en verde',
  DELIVERED: 'Entregado',
  READY_TO_INTEGRATE: 'Lista para integrar',
  INTEGRATED: 'Integrada',
  BLOCKED_CORRECTION_LIMIT: 'Bloqueada: límite de correcciones',
  BLOCKED_EXECUTION_ERROR: 'Bloqueada: error de ejecución',
  BLOCKED_FAILURE: 'Bloqueada: fallo',
  IMPLEMENTATION_FAILED: 'Fallido',
}

// Statuses offered in the status filter of the story list.
export const storyStatusFilter = [
  'DRAFT', 'PLANNING', 'AWAITING_ANSWERS', 'PLAN_READY', 'ROUND_LIMIT', 'FAILED', 'APPROVED',
  'IMPLEMENTING', 'PAUSED', 'DELIVERED', 'READY_TO_INTEGRATE', 'IMPLEMENTATION_FAILED', 'CANCELLED',
]

export const runKindLabel: Record<string, string> = {
  plan: 'Planificación',
  review: 'Revisión',
  implementation: 'Implementación',
  elaborate: 'Elaboración',
}

// runTitle names a run in lists and headings.
export function runTitle(r: { kind: string; round: number; plan_version?: number }): string {
  if (r.kind === 'plan') return `Ronda ${r.round}`
  if (r.kind === 'review') return `Revisión v${r.plan_version}`
  if (r.kind === 'elaborate') return `Elaboración #${r.round}`
  return `Implementación #${r.round}`
}

export const runStatusLabel: Record<string, string> = {
  queued: 'en cola',
  running: 'ejecutando',
  succeeded: 'terminada',
  failed: 'fallida',
  cancelled: 'cancelada',
}

export const triageLabel: Record<string, string> = {
  pending: 'Pendiente',
  accepted: 'Aceptado',
  rejected: 'Rechazado',
  sent_to_planner: 'Enviado al planificador',
}

export function modelLabel(model?: string): string {
  return model ? model : 'predeterminado del CLI'
}

// Delivery profiles of a flow (internal/workflowdef/policy.go).
export const policyLabel: Record<string, string> = {
  development: 'desarrollo (pruebas + revisión)',
  development_system: 'desarrollo + sistema',
  untested: 'entrega sin pruebas',
  legacy: 'heredado (v2)',
}

export const checkStatusLabel: Record<string, string> = {
  pending: 'pendiente',
  running: 'en curso',
  passed: 'superada',
  failed: 'fallida',
  stale: 'obsoleta',
  not_required: 'no exigida',
  skipped: 'omitida por urgencia',
}

export const eventKindLabel: Record<string, string> = {
  transition: 'transición',
  invalidation: 'invalidación',
  result_rejected: 'resultado rechazado',
  integration: 'integración',
  gate: 'punto de control',
  correction: 'corrección',
  publication: 'publicación',
  finalization: 'cierre de la historia',
}

export const integrationPhaseLabel: Record<string, string> = {
  preparing: 'preparando el candidato',
  checking: 'comprobando el candidato',
  advancing: 'avanzando la base',
  done: 'integrada',
}

export const integrationStatusLabel: Record<string, string> = {
  preparing: 'preparando el candidato',
  resolving: 'resolviendo conflictos',
  ready: 'candidato comprobado',
  publishing: 'publicando en el destino',
  integrated: 'integrada',
  no_changes: 'sin cambios que integrar',
  stale: 'obsoleta: regenera el candidato',
  cancelled: 'cancelada',
  failed: 'fallida',
}

export const mergeOperationLabel: Record<string, string> = {
  publish_unit: 'Publicación de task',
  repair: 'Reparación',
  integration: 'Integración',
  cleanup: 'Limpieza',
  sync_target: 'Sincronización con el destino',
}

export const mergeOutcomeLabel: Record<string, string> = {
  in_progress: 'en curso',
  paused: 'en pausa',
  published: 'publicada',
  integrated: 'integrada',
  no_changes: 'sin cambios',
  cancelled: 'cancelada',
  superseded: 'sustituida',
  synced: 'sincronizada',
  conflicts: 'con conflictos',
  stale: 'obsoleta',
  failed: 'fallida',
  cleaned: 'limpia',
}

// How a check of a gate was settled; only executed and reused can be green.
export const checkModeLabel: Record<string, string> = {
  executed: 'ejecutada',
  reused: 'reutilizada (árbol idéntico)',
  skipped_urgent: 'omitida por urgencia',
  pending: 'pendiente',
}

export const cleanupLabel: Record<string, string> = {
  pending: 'pendiente',
  done: 'hecha',
  failed: 'fallida',
}

export const lifecycleLabel: Record<string, string> = {
  legacy_integrate: 'Integración heredada',
  story_branch_v1: 'Rama por historia',
}

export const gateLabel: Record<string, string> = {
  publish_unit: 'Al publicar una task',
  finalize_idea: 'Al finalizar la historia',
  integration: 'Al integrar en el destino',
}

export const checkTypeLabel: Record<string, string> = {
  unit: 'unitarias',
  system: 'sistema',
  mutation: 'mutación',
  review: 'revisión adversaria',
  architecture: 'arquitectura',
}
