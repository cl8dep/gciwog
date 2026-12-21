<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, reactive, ref, watch } from 'vue';
import { useVirtualizer } from '@tanstack/vue-virtual';
import { useRoute } from 'vue-router';
import SbomComponents from '../components/SbomComponents.vue';
import { HttpError, get, post, type JobDetail, type LoadPerformance, type PerformanceSubject, type Trace } from '../api.ts';
import { scoreFirst, uniqueSubjects } from '../artifacts.ts';
import { confirmPlay } from '../confirm.ts';
import { loadSummary } from '../loadPerformance.ts';
import Alert from '../components/Alert.vue';
import CiIcon from '../components/CiIcon.vue';
import Icon from '../components/Icon.vue';
import NotFound from './NotFound.vue';
import RepoName from '../components/RepoName.vue';
import Sha from '../components/Sha.vue';
import { active, ago, clock, fromNow, live, long, stamp, startsIn, words } from '../format.ts';
import { useTicker } from '../now.ts';
import { ansi, base64Bytes, flattenSteps, parseSteps } from '../log.ts';
import { useEvents } from '../useEvents.ts';

const route = useRoute();
const id = route.params.id as string;
const j = ref<JobDetail>();
const loadedAt = ref(Date.now());
useTicker(() => !!j.value && active(j.value.status));
const failed = ref('');

// Log window: at most 2 MB of raw log bytes in memory. Older content is evicted on scroll.
// ponytail: char index used as byte offset proxy — valid for ASCII CI output (ANSI + shell text).
const WIN = 1 << 21; // 2 MB
const CHUNK = WIN >> 1; // fetch half the window at a time

const win = ref('');
let winStart = 0;   // byte offset of win.value[0]
let winEnd = 0;     // byte offset past win.value
let totalSize = 0;  // total log bytes on the server
const hasBefore = ref(false);
const hasAfter = ref(false);
let loading = false;
let initialized = false;

const folded = reactive(new Set<string>());
const flatRows = computed(() => flattenSteps(parseSteps(win.value), folded));

// Virtual scroller — call getTotalSize() and getVirtualItems() directly in the template (not via
// computed refs), because the library calls forceUpdate() internally to trigger re-renders;
// computed wrappers cache the initial stale value and never see those updates.
const box = ref<HTMLElement | null>(null);
const virtualizer = useVirtualizer(computed(() => ({
  count: flatRows.value.length,
  getScrollElement: () => box.value,
  estimateSize: () => 20,
  overscan: 30,
})));

const atBottom = () => !!box.value && box.value.scrollHeight - box.value.scrollTop - box.value.clientHeight < 24;

function appendContent(content: string, end: number, size: number) {
  win.value += content;
  winEnd = end;
  totalSize = size;
  hasAfter.value = winEnd < totalSize;
  if (win.value.length > WIN) {
    const trim = win.value.length - WIN;
    win.value = win.value.slice(trim);
    winStart += trim;
    hasBefore.value = true;
  }
}

async function loadBefore() {
  if (loading || !hasBefore.value) return;
  loading = true;
  try {
    const fetchAt = Math.max(0, winStart - CHUNK);
    const t = await get<Trace>(`/jobs/${id}/trace?offset=${fetchAt}`);
    // slice to avoid overlap with existing window (char ≈ byte for ASCII)
    const content = t.content.slice(0, winStart - t.offset);
    if (!content) return;
    const prevLen = flatRows.value.length;
    win.value = content + win.value;
    winStart = fetchAt;
    hasBefore.value = winStart > 0;
    if (win.value.length > WIN) {
      win.value = win.value.slice(0, WIN);
      winEnd = winStart + win.value.length; // approximate
      hasAfter.value = winEnd < totalSize;
    }
    await nextTick();
    // Maintain scroll position after prepending rows above the viewport (20px estimate per row)
    const added = flatRows.value.length - prevLen;
    if (box.value && added > 0) box.value.scrollTop += added * 20;
  } finally {
    loading = false;
  }
}

async function loadAfter() {
  if (loading || !hasAfter.value) return;
  loading = true;
  try {
    const t = await get<Trace>(`/jobs/${id}/trace?offset=${winEnd}`);
    if (t.content) appendContent(t.content, t.next, t.size);
  } finally {
    loading = false;
  }
}

function onScroll() {
  if (!box.value || loading) return;
  const { scrollTop, clientHeight, scrollHeight } = box.value;
  if (hasBefore.value && scrollTop < 300) loadBefore();
  if (hasAfter.value && scrollHeight - scrollTop - clientHeight < 300) loadAfter();
}

let first = true;
const error = ref<HttpError | null>(null);

async function run() {
  try {
    const data = await get<JobDetail>(`/jobs/${id}`);
    const t = data.log_expired
      ? null
      : initialized
        ? await get<Trace>(`/jobs/${id}/trace?offset=${winEnd}`)
        : await get<Trace>(`/jobs/${id}/trace?offset=${-CHUNK}`);
    const follow = atBottom();
    j.value = data;
    loadedAt.value = Date.now();
    error.value = null;
    if (t) {
      if (!initialized) {
        win.value = t.content;
        winStart = t.offset;
        winEnd = t.next;
        totalSize = t.size;
        hasBefore.value = winStart > 0;
        hasAfter.value = winEnd < totalSize;
        initialized = true;
      } else if (t.content) {
        appendContent(t.content, t.next, t.size);
      }
    }
    if (t?.content && (follow || (first && active(data.status)))) {
      nextTick(() => box.value?.scrollTo({ top: box.value!.scrollHeight }));
    }
    first = false;
  } catch (e) {
    if (e instanceof HttpError) error.value = e;
  }
}

useEvents('job', (data) => {
  const ev = data as { id: number; status: string };
  if (ev.id !== Number(id)) return;
  if (j.value) j.value = { ...j.value, status: ev.status };
});

// SSE log streaming: used for running jobs instead of polling for new log data.
let es: EventSource | null = null;

function startSSE() {
  if (es) return;
  if (typeof EventSource === 'undefined') return; // fallback: polling handles it
  const src = new EventSource(`/api/v1/jobs/${id}/trace/stream`);
  es = src;
  const decoder = new TextDecoder(); // streaming: a UTF-8 character may be split between chunks

  src.onmessage = (ev) => {
    try {
      const { offset, chunk } = JSON.parse(ev.data) as { offset: number; chunk: string };
      const bytes = base64Bytes(chunk);
      // Only append if this chunk follows our current window end (guard against overlap).
      if (offset <= winEnd) {
        const overlap = winEnd - offset;
        const content = decoder.decode(bytes.subarray(overlap), { stream: true });
        if (content) {
          const follow = atBottom();
          appendContent(content, offset + bytes.length, totalSize || offset + bytes.length);
          if (follow) nextTick(() => box.value?.scrollTo({ top: box.value!.scrollHeight }));
        }
      }
    } catch { /* ignore malformed event */ }
  };

  src.addEventListener('done', () => {
    src.close();
    es = null;
    // Final fetch to sync job status and ensure log is complete.
    run();
  });

  src.onerror = () => {
    src.close();
    es = null;
    // SSE failed: fall back to polling.
    run();
  };
}

onUnmounted(() => {
  es?.close();
  es = null;
});

// Below GitLab's 992px panel breakpoint the details sidebar is a drawer over the log, hidden until opened.
const narrow = ref(false);
const detailsOpen = ref(false);
const panelObserver = new ResizeObserver(([e]) => (narrow.value = e.contentRect.width < 992));
onMounted(() => {
  const panel = document.querySelector('main.content');
  if (panel) panelObserver.observe(panel);
});
onUnmounted(() => panelObserver.disconnect());

// The sticky sidebar is capped at the viewport height but starts below the page header, so its end would sit
// off screen. GitLab sets this variable from a script; subtract the space above it while it is not stuck yet.
const sidebar = ref<HTMLElement>();
function fitSidebar() {
  const el = sidebar.value;
  const grid = el?.parentElement;
  if (!el || !grid) return;
  const stuckAt = parseFloat(getComputedStyle(el).top) || 0;
  el.style.setProperty('--detail-layout-sidebar-space', `${Math.max(0, grid.getBoundingClientRect().top - stuckAt)}px`);
}
onMounted(() => {
  document.addEventListener('scroll', fitSidebar, { capture: true, passive: true });
  window.addEventListener('resize', fitSidebar);
});
onUnmounted(() => {
  document.removeEventListener('scroll', fitSidebar, { capture: true });
  window.removeEventListener('resize', fitSidebar);
});
watch(() => route.params.id, () => (detailsOpen.value = false));
watch(sidebar, fitSidebar);

// Watch job status: open SSE when active, close when done.
watch(() => j.value?.status, (status) => {
  if (status && active(status)) {
    startSSE();
  } else if (es) {
    es.close();
    es = null;
  }
});

run();

async function play() {
  if (j.value && (await confirmPlay(j.value))) act('play');
}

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

// Type helpers for the template — vue-tsc can't narrow union types through v-if kind checks.
import type { FlatRow } from '../log.ts';
const rowStep = (r: FlatRow) => (r as Extract<FlatRow, { kind: 'header' }>).step;
const rowLine = (r: FlatRow) => (r as Extract<FlatRow, { kind: 'line' }>).line;

// Log toolbar: search, wrap, fullscreen
const searchQuery = ref('');
const searchIdx = ref(0);
const fullscreen = ref(false);
const logContainer = ref<HTMLElement | null>(null);

async function toggleFullscreen() {
  if (!document.fullscreenElement) {
    await logContainer.value?.requestFullscreen();
  } else {
    await document.exitFullscreen();
  }
}

document.addEventListener('fullscreenchange', () => {
  fullscreen.value = !!document.fullscreenElement;
});

const stripAnsi = (s: string) => s.replace(/\x1b\[[^a-zA-Z]*[a-zA-Z]/g, '');

const rowRaw = (r: FlatRow) => r.kind === 'line' ? r.line.text : (r.step.lines[0]?.text ?? '');
const rowText = (r: FlatRow) => stripAnsi(rowRaw(r));

const searchMatches = computed(() => {
  const q = searchQuery.value.toLowerCase();
  if (!q) return [] as number[];
  return flatRows.value.map((r, i) => ({ i, t: rowText(r).toLowerCase() })).filter(r => r.t.includes(q)).map(r => r.i);
});

// Failure navigation: backend scans the full log (regardless of the in-memory window)
// and returns byte offsets of lines with red ANSI. The frontend fetches the right
// chunk on demand so windowing never hides a failure.
const redAnsi = /\x1b\[(?:\d+;)*(?:31|91)m/;
const failureOffsets = ref<number[]>([]);
const failureIdx = ref(0);

watch(() => j.value?.id, async (jid) => {
  if (!jid) return;
  try {
    failureOffsets.value = await get<number[]>(`/jobs/${jid}/trace/failures`);
  } catch { failureOffsets.value = []; }
}, { immediate: true });

async function navFailure() {
  if (!failureOffsets.value.length) return;
  const offset = failureOffsets.value[failureIdx.value];
  failureIdx.value = (failureIdx.value + 1) % failureOffsets.value.length;

  // Load the window chunk that contains this offset if it's not already in memory.
  if (offset < winStart || offset >= winEnd) {
    const fetchAt = Math.max(0, offset - CHUNK / 2);
    const t = await get<Trace>(`/jobs/${j.value!.id}/trace?offset=${fetchAt}`);
    win.value = t.content;
    winStart = t.offset;
    winEnd = t.next;
    totalSize = t.size;
    hasBefore.value = winStart > 0;
    hasAfter.value = winEnd < totalSize;
    initialized = true;
    await nextTick();
  }

  // Scroll to the first red row in the now-correct window.
  const idx = flatRows.value.findIndex(r => redAnsi.test(rowRaw(r)));
  if (idx >= 0) virtualizer.value.scrollToIndex(idx, { align: 'center' });
}

watch(failureOffsets, () => { failureIdx.value = 0; });

function navMatch(dir: 1 | -1) {
  if (!searchMatches.value.length) return;
  searchIdx.value = (searchIdx.value + dir + searchMatches.value.length) % searchMatches.value.length;
  virtualizer.value.scrollToIndex(searchMatches.value[searchIdx.value], { align: 'center' });
}

watch(searchMatches, (matches) => {
  searchIdx.value = 0;
  if (matches.length) virtualizer.value.scrollToIndex(matches[0], { align: 'center' });
});

type Segment = { cls: string; text: string };

function highlightSegs(segs: Segment[], query: string, current: boolean): Segment[] {
  if (!query) return segs;
  const q = query.toLowerCase();
  const out: Segment[] = [];
  for (const seg of segs) {
    const low = seg.text.toLowerCase();
    let pos = 0, idx = low.indexOf(q);
    if (idx === -1) { out.push(seg); continue; }
    while (idx !== -1) {
      if (idx > pos) out.push({ cls: seg.cls, text: seg.text.slice(pos, idx) });
      out.push({ cls: `${seg.cls} term-match${current ? ' term-match-current' : ''}`, text: seg.text.slice(idx, idx + q.length) });
      pos = idx + q.length;
      idx = low.indexOf(q, pos);
    }
    if (pos < seg.text.length) out.push({ cls: seg.cls, text: seg.text.slice(pos) });
  }
  return out;
}

function segsFor(text: string, flatIdx: number): Segment[] {
  const segs = ansi(text);
  if (!searchQuery.value) return segs;
  const isMatch = searchMatches.value.includes(flatIdx);
  if (!isMatch) return segs;
  const isCurrent = searchMatches.value[searchIdx.value] === flatIdx;
  return highlightSegs(segs, searchQuery.value, isCurrent);
}

const archive = computed(() => j.value?.artifacts.find((a) => a.type === 'archive'));
const sbom = computed(() => j.value?.artifacts.find((a) => a.type === 'cyclonedx'));
const performance = ref<PerformanceSubject[]>([]);
const loadPerf = ref<LoadPerformance | null>(null);
const loadRows = computed(() => (loadPerf.value ? loadSummary(loadPerf.value) : []));
const loadPerfError = ref('');
const loadPerfSig = computed(() => {
  const a = j.value?.artifacts.find((x) => x.type === 'load_performance');
  return a ? `${a.size}:${a.expire_at}` : '';
});
let loadPerfKey = '';
let loadPerfLoaded = false;
// The artifact row can appear before its parsed report, so each job refresh retries until the report loads; a later failure keeps what is shown.
watch(
  () => [j.value, loadPerfSig.value] as const,
  async ([job, sig], _old, onCleanup) => {
    let stale = false;
    onCleanup(() => (stale = true));
    const key = `${job?.id}|${sig}`;
    if (key !== loadPerfKey) {
      if (!loadPerfKey.startsWith(`${job?.id}|`) || !sig) loadPerf.value = null;
      loadPerfKey = key;
      loadPerfLoaded = false;
      loadPerfError.value = '';
    } else if (loadPerfLoaded) return;
    if (!job || !sig) return;
    try {
      const r = await get<LoadPerformance | null>(`/jobs/${job.id}/report/load_performance`);
      if (stale) return;
      loadPerf.value = r;
      loadPerfLoaded = !!r;
      loadPerfError.value = '';
    } catch (e) {
      if (stale) return;
      loadPerfError.value = e instanceof HttpError && e.status === 404 ? '' : e instanceof Error ? e.message : 'Could not load the report';
    }
  },
  { immediate: true },
);
const performanceError = ref('');
// "performance" is GitLab's deprecated name for browser_performance; a job may declare both.
const performanceArtifacts = computed(() => j.value?.artifacts.filter((a) => a.type === 'browser_performance' || a.type === 'performance') ?? []);
const performanceReports = new Map<string, { sig: string; data: PerformanceSubject[]; done: boolean }>();
let performanceJob: number | undefined;
// The artifact row can appear before its parsed report, so a 404 is retried on each job refresh until the job is finished.
watch(
  () => [j.value, performanceArtifacts.value.map((a) => `${a.type}:${a.size}:${a.expire_at}`).join()] as const,
  async ([job], _old, onCleanup) => {
    let stale = false;
    onCleanup(() => (stale = true));
    if (job?.id !== performanceJob) {
      performanceJob = job?.id;
      performanceReports.clear();
      performance.value = [];
      performanceError.value = '';
    }
    const arts = performanceArtifacts.value;
    for (const type of performanceReports.keys()) if (!arts.some((a) => a.type === type)) performanceReports.delete(type);
    const errors: string[] = [];
    await Promise.all(arts.map(async (a) => {
      const sig = `${a.size}:${a.expire_at}`;
      const prev = performanceReports.get(a.type);
      if (prev?.sig === sig && prev.done) return;
      try {
        const data = (await get<PerformanceSubject[] | null>(`/jobs/${job!.id}/report/${a.type}`)) ?? [];
        performanceReports.set(a.type, { sig, data, done: true });
      } catch (e) {
        if (e instanceof HttpError && e.status === 404) performanceReports.set(a.type, { sig, data: [], done: !!job!.finished });
        else {
          errors.push(e instanceof Error ? e.message : 'Could not load the report');
          performanceReports.set(a.type, { sig, data: prev?.data ?? [], done: false });
        }
      }
    }));
    if (stale) return;
    performanceError.value = errors.join('; ');
    performance.value = uniqueSubjects(arts.flatMap((a) => performanceReports.get(a.type)?.data ?? []));
  },
  { immediate: true },
);
const reports = computed(() => j.value?.artifacts.filter((a) => a.type !== 'archive') ?? []);

const logState = computed(() => {
  const s = j.value!.status;
  if (j.value!.log_expired) return 'The log has expired';
  if (flatRows.value.length) return hasBefore.value || hasAfter.value ? 'Showing part of the log' : 'Showing the full log';
  if (s === 'pending') return 'This job is waiting for a runner';
  if (s === 'skipped' || s === 'manual' || s === 'scheduled') return 'This job did not run';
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
          <button
            v-if="narrow"
            type="button"
            class="btn gl-button btn-default btn-md btn-icon"
            :aria-label="detailsOpen ? 'Hide job details' : 'Show job details'"
            :title="detailsOpen ? 'Hide job details' : 'Show job details'"
            :aria-expanded="detailsOpen"
            @click="detailsOpen = !detailsOpen"
          >
            <Icon name="sidebar-right" cls="s16 gl-fill-current gl-button-icon" />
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
      <div :class="['gl-detail-layout-container gl-detail-layout-container-has-sidebar gl-detail-layout-container-collapsible', { 'gl-detail-layout-sidebar-collapsed': narrow && !detailsOpen }]">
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
            <button v-if="j.can_write" type="button" class="btn gl-button btn-confirm btn-md gl-mt-5" @click="play"><span class="gl-button-text">Run job</span></button>
          </section>
          <section v-if="j.status === 'scheduled' && j.run_at" class="gl-flex gl-flex-col gl-items-center gl-text-center gl-py-8">
            <h2 class="gl-heading-2 gl-mb-0">This is a scheduled job to run in {{ startsIn(j.run_at) }}</h2>
            <p class="gl-mt-4 gl-mb-0 gl-text-subtle">It starts on its own at {{ stamp(j.run_at) }}. The jobs after it wait until it has run.</p>
            <button v-if="j.can_write" type="button" class="btn gl-button btn-confirm btn-md gl-mt-5" @click="act('play')"><span class="gl-button-text">Run job now</span></button>
          </section>
          <div ref="logContainer" :class="['build-log-container gl-relative', fullscreen ? 'build-log-fullscreen' : '']">
            <div class="top-bar js-job-log-top-bar gl-flex gl-flex-wrap gl-items-center gl-justify-between gl-gap-3">
              <div class="gl-truncate">
                <span>{{ logState }}</span>
                <span class="gl-ml-2 gl-text-subtle">Log timestamps in UTC.</span>
              </div>
              <div class="gl-flex gl-items-center gl-gap-2 gl-flex-wrap">
                <div class="gl-flex gl-items-center">
                  <div class="gl-relative">
                    <input
                      v-model="searchQuery"
                      type="text"
                      placeholder="Search visible log output"
                      class="gl-form-input form-control"
                      style="width:220px;border-radius:4px 0 0 4px;border-right:0;padding-right:1.75rem"
                      @keydown.enter.prevent="navMatch(1)"
                      @keydown.shift.enter.prevent="navMatch(-1)"
                    />
                    <button v-if="searchQuery" type="button" aria-label="Clear" class="gl-absolute gl-border-none gl-bg-transparent gl-p-0 gl-cursor-pointer gl-text-subtle" style="right:6px;top:50%;transform:translateY(-50%);line-height:1" @click="searchQuery = ''">
                      <Icon name="close" cls="s16 gl-fill-current" />
                    </button>
                  </div>
                  <button v-gl-tooltip type="button" title="Search" aria-label="Search" class="btn gl-button btn-default btn-md btn-icon" style="border-radius:0 4px 4px 0" @click="navMatch(1)">
                    <Icon name="search-sm" cls="s16 gl-fill-current gl-button-icon" />
                  </button>
                </div>
                <div class="gl-button-group btn-group" role="group">
                  <button v-gl-tooltip type="button" title="Scroll to previous result" aria-label="Scroll to previous result" class="btn gl-button btn-default btn-md btn-icon" :disabled="!searchMatches.length" @click="navMatch(-1)">
                    <Icon name="chevron-up" cls="s16 gl-fill-current gl-button-icon" />
                  </button>
                  <button v-gl-tooltip type="button" title="Scroll to next result" aria-label="Scroll to next result" class="btn gl-button btn-default btn-md btn-icon" :disabled="!searchMatches.length" @click="navMatch(1)">
                    <Icon name="chevron-down" cls="s16 gl-fill-current gl-button-icon" />
                  </button>
                </div>
                <div class="gl-button-group btn-group" role="group">
                  <a v-gl-tooltip :href="`/api/v1/jobs/${id}/trace/raw`" target="_blank" title="Show complete raw" aria-label="Show complete raw" class="btn gl-button btn-default btn-md btn-icon">
                    <Icon name="doc-code" cls="s16 gl-fill-current gl-button-icon" />
                  </a>
                  <button v-gl-tooltip type="button" title="Scroll to next failure" aria-label="Scroll to next failure" class="btn gl-button btn-default btn-md btn-icon" :disabled="!failureOffsets.length" @click="navFailure">
                    <Icon name="soft-wrap" cls="s16 gl-fill-current gl-button-icon" />
                  </button>
                  <button v-gl-tooltip type="button" title="Scroll to top" aria-label="Scroll to top" class="btn gl-button btn-default btn-md btn-icon" @click="box?.scrollTo({ top: 0, behavior: 'smooth' })">
                    <Icon name="scroll_up" cls="s16 gl-fill-current gl-button-icon" />
                  </button>
                  <button v-gl-tooltip type="button" title="Scroll to bottom" aria-label="Scroll to bottom" class="btn gl-button btn-default btn-md btn-icon" @click="box?.scrollTo({ top: box.scrollHeight, behavior: 'smooth' })">
                    <Icon name="scroll_down" cls="s16 gl-fill-current gl-button-icon" />
                  </button>
                  <button v-gl-tooltip type="button" :title="fullscreen ? 'Exit full screen' : 'Show full screen'" :aria-label="fullscreen ? 'Exit full screen' : 'Show full screen'" :class="['btn gl-button btn-default btn-md btn-icon', fullscreen ? 'active' : '']" @click="toggleFullscreen">
                    <Icon :name="fullscreen ? 'minimize' : 'maximize'" cls="s16 gl-fill-current gl-button-icon" />
                  </button>
                </div>
              </div>
            </div>
            <code ref="box" class="job-log gl-block" @scroll="onScroll">
              <div v-if="j.log_expired" class="js-log-line job-log-line">
                <span class="job-log-line-content"><span class="term-fg-l-black">This job's log has expired and was deleted by the log retention policy.</span></span>
              </div>
              <div v-else-if="hasBefore" class="js-log-line job-log-line">
                <span class="job-log-line-content">
                  <span class="term-fg-l-black">Earlier output not loaded. </span>
                  <a class="gl-link" role="button" style="cursor:pointer" @click.prevent="loadBefore">Load more</a>
                </span>
              </div>
              <!-- Virtual scroll: spacer div sets total scrollable height; each visible row is
                   absolutely positioned. Call getTotalSize()/getVirtualItems() directly —
                   NOT via computed refs — so forceUpdate() triggers fresh values on re-render. -->
              <div :style="{ height: `${virtualizer.getTotalSize()}px`, position: 'relative' }">
                <div
                  v-for="item in virtualizer.getVirtualItems()"
                  :key="String(item.key)"
                  :data-index="item.index"
                  :ref="(el) => virtualizer.measureElement(el as Element)"
                  :style="{ position: 'absolute', top: 0, left: 0, width: '100%', transform: `translateY(${item.start}px)` }"
                >
                  <template v-if="flatRows[item.index]?.kind === 'header'">
                    <div :class="['js-log-line job-log-line-header job-log-line', { closed: folded.has(rowStep(flatRows[item.index]).name) }]" role="button" @click="toggle(rowStep(flatRows[item.index]).name)">
                      <Icon :name="folded.has(rowStep(flatRows[item.index]).name) ? 'chevron-lg-right' : 'chevron-lg-down'" cls="s16 gl-fill-current arrow gl-absolute gl-top-2" />
                      <template v-if="rowStep(flatRows[item.index]).lines.length">
                        <a class="job-log-line-number" :id="`L${rowStep(flatRows[item.index]).lines[0].n}`" :href="`#L${rowStep(flatRows[item.index]).lines[0].n}`" @click.stop>{{ rowStep(flatRows[item.index]).lines[0].n }}</a>
                        <span v-if="rowStep(flatRows[item.index]).lines[0].time" class="job-log-time">{{ rowStep(flatRows[item.index]).lines[0].time }}</span>
                        <span class="job-log-line-content"><span v-for="(seg, k) in segsFor(rowStep(flatRows[item.index]).lines[0].text, item.index)" :key="k" :class="seg.cls">{{ seg.text }}</span></span>
                      </template>
                      <span v-else class="job-log-line-content">{{ rowStep(flatRows[item.index]).name }}</span>
                      <span v-if="rowStep(flatRows[item.index]).start && rowStep(flatRows[item.index]).end" class="gl-badge badge badge-pill badge-neutral"><span class="gl-badge-content">{{ clock(rowStep(flatRows[item.index]).end - rowStep(flatRows[item.index]).start) }}</span></span>
                    </div>
                  </template>
                  <template v-else-if="flatRows[item.index]?.kind === 'line'">
                    <div class="js-log-line job-log-line">
                      <a class="job-log-line-number" :id="`L${rowLine(flatRows[item.index]).n}`" :href="`#L${rowLine(flatRows[item.index]).n}`">{{ rowLine(flatRows[item.index]).n }}</a>
                      <span v-if="rowLine(flatRows[item.index]).time" class="job-log-time">{{ rowLine(flatRows[item.index]).time }}</span>
                      <span class="job-log-line-content"><span v-for="(seg, k) in segsFor(rowLine(flatRows[item.index]).text, item.index)" :key="k" :class="seg.cls">{{ seg.text }}</span></span>
                    </div>
                  </template>
                </div>
              </div>
              <div v-if="j.status === 'running'" class="js-log-line job-log-line"><span class="job-log-line-content"><span class="term-bold">▍</span></span></div>
            </code>
          </div>
        </div>
        <aside ref="sidebar" class="gl-detail-layout-sidebar gl-detail-layout-sidebar-no-animation">
          <div class="build-sidebar">
            <div v-if="narrow" class="gl-flex gl-justify-end">
              <button type="button" class="btn gl-button btn-default-tertiary btn-sm btn-icon" aria-label="Hide job details" title="Hide job details" @click="detailsOpen = false">
                <Icon name="close" cls="s16 gl-fill-current gl-button-icon" />
              </button>
            </div>
            <div>
              <p v-for="[title, value] in [
                  ['Duration', j.started ? long(live(j.duration, loadedAt, active(j.status))) : ''],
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
            <SbomComponents v-if="sbom" :job-id="j.id" :stamp="`${sbom.size}${sbom.expire_at ?? ''}`" />
            <div v-if="performance.length || performanceError" class="gl-detail-layout-sidebar-item">
              <h2 class="gl-my-0 gl-mr-3 gl-text-md gl-font-bold">Browser performance</h2>
              <p v-if="performanceError" class="gl-mb-0 gl-mt-3 gl-text-danger">{{ performanceError }}</p>
              <div v-for="(s, i) in performance" :key="`${s.subject}:${i}`" class="gl-mt-3">
                <p class="gl-mb-1 gl-break-all gl-text-subtle">{{ s.subject }}</p>
                <p v-for="m in scoreFirst(s)" :key="m.name" class="gl-mb-0 gl-flex gl-justify-between gl-gap-3" :title="m.desiredSize ? `${m.desiredSize} is better` : undefined">
                  <span :class="m.name === 'Total Score' ? 'gl-font-bold' : ''">{{ m.name }}</span> <strong>{{ m.value }}</strong>
                </p>
              </div>
            </div>
            <div v-if="loadPerf || loadPerfError" class="gl-detail-layout-sidebar-item">
              <h2 class="gl-my-0 gl-mr-3 gl-text-md gl-font-bold">Load performance</h2>
              <p v-for="r in loadRows" :key="r.label" class="gl-mb-0 gl-mt-2 gl-flex gl-justify-between gl-gap-3">
                <span>{{ r.label }}</span> <strong>{{ r.value }}</strong>
              </p>
              <p v-if="loadPerf && !loadRows.length" class="gl-mb-0 gl-mt-2 gl-text-subtle">No standard k6 metrics in this report</p>
              <p v-if="loadPerf?.truncated" class="gl-mb-0 gl-mt-2 gl-text-subtle">Report truncated</p>
              <p v-if="loadPerfError" class="gl-mb-0 gl-mt-2 gl-text-danger">{{ loadPerfError }}</p>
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
                in <RepoName :forge="j.pipeline.forge" :repo="j.pipeline.repo" :url="j.pipeline.repo_url" />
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
