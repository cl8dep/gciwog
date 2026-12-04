<script setup lang="ts">
import { ref } from 'vue';
import { post, type CreatedRunner } from '../api.ts';
import Alert from '../components/Alert.vue';
import Heading from '../components/Heading.vue';

const name = ref('');
const tags = ref('');
const untagged = ref(true);
const failed = ref('');
const created = ref<CreatedRunner>();

async function submit() {
  failed.value = '';
  try {
    const res = await post('/runners', { name: name.value, tags: tags.value.split(','), run_untagged: untagged.value });
    created.value = await res.json();
  } catch (e) {
    failed.value = (e as Error).message;
  }
}
</script>

<template>
  <template v-if="created">
    <Heading title="Register runner" />
    <Alert variant="success">Runner <strong>{{ created.name }}</strong> created. Its token is shown only once: copy it now.</Alert>
    <h2 class="gl-heading-2">Step 1</h2>
    <p>On the machine that will run the jobs, with <a class="gl-link" href="https://docs.gitlab.com/runner/install/">GitLab Runner installed</a>, register it against this server:</p>
    <pre class="code gl-p-4 gl-rounded-base gl-whitespace-pre-wrap gl-break-all">gitlab-runner register --non-interactive --url {{ created.url }} --token {{ created.token }} --executor docker --docker-image alpine:latest --name {{ created.name }}</pre>
    <p class="gl-text-subtle">The token is stored as a hash: if it gets lost, delete this runner and create a new one.</p>
    <h2 class="gl-heading-2">Step 2</h2>
    <p>Start it with <code>gitlab-runner run</code>, or as a service. It shows as online in <RouterLink class="gl-link" to="/admin/runners">Runners</RouterLink> after its first request.</p>
  </template>
  <template v-else>
    <Heading title="New runner" />
    <form class="gl-max-w-80" @submit.prevent="submit">
      <Alert v-if="failed" variant="danger">{{ failed }}</Alert>
      <fieldset class="form-group gl-form-group">
        <label class="d-block col-form-label" for="runner-name">Name</label>
        <input id="runner-name" v-model="name" type="text" required class="gl-form-input form-control" placeholder="build-box-1" />
        <small class="form-text gl-text-subtle">Shown in this list and in job logs.</small>
      </fieldset>
      <fieldset class="form-group gl-form-group">
        <label class="d-block col-form-label" for="runner-tags">Tags</label>
        <input id="runner-tags" v-model="tags" type="text" class="gl-form-input form-control" placeholder="docker, linux" />
        <small class="form-text gl-text-subtle">Separate multiple tags with a comma. For example, <code>macos, shared</code>.</small>
      </fieldset>
      <div class="gl-form-checkbox custom-control custom-checkbox gl-mb-5">
        <input id="runner-untagged" v-model="untagged" type="checkbox" class="custom-control-input" />
        <label class="custom-control-label" for="runner-untagged">
          <span>Run untagged jobs</span>
          <p class="help-block gl-text-subtle">Use the runner for jobs without tags, in addition to tagged jobs.</p>
        </label>
      </div>
      <div class="gl-flex gl-gap-3">
        <button type="submit" class="btn gl-button btn-confirm btn-md"><span class="gl-button-text">Create runner</span></button>
        <RouterLink to="/admin/runners" class="btn gl-button btn-default btn-md"><span class="gl-button-text">Cancel</span></RouterLink>
      </div>
    </form>
  </template>
</template>
