<script setup lang="ts">
import type { Job, Pipeline } from '../api.ts';
import { ago, hms, stamp, startsIn, words } from '../format.ts';
import Avatar from './Avatar.vue';
import CiIcon from './CiIcon.vue';
import Icon from './Icon.vue';
import RepoName from './RepoName.vue';
import Sha from './Sha.vue';

// showRepo adds a Repository column for lists that span repositories.
// canWrite on a row shows the run now and cancel buttons of its scheduled job.
defineProps<{ rows: { job: Job; pipeline: Pipeline; canWrite?: boolean }[]; showRepo?: boolean }>();
defineEmits<{ act: [path: string] }>();
</script>

<template>
  <table role="table" class="table b-table gl-table b-table-fixed b-table-stacked-md gl-table-no-top-border">
    <thead role="rowgroup">
      <tr role="row">
        <th role="columnheader"><div class="gl-flex"><span>Status</span></div></th>
        <th role="columnheader"><div class="gl-flex"><span>Job</span></div></th>
        <th role="columnheader"><div class="gl-flex"><span>Pipeline</span></div></th>
        <th v-if="showRepo" role="columnheader"><div class="gl-flex"><span>Repository</span></div></th>
        <th role="columnheader"><div class="gl-flex"><span>Image</span></div></th>
        <th v-if="rows.some((r) => r.job.status === 'scheduled')" role="columnheader"><div class="gl-flex gl-justify-end"><span>Actions</span></div></th>
      </tr>
    </thead>
    <tbody role="rowgroup">
      <tr v-for="{ job: j, pipeline: p, canWrite } in rows" :key="j.id" role="row">
        <td role="cell" data-label="Status">
          <div>
            <CiIcon :status="j.status" :to="`/jobs/${j.id}`" text />
            <div class="gl-ml-1 gl-mt-2 gl-text-sm gl-text-subtle">
              <div v-if="j.status === 'scheduled' && j.run_at"><Icon name="timer" cls="s12 gl-fill-icon-subtle" /> starts in {{ startsIn(j.run_at) }}</div>
              <div v-if="j.started"><Icon name="timer" cls="s12 gl-fill-icon-subtle" /> {{ hms(j.duration) }}</div>
              <div v-if="j.finished"><Icon name="calendar" cls="s12 gl-fill-icon-subtle" /> <time :title="stamp(j.finished)">{{ ago(j.finished) }}</time></div>
            </div>
          </div>
        </td>
        <th role="rowheader" data-label="Job">
          <div>
            <div class="-gl-mx-3 -gl-mb-2 -gl-mt-3 gl-truncate gl-p-3 gl-font-normal">
              <RouterLink :to="`/jobs/${j.id}`" class="gl-link"><span class="gl-truncate">#{{ j.id }}: {{ j.name }}</span></RouterLink>
            </div>
            <div class="gl-mt-1 gl-flex gl-items-center gl-justify-end gl-text-subtle @md/panel:gl-justify-start">
              <div class="gl-max-w-26 gl-truncate gl-rounded-base gl-bg-strong gl-px-2">
                <Icon :name="p.tag ? 'tag' : 'fork'" cls="s12 gl-fill-icon-subtle" /> <span class="gl-font-monospace gl-text-sm gl-text-subtle">{{ p.ref }}</span>
              </div>
              <div class="gl-ml-2 gl-flex gl-items-center gl-rounded-base gl-bg-strong gl-px-2">
                <Icon name="commit" cls="s12 gl-fill-icon-subtle gl-mx-2" />
                <Sha :sha="p.sha" :url="p.commit_url" cls="gl-font-monospace gl-text-sm gl-text-subtle hover:gl-text-subtle" />
              </div>
            </div>
            <div v-if="j.failure_reason" class="gl-mt-2 gl-flex">
              <span class="gl-inline-flex gl-items-center gl-gap-1 gl-rounded-base gl-bg-red-50 gl-px-2">
                <Icon name="error" cls="s12 gl-fill-icon-danger" /><span class="gl-text-sm gl-text-danger">{{ words(j.failure_reason) }}</span>
              </span>
            </div>
          </div>
        </th>
        <td role="cell" data-label="Pipeline">
          <div>
            <div class="-gl-mx-3 -gl-mt-3 gl-p-3">
              <RouterLink :to="`/pipelines/${p.id}`" class="gl-link gl-truncate">#{{ p.id }}</RouterLink>
              <span v-if="p.author" class="gl-ml-3 gl-inline-flex gl-items-center gl-gap-2 gl-text-subtle"><span>created by</span><Avatar :author="p.author" :size="16" /></span>
            </div>
            <div class="gl-mt-1 gl-truncate gl-text-sm gl-text-subtle"><span>Stage: {{ j.stage }}</span></div>
          </div>
        </td>
        <td v-if="showRepo" role="cell" data-label="Repository"><RepoName :forge="p.forge" :repo="p.repo" :url="p.repo_url" /></td>
        <td role="cell" data-label="Image"><div class="gl-truncate gl-font-monospace gl-text-sm gl-text-subtle">{{ j.image }}</div></td>
        <td v-if="rows.some((r) => r.job.status === 'scheduled')" role="cell" data-label="Actions">
          <div v-if="canWrite && j.status === 'scheduled'" class="gl-flex gl-justify-end gl-gap-2">
            <button type="button" :title="`Run ${j.name} now`" :aria-label="`Run ${j.name} now`" class="btn gl-button btn-default btn-sm btn-icon" @click="$emit('act', `/jobs/${j.id}/play`)">
              <Icon name="play" cls="s16 gl-fill-current gl-button-icon" />
            </button>
            <button type="button" :title="`Cancel ${j.name}`" :aria-label="`Cancel ${j.name}`" class="btn gl-button btn-default btn-sm btn-icon" @click="$emit('act', `/jobs/${j.id}/cancel`)">
              <Icon name="cancel" cls="s16 gl-fill-current gl-button-icon" />
            </button>
          </div>
        </td>
      </tr>
    </tbody>
  </table>
</template>
