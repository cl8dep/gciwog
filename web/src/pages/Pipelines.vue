<script setup lang="ts">
import { ref, watch } from 'vue';
import { useRoute } from 'vue-router';
import { HttpError, list, type Pipeline } from '../api.ts';
import Avatar from '../components/Avatar.vue';
import CiIcon from '../components/CiIcon.vue';
import Empty from '../components/Empty.vue';
import Heading from '../components/Heading.vue';
import Icon from '../components/Icon.vue';
import Pager from '../components/Pager.vue';
import Sha from '../components/Sha.vue';
import Tabs from '../components/Tabs.vue';
import { active, ago, hms, label, stamp } from '../format.ts';
import { useTicker } from '../now.ts';
import RepoName from '../components/RepoName.vue';
import { useEvents } from '../useEvents.ts';

const PER_PAGE = 20;
const route = useRoute();
const pipelines = ref<Pipeline[]>([]);
const total = ref(0);
const error = ref<HttpError | null>(null);
const loaded = ref(false);
useTicker(() => pipelines.value.some((p) => active(p.status)));

async function load() {
  try {
    const { items, total: t } = await list<Pipeline>('/pipelines', {
      scope: (route.query.scope as string) || 'all',
      page: Number(route.query.page) || 1,
      per_page: PER_PAGE,
    });
    pipelines.value = items;
    total.value = t;
    error.value = null;
    loaded.value = true;
  } catch (e) {
    if (e instanceof HttpError) error.value = e;
  }
}

watch(() => route.query, load, { immediate: true });

useEvents('pipeline', (data) => {
  const ev = data as { id: number; status: string };
  const p = pipelines.value.find((p) => p.id === ev.id);
  if (p) {
    p.status = ev.status;
  } else {
    // New pipeline: reload the list to get full data.
    load();
  }
});
</script>

<template>
  <Heading title="Pipelines">
    <template #actions>
      <RouterLink to="/pipelines/new" class="btn gl-button btn-confirm btn-md"><span class="gl-button-text">Run pipeline</span></RouterLink>
    </template>
  </Heading>
  <Tabs param="scope" :tabs="[['all', 'All'], ['finished', 'Finished'], ['branches', 'Branches'], ['tags', 'Tags']]" :count="loaded ? total : undefined" />
  <p v-if="error" class="gl-mt-5 gl-text-danger">{{ error.message }}</p>
  <Empty v-else-if="loaded && !pipelines.length" title="No pipelines yet">
    Push to a repository where the app is installed and its <code>.gitlab-ci.yml</code> (or <code>gciwog/pipeline.yml</code>) will run here.
  </Empty>
  <table v-else-if="loaded" role="table" class="table b-table gl-table b-table-fixed b-table-stacked-md">
    <thead role="rowgroup">
      <tr role="row">
        <th role="columnheader"><div>Status</div></th>
        <th role="columnheader"><div>Pipeline</div></th>
        <th role="columnheader"><div>Repository</div></th>
        <th role="columnheader"><div>Created by</div></th>
        <th role="columnheader"><div>Stages</div></th>
      </tr>
    </thead>
    <tbody role="rowgroup">
      <tr v-for="p in pipelines" :key="p.id" role="row" class="!gl-border-b">
        <td role="cell" class="!gl-border-none" data-label="Status">
          <div>
            <div class="gl-mb-2"><CiIcon :status="p.status" :to="`/pipelines/${p.id}`" text /></div>
            <div class="gl-text-sm gl-text-subtle">
              <p v-if="p.duration" class="gl-mb-0 gl-whitespace-nowrap"><Icon name="timer" cls="s12 gl-fill-icon-subtle gl-mr-2" /> {{ hms(p.duration) }}</p>
              <p class="gl-mb-0 gl-whitespace-nowrap"><Icon name="calendar" cls="s12 gl-fill-icon-subtle gl-mr-2" /> <time :title="stamp(p.created)">{{ ago(p.created) }}</time></p>
            </div>
          </div>
        </td>
        <td role="cell" class="!gl-border-none" data-label="Pipeline">
          <div>
            <RouterLink :to="`/pipelines/${p.id}`" class="gl-link gl-mb-2 gl-block gl-truncate">#{{ p.id }}</RouterLink>
            <div class="gl-mb-2">
              <RouterLink :to="`/pipelines/${p.id}`" class="gl-link gl-mb-2 gl-block gl-truncate">{{ p.title }}</RouterLink>
              <div class="gl-flex gl-flex-wrap gl-items-center gl-gap-3">
                <div class="gl-inline-flex gl-items-center gl-gap-1 gl-rounded-base gl-bg-strong gl-px-2">
                  <Icon :name="p.tag ? 'tag' : 'branch'" cls="s12 gl-fill-icon-subtle" />
                  <span class="gl-font-monospace gl-text-sm gl-text-subtle">{{ p.ref }}</span>
                </div>
                <div class="gl-inline-flex gl-items-center gl-gap-1 gl-rounded-base gl-bg-strong gl-px-2">
                  <Icon name="commit" cls="s12 gl-fill-icon-subtle" />
                  <Sha :sha="p.sha" :url="p.commit_url" cls="gl-font-monospace gl-text-sm gl-text-subtle hover:gl-text-subtle" />
                </div>
                <a
                  v-if="p.merge_request"
                  :href="p.merge_request.url"
                  :title="`Merge request !${p.merge_request.iid}: ${p.merge_request.title}, into ${p.merge_request.target_branch}`"
                  class="gl-inline-flex gl-items-center gl-gap-1 gl-rounded-base gl-bg-strong gl-px-2 !gl-no-underline"
                >
                  <Icon name="merge-request" cls="s12 gl-fill-icon-subtle" />
                  <span class="gl-font-monospace gl-text-sm gl-text-subtle">!{{ p.merge_request.iid }}</span>
                </a>
                <span v-if="p.fork" class="gl-inline-flex gl-items-center gl-gap-1 gl-rounded-base gl-px-2 gl-bg-strong" :title="`From the fork ${p.fork}`">
                  <Icon name="fork" cls="s12 gl-fill-icon-subtle" /><span class="gl-text-sm gl-text-subtle">fork</span>
                </span>
                <span v-if="p.source === 'parent_pipeline'" class="gl-inline-flex gl-items-center gl-gap-1 gl-rounded-base gl-px-2 gl-bg-strong" title="Started by a trigger job of a pipeline in the same project">
                  <Icon name="file-tree" cls="s12 gl-fill-icon-subtle" /><span class="gl-text-sm gl-text-subtle">child</span>
                </span>
                <span v-else-if="p.source === 'pipeline'" class="gl-inline-flex gl-items-center gl-gap-1 gl-rounded-base gl-px-2 gl-bg-strong" title="Started by a trigger job of a pipeline in another project">
                  <Icon name="external-link" cls="s12 gl-fill-icon-subtle" /><span class="gl-text-sm gl-text-subtle">downstream</span>
                </span>
                <span v-else-if="p.source === 'web'" class="gl-inline-flex gl-items-center gl-gap-1 gl-rounded-base gl-px-2 gl-bg-strong" title="Run by hand from gciwog">
                  <Icon name="play" cls="s12 gl-fill-icon-subtle" /><span class="gl-text-sm gl-text-subtle">manual</span>
                </span>
                <span v-if="p.error" class="gl-inline-flex gl-items-center gl-gap-1 gl-rounded-base gl-px-2 gl-bg-red-50" :title="p.error">
                  <Icon name="error" cls="s12 gl-fill-icon-danger" /><span class="gl-text-sm gl-text-danger">yaml invalid</span>
                </span>
              </div>
            </div>
          </div>
        </td>
        <td role="cell" class="!gl-border-none" data-label="Repository">
          <RepoName :forge="p.forge" :repo="p.repo" :url="p.repo_url" />
        </td>
        <td role="cell" class="!gl-border-none @max-md/panel:!gl-hidden" data-label="Created by">
          <div><div v-if="p.author" class="pipeline-triggerer gl-ml-3"><Avatar :author="p.author" :size="32" /></div></div>
        </td>
        <td role="cell" class="!gl-border-none" data-label="Stages">
          <div>
            <div v-for="s in p.stages" :key="s.name" class="pipeline-mini-graph-stage-container gl-my-1 gl-mr-2 gl-inline-flex gl-align-middle">
              <RouterLink :to="`/pipelines/${p.id}`" class="btn gl-button btn-link btn-md !gl-rounded-full" :title="`${s.name}: ${label(s.status)}`">
                <span class="gl-button-text"><CiIcon :status="s.status" /></span>
              </RouterLink>
            </div>
          </div>
        </td>
      </tr>
    </tbody>
  </table>
  <Pager :total="total" :per-page="PER_PAGE" />
</template>
