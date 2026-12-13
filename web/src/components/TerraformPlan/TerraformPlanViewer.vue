<script setup lang="ts">
import { computed, ref, toRef } from 'vue'
import { usePlanParser } from './usePlanParser'
import RawView from './RawView.vue'
import VisualView from './VisualView.vue'

const props = defineProps<{ plan?: Record<string, unknown> | null }>()

const mode = ref<'visual' | 'raw'>('visual')

const { changes, summary } = usePlanParser(toRef(props, 'plan'))

const hasChanges = computed(() => !!(props.plan?.resource_changes))
</script>

<template>
  <div class="tf-viewer">
    <div v-if="!plan || !hasChanges" class="tf-empty">
      No Terraform plan data.
    </div>
    <template v-else>
      <div class="tf-header">
        <div class="tf-pills">
          <span v-if="summary.add"     class="pill pill-add">+{{ summary.add }} to add</span>
          <span v-if="summary.change"  class="pill pill-change">~{{ summary.change }} to change</span>
          <span v-if="summary.destroy" class="pill pill-destroy">-{{ summary.destroy }} to destroy</span>
          <span v-if="summary.replace" class="pill pill-replace">±{{ summary.replace }} to replace</span>
        </div>
        <div class="tf-toggle">
          <button :class="['toggle-btn', mode === 'visual' ? 'active' : '']" @click="mode = 'visual'">Visual</button>
          <button :class="['toggle-btn', mode === 'raw' ? 'active' : '']" @click="mode = 'raw'">Raw</button>
        </div>
      </div>
      <RawView   v-if="mode === 'raw'"    :changes="changes" />
      <VisualView v-else                  :changes="changes" />
    </template>
  </div>
</template>

<style scoped>
.tf-viewer { font-family: system-ui, sans-serif; }
.tf-empty  { color: #57606a; padding: 1rem 0; }
.tf-header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 12px;
}
.tf-pills { display: flex; gap: 6px; flex-wrap: wrap; }
.pill {
  display: inline-block;
  padding: 2px 10px;
  border-radius: 10px;
  font-size: 0.8rem;
  font-weight: 600;
}
.pill-add     { background: #d1f8e0; color: #1a7f37; }
.pill-change  { background: #fff8c5; color: #9a6700; }
.pill-destroy { background: #ffebe9; color: #cf222e; }
.pill-replace { background: #ffebe9; color: #cf222e; }
.tf-toggle { display: flex; border: 1px solid #d0d7de; border-radius: 6px; overflow: hidden; }
.toggle-btn {
  padding: 4px 12px;
  font-size: 0.8125rem;
  background: none;
  border: none;
  cursor: pointer;
  color: #57606a;
}
.toggle-btn.active { background: #0969da; color: #fff; }
.toggle-btn:not(.active):hover { background: #f6f8fa; }
</style>
