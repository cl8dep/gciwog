<script setup lang="ts">
import { ref } from 'vue';
import { get } from '../api.ts';
import Alert from '../components/Alert.vue';
import Empty from '../components/Empty.vue';
import Heading from '../components/Heading.vue';
import { forgeMeta } from '../forges.ts';

interface ForgeEntry { id: string; url?: string }
const forges = ref<ForgeEntry[]>([]);
const error = ref('');

async function load() {
  try {
    forges.value = await get<ForgeEntry[]>('/forges');
  } catch (e: any) {
    error.value = e.message ?? 'Failed to load';
  }
}
load();
</script>

<template>
  <Heading title="Forges">
    Forges are configured in <code>gciwog.yaml</code>. Each active forge receives webhooks and reports statuses.
  </Heading>

  <Alert v-if="error" variant="danger" title="Could not load forges">{{ error }}</Alert>
  <Empty v-else-if="!forges.length" title="No forges configured">
    Add a forge to <code>gciwog.yaml</code> and restart to connect.
  </Empty>

  <table v-else role="table" class="table b-table gl-table b-table-stacked-md">
    <thead role="rowgroup">
      <tr role="row">
        <th role="columnheader"><div>Forge</div></th>
        <th role="columnheader"><div>ID</div></th>
        <th role="columnheader"><div class="gl-block gl-text-right">Actions</div></th>
      </tr>
    </thead>
    <tbody role="rowgroup">
      <tr v-for="f in forges" :key="f.id" role="row">
        <td role="cell" data-label="Forge">
          <div class="gl-flex gl-items-center gl-gap-3">
            <img v-if="forgeMeta[f.id]" :src="forgeMeta[f.id].logo" width="20" height="20" :alt="forgeMeta[f.id].label" style="object-fit:contain;border-radius:3px" />
            <span class="gl-font-bold">{{ forgeMeta[f.id]?.label ?? f.id }}</span>
          </div>
        </td>
        <td role="cell" data-label="ID">
          <div class="gl-font-monospace gl-text-subtle">{{ f.id }}</div>
        </td>
        <td role="cell" data-label="Actions">
          <div class="gl-flex gl-justify-end gl-gap-2">
            <RouterLink :to="`/admin/forges/${f.id}/variables`" class="btn gl-button btn-default btn-sm"><span class="gl-button-text">Variables</span></RouterLink>
            <RouterLink :to="`/admin/orgs?forge=${f.id}`" class="btn gl-button btn-default btn-sm"><span class="gl-button-text">Organizations</span></RouterLink>
          </div>
        </td>
      </tr>
    </tbody>
  </table>
</template>
