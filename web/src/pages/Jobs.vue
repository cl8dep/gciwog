<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { useRoute } from 'vue-router';
import { HttpError, get, list, post, type JobListItem } from '../api.ts';
import Empty from '../components/Empty.vue';
import Heading from '../components/Heading.vue';
import JobTable from '../components/JobTable.vue';
import Pager from '../components/Pager.vue';
import Tabs from '../components/Tabs.vue';
import { useTicker } from '../now.ts';
import { useEvents } from '../useEvents.ts';

const PER_PAGE = 30;
const route = useRoute();
const jobs = ref<JobListItem[]>([]);
const total = ref(0);
const error = ref<HttpError | null>(null);
const loaded = ref(false);
const rows = computed(() => jobs.value.map((j) => ({ job: j, pipeline: j.pipeline, canWrite: j.can_write })));
useTicker(() => jobs.value.some((j) => j.status === 'scheduled'));

async function act(path: string) {
  try {
    await post(path);
  } catch (e) {
    error.value = e instanceof HttpError ? e : null;
  }
  load();
}

async function load() {
  try {
    const { items, total: t } = await list<JobListItem>('/jobs', {
      scope: (route.query.scope as string) || 'all',
      page: Number(route.query.page) || 1,
      per_page: PER_PAGE,
    });
    jobs.value = items;
    total.value = t;
    error.value = null;
    loaded.value = true;
  } catch (e) {
    if (e instanceof HttpError) error.value = e;
  }
}

watch(() => route.query, load, { immediate: true });

useEvents('job', async (data) => {
  const ev = data as { id: number; pipeline_id: number; name: string; status: string };
  const j = jobs.value.find((j) => j.id === ev.id);
  if (j) {
    j.status = ev.status;
  } else if (Number(route.query.page || 1) === 1) {
    // New job not yet in the list — fetch it and prepend
    try {
      const full = await get<JobListItem>(`/jobs/${ev.id}`);
      jobs.value.unshift(full);
      total.value++;
    } catch {}
  }
});
</script>

<template>
  <Heading title="Jobs" />
  <Tabs param="scope" :tabs="[['all', 'All'], ['pending', 'Pending'], ['scheduled', 'Scheduled'], ['running', 'Running'], ['finished', 'Finished']]" :count="loaded ? total : undefined" />
  <p v-if="error" class="gl-mt-5 gl-text-danger">{{ error.message }}</p>
  <Empty v-else-if="loaded && !jobs.length" title="No jobs yet" />
  <JobTable v-else-if="loaded" :rows="rows" show-repo @act="act" />
  <Pager :total="total" :per-page="PER_PAGE" />
</template>
