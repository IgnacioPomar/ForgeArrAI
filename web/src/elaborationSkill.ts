// Pure logic of the elaboration prompt of a notebook: what the select offers
// and shows, and where the effective prompt comes from.
import type { SkillTemplateView, SpaceElaborationSkillView } from './types'

export const sourceLabel: Record<string, string> = { space: 'un cuaderno', global: 'el global por defecto' }

export interface SkillOption {
  key: string
  label: string
  disabled: boolean
}

// The value the select shows: the notebook's own choice, '' when it inherits.
export const ownChoice = (view: SpaceElaborationSkillView): string => view.key ?? ''

// Elaborator templates with a published version. The notebook's own key stays
// in the list even when it is no longer offered (disabled), so the select
// never shows «Heredar» while the notebook still keeps that choice.
export function skillOptions(templates: SkillTemplateView[], own: string): SkillOption[] {
  const out: SkillOption[] = templates
    .filter((t) => t.role === 'elaborator' && t.published_version > 0)
    .map((t) => ({ key: t.key, label: `${t.name} v${t.published_version}`, disabled: false }))
  if (own && !out.some((o) => o.key === own)) {
    const t = templates.find((x) => x.key === own)
    out.push({ key: own, label: `${t?.name ?? own} (no publicada)`, disabled: true })
  }
  return out
}

// What the component shows for one notebook. The state is replaced as a whole,
// so the view and the options always belong to the same load.
export interface SkillState {
  id: string
  view: SpaceElaborationSkillView | null
  choice: string
  options: SkillOption[]
  error: string
}

export const emptySkillState = (id: string): SkillState => ({ id, view: null, choice: '', options: [], error: '' })

// The state after both reads of a notebook succeeded.
export function loadedState(id: string, view: SpaceElaborationSkillView, templates: SkillTemplateView[]): SkillState {
  const choice = ownChoice(view)
  return { id, view, choice, options: skillOptions(templates, choice), error: '' }
}

// The state after a failed read. A failed reload keeps what the server last
// confirmed for the same notebook, not the choice the user had just made
// (that one was never saved); another notebook's state is never kept.
export const failedState = (id: string, error: string, prev?: SkillState): SkillState =>
  prev && prev.id === id && prev.view
    ? { ...prev, choice: ownChoice(prev.view), error }
    : { ...emptySkillState(id), error }

// The state to show for the notebook `id`: a state loaded for another notebook
// is never shown.
export const visibleState = (state: SkillState, id: string): SkillState =>
  state.id === id ? state : emptySkillState(id)

// The state with an error message kept on top of what the server now holds.
export const withError = (state: SkillState, error: string): SkillState => ({ ...state, error })

// Whether a finished load may write the state: it must be the latest request
// started and still be for the notebook on screen.
export const mayApply = (ticket: number, latest: number, id: string, shownId: string): boolean =>
  ticket === latest && id === shownId

// One save that failed: the notebook it was for and the server's message.
export interface SaveOutcome {
  id: string
  error: string
}

// Only the last save queued reloads: the earlier ones have not settled the
// notebook's final choice yet.
export const reloadsAfter = (ticket: number, last: number): boolean => ticket === last

// The error to show after the reload: the first failed save of the notebook on
// screen. Failures of other notebooks are never shown here.
export const errorToShow = (outcomes: SaveOutcome[], shownId: string): string =>
  outcomes.find((o) => o.id === shownId)?.error ?? ''

// The save error to show after a reload. It is written only when the state
// still belongs to the notebook the save was for: a reload that found no error,
// or a notebook switch during the reload, leaves the state as it is.
export const errorFor = (state: SkillState, id: string, error: string): SkillState =>
  error && state.id === id ? { ...state, error } : state

// Why the chosen skill cannot be used to elaborate; '' when it can. Only a
// published option that is not disabled may be launched.
export function skillLaunchBlock(options: SkillOption[], key: string): string {
  if (!options.some((o) => !o.disabled)) return 'No hay ninguna skill de elaboración publicada.'
  const o = options.find((x) => x.key === key)
  if (!o) return 'Elige una skill.'
  return o.disabled ? 'La skill elegida no está publicada: elige otra.' : ''
}

// The key the select starts on: the wanted one if it can be launched, else the
// first published one.
export const launchableKey = (options: SkillOption[], wanted: string): string =>
  options.find((o) => o.key === wanted && !o.disabled)?.key ?? options.find((o) => !o.disabled)?.key ?? wanted
