<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { HttpError, get, type LicenseReport } from '../api.ts';

const props = defineProps<{ jobId: number; stamp: string }>();
const report = ref<LicenseReport | null>(null);
const failed = ref(false);
const opened = ref(false);
const shown = ref(100);
const STEP = 100;

// Only the latest request may write, so a slow answer for another job is dropped.
watch(() => [props.jobId, props.stamp], async (_, __, onCleanup) => {
  let stale = false;
  onCleanup(() => { stale = true; });
  report.value = null;
  failed.value = false;
  shown.value = STEP;
  try {
    const r = await get<LicenseReport>(`/jobs/${props.jobId}/report/cyclonedx`);
    if (!stale) report.value = r;
  } catch (e) {
    if (!stale) failed.value = !(e instanceof HttpError && e.status === 404);
  }
}, { immediate: true });

const rows = computed(() => (report.value?.components ?? []).slice(0, shown.value));
const licenseText = (c: LicenseReport['components'][number]) => c.licenses?.map((l) => l.name).filter(Boolean).join(', ') || 'No license';
</script>

<template>
  <div v-if="failed" class="gl-detail-layout-sidebar-item">
    <h2 class="gl-my-0 gl-mr-3 gl-text-md gl-font-bold">Components</h2>
    <p class="gl-mt-2 gl-mb-0 gl-text-subtle">The component list could not be loaded.</p>
  </div>
  <div v-else-if="report?.components?.length" class="gl-detail-layout-sidebar-item">
    <h2 class="gl-my-0 gl-mr-3 gl-text-md gl-font-bold">Components</h2>
    <p class="gl-mt-2 gl-mb-0 gl-text-subtle">
      {{ report.total }} in the SBOM, {{ report.unlicensed }} without a license<template v-if="report.truncated">; showing the first {{ report.components.length }}</template>
    </p>
    <details class="gl-mt-3" @toggle="opened = ($event.target as HTMLDetailsElement).open">
      <summary class="gl-cursor-pointer">Show components</summary>
      <ul v-if="opened" class="gl-mt-3 gl-mb-0 gl-pl-0 gl-list-none">
        <li v-for="(c, i) in rows" :key="i" class="gl-mb-3">
          <p class="gl-mb-0 gl-break-all gl-font-bold">{{ c.name }} <span v-if="c.version" class="gl-font-normal gl-text-subtle">{{ c.version }}</span></p>
          <p class="gl-mb-0 gl-break-all">{{ licenseText(c) }}</p>
          <p v-if="c.type" class="gl-mb-0 gl-text-subtle">{{ c.type }}</p>
          <p v-if="c.purl" class="gl-mb-0 gl-break-all gl-text-sm gl-text-subtle">{{ c.purl }}</p>
        </li>
      </ul>
      <button v-if="opened && shown < report.components.length" type="button" class="gl-link gl-bg-transparent gl-border-0 gl-p-0 gl-mt-3" @click="shown += STEP">Show more ({{ report.components.length - shown }} left)</button>
    </details>
  </div>
</template>
