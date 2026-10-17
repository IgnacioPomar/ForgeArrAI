// Requests of the per-unit selection API, apart from the transport so they
// can be tested without it.
import type { DecideUnitExceptionRequest, EditUnitScoresRequest } from './types'

export interface Route {
  method: 'GET' | 'PATCH' | 'POST'
  path: string
  body?: unknown
}

const unitPath = (ideaId: string, version: number, unit: string) =>
  `/api/v1/ideas/${ideaId}/plans/${version}/units/${unit}`

export const selectionRoutes = {
  units: (ideaId: string, version: number): Route => ({ method: 'GET', path: `/api/v1/ideas/${ideaId}/units/selection?version=${version}` }),
  editScores: (ideaId: string, version: number, unit: string, body: EditUnitScoresRequest): Route => ({
    method: 'PATCH', path: `${unitPath(ideaId, version, unit)}/scores`, body,
  }),
  decideException: (ideaId: string, version: number, unit: string, body: DecideUnitExceptionRequest): Route => ({
    method: 'POST', path: `${unitPath(ideaId, version, unit)}/exception`, body,
  }),
}
