import { computed, type Ref } from 'vue'
import type { Action, PlanSummary, ResourceChange } from './types'

interface RawResourceChange {
  address: string
  type: string
  name: string
  change: {
    actions: string[]
    before: Record<string, unknown> | null
    after: Record<string, unknown> | null
  }
}

function mapAction(actions: string[]): Action {
  if (actions.length === 2 && actions.includes('create') && actions.includes('delete')) return 'replace'
  return (actions[0] ?? 'no-op') as Action
}

export function usePlanParser(plan: Ref<Record<string, unknown> | null | undefined>) {
  const changes = computed<ResourceChange[]>(() => {
    const raw = plan.value?.resource_changes as RawResourceChange[] | undefined
    if (!raw) return []
    return raw
      .map((r) => ({
        address: r.address,
        type: r.type,
        name: r.name,
        action: mapAction(r.change.actions),
        before: r.change.before,
        after: r.change.after,
      }))
      .filter((r) => r.action !== 'no-op')
  })

  const summary = computed<PlanSummary>(() => {
    const s = { add: 0, change: 0, destroy: 0, replace: 0 }
    for (const c of changes.value) {
      if (c.action === 'create') s.add++
      else if (c.action === 'update') s.change++
      else if (c.action === 'delete') s.destroy++
      else if (c.action === 'replace') s.replace++
    }
    return s
  })

  return { changes, summary }
}
