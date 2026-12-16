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
export type HideAppliedMode = "none" | "active" | "any";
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
  queueRank: number | null;
  priorApplications: number;
  activeApplications?: number;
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

export interface FormField {
  path: string;
  title: string;
  type: string;
  required: boolean;
  options?: string[];
}

export interface ApplicationView {
  applyUrl: string | null;
  atsType: string | null;
  emailAlias: string | null;
  salaryAsk: string | null;
  cvVariant: string | null;
  coverLetter: string | null;
  hasCoverLetterPdfSource?: boolean;
  notes: string | null;
  hasFormSchema: boolean;
  formFieldCount: number;
  essayCount: number;
  requiredEssayCount: number;
  unansweredEssayCount: number;
  noAiAttestation?: boolean;
  formFields?: FormField[];
  answers: ResolvedAnswer[];
  answersRaw?: Record<string, unknown>;
  updatedAt: string;
}

export interface ApplicationPatch {
  applyUrl?: string | null;
  atsType?: string | null;
  emailAlias?: string | null;
  salaryAsk?: string | null;
  cvVariant?: string | null;
  coverLetter?: string | null;
  notes?: string | null;
  answers?: Record<string, unknown>;
  replaceAnswers?: boolean;
}

export interface QueueApplicationSummary {
  applyUrl: string | null;
  atsType: string | null;
  emailAlias: string | null;
  salaryAsk: string | null;
  cvVariant: string | null;
  hasFormSchema: boolean;
  formFieldCount: number;
  essayCount: number;
  requiredEssayCount: number;
  unansweredEssayCount: number;
  answerCount: number;
  hasCoverLetter: boolean;
  hasCoverLetterPdfSource?: boolean;
  hasNotes: boolean;
  updatedAt: string;
}

export type PrepareMode = "factual" | "essays" | "cover_letter" | "full";

export type PrepJobState =
  | "available"
  | "pending"
  | "running"
  | "scheduled"
  | "retryable"
  | "completed"
  | "discarded"
  | "cancelled";

export interface PrepJobStatus {
  id: number;
  mode?: PrepareMode;
  state: PrepJobState;
  attempt: number;
  maxAttempts: number;
  lastError?: string;
  createdAt: string;
  attemptedAt?: string | null;
  finalizedAt?: string | null;
}

export interface PrepareJobResponse {
  jobId: number;
  mode?: PrepareMode;
  riverJobId: number;
  state: PrepJobState;
  duplicate: boolean;
  prepJob: PrepJobStatus | null;
}

export interface ApplyFieldLog {
  status: "ok" | "manual" | "info";
  field: string;
  value?: string;
  raw: string;
}

export interface ApplyStageResult {
  jobId: number;
  company: string;
  title: string;
  ats: string;
  applyUrl: string;
  cvFileName: string;
  cvPath?: string;
  coverLetter?: string;
  coverLetterPdfPath?: string;
  coverLetterPdfFilename?: string;
  filledCount: number;
  manualCount: number;
  manualFields: string[];
  fields: ApplyFieldLog[];
  warning?: string;
  cdpUrl: string;
}

export interface JobCVPathResponse {
  path: string;
  filename: string;
}

export interface JobCoverLetterPDFResponse {
  path: string;
  filename: string;
  source: string;
}

export function isPrepJobActive(job: PrepJobStatus | null | undefined): boolean {
  if (!job) return false;
  return (
    job.state === "available" ||
    job.state === "pending" ||
    job.state === "running" ||
    job.state === "scheduled" ||
    job.state === "retryable"
  );
}

export function isPrepJobFailed(job: PrepJobStatus | null | undefined): boolean {
  if (!job) return false;
  return job.state === "discarded" || job.state === "cancelled";
}

export interface QueueItemView extends JobListView {
  position: number;
  explicit: boolean;
  effectiveUrl: string | null;
  detectedAts: string | null;
  activeCompany: boolean;
  ready: boolean;
  application: QueueApplicationSummary | null;
  prepJob: PrepJobStatus | null;
}

export interface QueueResponse {
  items: QueueItemView[];
  total: number;
  explicitCount: number;
  totalExplicitCount?: number;
  readyCount: number;
  stagedCount: number;
  skippedActiveCompanies: number;
  skippedAppliedCompanies?: number;
  hideApplied?: HideAppliedMode;
  includeDuplicates: boolean;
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
  prepJob: PrepJobStatus | null;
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
  queueCount: number;
  explicitQueueCount: number;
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
  hideApplied?: HideAppliedMode;
  hiddenCompanyCount?: number;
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
  syncCapable?: boolean;
  prepEnabled?: boolean;
  essayModel?: string;
  applyEnabled?: boolean;
  cdpUrl?: string;
  browserProfile?: string;
  version: string;
}

export function isStatus(v: unknown): v is Status {
  return typeof v === "string" && (STATUSES as readonly string[]).includes(v);
}

export interface InterviewRole {
  jobId: number;
  company: string;
  title: string;
}
export interface Interview extends InterviewRole {
  id: string;
  start: string;
  end?: string;
  review: boolean;
  source: "manual" | "invite" | "email";
}
export interface InterviewCalendar {
  events: Interview[];
  roles: InterviewRole[];
}
