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

export const ideaStatusLabel: Record<string, string> = {
  DRAFT: 'Borrador',
  PLANNING: 'Planificando',
  AWAITING_ANSWERS: 'Esperando respuestas',
  PLAN_READY: 'Plan listo',
  ROUND_LIMIT: 'Límite de rondas',
  FAILED: 'Fallo técnico',
  APPROVED: 'Aprobado',
  CANCELLED: 'Cancelada',
  IMPLEMENTING: 'Implementando',
  TESTING: 'Probando',
  CORRECTING: 'Corrigiendo',
  TESTS_GREEN: 'Tests en verde',
  DELIVERED: 'Entregado',
  BLOCKED_CORRECTION_LIMIT: 'Bloqueada: límite de correcciones',
  BLOCKED_EXECUTION_ERROR: 'Bloqueada: error de ejecución',
  BLOCKED_FAILURE: 'Bloqueada: fallo',
  IMPLEMENTATION_FAILED: 'Fallido',
}

// Statuses offered in the status filter of the idea list.
export const ideaStatusFilter = [
  'DRAFT', 'PLANNING', 'AWAITING_ANSWERS', 'PLAN_READY', 'ROUND_LIMIT', 'FAILED', 'APPROVED',
  'IMPLEMENTING', 'DELIVERED', 'IMPLEMENTATION_FAILED', 'CANCELLED',
]

export const runKindLabel: Record<string, string> = {
  plan: 'Planificación',
  review: 'Revisión',
  implementation: 'Implementación',
}

// runTitle names a run in lists and headings.
export function runTitle(r: { kind: string; round: number; plan_version?: number }): string {
  if (r.kind === 'plan') return `Ronda ${r.round}`
  if (r.kind === 'review') return `Revisión v${r.plan_version}`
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
