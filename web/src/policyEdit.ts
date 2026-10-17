// Pure helpers of the selection policy editor. The server validates on
// publication; these checks only give early feedback while editing.
import type { PolicyBand, SelectionPolicy, UnitAssessment } from './types'

export const MAX_TOTAL = 8
// Efforts a band may use; xhigh and max exist only as approved exceptions.
export const BAND_EFFORTS = ['low', 'medium', 'high']
export const EXCEPTION_EFFORTS = ['high', 'xhigh', 'max']
export const RISK_LEVELS = ['R2', 'R3']
export const CHECK_IDS = ['independent_review', 'negative_tests', 'failure_recovery']
export const FABLE = 'claude-fable-5-1'

export function clonePolicy(p: SelectionPolicy): SelectionPolicy {
  return JSON.parse(JSON.stringify(p))
}

// Problems of the bands: they must cover 0..MAX_TOTAL without gaps or overlaps.
export function bandProblems(bands: PolicyBand[], models: string[]): string[] {
  const out: string[] = []
  const sorted = [...bands].sort((a, b) => a.min - b.min)
  let next = 0
  for (const b of sorted) {
    if (b.min > b.max) out.push(`banda ${b.min}–${b.max}: el mínimo supera el máximo`)
    if (b.min > next) out.push(`hueco: ${next}${b.min - 1 > next ? '–' + (b.min - 1) : ''} sin banda`)
    else if (b.min < next) out.push(`solape en ${b.min}${next - 1 > b.min ? '–' + (next - 1) : ''}`)
    next = Math.max(next, b.max + 1)
    const tag = `banda ${b.min}–${b.max}`
    if (!b.model) out.push(`${tag}: falta el modelo`)
    else if (b.model === FABLE) out.push(`${tag}: ${FABLE} solo puede ser una excepción aprobada`)
    else if (models.length && !models.includes(b.model)) out.push(`${tag}: modelo no registrado (${b.model})`)
    if (!BAND_EFFORTS.includes(b.effort)) out.push(`${tag}: el esfuerzo debe ser low, medium o high`)
    if (!(b.budget.max_cost_usd > 0) || !(b.budget.max_minutes > 0)) out.push(`${tag}: el presupuesto debe ser positivo`)
  }
  if (next <= MAX_TOTAL) out.push(`hueco: ${next}${MAX_TOTAL > next ? '–' + MAX_TOTAL : ''} sin banda`)
  if (next > MAX_TOTAL + 1) out.push(`las bandas superan el máximo ${MAX_TOTAL}`)
  return out
}

export function newBand(bands: PolicyBand[], model: string): PolicyBand {
  const top = bands.reduce((m, b) => Math.max(m, b.max), -1)
  const min = Math.min(top + 1, MAX_TOTAL)
  return { min, max: MAX_TOTAL, model, effort: 'medium', budget: { max_cost_usd: 1, max_minutes: 30 } }
}

// Splits a comma/newline separated text into trimmed, non-empty items.
export function parseList(text: string): string[] {
  return text.split(/[\n,]/).map((s) => s.trim()).filter(Boolean)
}

export function parseThresholds(text: string): number[] {
  return parseList(text).map(Number).filter((n) => Number.isFinite(n) && n > 0)
}

// Assessment for the simulator: only scores, risk and, optionally, an exception.
export function simAssessment(points: Array<number | null>, risk: string): UnitAssessment {
  const f = (i: number) => ({ points: points[i], reason: 'simulación' })
  return {
    outcome: 'simulación',
    acceptance_criteria: [],
    in_scope: [],
    out_of_scope: [],
    entry_points: [],
    fixed_decisions: [],
    open_questions: [],
    scores: { uncertainty: f(0), coupling: f(1), coordination: f(2), verification: f(3) },
    risk: { level: risk, reason: 'simulación' },
    exception_request: null,
  }
}

// What the platform really enforces and what it only detects or informs.
export const CONTROLS: Array<{ control: string; mechanism: string; effective: string }> = [
  { control: 'Modelo del agente principal', mechanism: 'El runner pasa --model desde la instantánea', effective: 'Sí (runner)' },
  { control: 'Esfuerzo', mechanism: '--effort o ajuste effortLevel de la CLI', effective: 'Sí (runner, vía la CLI)' },
  { control: 'Tiempo máximo', mechanism: 'Timeout en el runner; el proceso se mata', effective: 'Sí (runner)' },
  { control: 'Coste por invocación', mechanism: '--max-budget-usd con el saldo de la unidad', effective: 'Sí, lo hace cumplir la CLI. Es una estimación del cliente, no el cargo facturado; puede excederse en el último turno' },
  { control: 'Coste agregado por unidad', mechanism: 'El circuito acumula el coste y pausa al 100 % con commit WIP', effective: 'Sí, entre invocaciones' },
  { control: 'Prohibir subagentes', mechanism: '--disallowedTools con las herramientas de delegación', effective: 'Sí (la CLI); si el runner no puede, no se le asigna la unidad' },
  { control: 'Modelos de los subagentes', mechanism: 'Se comprueba después con ModelUsage', effective: 'No preventivo: se registra una violación y un hallazgo' },
  { control: 'Presupuesto de cada subagente', mechanism: 'Su coste va en el del padre', effective: 'Solo como presupuesto compartido' },
  { control: 'Turnos', mechanism: 'Señal registrada en las métricas', effective: 'No es un límite' },
  { control: 'Runner Codex', mechanism: 'Sin límite de coste ni de herramientas', effective: 'Si la política lo exige, la unidad no se le asigna' },
]
