export type Action = 'create' | 'delete' | 'update' | 'replace' | 'no-op'

export interface ResourceChange {
  address: string
  type: string
  name: string
  action: Action
  before: Record<string, unknown> | null
  after: Record<string, unknown> | null
}

export interface PlanSummary {
  add: number
  change: number
  destroy: number
  replace: number
}
