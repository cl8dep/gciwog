<script setup lang="ts">
import { computed, ref, watch } from 'vue';
import { get, put, type ForkPolicy } from '../api.ts';
import Alert from './Alert.vue';

const props = defineProps<{ forge: string; org?: string; repo?: string }>();

const labels: Record<string, string> = {
  never: 'Never run them',
  approval: 'Run after someone with write access approves',
  always: 'Run at once, without variables and secrets',
};
const loaded = ref<ForkPolicy | null>(null);
const choice = ref('');
const failed = ref('');
const saved = ref(false);

const query = computed(() => {
  const q = new URLSearchParams({ forge: props.forge });
  if (props.org) q.set('org', props.org);
  if (props.repo) q.set('repo', props.repo);
  return q.toString();
});
// A forge has no parent: "inherit" there means gciwog's default.
const parent = computed(() => (props.repo ? 'organization' : props.org ? 'forge' : 'default'));

async function load() {
  failed.value = '';
  try {
    loaded.value = await get<ForkPolicy>(`/fork-policy?${query.value}`);
    choice.value = loaded.value.policy;
  } catch (e) {
    failed.value = (e as Error).message;
  }
}
watch(query, load, { immediate: true });

async function save() {
  failed.value = '';
  saved.value = false;
  try {
    await put(`/fork-policy?${query.value}`, { policy: choice.value });
    saved.value = true;
    await load();
  } catch (e) {
    failed.value = (e as Error).message;
  }
}
</script>

<template>
  <section class="gl-max-w-80">
    <h2 class="gl-heading-2">Fork pull requests</h2>
    <p class="gl-text-subtle">
      What a pull request from a fork does. Its code is written by someone outside the repository:
      approved pipelines get this repository's variables and secrets, and the others get none.
    </p>
    <Alert v-if="failed" variant="danger">{{ failed }}</Alert>
    <Alert v-if="saved" variant="success">Saved.</Alert>
    <form v-if="loaded" class="gl-flex gl-items-end gl-gap-3" @submit.prevent="save">
      <fieldset class="form-group gl-form-group gl-mb-0 gl-grow">
        <label class="d-block col-form-label" :for="`fork-policy-${query}`">Pipelines for fork pull requests</label>
        <select :id="`fork-policy-${query}`" v-model="choice" class="gl-form-select custom-select">
          <option value="">Inherit from {{ parent }}: {{ labels[loaded.inherited] }}</option>
          <option v-for="(label, value) in labels" :key="value" :value="value">{{ label }}</option>
        </select>
      </fieldset>
      <button type="submit" class="btn gl-button btn-confirm btn-md gl-shrink-0" :disabled="choice === loaded.policy">
        <span class="gl-button-text">Save</span>
      </button>
    </form>
  </section>
</template>
