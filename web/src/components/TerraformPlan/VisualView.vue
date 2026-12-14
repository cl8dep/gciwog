<script setup lang="ts">
import { ref } from 'vue'
import type { ResourceChange } from './types'
import ResourceDiff from './ResourceDiff.vue'

defineProps<{ changes: ResourceChange[] }>()

const expanded = ref<Set<string>>(new Set())

function toggle(address: string) {
  if (expanded.value.has(address)) expanded.value.delete(address)
  else expanded.value.add(address)
}

const BADGE: Record<string, { label: string; cls: string }> = {
  create:  { label: '+', cls: 'badge-create' },
  delete:  { label: '-', cls: 'badge-delete' },
  update:  { label: '~', cls: 'badge-update' },
  replace: { label: '±', cls: 'badge-replace' },
}
</script>

<template>
  <div class="visual-view">
    <div v-if="!changes.length" class="empty">No changes.</div>
    <div v-for="c in changes" :key="c.address" class="resource-row">
      <button class="resource-header" @click="toggle(c.address)">
        <span :class="['badge', BADGE[c.action]?.cls]">{{ BADGE[c.action]?.label }}</span>
        <span class="address">{{ c.address }}</span>
        <span class="chevron">{{ expanded.has(c.address) ? '▲' : '▼' }}</span>
      </button>
      <div v-if="expanded.has(c.address)" class="resource-body">
        <ResourceDiff :change="c" />
      </div>
    </div>
  </div>
</template>

<style scoped>
.visual-view { display: flex; flex-direction: column; gap: 4px; }
.empty { color: #57606a; padding: 1rem 0; }
.resource-row { border: 1px solid #d0d7de; border-radius: 6px; overflow: hidden; }
.resource-header {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  padding: 8px 12px;
  background: #f6f8fa;
  border: none;
  cursor: pointer;
  text-align: left;
  font-size: 0.875rem;
}
.resource-header:hover { background: #eaeef2; }
.address { font-family: ui-monospace, 'SFMono-Regular', Menlo, monospace; flex: 1; }
.chevron { font-size: 0.625rem; color: #57606a; }
.resource-body { padding: 8px 12px; }
.badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 20px;
  height: 20px;
  border-radius: 10px;
  font-weight: 700;
  font-size: 0.75rem;
  flex-shrink: 0;
}
.badge-create  { background: #2da44e; color: #fff; }
.badge-delete  { background: #cf222e; color: #fff; }
.badge-update  { background: #9a6700; color: #fff; }
.badge-replace { background: #cf222e; color: #fff; }
</style>
