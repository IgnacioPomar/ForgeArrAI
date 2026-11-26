// The actions of the new-story screen. «draft» only saves the story (the
// primary action); «elaborate» also opens its AI conversation without a round;
// «plan» also starts round 1.
export type CreateAction = 'draft' | 'elaborate' | 'plan'

export interface NewStoryDeps<Input> {
  createStory(input: Input): Promise<{ id: string }>
  startChat(id: string): Promise<unknown>
  startRound(id: string): Promise<unknown>
}

// The story created by this form, kept across attempts: a failed follow-up
// call (chat or round) must retry on the same story, not create a second one.
// `action` is the action that created it; its follow-up call is the only one
// that can still run.
export interface NewStoryState {
  storyId?: string
  action?: CreateAction
}

// Once the story exists its content is fixed and the form is read-only.
export function isLocked(state: NewStoryState): boolean {
  return !!state.storyId
}

// Runs the action and returns the id of the story to open. The first call
// creates the story and remembers `action`. Later calls, whatever action they
// name, only repeat that original follow-up, so a pending chat or round is
// never dropped by a click on another button.
export async function runNewStory<Input>(
  state: NewStoryState,
  deps: NewStoryDeps<Input>,
  input: Input,
  action: CreateAction,
): Promise<string> {
  if (!state.storyId) {
    state.storyId = (await deps.createStory(input)).id
    state.action = action
  }
  const id = state.storyId
  if (state.action === 'elaborate') await deps.startChat(id)
  if (state.action === 'plan') await deps.startRound(id)
  return id
}
