import type {
  InboxDashboardResponse,
  InboxEmailView,
  InboxItemView,
  InboxReclassifyResponse,
  InboxScanResponse,
  JobDetailView,
  JobsPageResponse,
  MetaResponse,
  PipelineResponse,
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
  meta: () => call<MetaResponse>("/api/meta"),
  stats: () => call<StatsResponse>("/api/stats"),
  jobs: (search: string) => call<JobsPageResponse>(`/api/jobs${search ? `?${search.replace(/^\?/, "")}` : ""}`),
  pipeline: (showClosed: boolean) => call<PipelineResponse>(`/api/pipeline${showClosed ? "?closed=1" : ""}`),
  inbox: () => call<InboxDashboardResponse>("/api/inbox"),
  inboxEmail: (id: number) => call<InboxEmailView>(`/api/inbox/${id}/email`),
  resolveInboxItem: (id: number, actionState: "open" | "done" | "dismissed", jobStatus?: Status) =>
    call<InboxItemView>(`/api/inbox/${id}`, { method: "PATCH", body: JSON.stringify({ actionState, jobStatus }) }),
  scanInbox: (opts: { sinceDays?: number; dryRun?: boolean } = {}) =>
    call<InboxScanResponse>("/api/inbox/scan", { method: "POST", body: JSON.stringify(opts) }),
  reclassifyInbox: () => call<InboxReclassifyResponse>("/api/inbox/reclassify", { method: "POST" }),
  job: (id: number) => call<JobDetailView>(`/api/jobs/${id}`),
  setStatus: (id: number, status: Status, note?: string) =>
    call<JobDetailView>(`/api/jobs/${id}/status`, { method: "PATCH", body: JSON.stringify({ status, note }) }),
  addNote: (id: number, text: string) =>
    call<JobDetailView>(`/api/jobs/${id}/notes`, { method: "POST", body: JSON.stringify({ text }) }),
  bulkStatus: (ids: number[], status: Status) =>
    call<{ updated: number }>(`/api/jobs/bulk-status`, { method: "POST", body: JSON.stringify({ ids, status }) }),
  createJob: (input: Record<string, unknown>) =>
    call<{ id: number; merged: boolean }>(`/api/jobs`, { method: "POST", body: JSON.stringify(input) }),
};
