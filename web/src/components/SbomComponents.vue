<script setup lang="ts">
import { ref, watchEffect } from 'vue';
import { get, type LicenseReport } from '../api.ts';

const props = defineProps<{ jobId: number }>();
const report = ref<LicenseReport | null>(null);

watchEffect(async () => {
  try {
    report.value = await get<LicenseReport>(`/jobs/${props.jobId}/report/cyclonedx`);
  } catch {
    report.value = null;
  }
});
</script>

<template>
  <div v-if="report?.components?.length" class="gl-detail-layout-sidebar-item">
    <h2 class="gl-my-0 gl-mr-3 gl-text-md gl-font-bold">Components</h2>
    <p class="gl-mt-2 gl-mb-0 gl-text-subtle">
      {{ report.total }} in the SBOM, {{ report.unlicensed }} without a license<template v-if="report.truncated">; showing the first {{ report.components.length }}</template>
    </p>
    <details class="gl-mt-3">
      <summary class="gl-cursor-pointer">Show components</summary>
      <ul class="gl-mt-3 gl-mb-0 gl-pl-0 gl-list-none">
        <li v-for="(c, i) in report.components" :key="i" class="gl-mb-3">
          <p class="gl-mb-0 gl-break-all gl-font-bold">{{ c.name }} <span v-if="c.version" class="gl-font-normal gl-text-subtle">{{ c.version }}</span></p>
          <p class="gl-mb-0 gl-break-all">{{ c.licenses?.map((l) => l.name).join(', ') || 'No license' }}</p>
          <p v-if="c.type" class="gl-mb-0 gl-text-subtle">{{ c.type }}</p>
          <p v-if="c.purl" class="gl-mb-0 gl-break-all gl-text-sm gl-text-subtle">{{ c.purl }}</p>
        </li>
      </ul>
    </details>
  </div>
</template>
