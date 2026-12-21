<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { HttpError, get, type A11yReport } from '../api.ts';
import { a11yBadge, a11yTypes } from '../accessibility.ts';

const props = defineProps<{ jobId: number; stamp: string }>();
const report = ref<A11yReport | null>(null);
const failed = ref(false);
const label = (t: string) => (t === 'notice' ? 'notices' : t + 's');
const shown = computed(() => report.value?.pages.reduce((n, p) => n + p.issues.length, 0) ?? 0);

// Only the latest request may write, so a slow answer for another job is dropped.
watch(() => [props.jobId, props.stamp], async (_, __, onCleanup) => {
  let stale = false;
  onCleanup(() => { stale = true; });
  report.value = null;
  failed.value = false;
  try {
    const r = await get<A11yReport>(`/jobs/${props.jobId}/report/accessibility`);
    if (!stale) report.value = r;
  } catch (e) {
    if (!stale) failed.value = !(e instanceof HttpError && e.status === 404);
  }
}, { immediate: true });
</script>

<template>
  <div v-if="failed" class="gl-detail-layout-sidebar-item">
    <h2 class="gl-my-0 gl-mr-3 gl-text-md gl-font-bold">Accessibility</h2>
    <p class="gl-mt-2 gl-mb-0 gl-text-subtle">The accessibility report could not be loaded.</p>
  </div>
  <div v-else-if="report" class="gl-detail-layout-sidebar-item">
    <h2 class="gl-my-0 gl-mr-3 gl-text-md gl-font-bold">Accessibility</h2>
    <p class="gl-mb-0 gl-mt-3 gl-text-subtle">
      <template v-if="!report.total">No issues found.</template>
      <template v-else>
        {{ report.total }} {{ report.total === 1 ? 'issue' : 'issues' }}:
        <span v-for="t in [...a11yTypes, 'unknown'].filter((k) => report!.counts[k])" :key="t" class="gl-mr-3"><strong>{{ report.counts[t] }}</strong> {{ t === 'unknown' ? 'unknown' : label(t) }}</span>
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
    <p v-if="report.truncated" class="gl-mt-3 gl-mb-0 gl-text-subtle">Report truncated: showing the first {{ shown }} issues.</p>
  </div>
</template>
