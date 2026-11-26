import type { ImplementationReport } from './types'

// The implementation report section shows the reports of the runs, one per
// run. The list of the story also holds the reports of its Tasks with
// Subtasks (task_id): they are only shown when ?report= asks for one.

type Report = Pick<ImplementationReport, 'id' | 'task_id'>

// The report to show: the one asked for, else the one already shown, else
// the latest of a run ('' if there is none). reports comes newest first.
export function selectReport(reports: Report[], wanted: string, current: string): string {
  const known = (id: string) => reports.some((r) => r.id === id)
  if (wanted && known(wanted)) return wanted
  if (current && known(current)) return current
  return reports.find((r) => !r.task_id)?.id ?? ''
}

// The reports to choose from: those of the runs, plus the one of a Task
// while it is the one shown.
export function listedReports<T extends Report>(reports: T[], selected: string): T[] {
  return reports.filter((r) => !r.task_id || r.id === selected)
}
