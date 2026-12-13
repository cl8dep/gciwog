<script setup lang="ts">
import type { ResourceChange } from './types'

defineProps<{ changes: ResourceChange[] }>()

function entries(obj: Record<string, unknown> | null): [string, unknown][] {
  return obj ? Object.entries(obj) : []
}

function fmt(v: unknown): string {
  return JSON.stringify(v) ?? 'null'
}

function actionLabel(action: string): string {
  if (action === 'replace') return 'must be replaced'
  if (action === 'create') return 'will be created'
  if (action === 'delete') return 'will be destroyed'
  return 'will be updated in-place'
}
</script>

<template>
  <pre class="raw-view"><template v-for="c in changes" :key="c.address"><span class="line-comment"># {{ c.address }} {{ actionLabel(c.action) }}
</span><span class="line-resource">resource "{{ c.type }}" "{{ c.name }}" {
</span>
  <template v-if="c.action === 'create'"><template v-for="[k, v] in entries(c.after)" :key="k"><span class="line-add">+   {{ k }} = {{ fmt(v) }}
</span></template></template>
  <template v-else-if="c.action === 'delete'"><template v-for="[k, v] in entries(c.before)" :key="k"><span class="line-del">-   {{ k }} = {{ fmt(v) }}
</span></template></template>
  <template v-else>
    <template v-for="[k, bv] in entries(c.before)" :key="k">
      <template v-if="c.after && k in c.after && JSON.stringify(bv) !== JSON.stringify(c.after[k])">
        <span :class="c.action === 'replace' ? 'line-replace' : 'line-change'">{{ c.action === 'replace' ? '-/+' : '~  ' }} {{ k }} = {{ fmt(bv) }} → {{ fmt(c.after[k]) }}
</span>
      </template>
      <template v-else-if="!c.after || !(k in c.after)">
        <span class="line-del">-   {{ k }} = {{ fmt(bv) }}
</span>
      </template>
      <template v-else>
        <span class="line-unchanged">    {{ k }} = {{ fmt(bv) }}
</span>
      </template>
    </template>
    <template v-if="c.after">
      <template v-for="[k, av] in entries(c.after)" :key="k">
        <template v-if="!c.before || !(k in c.before)">
          <span class="line-add">+   {{ k }} = {{ fmt(av) }}
</span>
        </template>
      </template>
    </template>
  </template>
<span class="line-resource">}

</span></template></pre>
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
