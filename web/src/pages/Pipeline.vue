<script setup lang="ts">
import { computed, ref } from 'vue';
import { useRoute } from 'vue-router';
import { get, post, type PipelineDetail } from '../api.ts';
import Alert from '../components/Alert.vue';
import CiIcon from '../components/CiIcon.vue';
import Icon from '../components/Icon.vue';
import JobTable from '../components/JobTable.vue';
import NotFound from './NotFound.vue';
import Sha from '../components/Sha.vue';
import Tabs from '../components/Tabs.vue';
import { active, ago, clock, forgeIcon, label, long, stamp } from '../format.ts';
import { usePoll } from '../poll.ts';

const route = useRoute();
const id = route.params.id as string;
const p = ref<PipelineDetail>();
const failed = ref('');
const rows = computed(() => p.value?.jobs.map((job) => ({ job, pipeline: p.value! })) ?? []);

const { run, error } = usePoll(async () => {
  const data = await get<PipelineDetail>(`/pipelines/${id}`);
  return () => {
    p.value = data;
    return active(data.status) || data.jobs.some((j) => j.downstream && active(j.downstream.status));
  };
});
run();

async function act(path: string) {
  failed.value = '';
  try {
    await post(path);
  } catch (e) {
    failed.value = (e as Error).message;
  }
  run();
}
</script>

<template>
  <NotFound v-if="error?.status === 404" />
  <p v-else-if="error" class="gl-mt-5 gl-text-danger">{{ error.message }}</p>
  <template v-else-if="p">
    <header class="gl-mt-2 gl-flex gl-flex-wrap gl-items-center gl-justify-between gl-gap-y-3 gl-mb-0">
      <div class="gl-flex gl-w-full gl-flex-wrap gl-items-start gl-justify-between gl-gap-x-5 gl-gap-y-3 @md/panel:gl-flex-nowrap">
        <h1 class="gl-heading-1 !gl-m-0">{{ p.title }}</h1>
        <button v-if="p.can_write && active(p.status)" type="button" class="btn gl-button btn-danger btn-md" @click="act(`/pipelines/${p.id}/cancel`)">
          <span class="gl-button-text">Cancel pipeline</span>
        </button>
      </div>
      <div class="gl-w-full gl-text-subtle">
        <div class="gl-mb-3">
          <CiIcon :status="p.status" :to="`/pipelines/${p.id}`" text /> Created <time :title="stamp(p.created)">{{ ago(p.created) }}</time>
          <template v-if="p.author"> by <span class="gl-inline-block gl-font-bold gl-text-default">{{ p.author.name }}</span></template>
          <template v-if="p.finished && !active(p.status)">, finished <time :title="stamp(p.finished)">{{ ago(p.finished) }}</time></template>
        </div>
        <div class="gl-mb-3">
          For commit <Sha :sha="p.sha" :url="p.commit_url" cls="commit-sha-container" /> in <Icon :name="forgeIcon(p.forge)" cls="s16 gl-fill-current gl-align-text-bottom" /> <span class="gl-font-bold gl-text-default">{{ p.repo }}</span>
        </div>
        <div v-if="p.merge_request" class="gl-mb-3">
          Related merge request <a :href="p.merge_request.url" class="gl-link">!{{ p.merge_request.iid }}</a> to merge <span class="ref-container">{{ p.ref }}</span> into
          <span class="ref-container">{{ p.merge_request.target_branch }}</span>
        </div>
        <div v-else class="gl-mb-3">In <span class="ref-container">{{ p.ref }}</span></div>
        <div v-if="p.upstream" class="gl-mb-3">
          {{ p.source === 'parent_pipeline' ? 'Child pipeline of' : 'Triggered by' }}
          <RouterLink :to="`/pipelines/${p.upstream.id}`" class="gl-link">#{{ p.upstream.id }}</RouterLink> in <span class="gl-font-bold gl-text-default">{{ p.upstream.repo }}</span>
        </div>
        <div>
          <div class="gl-inline-block">
            <span class="gl-ml-2"><Icon name="pipeline" cls="s16 gl-fill-current" /> {{ p.job_count }} jobs</span>
            <span v-if="p.duration" class="gl-ml-2"><Icon name="timer" cls="s16 gl-fill-current" /> {{ long(p.duration) }}</span>
          </div>
        </div>
      </div>
    </header>
    <Alert v-if="failed" variant="danger" class="gl-mt-3">{{ failed }}</Alert>
    <Alert v-if="p.error" variant="danger" title="Unable to create pipeline" class="gl-mt-3">
      <pre class="gl-mb-0 gl-whitespace-pre-wrap">{{ p.error }}</pre>
    </Alert>
    <Tabs param="tab" :tabs="[['pipeline', 'Pipeline'], ['jobs', 'Jobs']]" :count="route.query.tab === 'jobs' ? p.jobs.length : undefined">
      <div class="tab-content gl-tab-content">
        <JobTable v-if="route.query.tab === 'jobs'" :rows="rows" />
        <div
          v-else-if="p.jobs.length"
          class="pipeline-graph gl-position-relative gl-flex gl-whitespace-nowrap gl-rounded-lg pipeline-graph-container gl-pipeline-min-h gl-mt-3 gl-items-start gl-overflow-auto gl-bg-subtle gl-pb-8 gl-pt-3"
        >
          <div class="gl-flex gl-flex-wrap @sm/panel:gl-flex-nowrap">
            <div class="pipeline-links-container">
              <div class="gl-relative gl-flex gl-flex-wrap @sm/panel:gl-flex-nowrap">
                <div v-for="s in p.stages" :key="s.name" class="is-stage-view gl-m-5 stage-column gl-relative gl-basis-full">
                  <div class="gl-card ci-card">
                    <div class="gl-card-header gl-px-0 gl-pb-4">
                      <div class="stage-column-title gl-pipeline-job-width gl-relative -gl-mb-2 gl-flex gl-justify-between gl-truncate gl-pl-4 gl-font-bold">
                        <h2 class="gl-m-0 gl-w-17/20 gl-truncate gl-pr-3 gl-text-base gl-leading-reset">{{ s.name }}</h2>
                      </div>
                    </div>
                    <div class="gl-card-body gl-pt-2 gl-pb-0 gl-px-0">
                      <div class="gl-px-2">
                        <div v-for="j in s.jobs" :key="j.id" class="gl-pipeline-job-width gl-relative gl-mb-2 gl-whitespace-normal">
                          <div class="ci-job-component gl-pipeline-job-width gl-flex gl-min-w-30 gl-overflow-hidden">
                            <RouterLink
                              :to="`/jobs/${j.id}`"
                              class="gl-link gl-w-full gl-p-3 gl-border-0 !gl-rounded-base pipeline-job-action !gl-no-underline"
                              :title="`${j.name} - ${label(j.status)}${j.allow_failure ? ' (allowed to fail)' : ''}${j.started ? ` (${clock(j.duration)})` : ''}`"
                            >
                              <div class="gl-flex gl-grow gl-items-center">
                                <CiIcon :status="j.status" />
                                <div class="gl-pipeline-job-width gl-flex gl-flex-col gl-pl-3 gl-pr-3">
                                  <div class="gl-flex gl-items-center"><div class="gl-line-clamp-2 gl-pr-1 gl-text-left gl-leading-normal gl-text-default">{{ j.name }}</div></div>
                                </div>
                              </div>
                            </RouterLink>
                            <RouterLink
                              v-if="j.downstream"
                              :to="`/pipelines/${j.downstream.id}`"
                              :title="`Downstream pipeline #${j.downstream.id}: ${label(j.downstream.status)}`"
                              class="gl-mr-2 gl-flex gl-items-center gl-link"
                            >
                              <CiIcon :status="j.downstream.status" /><span class="gl-ml-1 gl-text-sm">#{{ j.downstream.id }}</span>
                            </RouterLink>
                            <div v-if="p.can_write && j.status === 'manual'" class="gl-mr-2 gl-flex gl-items-center">
                              <button type="button" title="Run" :aria-label="`Run ${j.name}`" class="btn gl-button btn-default btn-sm btn-icon !gl-rounded-full" @click="act(`/jobs/${j.id}/play`)">
                                <Icon name="play" cls="s16 gl-fill-current gl-button-icon" />
                              </button>
                            </div>
                          </div>
                        </div>
                      </div>
                    </div>
                  </div>
                </div>
              </div>
            </div>
          </div>
        </div>
      </div>
    </Tabs>
  </template>
</template>
