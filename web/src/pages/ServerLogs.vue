<script setup lang="ts">
import { ref, watch } from 'vue';
import { useRoute } from 'vue-router';
import { list, HttpError, type ServerLog } from '../api.ts';
import Alert from '../components/Alert.vue';
import Empty from '../components/Empty.vue';
import Heading from '../components/Heading.vue';
import Pager from '../components/Pager.vue';
import { ago, stamp } from '../format.ts';

const PER_PAGE = 50;
const route = useRoute();
const logs = ref<ServerLog[]>([]);
const total = ref(0);
const error = ref<HttpError | null>(null);
const loaded = ref(false);
const selected = ref<ServerLog | null>(null);

async function load() {
  try {
    const params: Record<string, string | number> = {
      page: Number(route.query.page) || 1,
      per_page: PER_PAGE,
    };
    if (route.query.level) params.level = String(route.query.level);
    if (route.query.q) params.q = String(route.query.q);
    const { items, total: t } = await list<ServerLog>('/server-logs', params);
    logs.value = items;
    total.value = t;
    error.value = null;
    loaded.value = true;
  } catch (e) {
    if (e instanceof HttpError) error.value = e;
  }
}

function toggle(l: ServerLog) {
  if (selected.value?.id === l.id) { selected.value = null; return; }
  selected.value = l;
}

function levelClass(level: string) {
  if (level === 'ERROR') return 'gl-badge badge-danger';
  if (level === 'WARN') return 'gl-badge badge-warning';
  if (level === 'DEBUG') return 'gl-badge badge-muted';
  return 'gl-badge badge-info';
}

watch(() => route.query, load, { immediate: true });
</script>

<template>
  <Heading title="Server Logs" />

  <Alert v-if="error" variant="danger" title="Could not load logs">{{ error.message }}</Alert>
  <Empty v-else-if="loaded && !logs.length" title="No logs yet">
    Server log entries appear here as gciwog runs.
  </Empty>

  <template v-else-if="loaded">
    <table role="table" class="table b-table gl-table b-table-fixed b-table-stacked-md">
      <thead>
        <tr>
          <th style="width:160px">Time</th>
          <th style="width:80px">Level</th>
          <th>Message</th>
        </tr>
      </thead>
      <tbody>
        <template v-for="l in logs" :key="l.id">
          <tr @click="toggle(l)" style="cursor:pointer">
            <td><time :title="stamp(l.logged_at)">{{ ago(l.logged_at) }}</time></td>
            <td><span :class="levelClass(l.level)">{{ l.level }}</span></td>
            <td class="gl-font-monospace gl-text-sm gl-truncate">{{ l.msg }}</td>
          </tr>
          <tr v-if="selected?.id === l.id && l.fields" class="gl-bg-subtle">
            <td colspan="3" class="gl-p-4">
              <pre class="gl-bg-overlap gl-p-3 gl-rounded-base gl-text-sm gl-overflow-auto" style="max-height:300px">{{ JSON.stringify(JSON.parse(l.fields), null, 2) }}</pre>
            </td>
          </tr>
        </template>
      </tbody>
    </table>

    <Pager :total="total" :per-page="PER_PAGE" />
  </template>
</template>
