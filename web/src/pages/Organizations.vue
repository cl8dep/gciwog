<script setup lang="ts">
import { ref, computed, watch } from 'vue';
import { useRoute } from 'vue-router';
import { get, post, type ForgeOrg } from '../api.ts';
import Alert from '../components/Alert.vue';
import Empty from '../components/Empty.vue';
import Heading from '../components/Heading.vue';
import { forgeMeta } from '../forges.ts';

const route = useRoute();
const orgs = ref<ForgeOrg[]>([]);
const error = ref('');

const forge = () => String(route.query.forge ?? '');
const allForges = computed(() => !forge());

async function load() {
  error.value = '';
  try {
    if (allForges.value) {
      orgs.value = await get<ForgeOrg[]>('/orgs/all');
    } else {
      orgs.value = await get<ForgeOrg[]>(`/orgs?forge=${encodeURIComponent(forge())}`);
    }
  } catch (e: any) {
    error.value = e.message ?? 'Failed to load';
  }
}
watch(() => route.query, load, { immediate: true });

// — Drawer —
const drawer = ref<{ id: string; name: string } | null>(null);
const saving = ref(false);
const saveError = ref('');

function openAdd() { saveError.value = ''; drawer.value = { id: '', name: '' }; }
function closeDrawer() { drawer.value = null; saveError.value = ''; }

async function save() {
  if (!drawer.value) return;
  saving.value = true;
  saveError.value = '';
  try {
    await post('/orgs', { forge: forge(), name: drawer.value.id, display_name: drawer.value.name });
    closeDrawer();
    await load();
  } catch (e: any) {
    saveError.value = e.message ?? 'Save failed';
  } finally {
    saving.value = false;
  }
}
</script>

<template>
  <div class="gl-flex gl-items-center gl-justify-between gl-mb-5">
    <Heading title="Organizations" class="gl-m-0" />
    <button v-if="route.query.forge" class="btn gl-button btn-confirm btn-md" @click="openAdd">
      <span class="gl-button-text">New organization</span>
    </button>
  </div>

  <Alert v-if="error" variant="danger" title="Could not load organizations">{{ error }}</Alert>
  <Empty v-else-if="!orgs.length" title="No organizations yet">
    Organizations appear here after gciwog receives a webhook from one of their repositories, or you can add one manually.
  </Empty>

  <table v-else role="table" class="table b-table gl-table b-table-stacked-md">
    <thead role="rowgroup">
      <tr role="row">
        <th v-if="allForges" role="columnheader" style="width:120px"><div>Forge</div></th>
        <th role="columnheader"><div>Organization</div></th>
        <th role="columnheader"><div class="gl-block gl-text-right">Actions</div></th>
      </tr>
    </thead>
    <tbody role="rowgroup">
      <tr v-for="o in orgs" :key="o.id" role="row">
        <td v-if="allForges" role="cell" data-label="Forge">
          <div class="gl-flex gl-items-center gl-gap-2">
            <img v-if="forgeMeta[o.forge]" :src="forgeMeta[o.forge].logo" width="16" height="16" :alt="forgeMeta[o.forge].label" style="object-fit:contain;border-radius:2px" />
            <span class="gl-font-monospace gl-text-sm">{{ forgeMeta[o.forge]?.label ?? o.forge }}</span>
          </div>
        </td>
        <td role="cell" data-label="Organization">
          <div v-if="o.display_name && o.display_name !== o.name">
            <div class="gl-font-bold">{{ o.display_name }}</div>
            <div class="gl-font-monospace gl-text-subtle gl-text-sm">{{ o.name }}</div>
          </div>
          <div v-else class="gl-font-monospace gl-font-bold">{{ o.name }}</div>
        </td>
        <td role="cell" data-label="Actions">
          <div class="gl-flex gl-justify-end gl-gap-2">
            <RouterLink :to="`/admin/forges/${encodeURIComponent(o.forge)}/orgs/${encodeURIComponent(o.name)}/variables`" class="btn gl-button btn-default btn-sm"><span class="gl-button-text">Variables</span></RouterLink>
            <RouterLink :to="`/admin/repos?forge=${encodeURIComponent(o.forge)}&org=${encodeURIComponent(o.name)}`" class="btn gl-button btn-default btn-sm"><span class="gl-button-text">Repositories</span></RouterLink>
          </div>
        </td>
      </tr>
    </tbody>
  </table>

  <Teleport to="body">
    <div v-if="drawer" class="modal" role="dialog" style="display:block;background:rgba(0,0,0,.5)" @click.self="closeDrawer">
      <div class="modal-dialog" role="document">
        <div class="modal-content">
          <div class="modal-header">
            <h4 class="modal-title">New organization</h4>
            <button type="button" class="close" aria-label="Close" @click="closeDrawer">
              <span aria-hidden="true">&times;</span>
            </button>
          </div>
          <form @submit.prevent="save">
            <div class="modal-body">
              <div class="form-group gl-form-group">
                <label class="d-block col-form-label gl-pt-0" for="org-id">Namespace identifier</label>
                <input id="org-id" v-model="drawer.id" type="text" class="gl-form-input form-control gl-font-monospace" placeholder="acme-corp" required autofocus />
                <small class="form-text text-muted">Must match the organization or user namespace in <strong>{{ route.query.forge }}</strong> exactly. This is the slug that appears in repository URLs (e.g. <code>acme-corp</code> in <code>acme-corp/my-repo</code>).</small>
              </div>
              <div class="form-group gl-form-group gl-mb-0">
                <label class="d-block col-form-label gl-pt-0" for="org-name">Display name <span class="text-muted" style="font-weight:normal">(optional)</span></label>
                <input id="org-name" v-model="drawer.name" type="text" class="gl-form-input form-control" placeholder="Acme Corp" />
                <small class="form-text text-muted">Human-readable name shown in the UI. Defaults to the namespace if left blank.</small>
              </div>
              <Alert v-if="saveError" variant="danger" title="Could not save">{{ saveError }}</Alert>
            </div>
            <div class="modal-footer">
              <button type="button" class="btn gl-button btn-default btn-md" @click="closeDrawer">
                <span class="gl-button-text">Cancel</span>
              </button>
              <button type="submit" class="btn gl-button btn-confirm btn-md" :disabled="saving">
                <span class="gl-button-text">{{ saving ? 'Saving…' : 'Create organization' }}</span>
              </button>
            </div>
          </form>
        </div>
      </div>
    </div>
  </Teleport>
</template>
