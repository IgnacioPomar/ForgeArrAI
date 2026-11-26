// Requests of the per-unit selection API, apart from the transport so they
// can be tested without it.
import type { DecideTaskExceptionRequest, EditTaskScoresRequest } from './types'

export interface Route {
  method: 'GET' | 'PATCH' | 'POST'
  path: string
  body?: unknown
}

const taskPath = (storyId: string, version: number, unit: string) =>
  `/api/v1/stories/${storyId}/plans/${version}/units/${unit}`

export const selectionRoutes = {
  units: (storyId: string, version: number): Route => ({ method: 'GET', path: `/api/v1/stories/${storyId}/units/selection?version=${version}` }),
  editScores: (storyId: string, version: number, unit: string, body: EditTaskScoresRequest): Route => ({
    method: 'PATCH', path: `${taskPath(storyId, version, unit)}/scores`, body,
  }),
  decideException: (storyId: string, version: number, unit: string, body: DecideTaskExceptionRequest): Route => ({
    method: 'POST', path: `${taskPath(storyId, version, unit)}/exception`, body,
  }),
}
