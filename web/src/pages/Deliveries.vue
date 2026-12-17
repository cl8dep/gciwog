<script setup lang="ts">
import { ref, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { get, HttpError, type Delivery } from '../api.ts';
import Empty from '../components/Empty.vue';
import Heading from '../components/Heading.vue';
import Pager from '../components/Pager.vue';
import { ago, stamp } from '../format.ts';

const PER_PAGE = 30;
const route = useRoute();
const router = useRouter();
const deliveries = ref<Delivery[]>([]);
const total = ref(0);
const error = ref<HttpError | null>(null);
const loaded = ref(false);
const selected = ref<Delivery | null>(null);

async function load() {
  try {
    const page = Number(route.query.page) || 1;
    const q = new URLSearchParams({ page: String(page), per_page: String(PER_PAGE) });
    if (route.query.repo) q.set('repo', String(route.query.repo));
    if (route.query.forge) q.set('forge', String(route.query.forge));
    const res = await fetch('/api/v1/deliveries?' + q);
    if (!res.ok) throw new HttpError(res.status, (await res.json()).message);
    total.value = Number(res.headers.get('X-Total'));
    const data = await res.json();
    deliveries.value = data.deliveries ?? [];
    error.value = null;
    loaded.value = true;
  } catch (e) {
    if (e instanceof HttpError) error.value = e;
  }
}

async function open(d: Delivery) {
  if (selected.value?.id === d.id) { selected.value = null; return; }
  try {
    selected.value = await get<Delivery>(`/deliveries/${d.id}`);
  } catch { selected.value = d; }
}

function statusClass(s: string) {
  if (s === 'accepted') return 'gl-badge badge-success';
  if (s === 'rejected') return 'gl-badge badge-danger';
  return 'gl-badge badge-muted';
}

watch(() => route.query, load, { immediate: true });
</script>

<template>
  <Heading title="Webhook Deliveries" />

  <p v-if="error" class="gl-mt-5 gl-text-danger">{{ error.message }}</p>
  <Empty v-else-if="loaded && !deliveries.length" title="No deliveries yet">
    Deliveries appear here when gciwog receives a webhook from a forge.
  </Empty>

  <template v-else-if="loaded">
    <table role="table" class="table b-table gl-table b-table-fixed b-table-stacked-md">
      <thead>
        <tr>
          <th style="width:160px">Time</th>
          <th style="width:90px">Forge</th>
          <th>Repo</th>
          <th style="width:110px">Event</th>
          <th style="width:90px">Status</th>
          <th style="width:100px">Pipeline</th>
        </tr>
      </thead>
      <tbody>
        <template v-for="d in deliveries" :key="d.id">
          <tr @click="open(d)" style="cursor:pointer">
            <td><time :title="stamp(d.received_at)">{{ ago(d.received_at) }}</time></td>
            <td class="gl-text-secondary">{{ d.forge }}</td>
            <td class="gl-font-monospace gl-text-sm">{{ d.repo }}</td>
            <td class="gl-text-secondary">{{ d.event }}</td>
            <td><span :class="statusClass(d.status)">{{ d.status }}</span></td>
            <td>
              <router-link v-if="d.pipeline_id" :to="`/pipelines/${d.pipeline_id}`" @click.stop>
                #{{ d.pipeline_id }}
              </router-link>
              <span v-else-if="d.error" class="gl-text-danger gl-text-sm">{{ d.error }}</span>
            </td>
          </tr>
          <tr v-if="selected?.id === d.id" class="gl-bg-subtle">
            <td colspan="6" class="gl-p-4">
              <div class="gl-mb-3">
                <strong>Ref:</strong> {{ selected.ref }}
                <span v-if="selected.sha" class="gl-ml-3 gl-font-monospace gl-text-secondary">{{ selected.sha.slice(0, 8) }}</span>
              </div>
              <div v-if="selected.headers" class="gl-mb-3">
                <strong class="gl-block gl-mb-1">Headers</strong>
                <pre class="gl-bg-overlap gl-p-3 gl-rounded-base gl-text-sm gl-overflow-auto" style="max-height:200px">{{ JSON.stringify(JSON.parse(selected.headers), null, 2) }}</pre>
              </div>
              <div v-if="selected.payload">
                <strong class="gl-block gl-mb-1">Payload</strong>
                <pre class="gl-bg-overlap gl-p-3 gl-rounded-base gl-text-sm gl-overflow-auto" style="max-height:400px">{{ JSON.stringify(JSON.parse(selected.payload), null, 2) }}</pre>
              </div>
            </td>
          </tr>
        </template>
      </tbody>
    </table>

    <Pager :total="total" :per-page="PER_PAGE" />
  </template>
</template>
