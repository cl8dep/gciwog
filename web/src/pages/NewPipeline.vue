<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { get, post, type PipelineRef, type RunRepo, type RunVariable } from '../api.ts';
import Alert from '../components/Alert.vue';
import Empty from '../components/Empty.vue';
import Heading from '../components/Heading.vue';
import Icon from '../components/Icon.vue';

const route = useRoute();
const router = useRouter();

const repos = ref<RunRepo[] | null>(null);
const repo = ref(''); // "forge|owner/name"
const kind = ref<'branch' | 'tag'>('branch');
const refName = ref('');
// Prefilled rows come from the file and keep their description and options; added rows have neither.
interface Row { key: string; value: string; description?: string; options?: string[]; added?: boolean }
const rows = ref<Row[]>([]);
const formError = ref('');
const failed = ref('');
const running = ref(false);

const selected = computed(() => {
  const [forge, name] = repo.value.split('|');
  return name ? { forge, repo: name } : null;
});

get<RunRepo[]>('/run/repos').then((r) => {
  repos.value = r;
  const want = `${route.query.forge}|${route.query.repo}`;
  repo.value = r.some((x) => `${x.forge}|${x.repo}` === want) ? want : r.length ? `${r[0].forge}|${r[0].repo}` : '';
});

let timer: ReturnType<typeof setTimeout> | undefined;
let seq = 0;
async function loadVariables() {
  const s = selected.value;
  if (!s) return;
  const mine = ++seq; // a slower earlier answer must not overwrite a newer one
  formError.value = '';
  const q = new URLSearchParams({ forge: s.forge, repo: s.repo, ref: refName.value, tag: String(kind.value === 'tag') });
  try {
    const vars = await get<RunVariable[]>(`/run/variables?${q}`);
    if (mine !== seq) return;
    const typed = new Map(rows.value.map((r) => [r.key, r.value]));
    rows.value = [
      ...vars.map((v) => ({ ...v, value: typed.has(v.key) && (!v.options || v.options.includes(typed.get(v.key)!)) ? typed.get(v.key)! : v.value })),
      ...rows.value.filter((r) => r.added && !vars.some((v) => v.key === r.key)),
    ];
  } catch (e) {
    if (mine === seq) formError.value = (e as Error).message;
  }
}
watch([repo, kind], loadVariables);
watch(refName, () => {
  clearTimeout(timer);
  timer = setTimeout(loadVariables, 400);
});

function addRow() {
  rows.value.push({ key: '', value: '', added: true });
}

async function submit() {
  const s = selected.value;
  if (!s) return;
  failed.value = '';
  running.value = true;
  try {
    const res = await post('/pipelines', {
      forge: s.forge, repo: s.repo, ref: refName.value, tag: kind.value === 'tag',
      variables: rows.value.filter((r) => r.key.trim()).map((r) => ({ key: r.key.trim(), value: r.value })),
    });
    const p: PipelineRef = await res.json();
    router.push(`/pipelines/${p.id}`);
  } catch (e) {
    failed.value = (e as Error).message;
  } finally {
    running.value = false;
  }
}
</script>

<template>
  <Heading title="Run pipeline" />
  <p v-if="repos === null" class="gl-text-subtle">Loading…</p>
  <Empty v-else-if="!repos.length" title="No repositories to run">
    You need write access to a repository that has sent gciwog at least one webhook.
  </Empty>
  <form v-else class="gl-max-w-80" @submit.prevent="submit">
    <Alert v-if="failed" variant="danger" title="The pipeline could not start">{{ failed }}</Alert>
    <fieldset class="form-group gl-form-group">
      <label class="d-block col-form-label" for="run-repo">Repository</label>
      <select id="run-repo" v-model="repo" class="gl-form-select custom-select">
        <option v-for="r in repos" :key="`${r.forge}|${r.repo}`" :value="`${r.forge}|${r.repo}`">{{ r.repo }} ({{ r.forge }})</option>
      </select>
    </fieldset>
    <fieldset class="form-group gl-form-group">
      <legend class="d-block col-form-label gl-pt-0">Run for</legend>
      <div class="gl-flex gl-gap-4 gl-mb-3">
        <div class="gl-form-radio custom-control custom-radio">
          <input id="run-branch" v-model="kind" type="radio" value="branch" class="custom-control-input" />
          <label class="custom-control-label" for="run-branch">Branch</label>
        </div>
        <div class="gl-form-radio custom-control custom-radio">
          <input id="run-tag" v-model="kind" type="radio" value="tag" class="custom-control-input" />
          <label class="custom-control-label" for="run-tag">Tag</label>
        </div>
      </div>
      <input v-model="refName" type="text" class="gl-form-input form-control gl-font-monospace" :aria-label="kind === 'tag' ? 'Tag name' : 'Branch name'"
        :placeholder="kind === 'tag' ? 'v1.0.0' : 'Default branch'" :required="kind === 'tag'" />
    </fieldset>
    <fieldset class="form-group gl-form-group">
      <legend class="d-block col-form-label gl-pt-0">Variables</legend>
      <p class="gl-text-subtle gl-text-sm gl-mt-0">They override the file's variables and those set by admins, for this pipeline only.</p>
      <Alert v-if="formError" variant="warning" title="Could not read the pipeline's variables">{{ formError }}</Alert>
      <div v-for="(r, i) in rows" :key="i" class="gl-mb-4">
        <div class="gl-flex gl-gap-3 gl-items-start">
          <input v-model="r.key" type="text" class="gl-form-input form-control gl-font-monospace" style="max-width:14rem" placeholder="KEY" :aria-label="`Variable ${i + 1} key`" :readonly="!r.added" />
          <select v-if="r.options" v-model="r.value" class="gl-form-select custom-select" :aria-label="`${r.key} value`">
            <option v-for="o in r.options" :key="o" :value="o">{{ o }}</option>
          </select>
          <input v-else v-model="r.value" type="text" class="gl-form-input form-control" placeholder="value" :aria-label="`${r.key || `Variable ${i + 1}`} value`" />
          <button type="button" class="btn gl-button btn-default btn-md btn-icon" title="Remove variable" aria-label="Remove variable" @click="rows.splice(i, 1)">
            <Icon name="remove" cls="s16 gl-fill-current gl-button-icon" />
          </button>
        </div>
        <small v-if="r.description" class="form-text gl-text-subtle">{{ r.description }}</small>
      </div>
      <button type="button" class="btn gl-button btn-default btn-sm" @click="addRow"><span class="gl-button-text">Add variable</span></button>
    </fieldset>
    <div class="gl-flex gl-gap-3">
      <button type="submit" class="btn gl-button btn-confirm btn-md" :disabled="running || !selected">
        <span class="gl-button-text">{{ running ? 'Starting…' : 'Run pipeline' }}</span>
      </button>
      <RouterLink to="/" class="btn gl-button btn-default btn-md"><span class="gl-button-text">Cancel</span></RouterLink>
    </div>
  </form>
</template>
