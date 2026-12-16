// Saving from the writing screen. Creates the story the first time and, after
// that, only sends what changed: a new title (never an empty one) and, when
// the text changed, a new version. The state outlives a failed attempt, so a
// retry continues on the same story and repeats only the step that failed.
export interface StoryWriteState {
  storyId?: string
  // What the server already has.
  title?: string
  body?: string
}

export interface StoryWriteDeps {
  createStory(input: { title: string; body_md: string; space_id?: string }): Promise<{ id: string }>
  updateStory(id: string, req: { title: string }): Promise<unknown>
  addVersion(id: string, body: string): Promise<unknown>
}

export interface StoryWriteInput {
  title: string
  body: string
  spaceId?: string
}

// State for an existing story, as loaded.
export const stateOf = (story: { id: string; title: string; body: string }): StoryWriteState => ({ storyId: story.id, title: story.title, body: story.body })

// Statuses in which the story text can no longer change.
const closedStatuses = ['CANCELLED', 'APPROVED', 'IMPLEMENTING', 'PAUSED', 'DELIVERED', 'READY_TO_INTEGRATE', 'INTEGRATING', 'INTEGRATED', 'IMPLEMENTATION_FAILED']
export const isClosed = (status: string): boolean => closedStatuses.includes(status)

// Why the text cannot be saved now, or '' when it can.
export function blockedReason(i: { status: string; readOnly?: boolean; busy?: boolean; activeElaboration?: boolean }): string {
  if (i.readOnly || isClosed(i.status)) return 'La historia está cerrada: no se puede cambiar.'
  if (i.busy || i.activeElaboration) return 'Hay un turno de elaboración en curso: espera a que termine.'
  return ''
}

// Saves and returns the id of the story.
export async function saveStory(state: StoryWriteState, deps: StoryWriteDeps, input: StoryWriteInput): Promise<string> {
  const title = input.title.trim()
  const body = input.body.trim()
  if (!state.storyId) {
    const created = await deps.createStory({ title: input.title, body_md: input.body, space_id: input.spaceId || undefined })
    state.storyId = created.id
    state.title = title
    state.body = body
    return created.id
  }
  const id = state.storyId
  if (title && title !== (state.title ?? '').trim()) {
    await deps.updateStory(id, { title })
    state.title = title
  }
  if (body !== (state.body ?? '').trim()) {
    await deps.addVersion(id, input.body)
    state.body = body
  }
  return id
}

// Versions that came from an AI proposal: those that a draft with source 'ai'
// reports as its applied version.
export function proposedVersions(chat: { drafts?: { source: string; applied_version?: number }[] } | null | undefined): Set<number> {
  const out = new Set<number>()
  for (const d of chat?.drafts ?? []) if (d.source === 'ai' && d.applied_version) out.add(d.applied_version)
  return out
}

// Whether the Editar action of the story is available: the story is open and
// no elaboration turn is running.
export const canEditStory = (i: { status: string; readOnly?: boolean; busy?: boolean; activeElaboration?: boolean }): boolean => !blockedReason(i)

// Link of the new-story screen for a notebook.
export const newStoryLink = (spaceId?: string) => ({ path: '/stories/new', query: spaceId ? { space: spaceId } : {} })

// Whether a version can be restored: it is not the current one, the story is
// open and no elaboration turn is running. Restoring only adds a new version.
export function canRestoreVersion(i: { status: string; version: number; current: number; readOnly?: boolean; busy?: boolean; activeElaboration?: boolean }): boolean {
  return i.version !== i.current && !blockedReason(i)
}
