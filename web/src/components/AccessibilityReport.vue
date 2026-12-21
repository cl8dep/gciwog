<script setup lang="ts">
import { ref, watch } from 'vue';
import { get, type A11yReport } from '../api.ts';
import { a11yBadge, a11yTypes } from '../accessibility.ts';

const props = defineProps<{ jobId: number }>();
const report = ref<A11yReport>();

// A missing or unreadable report just hides the block.
watch(() => props.jobId, async (id) => {
  report.value = await get<A11yReport>(`/jobs/${id}/report/accessibility`).catch(() => undefined);
}, { immediate: true });
</script>

<template>
  <div v-if="report" class="gl-detail-layout-sidebar-item">
    <h2 class="gl-my-0 gl-mr-3 gl-text-md gl-font-bold">Accessibility</h2>
    <p class="gl-mb-0 gl-mt-3 gl-text-subtle">
      <template v-if="!report.total">No issues found.</template>
      <template v-else>
        {{ report.total }} {{ report.total === 1 ? 'issue' : 'issues' }}:
        <span v-for="t in a11yTypes.filter((k) => report!.counts[k])" :key="t" class="gl-mr-3"><strong>{{ report.counts[t] }}</strong> {{ t === 'notice' ? 'notices' : t + 's' }}</span>
      </template>
    </p>
    <div v-for="pg in report.pages.filter((p) => p.issues.length)" :key="pg.url" class="gl-mt-4">
      <p class="gl-mb-2 gl-break-all gl-font-bold">{{ pg.url }}</p>
      <div v-for="(i, n) in pg.issues" :key="n" class="gl-mb-3 gl-border-t gl-pt-3">
        <p class="gl-mb-1">
          <span :class="['gl-badge badge badge-pill', a11yBadge(i.type)]"><span class="gl-badge-content gl-capitalize">{{ i.type }}</span></span>
          <span class="gl-ml-2 gl-break-words">{{ i.message }}</span>
        </p>
        <p v-if="i.code" class="gl-mb-1 gl-break-all gl-text-subtle gl-text-sm">{{ i.code }}</p>
        <p v-if="i.selector" class="gl-mb-1 gl-break-all gl-text-sm"><code>{{ i.selector }}</code></p>
        <p v-if="i.context" class="gl-mb-0 gl-break-all gl-text-subtle gl-text-sm"><code>{{ i.context }}</code></p>
      </div>
    </div>
    <p v-if="report.pages.reduce((n, p) => n + p.issues.length, 0) < report.total" class="gl-mt-3 gl-mb-0 gl-text-subtle">Showing the first {{ report.pages.reduce((n, p) => n + p.issues.length, 0) }} issues.</p>
  </div>
</template>
