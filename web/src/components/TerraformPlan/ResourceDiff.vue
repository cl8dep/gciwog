<script setup lang="ts">
import { computed, ref } from 'vue'
import type { ResourceChange } from './types'

const props = defineProps<{ change: ResourceChange }>()

const showUnchanged = ref(false)

function fmt(v: unknown): string {
  const s = JSON.stringify(v) ?? 'null'
  return s.length > 80 ? s.slice(0, 79) + '…' : s
}

type RowKind = 'added' | 'deleted' | 'changed' | 'unchanged'
interface Row { key: string; kind: RowKind; before?: string; after?: string; value?: string }

const rows = computed<Row[]>(() => {
  const { action, before, after } = props.change
  const result: Row[] = []

  if (action === 'create') {
    for (const [k, v] of Object.entries(after ?? {})) {
      result.push({ key: k, kind: 'added', value: fmt(v) })
    }
    return result
  }
  if (action === 'delete') {
    for (const [k, v] of Object.entries(before ?? {})) {
      result.push({ key: k, kind: 'deleted', value: fmt(v) })
    }
    return result
  }

  // update or replace: compare keys
  const allKeys = new Set([...Object.keys(before ?? {}), ...Object.keys(after ?? {})])
  for (const k of allKeys) {
    const bv = before?.[k]
    const av = after?.[k]
    if (!(k in (before ?? {}))) {
      result.push({ key: k, kind: 'added', value: fmt(av) })
    } else if (!(k in (after ?? {}))) {
      result.push({ key: k, kind: 'deleted', value: fmt(bv) })
    } else if (JSON.stringify(bv) !== JSON.stringify(av)) {
      result.push({ key: k, kind: 'changed', before: fmt(bv), after: fmt(av) })
    } else {
      result.push({ key: k, kind: 'unchanged', value: fmt(bv) })
    }
  }
  return result
})

const visibleRows = computed(() =>
  showUnchanged.value ? rows.value : rows.value.filter((r) => r.kind !== 'unchanged')
)
const unchangedCount = computed(() => rows.value.filter((r) => r.kind === 'unchanged').length)
</script>

<template>
  <div class="diff-table-wrap">
    <table class="diff-table">
      <thead>
        <tr>
          <th class="col-key">Attribute</th>
          <th>Value</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="row in visibleRows" :key="row.key" :class="row.kind">
          <td class="col-key">{{ row.key }}</td>
          <td v-if="row.kind === 'changed'" class="col-val">
            <span class="val-before">{{ row.before }}</span>
            <span class="arrow"> → </span>
            <span class="val-after">{{ row.after }}</span>
          </td>
          <td v-else class="col-val">{{ row.value }}</td>
        </tr>
      </tbody>
    </table>
    <button v-if="unchangedCount" class="toggle-unchanged" @click="showUnchanged = !showUnchanged">
      {{ showUnchanged ? 'Hide' : 'Show' }} {{ unchangedCount }} unchanged attribute{{ unchangedCount !== 1 ? 's' : '' }}
    </button>
  </div>
</template>

<style scoped>
.diff-table-wrap { overflow-x: auto; }
.diff-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 0.8125rem;
  font-family: ui-monospace, 'SFMono-Regular', Menlo, monospace;
}
.diff-table th, .diff-table td {
  text-align: left;
  padding: 3px 8px;
  border-bottom: 1px solid #d0d7de;
}
.diff-table th { font-weight: 600; background: #f6f8fa; }
.col-key { width: 30%; white-space: nowrap; color: #57606a; }
.col-val { word-break: break-all; }
tr.added   { background: #e6ffec; }
tr.deleted { background: #ffebe9; }
tr.changed { background: #fff8c5; }
tr.unchanged { background: #f6f8fa; color: #57606a; }
.val-before { color: #cf222e; }
.val-after  { color: #2da44e; }
.arrow      { color: #57606a; }
.toggle-unchanged {
  margin-top: 6px;
  font-size: 0.75rem;
  color: #57606a;
  background: none;
  border: none;
  cursor: pointer;
  text-decoration: underline;
  padding: 0;
}
</style>
