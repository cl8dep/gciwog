<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { useRoute } from 'vue-router';
import { list, type JobListItem } from '../api.ts';
import Empty from '../components/Empty.vue';
import Heading from '../components/Heading.vue';
import JobTable from '../components/JobTable.vue';
import Pager from '../components/Pager.vue';
import Tabs from '../components/Tabs.vue';
import { active } from '../format.ts';
import { usePoll } from '../poll.ts';

const PER_PAGE = 30;
const route = useRoute();
const jobs = ref<JobListItem[]>([]);
const total = ref(0);
const rows = computed(() => jobs.value.map((j) => ({ job: j, pipeline: j.pipeline })));

const { run, error, loaded } = usePoll(async () => {
  const { items, total: t } = await list<JobListItem>('/jobs', {
    scope: (route.query.scope as string) || 'all',
    page: Number(route.query.page) || 1,
    per_page: PER_PAGE,
  });
  return () => {
    jobs.value = items;
    total.value = t;
    return items.some((j) => active(j.status));
  };
});
watch(() => route.query, run, { immediate: true });
</script>

<template>
  <Heading title="Jobs" />
  <Tabs param="scope" :tabs="[['all', 'All'], ['pending', 'Pending'], ['running', 'Running'], ['finished', 'Finished']]" :count="loaded ? total : undefined" />
  <p v-if="error" class="gl-mt-5 gl-text-danger">{{ error.message }}</p>
  <Empty v-else-if="loaded && !jobs.length" title="No jobs yet" />
  <JobTable v-else-if="loaded" :rows="rows" />
  <Pager :total="total" :per-page="PER_PAGE" />
</template>
