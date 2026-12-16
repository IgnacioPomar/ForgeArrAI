// Pure logic of the elaboration tab: what can be sent, with which tool and
// model, and how a turn and its checks are shown.
import type { ChatDraftView, StoryVersion, ChatMessageView, PostChatMessageRequest, SetChatSkillRequest, StartChatRequest, StoryChatView, PlanningConfig, VerificationStatus } from './types'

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

// The fixed instruction that precedes the user's text in each request.
export const improveInstruction =
  'Desarrolla o mejora el borrador actual de la historia siguiendo estas indicaciones. Devuelve el cuerpo completo actualizado en draft_md y explica los cambios en reply_md.'
export const replyInstruction = 'Responde sobre el borrador actual de la historia sin modificarlo. Devuelve la respuesta en reply_md y draft_md como null.'

// Keep the requested action in the conversation for retries and model changes.
export function elaborationMessage(text: string, mode: 'reply' | 'improve'): string {
  return (mode === 'improve' ? improveInstruction : replyInstruction) + '\n\n' + text.trim()
}

// The request as the user wrote it: without the fixed instruction.
export function requestText(content: string): string {
  for (const i of [improveInstruction, replyInstruction]) {
    if (content.startsWith(i + '\n\n')) return content.slice(i.length + 2).trim()
    if (content === i) return ''
  }
  return content === firstElaborationMessage ? '' : content
}

export interface Turn {
  request?: ChatMessageView
  reply: ChatMessageView
  draft?: ChatDraftView
  // Version the proposal was saved as, with the texts to compare.
  version?: number
  before: string
  after: string
  questions: string[]
}

// Groups the messages into turns: each assistant message with the request
// before it, its draft and the saved versions around the one it created.
export function buildTurns(chat: Pick<StoryChatView, 'messages' | 'drafts'>, versions: StoryVersion[]): Turn[] {
  const body = (n: number) => versions.find((v) => v.version === n)?.body_md ?? ''
  const turns: Turn[] = []
  let request: ChatMessageView | undefined
  for (const m of [...chat.messages].sort((x, y) => x.seq - y.seq)) {
    if (m.role === 'user') request = m
    else if (m.role === 'assistant') {
      const draft = chat.drafts.find((d) => d.message_id === m.id)
      const version = draft?.applied_version || undefined
      turns.push({
        request,
        reply: m,
        draft,
        version,
        before: version ? body(version - 1) : '',
        after: version ? body(version) : '',
        questions: m.output?.classification?.open_questions ?? [],
      })
      request = undefined
    }
  }
  return turns
}

// One select for tool and model together, e.g. «Claude · claude-sonnet-5-5».
export interface ToolModelOption {
  value: string
  tool: string
  model: string
  label: string
  available: boolean
}

const sep = '|'

export const toolModelValue = (tool: string, model: string): string => `${tool}${sep}${model}`

export function toolModelOptions(cfg: ElaborationConfig): ToolModelOption[] {
  return Object.keys(cfg.elaborate_models ?? {}).flatMap((tool) =>
    modelOptions(cfg, tool).map((o) => ({
      value: toolModelValue(tool, o.model),
      tool,
      model: o.model,
      label: `${toolLabel[tool] ?? tool} · ${o.model || 'predeterminado del CLI'}${o.available ? '' : ' (sin runner)'}`,
      available: o.available,
    })),
  )
}

// The value to select: the conversation's own tool and model if a runner can
// run them, then the default of Claude, then the first available one. '' when
// none is available.
export function defaultToolModel(cfg: ElaborationConfig, chat?: Pick<StoryChatView, 'tool' | 'model'> | null): string {
  const opts = toolModelOptions(cfg).filter((o) => o.available)
  if (chat) {
    const own = opts.find((o) => o.tool === chat.tool && o.model === chat.model)
    if (own) return own.value
  }
  const wanted = cfg.default_elaborate_models?.claude
  const claude = opts.find((o) => o.tool === 'claude' && o.model === wanted) ?? opts.find((o) => o.tool === 'claude' && wanted === undefined)
  return (claude ?? opts[0])?.value ?? ''
}

// The fixed first message of an elaboration: no text is asked of the user.
export const firstElaborationMessage =
  'Desarrolla la historia a partir de su texto actual. Devuelve el texto completo de la historia desarrollada en draft_md y explica los cambios en reply_md.'

// The skill the select starts on: the one the conversation remembers, else the
// notebook's own.
export const defaultSkillKey = (chat: Pick<StoryChatView, 'prompt'> | null | undefined, spaceKey: string): string => chat?.prompt.key || spaceKey

export interface LaunchDeps {
  startChat: (req: StartChatRequest) => Promise<StoryChatView>
  setChatSkill: (req: SetChatSkillRequest) => Promise<StoryChatView>
  postChatMessage: (key: string, req: PostChatMessageRequest) => Promise<StoryChatView>
}

export interface LaunchState {
  // The conversation, once it exists: a retry never opens another one.
  chat: StoryChatView | null
  // The skill already applied to the conversation.
  skillKey?: string
}

// Starts the first turn. Without a conversation it opens one with the skill,
// tool and model; with one it only sets the skill. A failed send can be
// repeated with the same state and key: the conversation is not opened twice.
export async function launchElaboration(
  deps: LaunchDeps,
  state: LaunchState,
  input: { skillKey: string; tool: string; model: string; idempotencyKey: string },
): Promise<StoryChatView> {
  if (!state.chat) {
    state.chat = await deps.startChat({ skill_key: input.skillKey, tool: input.tool, model: input.model })
    state.skillKey = input.skillKey
  }
  else if (state.skillKey !== input.skillKey) {
    state.chat = await deps.setChatSkill({ skill_key: input.skillKey })
    state.skillKey = input.skillKey
  }
  return deps.postChatMessage(input.idempotencyKey, { content_md: firstElaborationMessage, tool: input.tool, model: input.model })
}
