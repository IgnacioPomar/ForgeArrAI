// Tabs of the story detail and the one shown by default for each phase.
import type { IdeaStatus } from './types'

export type StoryTab = 'idea' | 'elaboration' | 'plan' | 'questions' | 'reviews' | 'tasks' | 'impl_report' | 'integration_report' | 'runs'

export interface PhaseInput {
  status: IdeaStatus
  // Plan versions (rounds) the story has.
  plans: number
  // The story has an integration operation (also a failed one).
  hasIntegration: boolean
  // The story has an elaboration conversation.
  hasChat?: boolean
}

export function defaultTab(p: PhaseInput): StoryTab {
  switch (p.status) {
    case 'DRAFT':
      if (p.plans > 0) return 'plan'
      return p.hasChat ? 'elaboration' : 'idea'
    case 'CANCELLED':
      return p.plans === 0 ? 'idea' : 'plan'
    case 'APPROVED':
    case 'IMPLEMENTING':
    case 'PAUSED':
    case 'IMPLEMENTATION_FAILED':
      return 'tasks'
    case 'READY_TO_INTEGRATE':
      return p.hasIntegration ? 'integration_report' : 'impl_report'
    case 'DELIVERED':
      return 'impl_report'
    case 'INTEGRATING':
    case 'INTEGRATED':
      return 'integration_report'
    default:
      return 'plan'
  }
}

// Identifies the phase of a story: a manual tab choice lives as long as it.
export function phaseKey(p: PhaseInput): string {
  if (p.status === 'DRAFT' || p.status === 'CANCELLED') return `${p.status}:${p.plans === 0 ? (p.hasChat ? 'chat' : 'empty') : 'plans'}`
  if (p.status === 'READY_TO_INTEGRATE') return `${p.status}:${p.hasIntegration ? 'op' : 'noop'}`
  return p.status
}

// A manual choice is remembered together with the phase key it was made in; it
// is dropped when the phase changes, not when the data is polled.
export interface TabChoice {
  key: string
  tab: StoryTab
}

export function effectiveTab(key: string, def: StoryTab, choice: TabChoice | null): StoryTab {
  return choice && choice.key === key ? choice.tab : def
}
