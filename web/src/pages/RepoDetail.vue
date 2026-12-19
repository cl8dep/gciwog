<script setup lang="ts">
import { ref, computed, watch } from 'vue';
import { useRoute } from 'vue-router';
import { get, post, put, del, type ScopeVar, type ScopeSecret, type Environment } from '../api.ts';
import { confirmAction } from '../confirm.ts';
import Alert from '../components/Alert.vue';
import Empty from '../components/Empty.vue';
import Icon from '../components/Icon.vue';
import VarModal, { type VarModalState } from '../components/VarModal.vue';
import ForkPolicy from '../components/ForkPolicy.vue';
import TriggerTokens from '../components/TriggerTokens.vue';

const route = useRoute();
const forge = computed(() => String(route.query.forge ?? ''));
const org = computed(() => String(route.query.org ?? ''));
const repo = computed(() => String(route.query.repo ?? ''));

const tab = ref<'variables' | 'environments' | 'settings'>('variables');

// — Variables & Secrets —
const vars = ref<ScopeVar[]>([]);
const secrets = ref<ScopeSecret[]>([]);
const error = ref('');
const loading = ref(false);

type Row = { type: 'var'; data: ScopeVar } | { type: 'secret'; data: ScopeSecret };
const rows = computed<Row[]>(() => [
  ...vars.value.map(d => ({ type: 'var' as const, data: d })),
  ...secrets.value.map(d => ({ type: 'secret' as const, data: d })),
]);

const scopeParams = computed(() => {
  const p: Record<string, string> = { forge: forge.value };
  if (org.value) p.org = org.value;
  if (repo.value) p.repo = repo.value;
  return new URLSearchParams(p).toString();
});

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

watch([forge, org, repo], () => { load(); loadInheritedKeys(); }, { immediate: true });

// — Inherited variables (eye toggle) —
const showInherited = ref(false);
const inheritedKeys = ref<Set<string>>(new Set());

interface InheritedGroup { crumb: string; vars: ScopeVar[]; secrets: ScopeSecret[] }
const inherited = ref<InheritedGroup[]>([]);

const envNames = computed(() => new Set(envs.value.map(e => e.name)));
// Repo-level rows; rows of an environment that no longer exists stay here so they can be fixed.
const repoRows = computed(() => rows.value.filter(r => !r.data.env || !envNames.value.has(r.data.env)));
const envRows = (env: string) => rows.value.filter(r => r.data.env === env);
const repoKeys = computed(() => new Set(repoRows.value.filter(r => !r.data.env).map(r => r.data.key)));

// Environments where the repo overrides `key` only for that environment.
function overriddenIn(key: string): string {
  return [...new Set(rows.value.filter(r => r.data.key === key && r.data.env && envNames.value.has(r.data.env)).map(r => r.data.env))].join(', ');
}

async function loadInheritedKeys() {
  if (!forge.value) return;
  const [fv, fs, ov, os] = await Promise.all([
    get<{ key: string }[]>(`/vars?forge=${encodeURIComponent(forge.value)}`).catch(() => []),
    get<{ key: string }[]>(`/secrets?forge=${encodeURIComponent(forge.value)}`).catch(() => []),
    get<{ key: string }[]>(`/vars?forge=${encodeURIComponent(forge.value)}&org=${encodeURIComponent(org.value)}`).catch(() => []),
    get<{ key: string }[]>(`/secrets?forge=${encodeURIComponent(forge.value)}&org=${encodeURIComponent(org.value)}`).catch(() => []),
  ]);
  const s = new Set<string>();
  [...fv, ...fs, ...ov, ...os].forEach(r => s.add(r.key));
  inheritedKeys.value = s;
}

async function loadInherited() {
  if (!showInherited.value || !forge.value) { inherited.value = []; return; }
  const groups: InheritedGroup[] = [];
  const [fv, fs] = await Promise.all([
    get<ScopeVar[]>(`/vars?forge=${encodeURIComponent(forge.value)}`).catch(() => []),
    get<ScopeSecret[]>(`/secrets?forge=${encodeURIComponent(forge.value)}`).catch(() => []),
  ]);
  if (fv.length || fs.length) groups.push({ crumb: forge.value, vars: fv, secrets: fs });
  const [ov, os] = await Promise.all([
    get<ScopeVar[]>(`/vars?forge=${encodeURIComponent(forge.value)}&org=${encodeURIComponent(org.value)}`).catch(() => []),
    get<ScopeSecret[]>(`/secrets?forge=${encodeURIComponent(forge.value)}&org=${encodeURIComponent(org.value)}`).catch(() => []),
  ]);
  if (ov.length || os.length) groups.push({ crumb: org.value, vars: ov, secrets: os });
  inherited.value = groups;
}

watch(showInherited, loadInherited);

// Closest scope that redefines `key` above inherited group `i`; empty when this one applies.
function overrider(i: number, key: string): string {
  if (repoKeys.value.has(key)) return 'this repository';
  for (let j = inherited.value.length - 1; j > i; j--) {
    const g = inherited.value[j];
    if (g.vars.some(v => v.key === key) || g.secrets.some(s => s.key === key)) return g.crumb;
  }
  return '';
}


const modal = ref<VarModalState | null>(null);

function openAdd(env = '') {
  modal.value = { mode: 'var', key: '', value: '', env };
}
function openEdit(r: Row) {
  modal.value = r.type === 'var'
    ? { mode: 'var', id: r.data.id, key: r.data.key, value: r.data.value, env: r.data.env }
    : { mode: 'secret', id: r.data.id, key: r.data.key, value: '', env: r.data.env };
}

async function remove(r: Row) {
  const label = r.type === 'var' ? 'variable' : 'secret';
  if (!(await confirmAction({ title: `Delete ${label} ${r.data.key}?`, body: 'Jobs that start from now on will not get it.', primaryText: `Delete ${label}` }))) return;
  try {
    if (r.type === 'var') await del(`/vars/${r.data.id}`);
    else await del(`/secrets/${r.data.id}`);
    await load();
    loadInheritedKeys();
    loadInherited();
  } catch (e: any) { error.value = e.message ?? 'Delete failed'; }
}

const revealedIds = ref<Set<number>>(new Set());
function toggleReveal(id: number) {
  if (revealedIds.value.has(id)) revealedIds.value.delete(id); else revealedIds.value.add(id);
  revealedIds.value = new Set(revealedIds.value);
}

// — Environments —
const envs = ref<Environment[]>([]);
const envError = ref('');
const envModal = ref<{ id?: number; name: string; description: string } | null>(null);
const envSaving = ref(false);
const envSaveError = ref('');

async function loadEnvs() {
  envError.value = '';
  try { envs.value = await get<Environment[]>(`/environments?${scopeParams.value}`); }
  catch (e: any) { envError.value = e.message ?? 'Failed to load'; }
}
watch([forge, org, repo], loadEnvs, { immediate: true });

function openEnv(e?: Environment) {
  envSaveError.value = '';
  envModal.value = e ? { id: e.id, name: e.name, description: e.description } : { name: '', description: '' };
}

async function saveEnv() {
  const m = envModal.value;
  if (!m) return;
  envSaving.value = true;
  envSaveError.value = '';
  try {
    if (m.id) await put(`/environments/${m.id}`, { description: m.description });
    else await post(`/environments?${scopeParams.value}`, m);
    envModal.value = null;
    await loadEnvs();
  } catch (e: any) {
    envSaveError.value = e.message ?? 'Save failed';
  } finally {
    envSaving.value = false;
  }
}

async function removeEnv(e: Environment) {
  if (!(await confirmAction({ title: `Delete environment ${e.name}?`, body: 'This cannot be undone.', primaryText: 'Delete environment' }))) return;
  envError.value = '';
  try { await del(`/environments/${e.id}`); await loadEnvs(); }
  catch (err: any) { envError.value = err.message ?? 'Delete failed'; }
}

const expanded = ref<Set<number>>(new Set());
function toggleEnv(id: number) {
  const s = new Set(expanded.value);
  if (s.has(id)) s.delete(id); else s.add(id);
  expanded.value = s;
}
</script>

<template>
  <!-- Repo context header -->
  <div class="gl-mb-6">
    <div class="gl-flex gl-items-center gl-gap-2 gl-text-subtle gl-text-sm gl-mb-1">
      <RouterLink class="gl-link" :to="`/admin/forges`">{{ forge }}</RouterLink>
      <span>/</span>
      <RouterLink class="gl-link" :to="`/admin/orgs?forge=${encodeURIComponent(forge)}`">{{ org }}</RouterLink>
      <span>/</span>
      <RouterLink class="gl-link" :to="`/admin/repos?forge=${encodeURIComponent(forge)}&org=${encodeURIComponent(org)}`">{{ repo }}</RouterLink>
    </div>
    <h1 class="gl-heading-1 gl-m-0">{{ org }}/{{ repo }}</h1>
  </div>

  <!-- Tabs -->
  <div class="gl-mb-6" style="border-bottom:2px solid #dcdcde">
    <nav class="gl-flex" aria-label="Repository settings tabs">
      <button
        v-for="t in [{ key: 'variables', label: 'Variables', disabled: false }, { key: 'environments', label: 'Environments', disabled: false }, { key: 'settings', label: 'Settings', disabled: false }]"
        :key="t.key"
        class="gl-px-4 gl-py-3 gl-bg-transparent gl-border-0 gl-text-sm"
        :style="tab === t.key
          ? 'margin-bottom:-2px;border-bottom:2px solid #1f75cb;color:#1f75cb;font-weight:600'
          : 'margin-bottom:-2px;border-bottom:2px solid transparent;color:#868686'"
        :disabled="t.disabled"
        @click="!t.disabled && (tab = t.key as typeof tab)"
      >{{ t.label }}</button>
    </nav>
  </div>

  <!-- Variables tab -->
  <template v-if="tab === 'variables'">
    <div class="gl-flex gl-items-center gl-justify-between gl-mb-5">
      <div class="gl-flex gl-items-center gl-gap-2">
        <p class="gl-text-subtle gl-m-0">Injected into every job in this repository. Environment-specific values live in the Environments tab.</p>
        <button
          class="btn gl-button btn-sm btn-icon"
          :class="showInherited ? 'btn-confirm' : 'btn-default'"
          :title="showInherited ? 'Hide inherited variables' : 'Show variables inherited from parent scopes'"
          :aria-label="showInherited ? 'Hide inherited variables' : 'Show inherited variables'"
          @click="showInherited = !showInherited"
        >
          <Icon name="eye" cls="s16 gl-fill-current gl-button-icon" />
        </button>
      </div>
      <button class="btn gl-button btn-confirm btn-md" @click="openAdd()">
        <span class="gl-button-text">Add variable</span>
      </button>
    </div>

    <Alert v-if="error" variant="danger" title="Error">{{ error }}</Alert>
    <div v-if="loading" class="gl-text-subtle">Loading…</div>
    <Empty v-else-if="!repoRows.length" title="No variables or secrets">
      Add a variable or secret to inject it into every job in this repository.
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
        <tr v-for="r in repoRows" :key="`${r.type}-${r.data.id}`" role="row">
          <td role="cell" data-label="Key">
            <div class="gl-flex gl-items-center gl-gap-2 gl-flex-wrap">
              <span class="gl-font-monospace gl-font-bold">{{ r.data.key }}</span>
              <span v-if="r.data.env" class="gl-badge badge badge-pill badge-danger" :title="`Scoped to ${r.data.env}, which is not a defined environment. Edit or delete it.`"><span class="gl-badge-content">Undefined environment {{ r.data.env }}</span></span>
              <span v-else-if="inheritedKeys.has(r.data.key)" class="gl-badge badge badge-pill badge-info" title="Overrides a variable from a parent scope"><span class="gl-badge-content">Overrides</span></span>
              <span v-if="!r.data.env && overriddenIn(r.data.key)" class="gl-badge badge badge-pill badge-warning"><span class="gl-badge-content">Overridden in {{ overriddenIn(r.data.key) }}</span></span>
            </div>
          </td>
          <td role="cell" data-label="Value">
            <div v-if="r.type === 'secret'" class="gl-flex gl-items-center gl-gap-2">
              <span class="gl-text-subtle gl-font-monospace">••••••••</span>
            </div>
            <div v-else class="gl-flex gl-items-center gl-gap-2">
              <span class="gl-font-monospace gl-text-sm">{{ revealedIds.has(r.data.id) ? (r.data as ScopeVar).value : '••••••••' }}</span>
              <button class="btn gl-button btn-default btn-sm btn-icon"
                :title="revealedIds.has(r.data.id) ? 'Hide value' : 'Reveal value'"
                :aria-label="revealedIds.has(r.data.id) ? 'Hide value' : 'Reveal value'"
                @click="toggleReveal(r.data.id)">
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
              <span v-else class="gl-badge badge badge-pill badge-neutral"><span class="gl-badge-content">Variable</span></span>
            </div>
          </td>
          <td role="cell" data-label="Actions">
            <div class="gl-flex gl-justify-end gl-gap-2">
              <button class="btn gl-button btn-default btn-sm btn-icon" title="Edit" aria-label="Edit" @click="openEdit(r)">
                <Icon name="pencil" cls="s16 gl-fill-current gl-button-icon" />
              </button>
              <button class="btn gl-button btn-danger btn-sm btn-danger-secondary btn-icon" title="Delete" aria-label="Delete" @click="remove(r)">
                <Icon name="remove" cls="s16 gl-fill-current gl-button-icon" />
              </button>
            </div>
          </td>
        </tr>
      </tbody>
    </table>
    <!-- Inherited variables -->
    <template v-if="showInherited && inherited.length">
      <div v-for="(group, gi) in inherited" :key="group.crumb" class="gl-mt-6">
        <div class="gl-flex gl-items-center gl-gap-2 gl-mb-3">
          <span class="gl-text-subtle gl-text-sm">Inherited from</span>
          <span class="gl-font-monospace gl-font-bold gl-text-sm">{{ group.crumb }}</span>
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
            <tr v-for="v in group.vars" :key="`ivar-${v.id}`" role="row" :style="overrider(gi, v.key) ? 'opacity:.5' : ''">
              <td role="cell" data-label="Key">
                <div class="gl-flex gl-items-center gl-gap-2">
                  <span class="gl-font-monospace gl-font-bold" :style="overrider(gi, v.key) ? 'text-decoration:line-through' : ''">{{ v.key }}</span>
                  <span v-if="overrider(gi, v.key)" class="gl-badge badge badge-pill badge-warning"><span class="gl-badge-content">Overridden by {{ overrider(gi, v.key) }}</span></span>
                  <span v-if="!overrider(gi, v.key) && overriddenIn(v.key)" class="gl-badge badge badge-pill badge-info"><span class="gl-badge-content">Overridden in {{ overriddenIn(v.key) }}</span></span>
                </div>
              </td>
              <td role="cell" data-label="Value"><div class="gl-font-monospace gl-text-sm gl-text-subtle">{{ v.value }}</div></td>
              <td role="cell" data-label="Type"><div><span class="gl-badge badge badge-pill badge-neutral"><span class="gl-badge-content">Variable</span></span></div></td>
            </tr>
            <tr v-for="s in group.secrets" :key="`isec-${s.id}`" role="row" :style="overrider(gi, s.key) ? 'opacity:.5' : ''">
              <td role="cell" data-label="Key">
                <div class="gl-flex gl-items-center gl-gap-2">
                  <span class="gl-font-monospace gl-font-bold" :style="overrider(gi, s.key) ? 'text-decoration:line-through' : ''">{{ s.key }}</span>
                  <span v-if="overrider(gi, s.key)" class="gl-badge badge badge-pill badge-warning"><span class="gl-badge-content">Overridden by {{ overrider(gi, s.key) }}</span></span>
                  <span v-if="!overrider(gi, s.key) && overriddenIn(s.key)" class="gl-badge badge badge-pill badge-info"><span class="gl-badge-content">Overridden in {{ overriddenIn(s.key) }}</span></span>
                </div>
              </td>
              <td role="cell" data-label="Value"><div class="gl-text-subtle">••••••••</div></td>
              <td role="cell" data-label="Type"><div><span class="gl-badge badge badge-pill badge-warning"><Icon name="lock" cls="s14 gl-badge-icon gl-badge-icon-optically-aligned" /><span class="gl-badge-content">Secret</span></span></div></td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
  </template>

  <template v-if="tab === 'settings'">
    <ForkPolicy :forge="forge" :org="org" :repo="repo" />
    <TriggerTokens :forge="forge" :org="org" :repo="repo" />
  </template>

  <!-- Environments tab -->
  <template v-if="tab === 'environments'">
    <div class="gl-flex gl-items-center gl-justify-between gl-mb-5">
      <p class="gl-text-subtle gl-m-0">Environments match the <code>environment:</code> name of a job. Variables scoped to an environment apply only to those jobs.</p>
      <button class="btn gl-button btn-confirm btn-md" @click="openEnv()">
        <span class="gl-button-text">Add environment</span>
      </button>
    </div>

    <Alert v-if="envError" variant="danger" title="Error">{{ envError }}</Alert>
    <Empty v-if="!envs.length" title="No environments yet">
      Create an environment such as <code>staging</code> or <code>production</code> to give jobs with that <code>environment:</code> their own variables and secrets.
    </Empty>

    <table v-else role="table" class="table b-table gl-table b-table-fixed b-table-stacked-md">
      <thead role="rowgroup">
        <tr role="row">
          <th role="columnheader" style="width:220px"><div>Name</div></th>
          <th role="columnheader"><div>Description</div></th>
          <th role="columnheader" style="width:120px"><div>Variables</div></th>
          <th role="columnheader" style="width:100px"><div class="gl-block gl-text-right">Actions</div></th>
        </tr>
      </thead>
      <tbody role="rowgroup">
        <template v-for="e in envs" :key="e.id">
          <tr role="row">
            <td role="cell" data-label="Name">
              <div class="gl-flex gl-items-center gl-gap-2">
                <button class="btn gl-button btn-default btn-sm btn-icon"
                  :title="expanded.has(e.id) ? 'Collapse variables' : 'Expand variables'"
                  :aria-label="expanded.has(e.id) ? 'Collapse variables' : 'Expand variables'"
                  :aria-expanded="expanded.has(e.id)"
                  @click="toggleEnv(e.id)">
                  <Icon :name="expanded.has(e.id) ? 'chevron-down' : 'chevron-right'" cls="s16 gl-fill-current gl-button-icon" />
                </button>
                <span class="gl-font-monospace gl-font-bold">{{ e.name }}</span>
              </div>
            </td>
            <td role="cell" data-label="Description"><div :class="{ 'gl-text-subtle': !e.description }">{{ e.description || 'No description' }}</div></td>
            <td role="cell" data-label="Variables"><div>{{ envRows(e.name).length }}</div></td>
            <td role="cell" data-label="Actions">
              <div class="gl-flex gl-justify-end gl-gap-2">
                <button class="btn gl-button btn-default btn-sm btn-icon" title="Edit" aria-label="Edit" @click="openEnv(e)">
                  <Icon name="pencil" cls="s16 gl-fill-current gl-button-icon" />
                </button>
                <button class="btn gl-button btn-danger btn-sm btn-danger-secondary btn-icon" title="Delete" aria-label="Delete" @click="removeEnv(e)">
                  <Icon name="remove" cls="s16 gl-fill-current gl-button-icon" />
                </button>
              </div>
            </td>
          </tr>
          <tr v-if="expanded.has(e.id)" role="row">
            <td role="cell" colspan="4" class="gl-bg-subtle">
              <div class="gl-flex gl-items-center gl-justify-between gl-mb-3">
                <span class="gl-text-subtle gl-text-sm">Only jobs with <code>environment: {{ e.name }}</code> receive these. They override repository and inherited values with the same key.</span>
                <button class="btn gl-button btn-default btn-sm" @click="openAdd(e.name)"><span class="gl-button-text">Add variable</span></button>
              </div>
              <div v-if="!envRows(e.name).length" class="gl-text-subtle gl-text-sm">No variables in this environment.</div>
              <table v-else role="table" class="table b-table gl-table b-table-fixed b-table-stacked-md gl-m-0">
                <thead role="rowgroup">
                  <tr role="row">
                    <th role="columnheader" style="width:220px"><div>Key</div></th>
                    <th role="columnheader"><div>Value</div></th>
                    <th role="columnheader" style="width:80px"><div>Type</div></th>
                    <th role="columnheader" style="width:100px"><div class="gl-block gl-text-right">Actions</div></th>
                  </tr>
                </thead>
                <tbody role="rowgroup">
                  <tr v-for="r in envRows(e.name)" :key="`${r.type}-${r.data.id}`" role="row">
                    <td role="cell" data-label="Key">
                      <div class="gl-flex gl-items-center gl-gap-2 gl-flex-wrap">
                        <span class="gl-font-monospace gl-font-bold">{{ r.data.key }}</span>
                        <span v-if="repoKeys.has(r.data.key)" class="gl-badge badge badge-pill badge-info" title="Replaces the repository value in this environment"><span class="gl-badge-content">Overrides repository</span></span>
                        <span v-else-if="inheritedKeys.has(r.data.key)" class="gl-badge badge badge-pill badge-info" title="Replaces a value from a parent scope in this environment"><span class="gl-badge-content">Overrides</span></span>
                      </div>
                    </td>
                    <td role="cell" data-label="Value">
                      <div v-if="r.type === 'secret'"><span class="gl-text-subtle gl-font-monospace">••••••••</span></div>
                      <div v-else class="gl-flex gl-items-center gl-gap-2">
                        <span class="gl-font-monospace gl-text-sm">{{ revealedIds.has(r.data.id) ? (r.data as ScopeVar).value : '••••••••' }}</span>
                        <button class="btn gl-button btn-default btn-sm btn-icon"
                          :title="revealedIds.has(r.data.id) ? 'Hide value' : 'Reveal value'"
                          :aria-label="revealedIds.has(r.data.id) ? 'Hide value' : 'Reveal value'"
                          @click="toggleReveal(r.data.id)">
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
                        <span v-else class="gl-badge badge badge-pill badge-neutral"><span class="gl-badge-content">Variable</span></span>
                      </div>
                    </td>
                    <td role="cell" data-label="Actions">
                      <div class="gl-flex gl-justify-end gl-gap-2">
                        <button class="btn gl-button btn-default btn-sm btn-icon" title="Edit" aria-label="Edit" @click="openEdit(r)">
                          <Icon name="pencil" cls="s16 gl-fill-current gl-button-icon" />
                        </button>
                        <button class="btn gl-button btn-danger btn-sm btn-danger-secondary btn-icon" title="Delete" aria-label="Delete" @click="remove(r)">
                          <Icon name="remove" cls="s16 gl-fill-current gl-button-icon" />
                        </button>
                      </div>
                    </td>
                  </tr>
                </tbody>
              </table>
            </td>
          </tr>
        </template>
      </tbody>
    </table>
  </template>

  <Teleport to="body">
    <div v-if="envModal" class="modal" role="dialog" style="display:block;background:rgba(0,0,0,.5)" @click.self="envModal = null">
      <div class="modal-dialog" role="document">
        <div class="modal-content">
          <div class="modal-header">
            <h4 class="modal-title">{{ envModal.id ? 'Edit' : 'Add' }} environment</h4>
            <button type="button" class="close" aria-label="Close" @click="envModal = null"><span aria-hidden="true">&times;</span></button>
          </div>
          <form @submit.prevent="saveEnv">
            <div class="modal-body" style="display:flex;flex-direction:column;gap:1.25rem">
              <div class="form-group gl-form-group gl-m-0">
                <label class="d-block col-form-label gl-pt-0" for="env-name">Name</label>
                <input id="env-name" v-model="envModal.name" type="text" class="gl-form-input form-control gl-font-monospace" placeholder="production" required autofocus :readonly="!!envModal.id" />
                <small class="form-text gl-text-subtle">Case-sensitive. Must equal the job's <code>environment:</code> name.</small>
              </div>
              <div class="form-group gl-form-group gl-m-0">
                <label class="d-block col-form-label gl-pt-0" for="env-desc">Description</label>
                <textarea id="env-desc" v-model="envModal.description" class="gl-form-input form-control" rows="3" style="resize:vertical" />
              </div>
              <Alert v-if="envSaveError" variant="danger" title="Could not save">{{ envSaveError }}</Alert>
            </div>
            <div class="modal-footer">
              <button type="button" class="btn gl-button btn-default btn-md" @click="envModal = null"><span class="gl-button-text">Cancel</span></button>
              <button type="submit" class="btn gl-button btn-confirm btn-md" :disabled="envSaving">
                <span class="gl-button-text">{{ envSaving ? 'Saving…' : (envModal.id ? 'Save changes' : 'Add environment') }}</span>
              </button>
            </div>
          </form>
        </div>
      </div>
    </div>
  </Teleport>

  <VarModal v-model="modal" :scope-params="scopeParams" @saved="load(); loadInheritedKeys(); loadInherited()" />
</template>
