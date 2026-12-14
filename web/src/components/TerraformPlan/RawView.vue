<script setup lang="ts">
import { computed, h } from 'vue'
import type { ResourceChange } from './types'

const props = defineProps<{ changes: ResourceChange[] }>()

type Seg = { cls: string; text: string }

function fmt(v: unknown): string { return JSON.stringify(v) ?? 'null' }

function actionLabel(a: string) {
  if (a === 'replace') return 'must be replaced'
  if (a === 'create')  return 'will be created'
  if (a === 'delete')  return 'will be destroyed'
  return 'will be updated in-place'
}

function segs(c: ResourceChange): Seg[] {
  const out: Seg[] = []
  const blockCls = c.action === 'create' ? 'line-add' : c.action === 'delete' ? 'line-del' : 'line-resource'
  out.push({ cls: 'line-comment', text: `# ${c.address} ${actionLabel(c.action)}\n` })
  out.push({ cls: blockCls,       text: `resource "${c.type}" "${c.name}" {\n` })

  if (c.action === 'create') {
    for (const [k, v] of Object.entries(c.after ?? {}))
      out.push({ cls: 'line-add', text: `+   ${k} = ${fmt(v)}\n` })
  } else if (c.action === 'delete') {
    for (const [k, v] of Object.entries(c.before ?? {}))
      out.push({ cls: 'line-del', text: `-   ${k} = ${fmt(v)}\n` })
  } else {
    for (const [k, bv] of Object.entries(c.before ?? {})) {
      if (c.after && k in c.after && JSON.stringify(bv) !== JSON.stringify(c.after[k])) {
        const prefix = c.action === 'replace' ? '-/+' : '~  '
        const cls    = c.action === 'replace' ? 'line-replace' : 'line-change'
        out.push({ cls, text: `${prefix} ${k} = ${fmt(bv)} → ${fmt(c.after[k])}\n` })
      } else if (!c.after || !(k in c.after)) {
        out.push({ cls: 'line-del',       text: `-   ${k} = ${fmt(bv)}\n` })
      } else {
        out.push({ cls: 'line-unchanged', text: `    ${k} = ${fmt(bv)}\n` })
      }
    }
    for (const [k, av] of Object.entries(c.after ?? {}))
      if (!c.before || !(k in c.before))
        out.push({ cls: 'line-add', text: `+   ${k} = ${fmt(av)}\n` })
  }

  out.push({ cls: blockCls, text: `}\n\n` })
  return out
}

const spans = computed(() => props.changes.flatMap(segs))
</script>

<template>
  <pre class="raw-view"><span v-for="(s, i) in spans" :key="i" :class="s.cls">{{ s.text }}</span></pre>
</template>

<style scoped>
.raw-view {
  font-family: ui-monospace, 'SFMono-Regular', Menlo, monospace;
  font-size: 0.8125rem;
  background: #0d1117;
  color: #c9d1d9;
  padding: 1rem;
  border-radius: 6px;
  overflow-x: auto;
  white-space: pre;
  margin: 0;
  line-height: 1.5;
}
.line-comment   { color: #57606a; }
.line-resource  { color: #c9d1d9; }
.line-add       { color: #2da44e; }
.line-del       { color: #cf222e; }
.line-change    { color: #9a6700; }
.line-replace   { color: #cf222e; font-weight: 700; }
.line-unchanged { color: #57606a; }
</style>
