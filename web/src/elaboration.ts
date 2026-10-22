// Pure logic of the elaboration tab: what can be sent, with which tool and
// model, and how a turn and its checks are shown.
import type { ChatMessageView, StoryChatView, PlanningConfig, VerificationStatus } from './types'

export const toolLabel: Record<string, string> = { claude: 'Claude', codex: 'Codex' }

export const verificationLabel: Record<VerificationStatus, string> = {
  verified: 'Contrastado con el código',
  partial: 'Contrastado en parte',
  not_possible: 'No se pudo contrastar',
}

export const messageStatusLabel: Record<string, string> = {
  pending: 'En cola',
  running: 'Trabajando',
  done: 'Hecho',
  failed: 'Fallido',
  cancelled: 'Cancelado',
}

export const skillSourceLabel: Record<string, string> = {
  override: 'sustituto de esta historia',
  pinned: 'versión fijada por la conversación',
  space: 'el cuaderno',
  global: 'el prompt global',
}

// From this many messages the whole history travels in every stateless turn.
export const longHistoryMessages = 40

export type ElaborationConfig = Pick<PlanningConfig, 'elaborate_models' | 'elaborate_models_available' | 'default_elaborate_models'>

export interface ModelOption {
  model: string
  label: string
  available: boolean
}

export const modelOptions = (cfg: ElaborationConfig, tool: string): ModelOption[] =>
  (cfg.elaborate_models?.[tool] ?? []).map((m) => {
    const available = (cfg.elaborate_models_available?.[tool] ?? []).includes(m)
    return { model: m, label: `${m || 'predeterminado del CLI'}${available ? '' : ' (sin runner)'}`, available }
  })

export const toolAvailable = (cfg: ElaborationConfig, tool: string): boolean => modelOptions(cfg, tool).some((o) => o.available)

// The model to select when the tool changes: the configured default if some
// runner can run it, else the first one that can.
export function defaultModel(cfg: ElaborationConfig, tool: string): string {
  const opts = modelOptions(cfg, tool)
  const wanted = cfg.default_elaborate_models?.[tool]
  const pick = opts.find((o) => o.model === wanted && o.available) ?? opts.find((o) => o.available)
  return pick ? pick.model : (wanted ?? '')
}

export const canRunWith = (cfg: ElaborationConfig, tool: string, model: string): boolean =>
  modelOptions(cfg, tool).some((o) => o.model === model && o.available)

// The assistant message of the turn in flight, if any.
export const activeTurn = (chat: StoryChatView | null | undefined): ChatMessageView | undefined =>
  chat?.messages.find((m) => m.role === 'assistant' && (m.status === 'pending' || m.status === 'running'))

// The turn that can be retried: the last assistant message, if it did not finish.
export function retryable(chat: StoryChatView): ChatMessageView | undefined {
  const last = [...chat.messages].reverse().find((m) => m.role === 'assistant')
  return last && (last.status === 'failed' || last.status === 'cancelled') ? last : undefined
}

export interface SendInput {
  chat: StoryChatView
  text: string
  runnable: boolean
  // Another run of the story (plan, review) is active.
  otherRunActive: boolean
}

// Why the message cannot be sent now; '' when it can.
export function sendBlock(i: SendInput): string {
  if (i.chat.read_only) return 'La historia está cerrada: la conversación es de solo lectura.'
  if (i.chat.busy) return 'Hay un turno en curso.'
  if (i.otherRunActive) return 'Hay una ejecución de la historia en curso: comparte el checkout.'
  if (!i.runnable) return 'Ningún runner en línea puede ejecutar ese modelo.'
  if (!i.text.trim()) return 'Escribe un mensaje.'
  return ''
}

// Milliseconds until the conversation is read again.
export const pollInterval = (chat: StoryChatView | null | undefined, runActive: boolean): number => (chat?.busy || runActive ? 2000 : 10000)

export const isLongHistory = (chat: StoryChatView): boolean => chat.messages.length >= longHistoryMessages

// «path:lines» as shown in a reference.
export const referenceText = (r: { path: string; lines: string }): string => (r.lines ? `${r.path}:${r.lines}` : r.path)

// Whether the prompt can be moved to a newer published version.
export const canUpdateSkill = (chat: StoryChatView): boolean => !chat.read_only && chat.prompt.latest_version > chat.prompt.version

// Runs a read of the conversation: a 404 (the story has none) is null.
export async function chatOrNull<T>(read: () => Promise<T>): Promise<T | null> {
  try {
    return await read()
  } catch (e) {
    if ((e as { status?: number }).status === 404) return null
    throw e
  }
}

// A read that started before an action replaced the conversation is older than
// what the action returned: it must not overwrite it.
export const chatAfterRead = <T>(current: T, loaded: T, genAtStart: number, genNow: number): T => (genAtStart === genNow ? loaded : current)

export interface DraftState {
  // The text of the story as it stands now.
  story: string
  // The edited text differs from the story: applying would add a version.
  changesStory: boolean
  // The edited text differs from the latest stored draft: it must be saved first.
  unsaved: boolean
}

// Compares the text in the editor with the current story and the latest draft.
// Line endings and surrounding blanks do not count, as on the server.
export function draftState(story: string, latest: string | undefined, edited: string): DraftState {
  const norm = (t: string) => t.replace(/\r\n/g, '\n').trim()
  return { story, changesStory: norm(edited) !== norm(story), unsaved: latest === undefined || norm(edited) !== norm(latest) }
}

// Why the draft cannot be applied or saved now; '' when it can.
export function draftBlock(chat: StoryChatView, edited: string, state: DraftState): string {
  if (chat.read_only) return 'La historia está cerrada: no se puede cambiar.'
  if (chat.busy) return 'Hay un turno en curso: espera a que termine.'
  if (!edited.trim()) return 'La redacción está vacía.'
  if (!state.changesStory) return 'La redacción es igual a la versión actual de la historia.'
  return ''
}

// The message that asks the assistant to adjust the draft.
export const adjustPrefix = 'Ajusta la redacción: '

// What to do when a new draft arrives: load it into the editor, or ask when
// the editor holds edits that the draft it was loaded from does not have.
export function incomingDraftAction(loaded: string | undefined, edited: string, next: string): 'load' | 'ask' {
  const norm = (t: string) => t.replace(/\r\n/g, '\n').trim()
  return norm(edited) === norm(loaded ?? '') || norm(edited) === norm(next) ? 'load' : 'ask'
}

// Keep the requested action in the conversation for retries and model changes.
export function elaborationMessage(text: string, mode: 'reply' | 'improve'): string {
  const instruction = mode === 'improve'
    ? 'Desarrolla o mejora el borrador actual de la historia siguiendo estas indicaciones. Devuelve el cuerpo completo actualizado en draft_md y explica los cambios en reply_md.'
    : 'Responde sobre el borrador actual de la historia sin modificarlo. Devuelve la respuesta en reply_md y draft_md como null.'
  return instruction + '\n\n' + text.trim()
}
