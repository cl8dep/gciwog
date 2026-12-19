<script setup lang="ts">
import { ref } from 'vue';
import { HttpError, del, get, type Runner } from '../api.ts';
import Alert from '../components/Alert.vue';
import { confirmAction } from '../confirm.ts';
import Empty from '../components/Empty.vue';
import Heading from '../components/Heading.vue';
import Icon from '../components/Icon.vue';
import { ago, stamp } from '../format.ts';
import { useEvents } from '../useEvents.ts';

const runners = ref<Runner[]>([]);
const failed = ref('');
const error = ref<HttpError | null>(null);
const loaded = ref(false);

async function load() {
  try {
    runners.value = await get<Runner[]>('/runners');
    error.value = null;
    loaded.value = true;
  } catch (e) {
    if (e instanceof HttpError) error.value = e;
  }
}
load();

useEvents('runner', (data) => {
  const ev = data as { id: number; name: string; last_contact: string };
  const r = runners.value.find((r) => r.id === ev.id);
  if (r) r.contacted = ev.last_contact;
});

async function remove(r: Runner) {
  const jobs = r.running_jobs ?? [];
  const ok = await confirmAction({
    title: `Delete runner #${r.id} ${r.name}?`,
    body: 'It stops taking jobs right away. Unregister it on the runner machine afterwards.',
    warning: jobs.length
      ? `It is running ${jobs.length === 1 ? 'job' : 'jobs'} ${jobs.map((id) => `#${id}`).join(', ')}. ${jobs.length === 1 ? 'It keeps' : 'They keep'} running to the end, but no new job starts on this runner.`
      : undefined,
    primaryText: 'Delete runner',
  });
  if (!ok) return;
  failed.value = '';
  try {
    await del(`/runners/${r.id}`);
  } catch (e) {
    failed.value = (e as Error).message;
  }
  load();
}
</script>

<template>
  <Heading title="Runners">
    <template #actions>
      <RouterLink to="/admin/runners/new" class="btn gl-button btn-confirm btn-md"><span class="gl-button-text">New runner</span></RouterLink>
    </template>
    Runners pick up jobs by polling this server, so they can run on any machine that reaches it. A job runs on a runner that has all of its tags.
  </Heading>
  <Alert v-if="failed" variant="danger">{{ failed }}</Alert>
  <p v-if="error" class="gl-mt-5 gl-text-danger">{{ error.message }}</p>
  <Empty v-else-if="loaded && !runners.length" title="No runners yet">Create a runner, then register it on the machine that will run the jobs.</Empty>
  <table v-else-if="loaded" role="table" class="table b-table gl-table b-table-fixed b-table-stacked-md">
    <thead role="rowgroup">
      <tr role="row">
        <th role="columnheader"><div>Status</div></th>
        <th role="columnheader"><div>Runner</div></th>
        <th role="columnheader"><div>Tags</div></th>
        <th role="columnheader"><div>Last contact</div></th>
        <th role="columnheader"><div class="gl-block gl-text-right">Actions</div></th>
      </tr>
    </thead>
    <tbody role="rowgroup">
      <tr v-for="r in runners" :key="r.id" role="row">
        <td role="cell" data-label="Status">
          <div>
            <span v-if="r.online" class="gl-badge badge badge-pill badge-success" :title="`Last contact ${ago(r.contacted!)}`">
              <Icon name="status-active" cls="s16 gl-badge-icon gl-badge-icon-optically-aligned" /><span class="gl-badge-content"><span class="gl-truncate">Online</span></span>
            </span>
            <span v-else class="gl-badge badge badge-pill badge-neutral" :title="r.contacted ? `Last contact ${ago(r.contacted)}` : undefined">
              <Icon name="time-out" cls="s16 gl-badge-icon gl-badge-icon-optically-aligned" />
              <span class="gl-badge-content"><span class="gl-truncate">{{ r.contacted ? 'Offline' : 'Never contacted' }}</span></span>
            </span>
          </div>
        </td>
        <td role="cell" data-label="Runner">
          <div class="gl-flex gl-flex-col gl-gap-3">
            <div class="gl-font-bold">#{{ r.id }} {{ r.name }}</div>
            <div v-if="r.version" class="gl-text-subtle">Version {{ r.version }} · {{ r.executor }} · {{ r.platform }}</div>
            <div v-if="r.ip" class="gl-text-sm gl-text-subtle"><Icon name="earth" cls="s12 gl-fill-icon-subtle" /> {{ r.ip }}</div>
          </div>
        </td>
        <td role="cell" data-label="Tags">
          <div class="gl-flex gl-flex-wrap gl-gap-2">
            <span v-for="t in r.tags" :key="t" class="gl-badge badge badge-pill badge-info gl-inline-block gl-overflow-hidden"><span class="gl-badge-content"><span class="gl-truncate">{{ t }}</span></span></span>
            <span v-if="r.run_untagged" class="gl-badge badge badge-pill badge-neutral"><span class="gl-badge-content">untagged jobs</span></span>
          </div>
        </td>
        <td role="cell" data-label="Last contact">
          <div class="gl-text-subtle"><time v-if="r.contacted" :title="stamp(r.contacted)">{{ ago(r.contacted) }}</time><template v-else>Never</template></div>
        </td>
        <td role="cell" data-label="Actions">
          <div class="gl-flex gl-justify-end">
            <button type="button" class="btn gl-button btn-danger btn-md btn-danger-secondary btn-icon" title="Delete runner" aria-label="Delete runner" @click="remove(r)">
              <Icon name="remove" cls="s16 gl-fill-current gl-button-icon" />
            </button>
          </div>
        </td>
      </tr>
    </tbody>
  </table>
</template>
