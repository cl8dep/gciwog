<script setup lang="ts">
import { computed, nextTick, onUnmounted, ref, watch, watchEffect } from 'vue';
import { useRoute, useRouter } from 'vue-router';
import { vulnLocation } from '../vulnerabilities.ts';
import { HttpError, get, post, type Job, type JUnitCase, type CoverageReport, type JUnitSuite, type PipelineDetail, type Vulnerability, type VulnerabilityReport, type LicenseReport } from '../api.ts';
import { confirmPlay } from '../confirm.ts';
import Markdown from '../components/Markdown.vue';
import Alert from '../components/Alert.vue';
import CiIcon from '../components/CiIcon.vue';
import Icon from '../components/Icon.vue';
import JobTable from '../components/JobTable.vue';
import NotFound from './NotFound.vue';
import Sha from '../components/Sha.vue';
import Tabs from '../components/Tabs.vue';
import { TerraformPlanViewer } from '../components/TerraformPlan/index';
import { bytes, kind, pct } from '../artifacts.ts';
import { byLicense, licenseLabel, mergeLicenses } from '../licenses.ts';
import { active, ago, clock, fromNow, label, live, long, stamp, startsIn } from '../format.ts';
import { useTicker } from '../now.ts';
import RepoName from '../components/RepoName.vue';
import { leafCrumb } from '../crumb.ts';
import { useEvents } from '../useEvents.ts';

const route = useRoute();
const router = useRouter();
const id = route.params.id as string;
const p = ref<PipelineDetail>();
const loadedAt = ref(Date.now());
const running = computed(() => !!p.value && active(p.value.status));
useTicker(() => running.value);
const failed = ref('');
const jobNames = computed(() => Object.fromEntries(p.value?.jobs.map((j) => [j.id, j.name]) ?? []));
const rows = computed(() => p.value?.jobs.map((job) => ({ job, pipeline: p.value! })) ?? []);

// junit: keyed by job ID string as returned by the API
const junitReports = ref<Record<string, JUnitSuite[]> | null>(null);

const terraformReport = ref<Record<string, unknown> | null>(null);

const severityRank = ['critical', 'high', 'medium', 'low', 'info', 'unknown'];
const rank = (sev: string) => { const i = severityRank.indexOf(sev.toLowerCase()); return i < 0 ? severityRank.length : i; };
const vulnTotals = ref({ total: 0, counts: {} as Record<string, number> });
const vulnerabilities = ref<(Vulnerability & { job: string; scanner: string })[]>([]);
const scanners: Record<string, string> = { container_scanning: 'Container scanning', dependency_scanning: 'Dependency scanning', secret_detection: 'Secret detection', sast: 'SAST', dast: 'DAST' };
const scannedResources = ref<number | null>(null);
const selectedVuln = ref<(Vulnerability & { job?: string; scanner?: string }) | null>(null);
const vulnDialog = ref<HTMLElement>();
let vulnOpener: HTMLElement | null = null;
function openVuln(v: Vulnerability & { job?: string; scanner?: string }, e: Event) {
  vulnOpener = e.currentTarget as HTMLElement;
  selectedVuln.value = v;
  nextTick(() => vulnDialog.value?.focus());
}
function closeVuln() {
  selectedVuln.value = null;
  vulnOpener?.focus();
}
// Severities outside GitLab's list count as unknown so the header adds up to the total.
const vulnCounts = computed(() => {
  const out: Record<string, number> = {};
  for (const [k, n] of Object.entries(vulnTotals.value.counts)) {
    const key = severityRank.includes(k) ? k : 'unknown';
    out[key] = (out[key] ?? 0) + n;
  }
  return out;
});
const safeUrl = (u?: string) => !!u && /^https?:\/\//i.test(u);
const hasVulnReport = ref(false);

const sboms = ref<{ job: string; jobId: number; report: LicenseReport }[]>([]);
const licenses = computed(() => mergeLicenses(sboms.value));
const licenseFilter = ref('');
const licenseRows = computed(() => byLicense(licenses.value.components, licenseFilter.value));

const coverageTypes = ['cobertura', 'jacoco'];
const coverage = ref<{ job: string; jobId: number; report: CoverageReport }[]>([]);
const coverageTotal = computed(() => {
  const t = { covered: 0, valid: 0, files: 0 };
  for (const c of coverage.value) { t.covered += c.report.lines_covered; t.valid += c.report.lines_valid; t.files += c.report.files_total; }
  return t;
});
const coverageFiles = computed(() => coverage.value
  .flatMap((c) => c.report.files.map((f) => ({ ...f, job: c.job, pct: pct(f.covered, f.valid) })))
  .sort((a, b) => a.pct - b.pct || a.path.localeCompare(b.path)));

// Aggregate per-job stats for the Jobs table
const junitByJob = computed(() => {
  if (!junitReports.value || !p.value) return null;
  return p.value.jobs.map((job) => {
    const suites = junitReports.value![String(job.id)] ?? [];
    const s = { total: 0, passed: 0, failed: 0, skipped: 0, errors: 0, duration: 0 };
    for (const suite of suites) {
      s.total += suite.total; s.passed += suite.passed; s.failed += suite.failed;
      s.skipped += suite.skipped; s.errors += suite.errors; s.duration += suite.duration;
    }
    return { job, ...s, hasSuites: suites.length > 0 };
  }).filter((r) => r.hasSuites);
});

const junitSummary = computed(() => {
  if (!junitByJob.value?.length) return null;
  const s = { total: 0, passed: 0, failed: 0, skipped: 0, errors: 0, duration: 0 };
  for (const r of junitByJob.value) {
    s.total += r.total; s.passed += r.passed; s.failed += r.failed;
    s.skipped += r.skipped; s.errors += r.errors; s.duration += r.duration;
  }
  return s;
});

const tabs = computed(() => {
  const t: [string, string][] = [['pipeline', 'Pipeline'], ['jobs', 'Jobs']];
  if (junitReports.value !== null) t.push(['tests', 'Tests']);
  if (terraformReport.value !== null) t.push(['terraform', 'Terraform']);
  t.push(['security', 'Security'], ['licenses', 'Licenses'], ['coverage', 'Coverage'], ['artifacts', 'Artifacts']);
  return t;
});

// Drill-down: selected job in the Tests tab
const drillJob = computed(() => {
  const job = p.value?.jobs.find((j) => String(j.id) === route.query.job);
  return job ? { id: job.id, name: job.name } : null;
});
const drill = (job?: number) => router.push({ query: job ? { tab: 'tests', job } : { tab: 'tests' } });
watchEffect(() => (leafCrumb.value = route.query.tab === 'tests' && drillJob.value ? drillJob.value.name : ''));
onUnmounted(() => (leafCrumb.value = ''));
const drillSuites = computed(() =>
  drillJob.value ? (junitReports.value?.[String(drillJob.value.id)] ?? []) : null
);
const drillSummary = computed(() => {
  if (!drillSuites.value?.length) return null;
  const s = { total: 0, passed: 0, failed: 0, skipped: 0, errors: 0, duration: 0 };
  for (const suite of drillSuites.value) {
    s.total += suite.total; s.passed += suite.passed; s.failed += suite.failed;
    s.skipped += suite.skipped; s.errors += suite.errors; s.duration += suite.duration;
  }
  return s;
});
const drillCases = computed(() => drillSuites.value?.flatMap((s) => s.cases ?? []) ?? []);

// Details modal for a single test case
const selectedCase = ref<JUnitCase | null>(null);

const error = ref<HttpError | null>(null);

// Only the latest call applies, and a failed refetch keeps the pipeline already shown.
let runSeq = 0;
async function run() {
  const seq = ++runSeq;
  try {
    const data = await get<PipelineDetail>(`/pipelines/${id}`);
    if (seq !== runSeq) return;
    p.value = data;
    loadedAt.value = Date.now();
    error.value = null;
  } catch (e) {
    if (seq === runSeq && !p.value && e instanceof HttpError) error.value = e;
  }
}
run();

useEvents('pipeline', (data) => {
  const ev = data as { id: number; status: string };
  if (!p.value || ev.id !== p.value.id) return;
  p.value.status = ev.status;
  // The event carries no finish time or duration; refetch once the status is final.
  if (!active(ev.status)) run();
});

useEvents('job', (data) => {
  const ev = data as { id: number; pipeline_id: number; status: string };
  if (!p.value || ev.pipeline_id !== p.value.id) return;
  const j = p.value.jobs.find((j) => j.id === ev.id);
  if (j) j.status = ev.status;
  if (['success', 'failed', 'canceled'].includes(ev.status)) { loadReports(p.value.id); run(); }
});

// Reports are fetched on load and again whenever a job of the pipeline finishes.
// Only the latest call applies its results, and a failed refetch keeps what is already shown.
let reportSeq = 0;
async function loadReports(pid: number) {
  const seq = ++reportSeq;
  try {
    const data = await get<Record<string, JUnitSuite[]>>(`/pipelines/${pid}/report/junit`);
    if (seq !== reportSeq) return;
    junitReports.value = data;
  } catch {
    if (seq === reportSeq && junitReports.value === null) junitReports.value = {};
  }
  try {
    const data = await get<Record<string, Record<string, unknown>>>(`/pipelines/${pid}/report/terraform`);
    if (seq !== reportSeq) return;
    // API returns { jobId: plan }; show the last job's plan
    const plans = Object.values(data);
    terraformReport.value = plans.length ? plans[plans.length - 1] : null;
  } catch {
    // no terraform report for this pipeline
  }
  try {
    const results = await Promise.all(coverageTypes.map((t) => get<Record<string, CoverageReport>>(`/pipelines/${pid}/report/${t}`)));
    if (seq !== reportSeq) return;
    coverage.value = results.flatMap((data) => Object.entries(data).map(([jid, report]) => ({ jobId: Number(jid), job: p.value?.jobs.find((j) => String(j.id) === jid)?.name ?? jid, report })))
      .sort((a, b) => a.job.localeCompare(b.job));
  } catch {
    // keep the coverage already shown
  }
  try {
    const data = await get<Record<string, LicenseReport>>(`/pipelines/${pid}/report/cyclonedx`).catch((e) => {
      if (e instanceof HttpError && e.status === 404) return {};
      throw e;
    });
    if (seq !== reportSeq) return;
    sboms.value = Object.entries(data).map(([jid, report]) => ({ jobId: Number(jid), job: p.value?.jobs.find((j) => String(j.id) === jid)?.name ?? jid, report }))
      .sort((a, b) => a.job.localeCompare(b.job));
    if (licenseFilter.value && !licenses.value.summary.some((r) => r.license === licenseFilter.value)) licenseFilter.value = '';
  } catch {
    // keep the licenses already shown
  }
  try {
    const types = Object.keys(scanners);
    // Only a 404 means the pipeline has no such report; any other failure keeps what is shown.
    const results = await Promise.all(types.map((t) => get<Record<string, VulnerabilityReport>>(`/pipelines/${pid}/report/${t}`).catch((e) => {
      if (e instanceof HttpError && e.status === 404) return {};
      throw e;
    })));
    if (seq !== reportSeq) return;
    const totals = { total: 0, counts: {} as Record<string, number> };
    const found: typeof vulnerabilities.value = [];
    let any = false;
    let scanned: number | null = null;
    results.forEach((data, i) => {
      for (const [jid, r] of Object.entries(data)) {
        any = true;
        if (typeof r.scanned_resources === 'number') scanned = (scanned ?? 0) + r.scanned_resources;
        // Reports stored before the findings table existed have another shape.
        const list = Array.isArray(r.vulnerabilities) ? r.vulnerabilities : [];
        totals.total += r.total ?? list.length;
        for (const [k, n] of Object.entries(r.counts ?? {})) totals.counts[k] = (totals.counts[k] ?? 0) + n;
        const job = p.value?.jobs.find((j) => String(j.id) === jid)?.name ?? '';
        found.push(...list.map((v) => ({ ...v, job, scanner: scanners[types[i]] })));
      }
    });
    hasVulnReport.value = any;
    scannedResources.value = scanned;
    vulnTotals.value = totals;
    vulnerabilities.value = found.sort((a, b) => rank(a.severity) - rank(b.severity));
  } catch {
    // no scanning report for this pipeline
  }
}

watch(() => p.value?.id, (pid) => { if (pid) loadReports(pid); });

async function play(j: Job) {
  if (await confirmPlay(j)) act(`/jobs/${j.id}/play`);
}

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
          For commit <Sha :sha="p.sha" :url="p.commit_url" cls="commit-sha-container" /> in <RepoName :forge="p.forge" :repo="p.repo" :url="p.repo_url" class="gl-font-bold gl-text-default" />
        </div>
        <div v-if="p.merge_request" class="gl-mb-3">
          Related merge request <a :href="p.merge_request.url" class="gl-link">!{{ p.merge_request.iid }}</a> to merge <template v-if="p.fork"><span class="gl-font-bold gl-text-default">{{ p.fork }}</span>:</template><span class="ref-container">{{ p.ref }}</span> into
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
            <span v-if="p.duration" class="gl-ml-2"><Icon name="timer" cls="s16 gl-fill-current" /> {{ long(live(p.duration, loadedAt, running)) }}</span>
          </div>
        </div>
      </div>
    </header>
    <Alert v-if="failed" variant="danger" class="gl-mt-3">{{ failed }}</Alert>
    <Alert v-if="p.approval === 'waiting'" variant="warning" title="Waiting for approval" class="gl-mt-3">
      This pull request comes from the fork <strong>{{ p.fork }}</strong>. Nothing from it was read or run.
      Review its changes first: running it gives its code this repository's variables and secrets.
      <template v-if="p.can_write">
        <div class="gl-mt-3">
          <button type="button" class="btn gl-button btn-confirm btn-md" @click="act(`/pipelines/${p.id}/approve`)"><span class="gl-button-text">Approve and run</span></button>
        </div>
      </template>
      <template v-else> Someone with write access to the repository can run it.</template>
    </Alert>
    <Alert v-else-if="p.approval === 'approved' && !p.job_count && !p.error" variant="info" class="gl-mt-3">
      Approved, but nothing ran: the rules of <code>.gitlab-ci.yml</code> leave no job in this merge request pipeline.
      Jobs without <code>rules</code> only run in branch pipelines; add a rule such as <code>if: $CI_PIPELINE_SOURCE == "merge_request_event"</code>.
    </Alert>
    <Alert v-else-if="p.fork && !p.approval" variant="info" class="gl-mt-3">
      This pull request comes from the fork <strong>{{ p.fork }}</strong> and ran without approval, so it got no variables or secrets from the admin.
    </Alert>
    <Alert v-if="p.error" variant="danger" title="Unable to create pipeline" class="gl-mt-3">
      <pre class="gl-mb-0 gl-whitespace-pre-wrap">{{ p.error }}</pre>
    </Alert>
    <Tabs param="tab" :tabs="tabs" :count="route.query.tab === 'jobs' ? p.jobs.length : route.query.tab === 'tests' && junitSummary ? junitSummary.failed || undefined : undefined">
      <div class="tab-content gl-tab-content">
        <JobTable v-if="route.query.tab === 'jobs'" :rows="rows" />
        <div v-else-if="route.query.tab === 'tests'" class="gl-p-5">
          <!-- Empty state -->
          <div v-if="!junitSummary" class="gl-flex gl-flex-col gl-items-center gl-py-10 gl-text-center gl-text-subtle">
            <Icon name="doc-text" cls="s48 gl-fill-current gl-mb-4 gl-opacity-50" />
            <p class="gl-font-bold gl-text-default gl-mb-2">There are no test reports for this pipeline</p>
            <p class="gl-text-sm">Configure a job with <code>artifacts:reports:junit</code> to show results here.</p>
          </div>
          <template v-else-if="drillJob && drillSummary">
            <!-- Drill-down: test cases for a specific job -->
            <div class="gl-flex gl-items-center gl-gap-3 gl-mb-4">
              <button type="button" class="btn gl-button btn-default btn-sm btn-icon" @click="drill()">
                <Icon name="arrow-left" cls="s16 gl-fill-current gl-button-icon" />
              </button>
              <h2 class="gl-m-0 gl-text-lg gl-font-bold">{{ drillJob.name }}</h2>
            </div>
            <!-- Summary bar -->
            <div class="gl-mb-5">
              <div class="gl-flex gl-flex-wrap gl-gap-5 gl-mb-3 gl-text-sm">
                <span><strong>{{ drillSummary.total }}</strong> tests</span>
                <span :class="drillSummary.failed ? 'gl-text-red-500' : ''"><strong>{{ drillSummary.failed }}</strong> failures</span>
                <span v-if="drillSummary.errors" class="gl-text-red-500"><strong>{{ drillSummary.errors }}</strong> errors</span>
                <span class="gl-text-subtle">{{ drillSummary.total ? Math.round((drillSummary.passed / drillSummary.total) * 100) : 100 }}% success rate</span>
                <span class="gl-text-subtle">{{ long(Math.round(drillSummary.duration)) }}</span>
              </div>
              <div class="gl-h-2 gl-rounded-full gl-overflow-hidden" style="background:var(--gl-color-red-500,#dd2b0e)">
                <div class="gl-h-full gl-rounded-full" style="background:var(--gl-color-green-500,#108548)"
                  :style="{ width: drillSummary.total ? `${Math.round((drillSummary.passed / drillSummary.total) * 100)}%` : '100%' }"></div>
              </div>
            </div>
            <!-- Tests table: Suite | Name | Status | Execution time | Details -->
            <h2 class="gl-mt-0 gl-mb-3 gl-text-md gl-font-bold">Tests</h2>
            <p v-if="!drillCases.length" class="gl-text-subtle gl-text-sm">This job reported no test cases.</p>
            <table v-else class="gl-w-full gl-text-sm" style="border-collapse:collapse">
              <thead>
                <tr class="gl-border-b gl-border-default">
                  <th class="gl-py-2 gl-pr-4 gl-text-left gl-font-bold" style="width:30%">Suite</th>
                  <th class="gl-py-2 gl-pr-4 gl-text-left gl-font-bold">Name</th>
                  <th class="gl-py-2 gl-pr-4 gl-text-center gl-font-bold" style="width:60px">Status</th>
                  <th class="gl-py-2 gl-pr-4 gl-text-right gl-font-bold" style="width:110px">Execution time</th>
                  <th class="gl-py-2 gl-text-right gl-font-bold" style="width:110px">Details</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="c in drillCases" :key="c.suite + c.classname + c.name" class="gl-border-b gl-border-subtle">
                  <td class="gl-py-3 gl-pr-4 gl-text-subtle gl-break-all gl-align-top">{{ c.classname || c.suite }}</td>
                  <td class="gl-py-3 gl-pr-4 gl-break-all gl-align-top">{{ c.name }}</td>
                  <td class="gl-py-3 gl-pr-4 gl-text-center gl-align-top">
                    <Icon
                      :name="c.status === 'passed' ? 'check-circle' : c.status === 'skipped' ? 'dash-circle' : 'status-failed'"
                      :cls="`s16 gl-fill-current ${c.status === 'passed' ? 'gl-text-green-500' : c.status === 'skipped' ? 'gl-text-subtle' : 'gl-text-red-500'}`"
                    />
                  </td>
                  <td class="gl-py-3 gl-pr-4 gl-text-right gl-text-subtle gl-whitespace-nowrap gl-align-top">{{ c.duration.toFixed(2) }}s</td>
                  <td class="gl-py-3 gl-text-right gl-align-top">
                    <button v-if="c.message || c.status !== 'passed'" type="button" class="btn gl-button btn-default btn-sm" @click="selectedCase = c">
                      <span class="gl-button-text">View details</span>
                    </button>
                  </td>
                </tr>
              </tbody>
            </table>
          </template>
          <template v-else>
            <!-- Jobs list view -->
            <div class="gl-mb-5">
              <div class="gl-flex gl-flex-wrap gl-gap-5 gl-mb-3 gl-text-sm">
                <span><strong>{{ junitSummary.total }}</strong> tests</span>
                <span :class="junitSummary.failed ? 'gl-text-red-500' : ''"><strong>{{ junitSummary.failed }}</strong> failures</span>
                <span v-if="junitSummary.errors" class="gl-text-red-500"><strong>{{ junitSummary.errors }}</strong> errors</span>
                <span class="gl-text-subtle"><strong>{{ junitSummary.skipped }}</strong> skipped</span>
                <span class="gl-text-subtle">{{ junitSummary.total ? Math.round((junitSummary.passed / junitSummary.total) * 100) : 100 }}% success rate</span>
                <span class="gl-text-subtle">{{ long(Math.round(junitSummary.duration)) }}</span>
              </div>
              <div class="gl-h-2 gl-rounded-full gl-overflow-hidden" style="background:var(--gl-color-red-500,#dd2b0e)">
                <div class="gl-h-full gl-rounded-full" style="background:var(--gl-color-green-500,#108548)"
                  :style="{ width: junitSummary.total ? `${Math.round((junitSummary.passed / junitSummary.total) * 100)}%` : '100%' }"></div>
              </div>
            </div>
            <h2 class="gl-mt-0 gl-mb-3 gl-text-md gl-font-bold">Jobs</h2>
            <table class="gl-w-full gl-text-sm" style="border-collapse:collapse">
              <thead>
                <tr class="gl-border-b gl-border-default">
                  <th class="gl-py-2 gl-pr-4 gl-text-left gl-font-bold">Job</th>
                  <th class="gl-py-2 gl-pr-4 gl-text-right gl-font-bold">Execution time</th>
                  <th class="gl-py-2 gl-pr-4 gl-text-right gl-font-bold">Failed</th>
                  <th class="gl-py-2 gl-pr-4 gl-text-right gl-font-bold">Errors</th>
                  <th class="gl-py-2 gl-pr-4 gl-text-right gl-font-bold">Skipped</th>
                  <th class="gl-py-2 gl-pr-4 gl-text-right gl-font-bold">Passed</th>
                  <th class="gl-py-2 gl-text-right gl-font-bold">Total</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="r in junitByJob" :key="r.job.id" class="gl-border-b gl-border-subtle gl-cursor-pointer hover:gl-bg-subtle" @click="drill(r.job.id)">
                  <td class="gl-py-2 gl-pr-4 gl-link">{{ r.job.name }}</td>
                  <td class="gl-py-2 gl-pr-4 gl-text-right gl-text-subtle gl-whitespace-nowrap">{{ long(Math.round(r.duration)) }}</td>
                  <td class="gl-py-2 gl-pr-4 gl-text-right" :class="r.failed ? 'gl-text-red-500 gl-font-bold' : 'gl-text-subtle'">{{ r.failed }}</td>
                  <td class="gl-py-2 gl-pr-4 gl-text-right" :class="r.errors ? 'gl-text-red-500' : 'gl-text-subtle'">{{ r.errors }}</td>
                  <td class="gl-py-2 gl-pr-4 gl-text-right gl-text-subtle">{{ r.skipped }}</td>
                  <td class="gl-py-2 gl-pr-4 gl-text-right gl-text-subtle">{{ r.passed }}</td>
                  <td class="gl-py-2 gl-text-right gl-text-subtle">{{ r.total }}</td>
                </tr>
              </tbody>
            </table>
          </template>
        </div>

        <div v-else-if="route.query.tab === 'security'" class="gl-p-5">
          <div v-if="!vulnerabilities.length" class="gl-flex gl-flex-col gl-items-center gl-py-10 gl-text-center gl-text-subtle">
            <Icon name="doc-text" cls="s48 gl-fill-current gl-mb-4 gl-opacity-50" />
            <template v-if="hasVulnReport">
              <p class="gl-font-bold gl-text-default gl-mb-2">The scanning reports list no findings</p>
              <p class="gl-text-sm">Dependency Scanning v2 only lists findings when its vulnerability scan evaluated the SBOM<template v-if="sboms.length">; its CycloneDX SBOM is listed in the Licenses tab</template>.</p>
            </template>
            <template v-else>
              <p class="gl-font-bold gl-text-default gl-mb-2">There are no security findings for this pipeline</p>
              <p class="gl-text-sm">Configure a job with <code>artifacts:reports:container_scanning</code>, <code>artifacts:reports:dependency_scanning</code>, <code>artifacts:reports:secret_detection</code>, <code>artifacts:reports:sast</code> or <code>artifacts:reports:dast</code> to show results here.</p>
            </template>
          </div>
          <template v-else>
          <p class="gl-mb-4 gl-text-subtle">
            <span v-for="sev in severityRank.filter((k) => vulnCounts[k])" :key="sev" class="gl-mr-4 gl-capitalize"><strong>{{ vulnCounts[sev] }}</strong> {{ sev }}</span>
            <span v-if="vulnerabilities.length < vulnTotals.total">Showing {{ vulnerabilities.length }} of {{ vulnTotals.total }}</span>
            <span v-if="scannedResources !== null" class="gl-ml-4">DAST scanned {{ scannedResources }} {{ scannedResources === 1 ? 'resource' : 'resources' }}</span>
          </p>
          <table role="table" class="table b-table gl-table b-table-fixed b-table-stacked-md">
            <thead role="rowgroup"><tr role="row">
              <th role="columnheader" style="width:110px"><div>Severity</div></th>
              <th role="columnheader"><div>Vulnerability</div></th>
              <th role="columnheader" style="width:170px"><div>CVE</div></th>
              <th role="columnheader"><div>Package</div></th>
              <th role="columnheader"><div>Image, file or endpoint</div></th>
              <th role="columnheader" style="width:160px"><div>Scanner</div></th>
            </tr></thead>
            <tbody role="rowgroup">
              <tr v-for="(v, i) in vulnerabilities" :key="i" role="row" tabindex="0" class="gl-cursor-pointer hover:gl-bg-subtle" @click="openVuln(v, $event)" @keydown.enter="openVuln(v, $event)">
                <td role="cell" data-label="Severity"><div class="gl-capitalize">{{ v.severity.toLowerCase() }}</div></td>
                <td role="cell" data-label="Vulnerability"><div>{{ v.name }}</div></td>
                <td role="cell" data-label="CVE"><div class="gl-font-monospace">{{ v.cve }}</div></td>
                <td role="cell" data-label="Package"><div>{{ [v.package, v.version].filter(Boolean).join(' ') }}</div></td>
                <td role="cell" data-label="Image, file or endpoint"><div class="gl-font-monospace gl-break-all">{{ vulnLocation(v) }}</div></td>
                <td role="cell" data-label="Scanner"><div>{{ v.scanner }}</div></td>
              </tr>
            </tbody>
          </table>
          </template>
        </div>

        <div v-else-if="route.query.tab === 'artifacts'" class="gl-p-5">
          <div v-if="!p.artifacts.length" class="gl-flex gl-flex-col gl-items-center gl-py-10 gl-text-center gl-text-subtle">
            <Icon name="doc-text" cls="s48 gl-fill-current gl-mb-4 gl-opacity-50" />
            <p class="gl-font-bold gl-text-default gl-mb-2">There are no artifacts for this pipeline</p>
            <p class="gl-text-sm">Configure a job with <code>artifacts:paths</code> or <code>artifacts:reports</code> to show them here.</p>
          </div>
          <table v-else role="table" class="table b-table gl-table b-table-fixed b-table-stacked-md">
            <thead role="rowgroup"><tr role="row">
              <th role="columnheader"><div>Job</div></th>
              <th role="columnheader"><div>Artifact</div></th>
              <th role="columnheader"><div>File</div></th>
              <th role="columnheader" style="width:100px"><div>Size</div></th>
              <th role="columnheader" style="width:150px"><div>Expires</div></th>
              <th role="columnheader" style="width:160px"><div class="gl-text-right">Actions</div></th>
            </tr></thead>
            <tbody role="rowgroup">
              <tr v-for="a in p.artifacts" :key="`${a.job_id}-${a.type}`" role="row">
                <td role="cell" data-label="Job"><div><RouterLink :to="`/jobs/${a.job_id}`" class="gl-link">{{ jobNames[a.job_id] ?? a.job_id }}</RouterLink></div></td>
                <td role="cell" data-label="Artifact"><div>{{ kind(a.type) }}</div></td>
                <td role="cell" data-label="File"><div class="gl-font-monospace gl-break-all">{{ a.filename }}</div></td>
                <td role="cell" data-label="Size"><div>{{ bytes(a.size) }}</div></td>
                <td role="cell" data-label="Expires"><div>{{ a.expire_at ? `Expires in ${fromNow(a.expire_at)}` : 'Never expires' }}</div></td>
                <td role="cell" data-label="Actions">
                  <div class="gl-flex gl-justify-end gl-gap-2">
                    <a :href="`/api/v1/jobs/${a.job_id}/artifacts/${a.type}`" class="btn gl-button btn-default btn-sm gl-whitespace-nowrap"><Icon name="download" cls="s16 gl-fill-current gl-button-icon" /><span class="gl-button-text">Download</span></a>
                  </div>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <div v-else-if="route.query.tab === 'licenses'" class="gl-p-5">
          <div v-if="!sboms.length" class="gl-flex gl-flex-col gl-items-center gl-py-10 gl-text-center gl-text-subtle">
            <Icon name="doc-text" cls="s48 gl-fill-current gl-mb-4 gl-opacity-50" />
            <p class="gl-font-bold gl-text-default gl-mb-2">There are no license reports for this pipeline</p>
            <p class="gl-text-sm">Configure a job with <code>artifacts:reports:cyclonedx</code> to show results here.</p>
          </div>
          <template v-else>
            <p class="gl-mb-4">
              <strong class="gl-text-lg">{{ licenses.total }}</strong> components,
              <strong>{{ licenses.distinct }}</strong> distinct licenses,
              <strong>{{ licenses.unlicensed }}</strong> with no license
            </p>
            <h2 class="gl-mt-0 gl-mb-3 gl-text-md gl-font-bold">Licenses</h2>
            <table role="table" class="table b-table gl-table b-table-fixed b-table-stacked-md">
              <thead role="rowgroup"><tr role="row">
                <th role="columnheader"><div>License</div></th>
                <th role="columnheader" style="width:110px"><div>Components</div></th>
              </tr></thead>
              <tbody role="rowgroup">
                <tr v-for="r in licenses.summary" :key="r.license" role="row">
                  <td role="cell" data-label="License"><div>
                    <button type="button" class="gl-link gl-bg-transparent gl-border-0 gl-p-0 gl-text-left" :aria-pressed="licenseFilter === r.license" :class="{ 'gl-font-bold': licenseFilter === r.license }" @click="licenseFilter = licenseFilter === r.license ? '' : r.license">{{ licenseLabel(r.license) }}</button>
                  </div></td>
                  <td role="cell" data-label="Components"><div>{{ r.count }}</div></td>
                </tr>
              </tbody>
            </table>
            <h2 class="gl-mt-5 gl-mb-3 gl-text-md gl-font-bold">Components<template v-if="licenseFilter"> with license {{ licenseLabel(licenseFilter) }}</template></h2>
            <p class="gl-mb-3 gl-text-subtle">
              Showing {{ licenseRows.length }} of {{ licenseFilter ? licenses.summary.find((r) => r.license === licenseFilter)?.count : licenses.total }}
              <template v-if="licenses.truncated && licenseFilter"> components, the filter applies to the first {{ licenses.components.length }} listed</template>
              <button v-if="licenseFilter" type="button" class="gl-link gl-bg-transparent gl-border-0 gl-p-0 gl-ml-2" @click="licenseFilter = ''">Clear filter</button>
            </p>
            <table role="table" class="table b-table gl-table b-table-fixed b-table-stacked-md">
              <thead role="rowgroup"><tr role="row">
                <th role="columnheader"><div>Name</div></th>
                <th role="columnheader" style="width:140px"><div>Version</div></th>
                <th role="columnheader"><div>Licenses</div></th>
                <th role="columnheader" style="width:200px"><div>Job</div></th>
              </tr></thead>
              <tbody role="rowgroup">
                <tr v-for="(c, i) in licenseRows" :key="i" role="row">
                  <td role="cell" data-label="Name"><div class="gl-break-all" :title="c.purl">{{ c.name }}</div></td>
                  <td role="cell" data-label="Version"><div class="gl-break-all">{{ c.version }}</div></td>
                  <td role="cell" data-label="Licenses"><div class="gl-break-all">
                    <template v-for="(l, k) in c.licenses" :key="k">
                      <template v-if="k">, </template>
                      <a v-if="safeUrl(l.url)" :href="l.url" target="_blank" rel="noopener noreferrer" class="gl-link">{{ l.name }}</a>
                      <template v-else>{{ l.name }}</template>
                    </template>
                    <span v-if="!c.licenses?.length" class="gl-text-subtle">Unknown</span>
                  </div></td>
                  <td role="cell" data-label="Job"><div><RouterLink :to="`/jobs/${c.jobId}`" class="gl-link">{{ c.job }}</RouterLink></div></td>
                </tr>
              </tbody>
            </table>
          </template>
        </div>
        <div v-else-if="route.query.tab === 'coverage'" class="gl-p-5">
          <div v-if="!coverage.length" class="gl-flex gl-flex-col gl-items-center gl-py-10 gl-text-center gl-text-subtle">
            <Icon name="doc-text" cls="s48 gl-fill-current gl-mb-4 gl-opacity-50" />
            <p class="gl-font-bold gl-text-default gl-mb-2">There are no coverage reports for this pipeline</p>
            <p class="gl-text-sm">Configure a job with <code>artifacts:reports:coverage_report</code> to show results here.</p>
          </div>
          <template v-else>
            <p class="gl-mb-4">
              <strong class="gl-text-lg">{{ pct(coverageTotal.covered, coverageTotal.valid) }}%</strong>
              line coverage, {{ coverageTotal.covered }} of {{ coverageTotal.valid }} lines
              <span v-if="coverage.length > 1" class="gl-text-subtle">(all {{ coverage.length }} reports combined by adding their covered and total lines)</span>
            </p>
            <h2 class="gl-mt-0 gl-mb-3 gl-text-md gl-font-bold">Jobs</h2>
            <table role="table" class="table b-table gl-table b-table-fixed b-table-stacked-md">
              <thead role="rowgroup"><tr role="row">
                <th role="columnheader"><div>Job</div></th>
                <th role="columnheader" style="width:130px"><div>Lines</div></th>
                <th role="columnheader" style="width:130px"><div>Branches</div></th>
                <th role="columnheader" style="width:110px"><div>Files</div></th>
              </tr></thead>
              <tbody role="rowgroup">
                <tr v-for="c in coverage" :key="c.jobId" role="row">
                  <td role="cell" data-label="Job"><div><RouterLink :to="`/jobs/${c.jobId}`" class="gl-link">{{ c.job }}</RouterLink></div></td>
                  <td role="cell" data-label="Lines"><div>{{ pct(c.report.lines_covered, c.report.lines_valid) }}%</div></td>
                  <td role="cell" data-label="Branches"><div>{{ c.report.branches_valid ? `${pct(c.report.branches_covered ?? 0, c.report.branches_valid)}%` : '' }}</div></td>
                  <td role="cell" data-label="Files"><div>{{ c.report.files_total }}</div></td>
                </tr>
              </tbody>
            </table>
            <h2 class="gl-mt-5 gl-mb-3 gl-text-md gl-font-bold">Files, least covered first</h2>
            <p v-if="coverageFiles.length < coverageTotal.files" class="gl-mb-3 gl-text-subtle">Showing {{ coverageFiles.length }} of {{ coverageTotal.files }} files</p>
            <table role="table" class="table b-table gl-table b-table-fixed b-table-stacked-md">
              <thead role="rowgroup"><tr role="row">
                <th role="columnheader"><div>File</div></th>
                <th v-if="coverage.length > 1" role="columnheader" style="width:160px"><div>Job</div></th>
                <th role="columnheader" style="width:110px"><div>Lines</div></th>
                <th role="columnheader" style="width:200px"><div>Coverage</div></th>
              </tr></thead>
              <tbody role="rowgroup">
                <tr v-for="(f, i) in coverageFiles" :key="i" role="row">
                  <td role="cell" data-label="File"><div class="gl-font-monospace gl-break-all">{{ f.path }}</div></td>
                  <td v-if="coverage.length > 1" role="cell" data-label="Job"><div>{{ f.job }}</div></td>
                  <td role="cell" data-label="Lines"><div>{{ f.covered }} / {{ f.valid }}</div></td>
                  <td role="cell" data-label="Coverage">
                    <div class="gl-flex gl-items-center gl-gap-3">
                      <div class="gl-h-2 gl-rounded-full gl-overflow-hidden gl-grow" style="background:var(--gl-color-red-500,#dd2b0e)">
                        <div class="gl-h-full" style="background:var(--gl-color-green-500,#108548)" :style="{ width: `${f.pct}%` }"></div>
                      </div>
                      <span>{{ f.pct }}%</span>
                    </div>
                  </td>
                </tr>
              </tbody>
            </table>
          </template>
        </div>
        <div v-else-if="route.query.tab === 'terraform'" class="gl-p-5">
          <TerraformPlanViewer :plan="terraformReport" />
        </div>

        <div
          v-else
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
                            <span v-if="j.status === 'scheduled' && j.run_at" class="gl-mr-2 gl-text-sm gl-text-subtle gl-whitespace-nowrap">{{ startsIn(j.run_at) }}</span>
                            <div v-if="p.can_write && (j.status === 'manual' || j.status === 'scheduled')" class="gl-mr-2 gl-flex gl-items-center">
                              <button type="button" title="Run" :aria-label="`Run ${j.name}`" class="btn gl-button btn-default btn-sm btn-icon !gl-rounded-full" @click="play(j)">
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
    <!-- Details modal (Teleport to body to avoid v-if chain interruption) -->
    <Teleport to="body">
      <div v-if="selectedCase" class="gl-modal-backdrop" style="position:fixed;inset:0;background:rgba(0,0,0,.5);z-index:1000;display:flex;align-items:center;justify-content:center" @click.self="selectedCase = null">
        <div class="gl-modal gl-card" style="min-width:400px;max-width:640px;width:90%;background:#fff;border-radius:4px;padding:1.5rem">
          <div class="gl-flex gl-justify-between gl-items-start gl-mb-4">
            <h3 class="gl-m-0 gl-text-md gl-font-bold gl-break-all">{{ selectedCase.classname || selectedCase.suite }}</h3>
            <button type="button" class="btn gl-button btn-default btn-sm btn-icon gl-ml-4" @click="selectedCase = null">
              <Icon name="close" cls="s16 gl-fill-current gl-button-icon" />
            </button>
          </div>
          <table class="gl-w-full gl-text-sm gl-mb-4" style="border-collapse:collapse">
            <tr class="gl-border-b gl-border-default">
              <td class="gl-py-2 gl-pr-4 gl-font-bold" style="width:140px">Name</td>
              <td class="gl-py-2 gl-break-all">{{ selectedCase.name }}</td>
            </tr>
            <tr class="gl-border-b gl-border-default">
              <td class="gl-py-2 gl-pr-4 gl-font-bold">Execution time</td>
              <td class="gl-py-2">{{ selectedCase.duration.toFixed(2) }}s</td>
            </tr>
            <tr v-if="selectedCase.message">
              <td class="gl-py-2 gl-pr-4 gl-font-bold gl-align-top">Error</td>
              <td class="gl-py-2"><pre class="gl-m-0 gl-text-xs gl-whitespace-pre-wrap gl-text-red-500">{{ selectedCase.message }}</pre></td>
            </tr>
          </table>
          <div class="gl-flex gl-justify-end">
            <button type="button" class="btn gl-button btn-confirm btn-md" @click="selectedCase = null">
              <span class="gl-button-text">Close</span>
            </button>
          </div>
        </div>
      </div>
      <div v-if="selectedVuln" class="gl-modal-backdrop" style="position:fixed;inset:0;background:rgba(0,0,0,.5);z-index:1000;display:flex;align-items:center;justify-content:center" @click.self="closeVuln()" @keydown.esc="closeVuln()">
        <div ref="vulnDialog" role="dialog" aria-modal="true" aria-labelledby="vuln-title" tabindex="-1" class="gl-modal gl-card gl-bg-default" style="min-width:400px;max-width:720px;width:90%;max-height:90vh;overflow:auto;border-radius:4px;padding:1.5rem;outline:none">
          <div class="gl-flex gl-justify-between gl-items-start gl-mb-4">
            <h3 id="vuln-title" class="gl-m-0 gl-text-md gl-font-bold gl-break-all">{{ selectedVuln.name }}</h3>
            <button type="button" class="btn gl-button btn-default btn-sm btn-icon gl-ml-4" aria-label="Close" @click="closeVuln()">
              <Icon name="close" cls="s16 gl-fill-current gl-button-icon" />
            </button>
          </div>
          <table class="gl-w-full gl-text-sm gl-mb-4" style="border-collapse:collapse">
            <tr class="gl-border-b gl-border-default">
              <td class="gl-py-2 gl-pr-4 gl-font-bold" style="width:140px">Severity</td>
              <td class="gl-py-2 gl-capitalize">{{ selectedVuln.severity.toLowerCase() }}</td>
            </tr>
            <tr v-if="selectedVuln.scanner" class="gl-border-b gl-border-default">
              <td class="gl-py-2 gl-pr-4 gl-font-bold">Scanner</td>
              <td class="gl-py-2">{{ selectedVuln.scanner }}</td>
            </tr>
            <tr v-if="selectedVuln.job" class="gl-border-b gl-border-default">
              <td class="gl-py-2 gl-pr-4 gl-font-bold">Job</td>
              <td class="gl-py-2">{{ selectedVuln.job }}</td>
            </tr>
            <tr v-if="selectedVuln.cve" class="gl-border-b gl-border-default">
              <td class="gl-py-2 gl-pr-4 gl-font-bold">CVE</td>
              <td class="gl-py-2 gl-font-monospace">{{ selectedVuln.cve }}</td>
            </tr>
            <tr v-if="selectedVuln.identifiers?.length" class="gl-border-b gl-border-default">
              <td class="gl-py-2 gl-pr-4 gl-font-bold gl-align-top">Identifiers</td>
              <td class="gl-py-2">
                <div v-for="(id, i) in selectedVuln.identifiers" :key="i">
                  <a v-if="safeUrl(id.url)" :href="id.url" target="_blank" rel="noopener noreferrer">{{ id.name || id.value }}</a>
                  <span v-else>{{ id.name || id.value }}</span>
                </div>
              </td>
            </tr>
            <tr v-if="selectedVuln.package" class="gl-border-b gl-border-default">
              <td class="gl-py-2 gl-pr-4 gl-font-bold">Package</td>
              <td class="gl-py-2">{{ [selectedVuln.package, selectedVuln.version].filter(Boolean).join(' ') }}</td>
            </tr>
            <tr v-if="selectedVuln.image" class="gl-border-b gl-border-default">
              <td class="gl-py-2 gl-pr-4 gl-font-bold">Image</td>
              <td class="gl-py-2 gl-font-monospace gl-break-all">{{ selectedVuln.image }}</td>
            </tr>
            <tr v-if="selectedVuln.file" class="gl-border-b gl-border-default">
              <td class="gl-py-2 gl-pr-4 gl-font-bold">File</td>
              <td class="gl-py-2 gl-font-monospace gl-break-all">{{ selectedVuln.line ? `${selectedVuln.file}:${selectedVuln.line}` : selectedVuln.file }}</td>
            </tr>
            <tr v-if="selectedVuln.path || selectedVuln.host" class="gl-border-b gl-border-default">
              <td class="gl-py-2 gl-pr-4 gl-font-bold">Endpoint</td>
              <td class="gl-py-2 gl-font-monospace gl-break-all">{{ [selectedVuln.http_method, selectedVuln.path].filter(Boolean).join(' ') }}{{ selectedVuln.param ? ` (${selectedVuln.param})` : '' }}<template v-if="selectedVuln.host"> on {{ selectedVuln.host }}</template></td>
            </tr>
            <tr v-if="selectedVuln.class || selectedVuln.method" class="gl-border-b gl-border-default">
              <td class="gl-py-2 gl-pr-4 gl-font-bold">Code</td>
              <td class="gl-py-2 gl-font-monospace gl-break-all">{{ [selectedVuln.class, selectedVuln.method].filter(Boolean).join('.') }}</td>
            </tr>
            <tr v-if="selectedVuln.commit && /[^0]/.test(selectedVuln.commit)" class="gl-border-b gl-border-default">
              <td class="gl-py-2 gl-pr-4 gl-font-bold">Commit</td>
              <td class="gl-py-2 gl-font-monospace gl-break-all">{{ selectedVuln.commit }}</td>
            </tr>
            <tr v-if="selectedVuln.description" class="gl-border-b gl-border-default">
              <td class="gl-py-2 gl-pr-4 gl-font-bold gl-align-top">Description</td>
              <td class="gl-py-2"><Markdown :text="selectedVuln.description" /></td>
            </tr>
            <tr v-if="selectedVuln.solution" class="gl-border-b gl-border-default">
              <td class="gl-py-2 gl-pr-4 gl-font-bold gl-align-top">Solution</td>
              <td class="gl-py-2"><Markdown :text="selectedVuln.solution" /></td>
            </tr>
            <tr v-if="selectedVuln.links?.some((l) => safeUrl(l.url))">
              <td class="gl-py-2 gl-pr-4 gl-font-bold gl-align-top">Links</td>
              <td class="gl-py-2">
                <div v-for="(l, i) in selectedVuln.links.filter((l) => safeUrl(l.url))" :key="i" class="gl-break-all">
                  <a :href="l.url" target="_blank" rel="noopener noreferrer">{{ l.name || l.url }}</a>
                </div>
              </td>
            </tr>
          </table>
          <div class="gl-flex gl-justify-end">
            <button type="button" class="btn gl-button btn-confirm btn-md" @click="closeVuln()">
              <span class="gl-button-text">Close</span>
            </button>
          </div>
        </div>
      </div>
    </Teleport>
  </template>
</template>
