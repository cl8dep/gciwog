<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { del, get, post, type CreatedTrigger, type Trigger } from '../api.ts';
import { confirmAction } from '../confirm.ts';
import { ago } from '../format.ts';
import Alert from './Alert.vue';
import Icon from './Icon.vue';

const props = defineProps<{ forge: string; org: string; repo: string }>();

const tokens = ref<Trigger[]>([]);
const created = ref<CreatedTrigger | null>(null);
const description = ref('');
const failed = ref('');

const query = computed(() => new URLSearchParams({ forge: props.forge, org: props.org, repo: props.repo }).toString());
const curl = computed(
  () => `curl -X POST --fail -d token=${created.value?.token} -d ref=main -d "variables[KEY]=value" ${location.origin}/api/v1/trigger/pipeline`,
);

async function load() {
  failed.value = '';
  try {
    tokens.value = await get<Trigger[]>(`/triggers?${query.value}`);
  } catch (e) {
    failed.value = (e as Error).message;
  }
}
watch(query, () => { created.value = null; load(); }, { immediate: true });

async function create() {
  failed.value = '';
  try {
    created.value = await (await post(`/triggers?${query.value}`, { description: description.value })).json();
    description.value = '';
    await load();
  } catch (e) {
    failed.value = (e as Error).message;
  }
}

async function revoke(t: Trigger) {
  if (!(await confirmAction({ title: `Revoke trigger token ${t.description || t.id}?`, body: 'Clients that use it stop working.', primaryText: 'Revoke token' }))) return;
  failed.value = '';
  try {
    await del(`/triggers/${t.id}?${query.value}`);
    if (created.value?.id === t.id) created.value = null;
    await load();
  } catch (e) {
    failed.value = (e as Error).message;
  }
}
</script>

<template>
  <section class="gl-mt-7">
    <h2 class="gl-heading-2">Pipeline trigger tokens</h2>
    <p class="gl-text-subtle">
      A token starts a pipeline on a branch or tag of this repository from any client, without signing in.
      Its pipelines have <code>CI_PIPELINE_SOURCE=trigger</code>. Keep tokens secret.
    </p>
    <Alert v-if="failed" variant="danger">{{ failed }}</Alert>
    <Alert v-if="created" variant="success" title="Trigger token created">
      Copy it now, it is not shown again.
      <div class="gl-font-monospace gl-mt-3">{{ created.token }}</div>
      <pre class="gl-mt-3 gl-mb-0" style="white-space:pre-wrap">{{ curl }}</pre>
    </Alert>
    <form class="gl-flex gl-items-end gl-gap-3 gl-mb-5 gl-max-w-80" @submit.prevent="create">
      <fieldset class="form-group gl-form-group gl-mb-0 gl-grow">
        <label class="d-block col-form-label" :for="`trigger-description-${query}`">Description</label>
        <input :id="`trigger-description-${query}`" v-model="description" type="text" class="gl-form-input form-control" placeholder="Deploy hook" />
      </fieldset>
      <button type="submit" class="btn gl-button btn-confirm btn-md gl-shrink-0"><span class="gl-button-text">Create token</span></button>
    </form>
    <table v-if="tokens.length" role="table" class="table b-table gl-table b-table-fixed b-table-stacked-md">
      <thead role="rowgroup">
        <tr role="row">
          <th role="columnheader"><div>Description</div></th>
          <th role="columnheader" style="width:160px"><div>Created</div></th>
          <th role="columnheader" style="width:160px"><div>Last used</div></th>
          <th role="columnheader" style="width:100px"><div class="gl-text-right">Actions</div></th>
        </tr>
      </thead>
      <tbody role="rowgroup">
        <tr v-for="t in tokens" :key="t.id" role="row">
          <td role="cell" data-label="Description"><div>{{ t.description || `Token ${t.id}` }}</div></td>
          <td role="cell" data-label="Created"><div>{{ ago(t.created) }}</div></td>
          <td role="cell" data-label="Last used"><div>{{ t.last_used ? ago(t.last_used) : 'Never' }}</div></td>
          <td role="cell" data-label="Actions">
            <div class="gl-flex gl-justify-end gl-gap-2">
              <button class="btn gl-button btn-danger btn-sm btn-danger-secondary btn-icon" title="Revoke" aria-label="Revoke" @click="revoke(t)">
                <Icon name="remove" cls="s16 gl-fill-current gl-button-icon" />
              </button>
            </div>
          </td>
        </tr>
      </tbody>
    </table>
  </section>
</template>
