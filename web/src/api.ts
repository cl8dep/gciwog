// Types mirror internal/api/types.go; the API spec is at /api/v1/swagger.json.
import { ref } from 'vue';

export interface User { login: string; name: string; admin: boolean; local: boolean; read_only: boolean; version: string }
export interface Author { id?: string; name: string; avatar?: string }
export interface MergeRequest { iid: number; title: string; url: string; target_branch: string }
export interface PipelineRef { id: number; repo: string; status: string }
export interface Stage { name: string; status: string; jobs?: Job[] }
export interface Artifact { type: string; filename: string; size: number; expire_at?: string }
export interface Pipeline {
  id: number; title: string; status: string; repo: string; ref: string; tag: boolean; sha: string
  commit_url?: string; repo_url?: string; author?: Author; source: string; forge?: string; error?: string
  created: string; finished?: string; duration: number; merge_request?: MergeRequest; job_count: number; stages: Stage[]
  fork?: string; approval?: 'waiting' | 'approved'
}
export interface Job {
  id: number; name: string; stage: string; status: string; when: string; allow_failure: boolean; image?: string; manual_confirmation?: string
  started?: string; finished?: string; run_at?: string; duration: number; failure_reason?: string; retried?: boolean
  downstream?: PipelineRef; pipeline_id: number
}
export interface JobListItem extends Job { pipeline: Pipeline; can_write: boolean }
export interface Runner {
  id: number; name: string; tags: string[]; run_untagged: boolean; contacted?: string; online: boolean
  version?: string; platform?: string; executor?: string; ip?: string; running_jobs?: number[]
}
export interface JobDetail extends Job {
  queued: number; exit_code?: number; attempt: number; tags: string[]; runner?: Runner; environment?: string
  artifacts: Artifact[]; log_expired?: boolean; pipeline: Pipeline; stage_jobs: Job[]; latest_id?: number; can_write: boolean
}
export interface Trigger { id: number; description: string; created: string; last_used?: string }
export interface CreatedTrigger extends Trigger { token: string }
export interface ForkPolicy { policy: string; inherited: string }
export interface PipelineArtifact extends Artifact { job_id: number }
export interface PipelineDetail extends Pipeline { jobs: Job[]; artifacts: PipelineArtifact[]; upstream?: PipelineRef; can_write: boolean }
export interface Trace { offset: number; size: number; next: number; content: string; complete: boolean }
export interface CreatedRunner extends Runner { token: string; url: string }

export interface CoverageReport {
  lines_covered: number; lines_valid: number; branches_covered?: number; branches_valid?: number
  files_total: number; files: { path: string; covered: number; valid: number }[]
}
export interface JUnitCase {
  suite: string; name: string; classname?: string; duration: number
  status: 'passed' | 'failed' | 'skipped' | 'error'; message?: string
}
export interface JUnitSuite {
  name: string; total: number; passed: number; failed: number; skipped: number; errors: number
  duration: number; cases: JUnitCase[] | null
}

export interface PerformanceSubject {
  subject: string; metrics: { name: string; value: number | string; desiredSize?: 'larger' | 'smaller' }[]
}

export interface LoadPerformance { metrics: Record<string, Record<string, number>>; truncated?: boolean }

export interface Vulnerability {
  severity: string; name: string; cve?: string; package?: string; version?: string; image?: string; file?: string; line?: number; end_line?: number; class?: string; method?: string; host?: string; http_method?: string; path?: string; param?: string; commit?: string; description?: string; solution?: string
  identifiers?: { type: string; name?: string; value: string; url?: string }[]; links?: { name?: string; url: string }[]
}

export interface VulnerabilityReport { total: number; counts: Record<string, number>; scanner?: string; scanned_resources?: number; vulnerabilities: Vulnerability[] }

export interface A11yIssue { code?: string; type: string; message: string; context?: string; selector?: string; runner?: string }
export interface A11yReport { total: number; truncated?: boolean; counts: Record<string, number>; pages: { url: string; counts: Record<string, number>; issues: A11yIssue[] }[] }

export interface Component { name: string; type?: string; version?: string; purl?: string; licenses?: { name: string; url?: string }[] }
export interface LicenseReport { total: number; truncated?: boolean; unlicensed: number; licenses: Record<string, number>; components: Component[] }

export interface Delivery {
  id: number;
  received_at: string;
  forge: string;
  repo: string;
  event: string;
  ref: string;
  sha: string;
  status: 'accepted' | 'rejected' | 'ignored';
  pipeline_id?: number;
  error?: string;
  headers?: string;
  payload?: string;
}

export interface ScopeVar { id: number; forge: string; org: string; repo: string; env: string; key: string; value: string }
export interface ScopeSecret { id: number; forge: string; org: string; repo: string; env: string; key: string }
export interface Environment { id: number; name: string; description: string }
export interface ForgeOrg { id: number; forge: string; name: string; display_name?: string }
export interface ForgeRepo { id: number; forge: string; org: string; name: string }
export interface RunRepo { forge: string; repo: string }
export interface RunVariable { key: string; value: string; description?: string; options?: string[] }
export interface ServerLog {
  id: number;
  logged_at: string;
  level: string;
  msg: string;
  fields?: string;
}

export class HttpError extends Error {
  constructor(public status: number, message: string) {
    super(message);
  }
}

// The signed-in user, loaded by the layout.
export const session = ref<User | null>(null);

async function request(method: string, path: string, body?: unknown): Promise<Response> {
  const res = await fetch('/api/v1' + path, {
    method,
    headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (res.status === 401 && location.pathname !== '/login') location.assign('/login?next=' + encodeURIComponent(location.pathname + location.search));
  if (!res.ok) {
    let msg = res.statusText;
    try {
      msg = (await res.json()).message;
    } catch {
      // Not JSON: keep the status text.
    }
    throw new HttpError(res.status, msg);
  }
  return res;
}

export const get = async <T>(path: string): Promise<T> => (await request('GET', path)).json();
export const post = (path: string, body?: unknown) => request('POST', path, body);
export const put = (path: string, body?: unknown) => request('PUT', path, body);
export const del = (path: string) => request('DELETE', path);

// list reads one page and the total count across pages.
export async function list<T>(path: string, params: Record<string, string | number>): Promise<{ items: T[]; total: number }> {
  const q = new URLSearchParams(Object.entries(params).map(([k, v]) => [k, String(v)]));
  const res = await request('GET', `${path}?${q}`);
  return { items: await res.json(), total: Number(res.headers.get('X-Total')) };
}
