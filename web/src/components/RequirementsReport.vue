<!-- Traceability table for artifacts:reports:requirements: requirement, status and the test or title when the report has one. -->
<script setup lang="ts">
import { onMounted, ref } from 'vue';
import { get, type RequirementsReport } from '../api.ts';
import CiIcon from './CiIcon.vue';

const props = defineProps<{ jobId: number; type: string }>();
const report = ref<RequirementsReport>();

onMounted(async () => {
  report.value = await get<RequirementsReport>(`/jobs/${props.jobId}/report/${props.type}`).catch(() => undefined);
});

const icon = (s: string) => (s === 'passed' ? 'success' : s === 'failed' ? 'failed' : 'skipped');
const text = (s: string) => (s === 'passed' ? 'Passed' : s === 'failed' ? 'Failed' : 'No result');
</script>

<template>
  <div v-if="report" class="gl-detail-layout-sidebar-item">
    <h2 class="gl-my-0 gl-mr-3 gl-text-md gl-font-bold">Requirements</h2>
    <p class="gl-mb-0 gl-mt-3 gl-text-subtle">
      {{ report.total }} requirement{{ report.total === 1 ? '' : 's' }}: {{ report.counts.passed ?? 0 }} passed, {{ report.counts.failed ?? 0 }} failed<template v-if="report.counts.unknown">, {{ report.counts.unknown }} without result</template>
    </p>
    <p v-if="report.all_passed" class="gl-mb-0 gl-mt-2"><CiIcon status="success" text /> All requirements satisfied</p>
    <table v-if="report.items.length" class="gl-mt-3 gl-w-full gl-text-sm" style="border-collapse:collapse">
      <thead>
        <tr class="gl-border-b gl-border-default">
          <th class="gl-py-2 gl-pr-3 gl-text-left gl-font-bold">Requirement</th>
          <th class="gl-py-2 gl-text-left gl-font-bold">Status</th>
        </tr>
      </thead>
      <tbody>
        <tr v-for="(r, i) in report.items" :key="i" class="gl-border-b gl-border-subtle">
          <td class="gl-py-2 gl-pr-3 gl-break-all gl-align-top">
            <span class="gl-font-bold">{{ r.id || '-' }}</span>
            <span v-if="r.title" class="gl-block gl-text-subtle">{{ r.title }}</span>
          </td>
          <td class="gl-py-2 gl-align-top"><CiIcon :status="icon(r.status)" text /><span class="gl-sr-only">{{ text(r.status) }}</span></td>
        </tr>
      </tbody>
    </table>
    <p v-if="report.total > report.items.length" class="gl-mb-0 gl-mt-2 gl-text-subtle">Showing the first {{ report.items.length }}.</p>
  </div>
</template>
