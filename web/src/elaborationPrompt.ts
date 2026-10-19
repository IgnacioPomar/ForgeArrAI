// Pure logic of the elaboration prompt of a notebook: what the select offers
// and shows, and where the effective prompt comes from.
import type { PromptTemplateView, SpaceElaborationPromptView } from './types'

export const sourceLabel: Record<string, string> = { space: 'un cuaderno', global: 'el global por defecto' }

export interface PromptOption {
  key: string
  label: string
  disabled: boolean
}

// The value the select shows: the notebook's own choice, '' when it inherits.
export const ownChoice = (view: SpaceElaborationPromptView): string => view.key ?? ''

// Elaborator templates with a published version. The notebook's own key stays
// in the list even when it is no longer offered (disabled), so the select
// never shows «Heredar» while the notebook still keeps that choice.
export function promptOptions(templates: PromptTemplateView[], own: string): PromptOption[] {
  const out: PromptOption[] = templates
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
export interface PromptState {
  id: string
  view: SpaceElaborationPromptView | null
  choice: string
  options: PromptOption[]
  error: string
}

export const emptyPromptState = (id: string): PromptState => ({ id, view: null, choice: '', options: [], error: '' })

// The state after both reads of a notebook succeeded.
export function loadedState(id: string, view: SpaceElaborationPromptView, templates: PromptTemplateView[]): PromptState {
  const choice = ownChoice(view)
  return { id, view, choice, options: promptOptions(templates, choice), error: '' }
}

// The state after a failed read. A failed reload keeps what the server last
// confirmed for the same notebook, not the choice the user had just made
// (that one was never saved); another notebook's state is never kept.
export const failedState = (id: string, error: string, prev?: PromptState): PromptState =>
  prev && prev.id === id && prev.view
    ? { ...prev, choice: ownChoice(prev.view), error }
    : { ...emptyPromptState(id), error }

// The state to show for the notebook `id`: a state loaded for another notebook
// is never shown.
export const visibleState = (state: PromptState, id: string): PromptState =>
  state.id === id ? state : emptyPromptState(id)

// The state with an error message kept on top of what the server now holds.
export const withError = (state: PromptState, error: string): PromptState => ({ ...state, error })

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
export const errorFor = (state: PromptState, id: string, error: string): PromptState =>
  error && state.id === id ? { ...state, error } : state
