<script setup lang="ts">
import { ref, computed, watch } from 'vue';
import { useRoute } from 'vue-router';
import { get, post, type ForgeRepo } from '../api.ts';
import Alert from '../components/Alert.vue';
import Empty from '../components/Empty.vue';
import Heading from '../components/Heading.vue';
import { forgeMeta } from '../forges.ts';

const route = useRoute();
const repos = ref<ForgeRepo[]>([]);
const error = ref('');

const forge = () => String(route.query.forge ?? '');
const org = () => String(route.query.org ?? '');
const allScopes = computed(() => !forge() && !org());

async function load() {
  error.value = '';
  try {
    if (allScopes.value) {
      repos.value = await get<ForgeRepo[]>('/repos/all');
    } else {
      if (!forge() || !org()) return;
      repos.value = await get<ForgeRepo[]>(`/repos?forge=${encodeURIComponent(forge())}&org=${encodeURIComponent(org())}`);
    }
  } catch (e: any) {
    error.value = e.message ?? 'Failed to load';
  }
}
watch(() => route.query, load, { immediate: true });

// — Drawer —
const drawer = ref<{ name: string } | null>(null);
const saving = ref(false);
const saveError = ref('');

function openAdd() { saveError.value = ''; drawer.value = { name: '' }; }
function closeDrawer() { drawer.value = null; saveError.value = ''; }

async function save() {
  if (!drawer.value) return;
  saving.value = true;
  saveError.value = '';
  try {
    await post('/repos', { forge: forge(), org: org(), name: drawer.value.name });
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
    <Heading title="Repositories" class="gl-m-0" />
    <button v-if="forge() && org()" class="btn gl-button btn-confirm btn-md" @click="openAdd">
      <span class="gl-button-text">New repository</span>
    </button>
  </div>

  <Alert v-if="error" variant="danger" title="Could not load repositories">{{ error }}</Alert>
  <Empty v-else-if="!repos.length" title="No repositories yet">
    Repositories appear here after gciwog receives a webhook from them, or you can add one manually.
  </Empty>

  <table v-else role="table" class="table b-table gl-table b-table-stacked-md">
    <thead role="rowgroup">
      <tr role="row">
        <th v-if="allScopes" role="columnheader" style="width:140px"><div>Forge</div></th>
        <th role="columnheader"><div>Repository</div></th>
        <th role="columnheader"><div class="gl-block gl-text-right">Actions</div></th>
      </tr>
    </thead>
    <tbody role="rowgroup">
      <tr v-for="r in repos" :key="r.id" role="row">
        <td v-if="allScopes" role="cell" data-label="Forge">
          <div class="gl-flex gl-items-center gl-gap-2">
            <img v-if="forgeMeta[r.forge]" :src="forgeMeta[r.forge].logo" width="16" height="16" :alt="forgeMeta[r.forge].label" style="object-fit:contain;border-radius:2px" />
            <span class="gl-font-monospace gl-text-sm">{{ forgeMeta[r.forge]?.label ?? r.forge }}</span>
          </div>
        </td>
        <td role="cell" data-label="Repository">
          <div class="gl-font-monospace gl-font-bold">{{ r.org }}/{{ r.name }}</div>
        </td>
        <td role="cell" data-label="Actions">
          <div class="gl-flex gl-justify-end gl-gap-2">
            <RouterLink
              :to="`/admin/repos/detail?forge=${encodeURIComponent(r.forge)}&org=${encodeURIComponent(r.org)}&repo=${encodeURIComponent(r.name)}`"
              class="btn gl-button btn-default btn-sm"
            ><span class="gl-button-text">Settings</span></RouterLink>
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
            <h4 class="modal-title">New repository</h4>
            <button type="button" class="close" aria-label="Close" @click="closeDrawer">
              <span aria-hidden="true">&times;</span>
            </button>
          </div>
          <form @submit.prevent="save">
            <div class="modal-body">
              <div class="form-group gl-form-group">
                <label class="d-block col-form-label gl-pt-0" for="repo-name">Repository name</label>
                <div class="gl-flex gl-items-center gl-gap-2 gl-mb-2">
                  <span class="gl-font-monospace gl-text-subtle">{{ org() }}/</span>
                  <input id="repo-name" v-model="drawer.name" type="text" class="gl-form-input form-control gl-font-monospace gl-flex-1" placeholder="my-repo" required autofocus />
                </div>
                <small class="form-text text-muted">Must match the repository name in {{ forge() }}.</small>
              </div>
              <Alert v-if="saveError" variant="danger" title="Could not save">{{ saveError }}</Alert>
            </div>
            <div class="modal-footer">
              <button type="button" class="btn gl-button btn-default btn-md" @click="closeDrawer">
                <span class="gl-button-text">Cancel</span>
              </button>
              <button type="submit" class="btn gl-button btn-confirm btn-md" :disabled="saving">
                <span class="gl-button-text">{{ saving ? 'Saving…' : 'Create repository' }}</span>
              </button>
            </div>
          </form>
        </div>
      </div>
    </div>
  </Teleport>
</template>
