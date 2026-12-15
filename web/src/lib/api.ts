import type {
  InterviewCalendar,
  ApplicationPatch,
  ApplyStageResult,
  HideAppliedMode,
  InboxDashboardResponse,
  InboxEmailView,
  InboxItemView,
  InboxReclassifyResponse,
  InboxScanResponse,
  JobCoverLetterPDFResponse,
  JobCVPathResponse,
  JobDetailView,
  JobsPageResponse,
  MetaResponse,
  PipelineResponse,
  PrepareJobResponse,
  PrepareMode,
  QueueResponse,
  StatsResponse,
  Status,
} from "./types";

async function call<T>(url: string, init: RequestInit = {}): Promise<T> {
  const res = await fetch(url, {
    ...init,
    cache: "no-store",
    headers: { "Content-Type": "application/json", ...(init.headers ?? {}) },
  });
  const body = await res.json().catch(() => null);
  if (!res.ok) throw new Error((body as { error?: string } | null)?.error ?? `HTTP ${res.status}`);
  return body as T;
}

export const api = {
  interviews: () => call<InterviewCalendar>("/api/interviews"),
  schedule: (jobId: number, start: string, end?: string) =>
    call<void>("/api/interviews", { method: "POST", body: JSON.stringify({ jobId, start, end }) }),
  changeInterview: (id: string, patch: { jobId: number } | { hidden: true }) =>
    call<void>(`/api/interviews/${id}`, { method: "PATCH", body: JSON.stringify(patch) }),
  scanCalendar: () => call<InboxScanResponse>("/api/inbox/scan", {
    method: "POST", body: JSON.stringify({ calendarOnly: true, sinceDays: 60 }),
  }),
  meta: () => call<MetaResponse>("/api/meta"),
  stats: () => call<StatsResponse>("/api/stats"),
  jobs: (search: string) => call<JobsPageResponse>(`/api/jobs${search ? `?${search.replace(/^\?/, "")}` : ""}`),
  queue: (opts: { limit?: number; includeDuplicates?: boolean; hideApplied?: HideAppliedMode } = {}) => {
    const sp = new URLSearchParams();
    if (opts.limit) sp.set("limit", String(opts.limit));
    if (opts.hideApplied) sp.set("hideApplied", opts.hideApplied);
    else if (opts.includeDuplicates) sp.set("includeDuplicates", "1");
    const qs = sp.toString();
    return call<QueueResponse>(`/api/queue${qs ? `?${qs}` : ""}`);
  },
  setQueue: (ids: number[]) => call<{ count: number }>("/api/queue", { method: "PUT", body: JSON.stringify({ ids }) }),
  addToQueue: (ids: number[], top = false) =>
    call<{ count: number }>("/api/queue", { method: "POST", body: JSON.stringify({ ids, top }) }),
  removeFromQueue: (id: number) => call<{ removed: number }>(`/api/queue/${id}`, { method: "DELETE" }),
  clearQueue: () => call<{ cleared: boolean }>("/api/queue", { method: "DELETE" }),
  pipeline: (showClosed: boolean) => call<PipelineResponse>(`/api/pipeline${showClosed ? "?closed=1" : ""}`),
  inbox: () => call<InboxDashboardResponse>("/api/inbox"),
  inboxEmail: (id: number) => call<InboxEmailView>(`/api/inbox/${id}/email`),
  resolveInboxItem: (id: number, actionState: "open" | "done" | "dismissed", jobStatus?: Status) =>
    call<InboxItemView>(`/api/inbox/${id}`, { method: "PATCH", body: JSON.stringify({ actionState, jobStatus }) }),
  scanInbox: (opts: { sinceDays?: number; dryRun?: boolean } = {}) =>
    call<InboxScanResponse>("/api/inbox/scan", { method: "POST", body: JSON.stringify(opts) }),
  reclassifyInbox: () => call<InboxReclassifyResponse>("/api/inbox/reclassify", { method: "POST" }),
  job: (id: number) => call<JobDetailView>(`/api/jobs/${id}`),
  prepareJob: (id: number, modeOrOpts: PrepareMode | { mode?: PrepareMode } = "factual") => {
    const mode = typeof modeOrOpts === "string" ? modeOrOpts : (modeOrOpts.mode ?? "factual");
    return call<PrepareJobResponse>(`/api/jobs/${id}/prepare`, {
      method: "POST",
      body: JSON.stringify({ mode }),
    });
  },
  applyJob: (id: number) => call<ApplyStageResult>(`/api/jobs/${id}/apply`, { method: "POST" }),
  ensureCvPath: (id: number) => call<JobCVPathResponse>(`/api/jobs/${id}/cv-path`, { method: "POST" }),
  ensureCoverLetterPdfPath: (id: number) =>
    call<JobCoverLetterPDFResponse>(`/api/jobs/${id}/cover-letter-pdf`, { method: "POST" }),
  coverLetterPdfUrl: (id: number) => `/api/jobs/${id}/cover-letter-pdf`,
  upsertApplication: (id: number, patch: ApplicationPatch) =>
    call<JobDetailView>(`/api/jobs/${id}/application`, { method: "PUT", body: JSON.stringify(patch) }),
  setStatus: (id: number, status: Status, note?: string) =>
    call<JobDetailView>(`/api/jobs/${id}/status`, { method: "PATCH", body: JSON.stringify({ status, note }) }),
  addNote: (id: number, text: string) =>
    call<JobDetailView>(`/api/jobs/${id}/notes`, { method: "POST", body: JSON.stringify({ text }) }),
  bulkStatus: (ids: number[], status: Status) =>
    call<{ updated: number }>(`/api/jobs/bulk-status`, { method: "POST", body: JSON.stringify({ ids, status }) }),
  createJob: (input: Record<string, unknown>) =>
    call<{ id: number; merged: boolean }>(`/api/jobs`, { method: "POST", body: JSON.stringify(input) }),
};
