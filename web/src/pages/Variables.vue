<script setup lang="ts">
import { ref, computed, watch } from 'vue';
import { useRoute } from 'vue-router';
import { get, del, type ScopeVar, type ScopeSecret } from '../api.ts';
import { forgeMeta } from '../forges.ts';
import Alert from '../components/Alert.vue';
import Empty from '../components/Empty.vue';
import ForkPolicy from '../components/ForkPolicy.vue';
import Heading from '../components/Heading.vue';
import Icon from '../components/Icon.vue';
import VarModal, { type VarModalState } from '../components/VarModal.vue';

// Forge and organization scopes; repository variables live in RepoDetail.
const route = useRoute();
const forge = computed(() => String(route.params.forge ?? ''));
const org = computed(() => String(route.params.org ?? ''));

const forgeLabel = (id: string) => forgeMeta[id]?.label ?? id;
const forgeQuery = computed(() => `forge=${encodeURIComponent(forge.value)}`);

// At org level the forge is the only parent scope.
const showInherited = ref(false);
const parent = ref<{ vars: ScopeVar[]; secrets: ScopeSecret[] } | null>(null);
const inheritedKeys = computed(() => new Set([...(parent.value?.vars ?? []), ...(parent.value?.secrets ?? [])].map(r => r.key)));

async function loadParent() {
  if (!org.value) { parent.value = null; return; }
  const [v, s] = await Promise.all([
    get<ScopeVar[]>(`/vars?${forgeQuery.value}`).catch(() => []),
    get<ScopeSecret[]>(`/secrets?${forgeQuery.value}`).catch(() => []),
  ]);
  parent.value = { vars: v, secrets: s };
}

const localKeys = computed(() => new Set(rows.value.map(r => r.data.key)));

const vars = ref<ScopeVar[]>([]);
const secrets = ref<ScopeSecret[]>([]);
const error = ref('');
const loading = ref(false);

type Row = { type: 'var'; data: ScopeVar } | { type: 'secret'; data: ScopeSecret };
const rows = computed<Row[]>(() => [
  ...vars.value.map(d => ({ type: 'var' as const, data: d })),
  ...secrets.value.map(d => ({ type: 'secret' as const, data: d })),
]);

const scopeParams = computed(() => org.value ? `${forgeQuery.value}&org=${encodeURIComponent(org.value)}` : forgeQuery.value);

async function load() {
  if (!forge.value) return;
  error.value = '';
  loading.value = true;
  try {
    [vars.value, secrets.value] = await Promise.all([
      get<ScopeVar[]>(`/vars?${scopeParams.value}`),
      get<ScopeSecret[]>(`/secrets?${scopeParams.value}`),
    ]);
  } catch (e: any) {
    error.value = e.message ?? 'Failed to load';
  } finally {
    loading.value = false;
  }
}

watch([forge, org], () => { load(); loadParent(); }, { immediate: true });

const modal = ref<VarModalState | null>(null);

function openAdd() {
  modal.value = { mode: 'var', key: '', value: '', env: '' };
}

function openEdit(r: Row) {
  modal.value = r.type === 'var'
    ? { mode: 'var', id: r.data.id, key: r.data.key, value: r.data.value, env: '' }
    : { mode: 'secret', id: r.data.id, key: r.data.key, value: '', env: '' };
}

async function remove(r: Row) {
  const label = r.type === 'var' ? 'variable' : 'secret';
  if (!confirm(`Delete this ${label}?`)) return;
  try {
    if (r.type === 'var') await del(`/vars/${r.data.id}`);
    else await del(`/secrets/${r.data.id}`);
    await load();
  } catch (e: any) {
    error.value = e.message ?? 'Delete failed';
  }
}

const revealedIds = ref<Set<number>>(new Set());
function toggleReveal(id: number) {
  if (revealedIds.value.has(id)) revealedIds.value.delete(id);
  else revealedIds.value.add(id);
  revealedIds.value = new Set(revealedIds.value);
}
</script>

<template>
  <Heading title="CI/CD Variables">
    <template #actions>
      <button class="btn gl-button btn-confirm btn-md" @click="openAdd()">
        <span class="gl-button-text">Add variable</span>
      </button>
    </template>
    Variables and secrets are injected into every job within their scope. Secrets are encrypted at rest and their value is never returned by the API.
  </Heading>

  <div class="gl-flex gl-items-center gl-gap-2 gl-mb-5">
    <RouterLink v-if="org" :to="`/admin/forges/${forge}/variables`" class="gl-link gl-font-monospace">{{ forgeLabel(forge) }}</RouterLink>
    <span v-if="org" class="gl-text-subtle">/</span>
    <span class="gl-font-monospace gl-font-bold">{{ org || forgeLabel(forge) }}</span>
    <button
      v-if="org"
      class="btn gl-button btn-sm btn-icon gl-ml-2"
      :class="showInherited ? 'btn-confirm' : 'btn-default'"
      :title="showInherited ? 'Hide inherited variables' : 'Show variables inherited from the forge'"
      :aria-label="showInherited ? 'Hide inherited variables' : 'Show inherited variables'"
      @click="showInherited = !showInherited"
    >
      <Icon name="eye" cls="s16 gl-fill-current gl-button-icon" />
    </button>
  </div>

  <Alert v-if="error" variant="danger" title="Error">{{ error }}</Alert>

  <template v-if="loading">
    <div class="gl-text-subtle gl-mt-5">Loading…</div>
  </template>

  <template v-else>
    <Empty v-if="rows.length === 0" title="No variables or secrets">
      Add a variable or secret to inject into jobs at this scope.
    </Empty>

    <table v-else role="table" class="table b-table gl-table b-table-fixed b-table-stacked-md">
      <thead role="rowgroup">
        <tr role="row">
          <th role="columnheader" style="width:220px"><div>Key</div></th>
          <th role="columnheader"><div>Value</div></th>
          <th role="columnheader" style="width:80px"><div>Type</div></th>
          <th role="columnheader" style="width:100px"><div class="gl-block gl-text-right">Actions</div></th>
        </tr>
      </thead>
      <tbody role="rowgroup">
        <tr v-for="r in rows" :key="`${r.type}-${r.data.id}`" role="row">
          <td role="cell" data-label="Key">
            <div class="gl-flex gl-items-center gl-gap-2">
              <span class="gl-font-monospace gl-font-bold">{{ r.data.key }}</span>
              <span v-if="inheritedKeys.has(r.data.key)" class="gl-badge badge badge-pill badge-info" title="Overrides a variable from a parent scope"><span class="gl-badge-content">Overrides</span></span>
            </div>
          </td>
          <td role="cell" data-label="Value">
            <div v-if="r.type === 'secret'" class="gl-flex gl-items-center gl-gap-2">
              <span class="gl-text-subtle gl-font-monospace">••••••••</span>
            </div>
            <div v-else class="gl-flex gl-items-center gl-gap-2">
              <span class="gl-font-monospace gl-text-sm">
                {{ revealedIds.has(r.data.id) ? (r.data as ScopeVar).value : '••••••••' }}
              </span>
              <button
                class="btn gl-button btn-default btn-sm btn-icon"
                :title="revealedIds.has(r.data.id) ? 'Hide value' : 'Reveal value'"
                :aria-label="revealedIds.has(r.data.id) ? 'Hide value' : 'Reveal value'"
                @click="toggleReveal(r.data.id)"
              >
                <Icon :name="revealedIds.has(r.data.id) ? 'eye-slash' : 'eye'" cls="s14 gl-fill-current gl-button-icon" />
              </button>
            </div>
          </td>
          <td role="cell" data-label="Type">
            <div>
              <span v-if="r.type === 'secret'" class="gl-badge badge badge-pill badge-warning">
                <Icon name="lock" cls="s14 gl-badge-icon gl-badge-icon-optically-aligned" />
                <span class="gl-badge-content">Secret</span>
              </span>
              <span v-else class="gl-badge badge badge-pill badge-neutral">
                <span class="gl-badge-content">Variable</span>
              </span>
            </div>
          </td>
          <td role="cell" data-label="Actions">
            <div class="gl-flex gl-justify-end gl-gap-2">
              <button
                class="btn gl-button btn-default btn-sm btn-icon"
                title="Edit"
                aria-label="Edit"
                @click="openEdit(r)"
              >
                <Icon name="pencil" cls="s16 gl-fill-current gl-button-icon" />
              </button>
              <button
                class="btn gl-button btn-danger btn-sm btn-danger-secondary btn-icon"
                title="Delete"
                aria-label="Delete"
                @click="remove(r)"
              >
                <Icon name="remove" cls="s16 gl-fill-current gl-button-icon" />
              </button>
            </div>
          </td>
        </tr>
      </tbody>
    </table>
  </template>

  <!-- Inherited variables from parent scopes -->
  <template v-if="showInherited && parent && (parent.vars.length || parent.secrets.length)">
    <div class="gl-mt-6">
      <div class="gl-flex gl-items-center gl-gap-2 gl-mb-3">
        <span class="gl-text-subtle gl-text-sm">Inherited from</span>
        <span class="gl-font-monospace gl-font-bold gl-text-sm">{{ forgeLabel(forge) }}</span>
      </div>
      <table role="table" class="table b-table gl-table b-table-stacked-md">
        <thead role="rowgroup">
          <tr role="row">
            <th role="columnheader" style="width:220px"><div>Key</div></th>
            <th role="columnheader"><div>Value</div></th>
            <th role="columnheader" style="width:80px"><div>Type</div></th>
          </tr>
        </thead>
        <tbody role="rowgroup">
          <tr v-for="v in parent.vars" :key="`ivar-${v.id}`" role="row" :style="localKeys.has(v.key) ? 'opacity:.5' : ''">
            <td role="cell" data-label="Key">
              <div class="gl-flex gl-items-center gl-gap-2">
                <span class="gl-font-monospace gl-font-bold" :style="localKeys.has(v.key) ? 'text-decoration:line-through' : ''">{{ v.key }}</span>
                <span v-if="localKeys.has(v.key)" class="gl-badge badge badge-pill badge-warning"><span class="gl-badge-content">Overridden by this organization</span></span>
              </div>
            </td>
            <td role="cell" data-label="Value"><div class="gl-font-monospace gl-text-sm gl-text-subtle">{{ v.value }}</div></td>
            <td role="cell" data-label="Type"><div><span class="gl-badge badge badge-pill badge-neutral"><span class="gl-badge-content">Variable</span></span></div></td>
          </tr>
          <tr v-for="s in parent.secrets" :key="`isec-${s.id}`" role="row" :style="localKeys.has(s.key) ? 'opacity:.5' : ''">
            <td role="cell" data-label="Key">
              <div class="gl-flex gl-items-center gl-gap-2">
                <span class="gl-font-monospace gl-font-bold" :style="localKeys.has(s.key) ? 'text-decoration:line-through' : ''">{{ s.key }}</span>
                <span v-if="localKeys.has(s.key)" class="gl-badge badge badge-pill badge-warning"><span class="gl-badge-content">Overridden by this organization</span></span>
              </div>
            </td>
            <td role="cell" data-label="Value"><div class="gl-text-subtle">••••••••</div></td>
            <td role="cell" data-label="Type"><div><span class="gl-badge badge badge-pill badge-warning"><Icon name="lock" cls="s14 gl-badge-icon gl-badge-icon-optically-aligned" /><span class="gl-badge-content">Secret</span></span></div></td>
          </tr>
        </tbody>
      </table>
    </div>
  </template>

  <ForkPolicy class="gl-mt-7" :forge="forge" :org="org || undefined" />

  <VarModal v-model="modal" :scope-params="scopeParams" @saved="load()" />
</template>
