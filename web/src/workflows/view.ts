import type { WorkflowStep, Stage, StepKind, ToolDef } from './graph'

export { canGiveFeedback } from './graph'

// StepNodeView is what a step node draws: the step plus what the editor
// knows about it (its tool, the server's issues, whether it can be edited).
export interface StepNodeView {
  stage: Stage
  step: WorkflowStep
  tool?: ToolDef
  issues: string[]
  readonly: boolean
}

export const KIND_ICONS: Record<StepKind, string> = {
  agent: '🤖',
  tool: '🔧',
  human: '🙋',
  integrate: '🔀',
  publish_unit: '📦',
  finalize_idea: '🏁',
}
export const KIND_LABELS: Record<StepKind, string> = {
  agent: 'agente',
  tool: 'herramienta',
  human: 'humano',
  integrate: 'integrar',
  publish_unit: 'publicar task',
  finalize_idea: 'finalizar historia',
}
