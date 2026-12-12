export const STATUSES = [
  "new",
  "skipped",
  "shortlisted",
  "applied",
  "interviewing",
  "offer",
  "rejected",
  "ghosted",
  "withdrawn",
  "closed",
] as const;

export type Status = (typeof STATUSES)[number];
export type RemoteMode = "remote" | "hybrid" | "onsite" | "unknown";
export type SortKey = "score" | "company" | "title" | "status" | "salary" | "updated" | "posted" | "newest";
export type SortDir = "asc" | "desc";

export interface TriageResult {
  score: number;
  verdict: "apply" | "maybe" | "skip";
  oneLiner: string;
  subscores?: Record<string, number>;
  pros?: string[];
  cons?: string[];
  redFlags?: string[];
}

export interface JobListView {
  id: number;
  company: string;
  title: string;
  location: string | null;
  remote: RemoteMode | null;
  salary: string;
  status: Status;
  score: number | null;
  verdict: TriageResult["verdict"] | null;
  oneLiner: string | null;
  url: string | null;
  seen: string;
  seenRel: string;
  posted: string;
  updatedRel: string;
  applied: string | null;
  daysInStage: number | null;
  priorApplications: number;
  otherOpenRoles: number;
}

export interface RelatedJobView {
  id: number;
  title: string;
  status: Status;
  score: number | null;
  when: string;
}

export interface ResolvedAnswer {
  key: string;
  question: string;
  value: unknown;
}

export interface ApplicationView {
  applyUrl: string | null;
  atsType: string | null;
  emailAlias: string | null;
  salaryAsk: string | null;
  cvVariant: string | null;
  coverLetter: string | null;
  notes: string | null;
  answers: ResolvedAnswer[];
  answersRaw?: Record<string, unknown>;
  updatedAt: string;
}

export interface JobDetailView extends JobListView {
  description: string | null;
  triage: TriageResult | null;
  triageModel: string | null;
  triagedAt: string;
  salaryRaw: { min: number | null; max: number | null; currency: string | null; period: string | null };
  events: Array<{ id: number; at: string; atRel: string; kind: string; actor: string; detail: string }>;
  sightings: Array<{ id: number; source: string; url: string | null; rawUrl: string; seen: string }>;
  emails?: InboxItemView[];
  application: ApplicationView | null;
  related: { prior: RelatedJobView[]; open: RelatedJobView[] };
}

export const TABS = [
  { key: "shortlisted", label: "Shortlisted", statuses: ["shortlisted"] as Status[] },
  { key: "review", label: "To review", statuses: ["new", "shortlisted"] as Status[] },
  { key: "active", label: "In progress", statuses: ["applied", "interviewing", "offer"] as Status[] },
  { key: "rejected", label: "Rejected / Ghosted", statuses: ["rejected", "ghosted", "withdrawn", "closed"] as Status[] },
  { key: "skipped", label: "Skipped", statuses: ["skipped"] as Status[] },
  { key: "all", label: "All", statuses: [...STATUSES] as Status[] },
] as const;

export type TabKey = (typeof TABS)[number]["key"];

export interface StatsResponse {
  counts: Record<Status, number>;
  total: number;
  appliedLast7Days: number;
  addedLast7Days: number;
  triagedCount: number;
  avgShortlistScore: number | null;
  actionableInbox: number;
  tabs: Record<TabKey, number>;
}

export interface InboxItemView {
  id: number;
  jobId: number;
  company: string;
  title: string;
  jobStatus: Status;
  label: "next_step" | "rejected" | "received" | "unknown";
  confidence: "high" | "low";
  evidence: string;
  receivedAt: string;
  receivedRel: string;
  archived: boolean;
  hasEmail: boolean;
  actionState: "open" | "done" | "dismissed";
}

export interface InboxEmailView {
  id: number;
  jobId: number;
  company: string;
  title: string;
  jobStatus: Status;
  label: "next_step" | "rejected" | "received" | "unknown";
  confidence: "high" | "low";
  evidence: string;
  receivedAt: string;
  archived: boolean;
  from: string;
  fromName?: string;
  to?: string[];
  subject: string;
  date: string;
  textBody: string;
  htmlBody?: string;
}

export interface InboxDashboardResponse {
  actionable: InboxItemView[];
  handled: InboxItemView[];
  staleApplied: JobListView[];
  topShortlisted: JobListView[];
  mailEncryptionEnabled: boolean;
  counts: {
    open: number;
    nextStep: number;
    needsReview: number;
    handled: number;
    archived: number;
    staleApplied: number;
  };
}

export interface InboxScanResponse {
  scanned: number;
  related: number;
  backfilled: number;
  archived: number;
  actionable: number;
  storedEmails: boolean;
  provider: string;
  aliasMatching: boolean;
}

export interface InboxReclassifyResponse {
  checked: number;
  updated: number;
}

export interface JobsPageResponse {
  items: JobListView[];
  total: number;
  offset: number;
  limit: number;
}

export interface PipelineColumn {
  status: Status;
  total: number;
  items: JobListView[];
}

export interface PipelineResponse {
  columns: PipelineColumn[];
  showClosed: boolean;
}

export interface MetaResponse {
  cvNamePrefix: string;
  backend: string;
  version: string;
}

export function isStatus(v: unknown): v is Status {
  return typeof v === "string" && (STATUSES as readonly string[]).includes(v);
}
