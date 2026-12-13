<script setup lang="ts">
import { computed, nextTick, reactive, ref } from 'vue';
import { useRoute } from 'vue-router';
import { get, post, type JobDetail, type Trace } from '../api.ts';
import Alert from '../components/Alert.vue';
import CiIcon from '../components/CiIcon.vue';
import Icon from '../components/Icon.vue';
import NotFound from './NotFound.vue';
import Sha from '../components/Sha.vue';
import { active, ago, clock, fromNow, long, stamp, words } from '../format.ts';
import { ansi, parseSteps } from '../log.ts';
import { usePoll } from '../poll.ts';

const route = useRoute();
const id = route.params.id as string;
const j = ref<JobDetail>();
const failed = ref('');

// The log is read in parts from where the last read ended, so a running job only fetches what is new.
const LOG_CAP = 2 * 1024 * 1024; // cap DOM to 2 MB; older content is discarded
const log = ref('');
let logEnd = 0;
let logStart = 0; // byte offset where log.value starts (> 0 when truncated)
const truncated = computed(() => logStart > 0);
const steps = computed(() => parseSteps(log.value));
const folded = reactive(new Set<string>());
const box = ref<HTMLElement>();
const atBottom = () => !!box.value && box.value.scrollHeight - box.value.scrollTop - box.value.clientHeight < 24;

// readLog reads the log from logEnd to its end, and where that end is.
async function readLog(): Promise<{ text: string; next: number }> {
  let text = '';
  let next = logEnd;
  for (;;) {
    const t = await get<Trace>(`/jobs/${id}/trace?offset=${next}`);
    text += t.content;
    next = t.next;
    if (!t.content || next >= t.size) return { text, next };
  }
}

let first = true;
const { run, error } = usePoll(async () => {
  const data = await get<JobDetail>(`/jobs/${id}`);
  const more = data.log_expired ? { text: '', next: logEnd } : await readLog();
  return () => {
    const follow = atBottom();
    j.value = data;
    log.value += more.text;
    logEnd = more.next;
    if (log.value.length > LOG_CAP) {
      const trim = log.value.length - LOG_CAP;
      log.value = log.value.slice(trim);
      logStart += trim;
    }
    // A running job opens at the tail of its log, like GitLab, and follows it while scrolled to the bottom.
    if (more.text && (follow || (first && data.status === 'running'))) nextTick(() => box.value?.scrollTo({ top: box.value.scrollHeight }));
    first = false;
    return active(data.status) || (!!data.downstream && active(data.downstream.status));
  };
});
run();

async function act(action: string) {
  failed.value = '';
  try {
    await post(`/jobs/${id}/${action}`);
  } catch (e) {
    failed.value = (e as Error).message;
  }
  run();
}

function toggle(name: string) {
  if (folded.has(name)) folded.delete(name);
  else folded.add(name);
}

const archive = computed(() => j.value?.artifacts.find((a) => a.type === 'archive'));
const reports = computed(() => j.value?.artifacts.filter((a) => a.type !== 'archive') ?? []);
const logState = computed(() => {
  const s = j.value!.status;
  if (j.value!.log_expired) return 'The log has expired';
  if (steps.value.length) return truncated.value ? 'Showing the last part of the log' : 'Showing the full log';
  if (s === 'pending') return 'This job is waiting for a runner';
  if (s === 'skipped' || s === 'manual') return 'This job did not run';
  return 'Waiting for log output';
});
</script>

<template>
  <NotFound v-if="error?.status === 404" />
  <p v-else-if="error" class="gl-mt-5 gl-text-danger">{{ error.message }}</p>
  <div v-else-if="j" class="gl-base-layout build-page">
    <header class="gl-mb-5 gl-mt-2 gl-flex gl-flex-wrap gl-items-center gl-justify-between gl-gap-y-3">
      <div class="gl-flex gl-w-full gl-flex-wrap gl-items-start gl-justify-between gl-gap-x-5 gl-gap-y-3 @md/panel:gl-flex-nowrap">
        <h1 class="gl-heading-1 !gl-m-0"><span class="gl-flex gl-items-center">{{ j.name }}</span></h1>
        <div class="gl-flex gl-gap-3">
          <button v-if="j.can_write && active(j.status) && j.status !== 'canceling'" type="button" class="btn gl-button btn-danger btn-md" @click="act('cancel')">
            <span class="gl-button-text">Cancel</span>
          </button>
          <button
            v-if="j.can_write && !j.retried && !active(j.status) && j.status !== 'manual' && !j.pipeline.error"
            type="button"
            class="btn gl-button btn-default btn-md"
            @click="act('retry')"
          >
            <span class="gl-button-text">Retry</span>
          </button>
        </div>
      </div>
      <div class="gl-w-full gl-text-subtle">
        <span>
          <CiIcon :status="j.status" :to="`/jobs/${j.id}`" text />
          <template v-if="j.started"> Started <time :title="stamp(j.started)">{{ ago(j.started) }}</time></template>
          <template v-else> Created <time :title="stamp(j.pipeline.created)">{{ ago(j.pipeline.created) }}</time></template>
          <template v-if="j.pipeline.author"> by <strong>{{ j.pipeline.author.name }}</strong></template>
        </span>
      </div>
    </header>
    <div class="gl-base-layout-content">
      <div class="gl-detail-layout-container gl-detail-layout-container-has-sidebar">
        <div class="gl-detail-layout-content">
          <Alert v-if="failed" variant="danger">{{ failed }}</Alert>
          <Alert v-if="j.retried" variant="warning">
            This job was retried.
            <template v-if="j.latest_id"><RouterLink :to="`/jobs/${j.latest_id}`" class="gl-link">View the latest attempt (#{{ j.latest_id }})</RouterLink>.</template>
          </Alert>
          <Alert v-if="j.downstream" variant="info">
            This job triggered <RouterLink :to="`/pipelines/${j.downstream.id}`" class="gl-link">pipeline #{{ j.downstream.id }}</RouterLink> in {{ j.downstream.repo }}, which is
            {{ words(j.downstream.status) }}.
          </Alert>
          <Alert v-if="j.status === 'failed'" variant="danger">
            There has been a {{ j.failure_reason ? words(j.failure_reason) : 'job failure' }}<template v-if="j.exit_code"> (exit code {{ j.exit_code }})</template>. Check the job log for details.
          </Alert>
          <Alert v-if="j.status === 'skipped'" variant="info">
            {{ j.when === 'on_failure' ? 'This job runs only when an earlier job fails, and none did.' : 'This job was skipped because an earlier job failed.' }}
          </Alert>
          <section v-if="j.status === 'manual'" class="gl-flex gl-flex-col gl-items-center gl-text-center gl-py-8">
            <h2 class="gl-heading-2 gl-mb-0">This job requires manual intervention to start</h2>
            <p class="gl-mt-4 gl-mb-0 gl-text-subtle">{{ j.allow_failure ? 'This job is optional: the pipeline passes without it.' : 'The jobs after it wait until it runs.' }}</p>
            <button v-if="j.can_write" type="button" class="btn gl-button btn-confirm btn-md gl-mt-5" @click="act('play')"><span class="gl-button-text">Run job</span></button>
          </section>
          <div class="build-log-container gl-relative">
            <div class="top-bar js-job-log-top-bar gl-flex gl-flex-wrap gl-items-center gl-justify-between gl-gap-3">
              <div class="gl-truncate">
                <span>{{ logState }}</span>
                <span class="gl-ml-2 gl-text-subtle">Log timestamps in UTC.</span>
              </div>
              <div class="gl-button-group btn-group" role="group">
                <button type="button" title="Scroll to top" aria-label="Scroll to top" class="btn gl-button btn-default btn-md btn-icon" @click="box?.scrollTo({ top: 0, behavior: 'smooth' })">
                  <Icon name="scroll_up" cls="s16 gl-fill-current gl-button-icon" />
                </button>
                <button
                  type="button"
                  title="Scroll to bottom"
                  aria-label="Scroll to bottom"
                  class="btn gl-button btn-default btn-md btn-icon"
                  @click="box?.scrollTo({ top: box.scrollHeight, behavior: 'smooth' })"
                >
                  <Icon name="scroll_down" cls="s16 gl-fill-current gl-button-icon" />
                </button>
              </div>
            </div>
            <code ref="box" class="job-log gl-block">
              <div v-if="j.log_expired" class="js-log-line job-log-line">
                <span class="job-log-line-content"><span class="term-fg-l-black">This job's log has expired and was deleted by the log retention policy.</span></span>
              </div>
              <div v-if="truncated" class="js-log-line job-log-line">
                <span class="job-log-line-content"><span class="term-fg-l-black">Earlier output not shown (log exceeds 2 MB).</span></span>
              </div>
              <template v-for="(s, i) in steps" :key="i">
                <div v-if="s.name" :class="['js-log-line job-log-line-header job-log-line', { closed: folded.has(s.name) }]" role="button" @click="toggle(s.name)">
                  <Icon :name="folded.has(s.name) ? 'chevron-lg-right' : 'chevron-lg-down'" cls="s16 gl-fill-current arrow gl-absolute gl-top-2" />
                  <template v-if="s.lines.length">
                    <a class="job-log-line-number" :id="`L${s.lines[0].n}`" :href="`#L${s.lines[0].n}`" @click.stop>{{ s.lines[0].n }}</a>
                    <span v-if="s.lines[0].time" class="job-log-time">{{ s.lines[0].time }}</span>
                    <span class="job-log-line-content"><span v-for="(seg, k) in ansi(s.lines[0].text)" :key="k" :class="seg.cls">{{ seg.text }}</span></span>
                  </template>
                  <span v-else class="job-log-line-content">{{ s.name }}</span>
                  <span v-if="s.start && s.end" class="gl-badge badge badge-pill badge-neutral"><span class="gl-badge-content">{{ clock(s.end - s.start) }}</span></span>
                </div>
                <div v-show="!folded.has(s.name)">
                  <div v-for="l in s.name ? s.lines.slice(1) : s.lines" :key="l.n" class="js-log-line job-log-line">
                    <a class="job-log-line-number" :id="`L${l.n}`" :href="`#L${l.n}`">{{ l.n }}</a>
                    <span v-if="l.time" class="job-log-time">{{ l.time }}</span>
                    <span class="job-log-line-content"><span v-for="(seg, k) in ansi(l.text)" :key="k" :class="seg.cls">{{ seg.text }}</span></span>
                  </div>
                </div>
              </template>
              <div v-if="j.status === 'running'" class="js-log-line job-log-line"><span class="job-log-line-content"><span class="term-bold">▍</span></span></div>
            </code>
          </div>
        </div>
        <aside class="gl-detail-layout-sidebar gl-detail-layout-sidebar-no-animation">
          <div class="build-sidebar">
            <div>
              <p v-for="[title, value] in [
                  ['Duration', j.started ? long(j.duration) : ''],
                  ['Finished', j.finished ? ago(j.finished) : ''],
                  ['Queued', long(j.queued)],
                  ['Runner', j.runner ? `#${j.runner.id} (${j.runner.name})` : ''],
                  ['Image', j.image ?? ''],
                ].filter(([, v]) => v)"
                :key="title"
                class="gl-detail-layout-sidebar-item gl-flex gl-flex-col gl-gap-3 gl-leading-normal"
              >
                <span class="gl-my-0 gl-mr-3 gl-text-md gl-font-bold">{{ title }}</span> <span class="gl-text-subtle">{{ value }}</span>
              </p>
              <p v-if="j.tags.length" class="gl-detail-layout-sidebar-item gl-flex gl-flex-col gl-gap-3 gl-leading-normal">
                <span class="gl-my-0 gl-mr-3 gl-text-md gl-font-bold">Tags</span>
                <span class="gl-text-subtle"><span v-for="t in j.tags" :key="t" class="gl-badge badge badge-pill badge-info gl-mr-1"><span class="gl-badge-content">{{ t }}</span></span></span>
              </p>
              <p v-for="[title, value] in [
                  ['Failure reason', j.failure_reason ? words(j.failure_reason) : ''],
                  ['Allowed to fail', j.allow_failure ? 'Yes' : ''],
                  ['Attempt', j.attempt > 1 ? String(j.attempt) : ''],
                  ['Environment', j.environment ?? ''],
                ].filter(([, v]) => v)"
                :key="title"
                class="gl-detail-layout-sidebar-item gl-flex gl-flex-col gl-gap-3 gl-leading-normal"
              >
                <span class="gl-my-0 gl-mr-3 gl-text-md gl-font-bold">{{ title }}</span> <span class="gl-text-subtle">{{ value }}</span>
              </p>
            </div>
            <div v-if="j.artifacts.length" class="gl-detail-layout-sidebar-item">
              <h2 class="gl-my-0 gl-mr-3 gl-text-md gl-font-bold">Job artifacts</h2>
              <template v-if="archive">
                <p class="gl-my-3 gl-text-subtle">{{ archive.expire_at ? `These artifacts expire ${fromNow(archive.expire_at)} from now.` : 'These artifacts never expire.' }}</p>
                <div class="gl-button-group btn-group" role="group">
                  <a :href="`/api/v1/jobs/${j.id}/artifacts/archive`" class="btn gl-button btn-default btn-sm"><Icon name="download" cls="s16 gl-fill-current gl-button-icon" /><span class="gl-button-text">Download</span></a>
                </div>
              </template>
              <ul class="gl-mt-3 gl-mb-0 gl-pl-0 gl-list-none">
                <li v-for="a in reports" :key="a.type" class="gl-mb-1">
                  <a :href="`/api/v1/jobs/${j.id}/artifacts/${a.type}`" class="gl-link">{{ a.filename }}</a> <span class="gl-text-subtle">{{ words(a.type) }} report</span>
                </li>
              </ul>
            </div>
            <div class="gl-detail-layout-sidebar-item">
              <p class="gl-mb-0 gl-flex gl-flex-wrap gl-items-baseline gl-gap-2">
                <span class="gl-flex gl-font-bold">Commit</span> <Sha :sha="j.pipeline.sha" :url="j.pipeline.commit_url" cls="commit-sha-container" />
              </p>
              <p class="gl-mb-0 gl-break-all gl-text-subtle">{{ j.pipeline.title }}</p>
            </div>
            <div class="gl-detail-layout-sidebar-item">
              <div class="gl-block">
                <span class="gl-inline-flex gl-font-bold">Pipeline</span>&#32;<RouterLink :to="`/pipelines/${j.pipeline.id}`" class="gl-link link-commit">#{{ j.pipeline.id }}</RouterLink>&#32;<CiIcon :status="j.pipeline.status" :to="`/pipelines/${j.pipeline.id}`" text /> for <span class="ref-name gl-break-all">{{ j.pipeline.ref }}</span>
              </div>
            </div>
            <div class="gl-detail-layout-sidebar-item gl-flex gl-flex-col gl-gap-3 gl-leading-normal builds-container">
              <h2 class="gl-my-0 gl-mr-3 gl-text-md gl-font-bold">Stage: {{ j.stage }}</h2>
              <div>
                <div v-for="o in j.stage_jobs" :key="o.id" :class="['build-job gl-relative gl-px-2', { 'gl-font-bold': o.id === j.id }]">
                  <RouterLink :to="`/jobs/${o.id}`" class="gl-link gl-mb-1 gl-flex gl-items-center gl-py-2 gl-pl-7 !gl-text-default">
                    <Icon v-if="o.id === j.id" name="arrow-right" cls="s16 gl-fill-current gl-absolute gl-left-2" />
                    <span class="gl-mr-3"><CiIcon :status="o.status" /></span>
                    <span class="gl-w-full gl-truncate">{{ o.name }}</span>
                  </RouterLink>
                </div>
              </div>
            </div>
          </div>
        </aside>
      </div>
    </div>
  </div>
</template>
