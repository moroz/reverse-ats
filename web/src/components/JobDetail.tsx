import { useEffect, useRef, useState } from "react";
import {
  AlertTriangle,
  AppWindow,
  Check,
  CheckCircle2,
  Copy,
  ExternalLink,
  FileCheck2,
  FilePenLine,
  FileText,
  History,
  Loader2,
  MailOpen,
  MessageSquarePlus,
  Minus,
  Pencil,
  Pin,
  PinOff,
  Plus,
  RotateCw,
  Sparkles,
  Trash2,
  X,
} from "lucide-react";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Progress } from "@/components/ui/progress";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { Textarea } from "@/components/ui/textarea";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { api } from "@/lib/api";
import { Link, useRouter } from "@/lib/router";
import { cvFilename } from "@/lib/safe";
import {
  isPrepJobActive,
  isPrepJobFailed,
  STATUSES,
  type ApplicationPatch,
  type ApplyStageResult,
  type InboxItemView,
  type JobDetailView,
  type PrepareMode,
  type RelatedJobView,
  type Status,
} from "@/lib/types";
import { cn } from "@/lib/utils";
import { RoleInterviews } from "./Interviews";
import { EmailViewerDialog, InboxLabelBadge } from "./EmailViewerDialog";
import {
  EssayCountBadge,
  PrepJobBadge,
  QueueRankBadge,
  RemotePill,
  SalaryBadge,
  ScoreBadge,
  StatusBadge,
  VerdictPill,
} from "./job-badges";
import { useToast } from "./Toast";

const QUICK: Array<{ status: Status; label: string }> = [
  { status: "applied", label: "Mark applied" },
  { status: "interviewing", label: "Interviewing" },
  { status: "rejected", label: "Rejected" },
  { status: "closed", label: "Closed" },
  { status: "ghosted", label: "Ghosted" },
  { status: "skipped", label: "Skip" },
];

const SUBSCORES = ["role", "seniority", "stack", "compensation", "location", "company"] as const;

function Section({ title, children, right }: { title: string; children: React.ReactNode; right?: React.ReactNode }) {
  return (
    <>
      <Separator />
      <section className="px-5 py-4">
        <div className="mb-2.5 flex items-center justify-between gap-2">
          <h3 className="text-xs font-semibold tracking-wide text-muted-foreground uppercase">{title}</h3>
          {right}
        </div>
        {children}
      </section>
    </>
  );
}

export function JobDetailPanel({
  job,
  cvNamePrefix = "CV",
  essayModel,
  onChanged,
  headingLevel = 2,
  stageResult: externalStageResult,
  onStageResult,
}: {
  job: JobDetailView;
  cvNamePrefix?: string;
  essayModel?: string;
  onChanged?: (j: JobDetailView) => void;
  headingLevel?: 1 | 2;
  stageResult?: ApplyStageResult | null;
  onStageResult?: (res: ApplyStageResult | null) => void;
}) {
  const Heading = headingLevel === 1 ? "h1" : "h2";
  const { refresh } = useRouter();
  const toast = useToast();
  const [current, setCurrent] = useState(job);
  const [prevJob, setPrevJob] = useState(job);
  const [statusDraft, setStatusDraft] = useState<Status>(job.status);
  const [statusNote, setStatusNote] = useState("");
  const [note, setNote] = useState("");
  const [busy, setBusy] = useState(false);
  const [prepSubmitting, setPrepSubmitting] = useState(false);
  const [applying, setApplying] = useState(false);
  const [localStageResult, setLocalStageResult] = useState<ApplyStageResult | null>(null);
  const [viewingEmail, setViewingEmail] = useState<InboxItemView | null>(null);
  const [showCoverLetter, setShowCoverLetter] = useState(false);
  const [editingApp, setEditingApp] = useState(false);

  if (job !== prevJob) {
    const jobChanged = job.id !== prevJob.id;
    setPrevJob(job);
    setCurrent(job);
    setStatusDraft(job.status);
    setEditingApp(false);
    if (jobChanged) {
      setLocalStageResult(null);
    }
  }
  const j = current;
  const effectiveApplyUrl = j.application?.applyUrl || j.url;
  const activeStageResult =
    externalStageResult !== undefined
      ? externalStageResult && externalStageResult.jobId === j.id
        ? externalStageResult
        : null
      : localStageResult && localStageResult.jobId === j.id
        ? localStageResult
        : null;
  const prepActive = isPrepJobActive(j.prepJob);
  const prepFailed = isPrepJobFailed(j.prepJob);
  const prepRetryable = j.prepJob?.state === "retryable";
  const statusRef = useRef(j.status);
  statusRef.current = j.status;
  const lastFocusRefreshRef = useRef(0);

  useEffect(() => {
    let cancelled = false;
    const jobId = j.id;
    const syncOnReturn = async () => {
      if (document.visibilityState !== "visible") return;
      const now = Date.now();
      if (now - lastFocusRefreshRef.current < 600) return;
      lastFocusRefreshRef.current = now;
      try {
        const next = await api.job(jobId);
        if (cancelled) return;
        const statusChanged = next.status !== statusRef.current;
        setCurrent(next);
        setStatusDraft(next.status);
        onChanged?.(next);
        if (statusChanged) {
          refresh();
        }
      } catch {
        // Ignore transient errors on focus refresh.
      }
    };
    const onFocus = () => {
      void syncOnReturn();
    };
    const onVisibility = () => {
      if (document.visibilityState === "visible") {
        void syncOnReturn();
      }
    };
    window.addEventListener("focus", onFocus);
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      cancelled = true;
      window.removeEventListener("focus", onFocus);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [j.id, onChanged, refresh]);

  useEffect(() => {
    if (!prepActive) return;
    let cancelled = false;
    const jobId = j.id;
    const timer = window.setInterval(async () => {
      try {
        const next = await api.job(jobId);
        if (cancelled) return;
        setCurrent(next);
        setStatusDraft(next.status);
        onChanged?.(next);
        if (!isPrepJobActive(next.prepJob)) {
          refresh();
          const mode = next.prepJob?.mode;
          if (next.prepJob?.state === "completed") {
            toast(
              mode === "cover_letter"
                ? `Drafted cover letter for #${next.id} ${next.company}`
                : mode === "essays"
                  ? `Drafted essays for #${next.id} ${next.company}`
                  : `Prepared factual fields for #${next.id} ${next.company}`,
            );
          } else if (isPrepJobFailed(next.prepJob)) {
            toast(
              mode === "cover_letter"
                ? `Cover letter drafting failed for #${next.id} ${next.company}`
                : mode === "essays"
                  ? `Essay drafting failed for #${next.id} ${next.company}`
                  : `Factual prep failed for #${next.id} ${next.company}`,
              "error",
            );
          }
        }
      } catch {
        // Ignore transient poll errors; next tick retries.
      }
    }, 2000);
    return () => {
      cancelled = true;
      window.clearInterval(timer);
    };
  }, [prepActive, j.id, onChanged, refresh, toast]);

  async function applyInBrave() {
    setApplying(true);
    try {
      const res = await api.applyJob(j.id);
      setLocalStageResult(res);
      onStageResult?.(res);
      toast(
        `Staged #${res.jobId} ${res.company} in Brave (${res.filledCount} filled, ${res.manualCount} manual)`,
      );
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), "error");
    } finally {
      setApplying(false);
    }
  }

  function dismissStageResult() {
    setLocalStageResult(null);
    onStageResult?.(null);
  }

  async function prepareWithAI(mode: PrepareMode = "factual") {
    setPrepSubmitting(true);
    try {
      const res = await api.prepareJob(j.id, { mode });
      const next: JobDetailView = { ...j, prepJob: res.prepJob ?? j.prepJob };
      setCurrent(next);
      onChanged?.(next);
      const modeLabel =
        mode === "cover_letter"
          ? "cover letter drafting"
          : mode === "essays"
            ? "essay drafting"
            : "factual prep";
      if (res.duplicate && res.state !== "available") {
        toast(`#${j.id} ${j.company} ${modeLabel} is already ${res.state}`);
      } else {
        toast(`Queued ${modeLabel} for #${j.id} ${j.company}`);
      }
      refresh();
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), "error");
    } finally {
      setPrepSubmitting(false);
    }
  }

  async function run(p: Promise<JobDetailView>, msg: string) {
    setBusy(true);
    try {
      const next = await p;
      setCurrent(next);
      setStatusDraft(next.status);
      onChanged?.(next);
      toast(msg);
      refresh();
      return true;
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), "error");
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function setStatus(status: Status, n?: string) {
    if (await run(api.setStatus(j.id, status, n), `#${j.id} → ${status}`)) setStatusNote("");
  }

  async function toggleQueuePin() {
    setBusy(true);
    try {
      if (j.queueRank != null) {
        await api.removeFromQueue(j.id);
        toast(`Removed #${j.id} from explicit queue`);
      } else {
        await api.addToQueue([j.id], true);
        toast(`Pinned #${j.id} to top of queue`);
      }
      const next = await api.job(j.id);
      setCurrent(next);
      onChanged?.(next);
      refresh();
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), "error");
    } finally {
      setBusy(false);
    }
  }

  async function copyText(text: string, label?: string) {
    try {
      await navigator.clipboard.writeText(text);
      toast(label ? `Copied ${label}` : `Copied ${text}`);
    } catch {
      toast(text);
    }
  }

  async function copyCvPath() {
    try {
      const res = await api.ensureCvPath(j.id);
      await copyText(res.path);
    } catch (e) {
      toast((e as Error).message, "error");
    }
  }

  async function copyCoverLetterPdfPath() {
    try {
      const res = await api.ensureCoverLetterPdfPath(j.id);
      await copyText(res.path);
    } catch (e) {
      toast((e as Error).message, "error");
    }
  }

  const t = j.triage;
  const cvName = cvFilename(j.title, j.company, cvNamePrefix);
  const isOpenRole = j.status === "new" || j.status === "shortlisted";
  const hasCoverLetterPdf = Boolean(j.application?.coverLetter || j.application?.hasCoverLetterPdfSource);

  return (
    <article className="flex flex-col pb-10">
      <div className="flex flex-col gap-3.5 px-5 pt-5 pb-4">
        <div className="flex items-start gap-3">
          <ScoreBadge score={j.score} size="lg" />
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2 text-sm text-muted-foreground">
              <span className="font-semibold text-foreground">{j.company}</span>
              <span className="num text-xs">#{j.id}</span>
              <QueueRankBadge rank={j.queueRank} />
              <StatusBadge status={j.status} />
            </div>
            <Heading className="mt-0.5 text-lg leading-snug font-semibold text-balance">{j.title}</Heading>
            <div className="mt-1.5 flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
              {j.location && <span>{j.location}</span>}
              <RemotePill remote={j.remote} />
              <SalaryBadge salary={j.salary} />
              <span className="num">posted {j.posted}</span>
              <span className="num">· seen {j.seen}</span>
              {j.applied && <span className="num font-medium text-blue-600 dark:text-blue-400">· applied {j.applied}</span>}
            </div>
          </div>
        </div>

        <RoleInterviews key={j.id} jobId={j.id} active={j.status === "applied" || j.status === "interviewing" || j.status === "offer"} />
        <div className="flex flex-wrap items-center gap-2">
          {effectiveApplyUrl ? (
            <>
              <Button type="button" size="sm" disabled={busy || applying} onClick={applyInBrave}>
                {applying ? (
                  <Loader2 className="size-3.5 animate-spin" aria-hidden />
                ) : (
                  <AppWindow className="size-3.5" aria-hidden />
                )}
                {applying ? "Staging in Brave…" : "Apply in Brave"}
              </Button>
              <Button variant="outline" size="sm" asChild>
                <a href={effectiveApplyUrl} target="_blank" rel="noopener noreferrer">
                  Open URL <ExternalLink className="size-3.5" aria-hidden />
                  <span className="sr-only">(opens in new tab)</span>
                </a>
              </Button>
            </>
          ) : (
            <Badge variant="destructive">No safe http(s) URL</Badge>
          )}
          {QUICK.filter((q) => q.status !== j.status).map((q) => (
            <Button key={q.status} type="button" variant="outline" size="sm" disabled={busy} onClick={() => setStatus(q.status)}>
              {q.label}
            </Button>
          ))}
          {isOpenRole && (
            <Button type="button" variant="outline" size="sm" disabled={busy} onClick={toggleQueuePin}>
              {j.queueRank != null ? (
                <>
                  <PinOff className="size-3.5" aria-hidden /> Unpin Q{j.queueRank}
                </>
              ) : (
                <>
                  <Pin className="size-3.5" aria-hidden /> Pin to top
                </>
              )}
            </Button>
          )}
          <Tooltip>
            <TooltipTrigger asChild>
              <Button type="button" variant="secondary" size="sm" onClick={copyCvPath}>
                <Copy className="size-3.5" aria-hidden /> Copy CV path
              </Button>
            </TooltipTrigger>
            <TooltipContent>Materialize {cvName} and copy full path for file picker</TooltipContent>
          </Tooltip>
          {hasCoverLetterPdf && (
            <>
              <Tooltip>
                <TooltipTrigger asChild>
                  <Button type="button" variant="secondary" size="sm" onClick={copyCoverLetterPdfPath}>
                    <Copy className="size-3.5" aria-hidden /> Copy cover letter PDF
                  </Button>
                </TooltipTrigger>
                <TooltipContent>Compile cover letter PDF via Typst and copy full path for file picker</TooltipContent>
              </Tooltip>
              <Button variant="outline" size="sm" asChild>
                <a href={api.coverLetterPdfUrl(j.id)} target="_blank" rel="noreferrer">
                  <FileText className="size-3.5" aria-hidden /> Preview PDF
                  <span className="sr-only">(opens in new tab)</span>
                </a>
              </Button>
            </>
          )}
        </div>

        <form
          className="flex flex-wrap items-center gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            setStatus(statusDraft, statusNote);
          }}
        >
          <Select value={statusDraft} onValueChange={(v) => setStatusDraft(v as Status)}>
            <SelectTrigger aria-label="Status" size="sm" className="w-36 capitalize">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {STATUSES.map((s) => (
                <SelectItem key={s} value={s} className="capitalize">
                  {s}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Input
            aria-label="Note for this status change"
            value={statusNote}
            onChange={(e) => setStatusNote(e.target.value)}
            placeholder="Optional note for this change…"
            className="h-7 min-w-48 flex-1 text-sm"
            maxLength={2000}
          />
          <Button type="submit" variant="outline" size="sm" disabled={busy || (statusDraft === j.status && !statusNote.trim())}>
            <Check className="size-3.5" aria-hidden /> Update
          </Button>
        </form>

        {activeStageResult && (
          <Alert className="border-emerald-500/35 bg-emerald-500/8">
            <CheckCircle2 className="size-4 text-emerald-600 dark:text-emerald-400" aria-hidden />
            <AlertTitle className="flex flex-wrap items-center justify-between gap-2 text-xs font-semibold">
              <div className="flex flex-wrap items-center gap-1.5">
                <span>Staged in Brave</span>
                {activeStageResult.ats && (
                  <Badge variant="secondary" className="rounded px-1.5 font-mono text-[10px] uppercase">
                    {activeStageResult.ats}
                  </Badge>
                )}
                <Badge
                  variant="outline"
                  className="num rounded border-emerald-500/35 bg-emerald-500/10 px-1.5 text-[11px] font-medium text-emerald-700 dark:text-emerald-300"
                >
                  {activeStageResult.filledCount} filled
                </Badge>
                <Badge
                  variant="outline"
                  className={cn(
                    "num rounded px-1.5 text-[11px] font-medium",
                    activeStageResult.manualCount > 0
                      ? "border-amber-500/40 bg-amber-500/12 text-amber-800 dark:text-amber-300"
                      : "text-muted-foreground",
                  )}
                >
                  {activeStageResult.manualCount} manual
                </Badge>
              </div>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                className="size-5 text-muted-foreground"
                onClick={dismissStageResult}
                aria-label="Dismiss Brave staging summary"
              >
                <X className="size-3" aria-hidden />
              </Button>
            </AlertTitle>
            <AlertDescription className="mt-1.5 space-y-2 text-xs text-foreground/90">
              <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground">
                {(activeStageResult.cvPath || activeStageResult.cvFileName) && (
                  <button
                    type="button"
                    onClick={() =>
                      activeStageResult.cvPath
                        ? copyText(activeStageResult.cvPath)
                        : copyCvPath()
                    }
                    className="inline-flex items-center gap-1 rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] text-foreground transition-colors hover:bg-accent"
                    title={activeStageResult.cvPath ? `Copy full path: ${activeStageResult.cvPath}` : "Copy full CV path"}
                  >
                    CV: {activeStageResult.cvPath || activeStageResult.cvFileName}
                    <Copy className="size-2.5 text-muted-foreground" aria-hidden />
                  </button>
                )}
                {(activeStageResult.coverLetterPdfPath || activeStageResult.coverLetterPdfFilename) && (
                  <button
                    type="button"
                    onClick={() =>
                      activeStageResult.coverLetterPdfPath
                        ? copyText(activeStageResult.coverLetterPdfPath)
                        : copyCoverLetterPdfPath()
                    }
                    className="inline-flex items-center gap-1 rounded bg-muted px-1.5 py-0.5 font-mono text-[11px] text-foreground transition-colors hover:bg-accent"
                    title={
                      activeStageResult.coverLetterPdfPath
                        ? `Copy full path: ${activeStageResult.coverLetterPdfPath}`
                        : "Copy full cover letter PDF path"
                    }
                  >
                    Cover: {activeStageResult.coverLetterPdfPath || activeStageResult.coverLetterPdfFilename}
                    <Copy className="size-2.5 text-muted-foreground" aria-hidden />
                  </button>
                )}
                <span>Review in Brave and click Submit — status will update to applied automatically on confirmation.</span>
              </div>
              {activeStageResult.warning && (
                <div className="rounded border border-amber-500/35 bg-amber-500/10 px-2.5 py-1.5 text-amber-900 dark:text-amber-200">
                  {activeStageResult.warning}
                </div>
              )}
              {activeStageResult.manualFields.length > 0 && (
                <div className="space-y-1">
                  <div className="font-medium text-foreground">Complete in Brave before submitting:</div>
                  <ul className="list-disc space-y-0.5 pl-4 text-foreground/90">
                    {activeStageResult.manualFields.map((mf, i) => (
                      <li key={i}>{mf}</li>
                    ))}
                  </ul>
                </div>
              )}
            </AlertDescription>
          </Alert>
        )}
      </div>

      <CompanyHistory company={j.company} prior={j.related.prior} open={j.related.open} />

      <Section
        title="Triage"
        right={
          <span className="num text-xs text-muted-foreground">
            {j.triageModel ?? "—"} · {j.triagedAt}
          </span>
        }
      >
        {t ? (
          <div className="flex flex-col gap-3.5">
            <div className="flex items-start gap-2.5">
              <VerdictPill verdict={t.verdict} />
              <p className="text-sm leading-snug">{t.oneLiner}</p>
            </div>
            {t.subscores && (
              <div className="grid grid-cols-2 gap-x-6 gap-y-2 sm:grid-cols-3">
                {SUBSCORES.map((k) => {
                  const v = t.subscores?.[k];
                  const pct = Math.max(0, Math.min(10, v ?? 0)) * 10;
                  const indicatorTone =
                    v == null
                      ? ""
                      : v >= 8
                        ? "[&_[data-slot=progress-indicator]]:bg-emerald-500"
                        : v >= 6
                          ? "[&_[data-slot=progress-indicator]]:bg-blue-500"
                          : v >= 4
                            ? "[&_[data-slot=progress-indicator]]:bg-amber-500"
                            : "[&_[data-slot=progress-indicator]]:bg-rose-500";
                  return (
                    <div key={k} className="flex items-center gap-2 text-xs">
                      <span className="w-24 text-muted-foreground capitalize">{k}</span>
                      <Progress value={pct} className={cn("h-1.5 flex-1", indicatorTone)} aria-label={`${k} score ${v ?? 0} of 10`} />
                      <span className="num w-5 text-right font-medium text-foreground">{v ?? "–"}</span>
                    </div>
                  );
                })}
              </div>
            )}
            {!!t.redFlags?.length && (
              <Alert variant="destructive" className="border-destructive/40 bg-destructive/5">
                <AlertTriangle className="size-4" aria-hidden />
                <AlertTitle>Red flags</AlertTitle>
                <AlertDescription>
                  <ul className="mt-1 list-disc space-y-0.5 pl-4">
                    {t.redFlags.map((x, i) => (
                      <li key={i}>{x}</li>
                    ))}
                  </ul>
                </AlertDescription>
              </Alert>
            )}
            <div className="grid gap-3 sm:grid-cols-2">
              <ul className="space-y-1.5 text-sm">
                {(t.pros ?? []).map((x, i) => (
                  <li key={i} className="flex gap-1.5 text-emerald-700 dark:text-emerald-300">
                    <Plus className="mt-0.5 size-3.5 shrink-0" aria-hidden />
                    <span className="sr-only">Pro:</span> {x}
                  </li>
                ))}
              </ul>
              <ul className="space-y-1.5 text-sm">
                {(t.cons ?? []).map((x, i) => (
                  <li key={i} className="flex gap-1.5 text-amber-700 dark:text-amber-300">
                    <Minus className="mt-0.5 size-3.5 shrink-0" aria-hidden />
                    <span className="sr-only">Con:</span> {x}
                  </li>
                ))}
              </ul>
            </div>
          </div>
        ) : (
          <p className="text-sm text-muted-foreground">Not triaged yet.</p>
        )}
      </Section>

      <Section
        title="Application record"
        right={
          <div className="flex flex-wrap items-center gap-2">
            <PrepJobBadge job={j.prepJob} />
            {j.application && (
              <span className="num text-xs text-muted-foreground">updated {j.application.updatedAt}</span>
            )}
            {!editingApp && (
              <>
                {effectiveApplyUrl && (
                  <Button
                    type="button"
                    variant="default"
                    size="sm"
                    className="h-6 px-2 text-xs"
                    disabled={busy || applying}
                    onClick={applyInBrave}
                  >
                    {applying ? (
                      <Loader2 className="size-3 animate-spin" aria-hidden />
                    ) : (
                      <AppWindow className="size-3" aria-hidden />
                    )}
                    {applying ? "Staging…" : "Apply in Brave"}
                  </Button>
                )}
                <Tooltip>
                  <TooltipTrigger asChild>
                    <Button
                      type="button"
                      variant={j.application ? "outline" : "default"}
                      size="sm"
                      className="h-6 px-2 text-xs"
                      disabled={busy || prepSubmitting || (prepActive && !prepRetryable)}
                      onClick={() => prepareWithAI("factual")}
                    >
                      {prepSubmitting ||
                      (prepActive &&
                        !prepRetryable &&
                        j.prepJob?.mode !== "essays" &&
                        j.prepJob?.mode !== "cover_letter") ? (
                        <Loader2 className="size-3 animate-spin" aria-hidden />
                      ) : prepFailed || prepRetryable ? (
                        <RotateCw className="size-3" aria-hidden />
                      ) : (
                        <Sparkles className="size-3" aria-hidden />
                      )}
                      {prepActive &&
                      !prepRetryable &&
                      j.prepJob?.mode !== "essays" &&
                      j.prepJob?.mode !== "cover_letter"
                        ? j.prepJob?.state === "running"
                          ? "Preparing…"
                          : "Queued…"
                        : prepFailed || prepRetryable
                          ? "Retry prepare"
                          : j.application
                            ? "Re-prepare"
                            : "Prepare"}
                    </Button>
                  </TooltipTrigger>
                  <TooltipContent>Fast factual prep: fetch live schema &amp; fill factual fields only</TooltipContent>
                </Tooltip>
                {j.application && j.application.unansweredEssayCount > 0 && !j.application.noAiAttestation && (
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <Button
                        type="button"
                        variant="secondary"
                        size="sm"
                        className="h-6 border border-violet-500/35 bg-violet-500/12 px-2 text-xs text-violet-800 hover:bg-violet-500/20 dark:text-violet-200"
                        disabled={busy || prepSubmitting || (prepActive && !prepRetryable)}
                        onClick={() => prepareWithAI("essays")}
                      >
                        {prepActive && !prepRetryable && j.prepJob?.mode === "essays" ? (
                          <Loader2 className="size-3 animate-spin" aria-hidden />
                        ) : (
                          <FilePenLine className="size-3" aria-hidden />
                        )}
                        {prepActive && !prepRetryable && j.prepJob?.mode === "essays"
                          ? j.prepJob?.state === "running"
                            ? "Drafting…"
                            : "Queued…"
                          : `Draft essays (${j.application.unansweredEssayCount})`}
                      </Button>
                    </TooltipTrigger>
                    <TooltipContent>
                      {essayModel
                        ? `Draft open-ended essays using ${essayModel} + career dossiers`
                        : "Draft open-ended essays using [essay] strong model + career dossiers"}
                    </TooltipContent>
                  </Tooltip>
                )}
                {!j.application?.noAiAttestation && (
                  <Tooltip>
                    <TooltipTrigger asChild>
                      <Button
                        type="button"
                        variant="secondary"
                        size="sm"
                        className="h-6 border border-sky-500/35 bg-sky-500/12 px-2 text-xs text-sky-800 hover:bg-sky-500/20 dark:text-sky-200"
                        disabled={busy || prepSubmitting || (prepActive && !prepRetryable)}
                        onClick={() => prepareWithAI("cover_letter")}
                      >
                        {prepActive && !prepRetryable && j.prepJob?.mode === "cover_letter" ? (
                          <Loader2 className="size-3 animate-spin" aria-hidden />
                        ) : (
                          <FileText className="size-3" aria-hidden />
                        )}
                        {prepActive && !prepRetryable && j.prepJob?.mode === "cover_letter"
                          ? j.prepJob?.state === "running"
                            ? "Drafting…"
                            : "Queued…"
                          : "Draft cover letter"}
                      </Button>
                    </TooltipTrigger>
                    <TooltipContent>
                      {essayModel
                        ? `Draft tailored cover letter using ${essayModel} + career dossiers (preserves existing answers)`
                        : "Draft tailored cover letter using [essay] strong model + career dossiers (preserves existing answers)"}
                    </TooltipContent>
                  </Tooltip>
                )}
                <Button type="button" variant="outline" size="sm" className="h-6 px-2 text-xs" onClick={() => setEditingApp(true)}>
                  <Pencil className="size-3" aria-hidden />
                  {j.application ? "Edit" : "Manual edit"}
                </Button>
              </>
            )}
          </div>
        }
      >
        {(prepFailed || prepRetryable) && j.prepJob?.lastError && (
          <Alert
            variant={prepFailed ? "destructive" : "default"}
            className={cn(
              "mb-3",
              prepFailed
                ? "border-destructive/40 bg-destructive/5"
                : "border-amber-500/40 bg-amber-500/8 text-amber-900 dark:text-amber-200",
            )}
          >
            <AlertTriangle className="size-4" aria-hidden />
            <AlertTitle className="flex items-center justify-between gap-2 text-xs font-semibold">
              <span>
                {prepFailed
                  ? `Preparation failed after ${j.prepJob.attempt}/${j.prepJob.maxAttempts} attempt(s)`
                  : `Preparation error on attempt ${j.prepJob.attempt}/${j.prepJob.maxAttempts} — retrying`}
              </span>
              <Button
                type="button"
                variant="outline"
                size="sm"
                className="h-6 px-2 text-xs"
                disabled={prepSubmitting}
                onClick={() => prepareWithAI(j.prepJob?.mode ?? "factual")}
              >
                <RotateCw className="size-3" aria-hidden />
                {prepRetryable ? "Retry now" : "Retry"}
              </Button>
            </AlertTitle>
            <AlertDescription className="mt-1 font-mono text-xs break-words">
              {j.prepJob.lastError}
            </AlertDescription>
          </Alert>
        )}
        {editingApp ? (
          <ApplicationEditor
            job={j}
            busy={busy}
            onCancel={() => setEditingApp(false)}
            onSave={async (patch) => {
              const ok = await run(api.upsertApplication(j.id, patch), `Saved application prep for #${j.id}`);
              if (ok) setEditingApp(false);
            }}
          />
        ) : j.application ? (
          <div className="space-y-3 text-sm">
            <div className="flex flex-wrap items-center gap-2 text-xs">
              {j.application.atsType && (
                <Badge variant="secondary" className="rounded-md px-1.5 font-mono uppercase">
                  {j.application.atsType}
                </Badge>
              )}
              {j.application.hasFormSchema && (
                <Badge
                  variant="outline"
                  className="rounded-md border-sky-500/35 bg-sky-500/10 px-2 font-medium text-sky-700 dark:text-sky-300"
                >
                  <FileCheck2 className="mr-1 size-3" aria-hidden />
                  Schema{j.application.formFieldCount > 0 ? ` (${j.application.formFieldCount})` : ""}
                </Badge>
              )}
              {j.application.hasFormSchema && (
                <EssayCountBadge
                  hasFormSchema={j.application.hasFormSchema}
                  essayCount={j.application.essayCount}
                  requiredEssayCount={j.application.requiredEssayCount}
                  unansweredEssayCount={j.application.unansweredEssayCount}
                />
              )}
              {j.application.noAiAttestation && (
                <Badge
                  variant="outline"
                  className="rounded-md border-rose-500/40 bg-rose-500/10 px-2 font-medium text-rose-700 dark:text-rose-300"
                  title="Posting requires own-words answers without AI — essay drafting is disabled"
                >
                  No-AI attestation
                </Badge>
              )}
              {j.application.emailAlias && (
                <button
                  type="button"
                  onClick={() => copyText(j.application!.emailAlias!, "email alias")}
                  className="inline-flex items-center gap-1 rounded-md border px-2 py-0.5 font-mono transition-colors hover:bg-accent"
                  title="Click to copy email alias"
                >
                  {j.application.emailAlias}
                  <Copy className="size-3 text-muted-foreground" aria-hidden />
                </button>
              )}
              {j.application.salaryAsk && (
                <button
                  type="button"
                  onClick={() => copyText(j.application!.salaryAsk!, "salary ask")}
                  className="inline-flex items-center gap-1 rounded-md border border-emerald-500/35 bg-emerald-500/10 px-2 py-0.5 font-medium text-emerald-700 transition-colors hover:bg-emerald-500/18 dark:text-emerald-300"
                  title="Click to copy salary ask"
                >
                  Ask: {j.application.salaryAsk}
                  <Copy className="size-3 opacity-70" aria-hidden />
                </button>
              )}
              {j.application.cvVariant && (
                <button
                  type="button"
                  onClick={copyCvPath}
                  className="inline-flex items-center gap-1 rounded-md border px-2 py-0.5 font-mono text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
                  title="Click to copy full absolute CV path for file picker"
                >
                  CV: {j.application.cvVariant}
                  <Copy className="size-3 text-muted-foreground" aria-hidden />
                </button>
              )}
              {j.application.applyUrl && (
                <a
                  href={j.application.applyUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex items-center gap-1 text-primary underline-offset-4 hover:underline"
                >
                  Direct form <ExternalLink className="size-3" aria-hidden />
                </a>
              )}
            </div>

            {j.application.notes && (
              <div className="rounded-md border bg-muted/30 p-3 text-xs leading-relaxed whitespace-pre-wrap">
                {j.application.notes}
              </div>
            )}

            {!!j.application.answers?.length && (
              <div className="space-y-2">
                <div className="text-xs font-medium text-muted-foreground">
                  Submitted / prepared answers ({j.application.answers.length})
                </div>
                <dl className="divide-y rounded-md border">
                  {j.application.answers.map((ans) => {
                    const formatted =
                      typeof ans.value === "boolean"
                        ? ans.value
                          ? "Yes"
                          : "No"
                        : typeof ans.value === "string"
                          ? ans.value
                          : JSON.stringify(ans.value);
                    return (
                      <div key={ans.key} className="space-y-1 px-3 py-2.5">
                        <div className="flex items-start justify-between gap-2">
                          <dt className="text-xs font-semibold text-foreground">{ans.question}</dt>
                          <Button
                            type="button"
                            variant="ghost"
                            size="icon-sm"
                            className="size-6 shrink-0 text-muted-foreground"
                            onClick={() => copyText(formatted, "answer")}
                            aria-label={`Copy answer for ${ans.question}`}
                          >
                            <Copy className="size-3" aria-hidden />
                          </Button>
                        </div>
                        <dd className="text-sm leading-relaxed break-words whitespace-pre-wrap text-foreground/90 select-text">
                          {formatted}
                        </dd>
                      </div>
                    );
                  })}
                </dl>
              </div>
            )}

            {(() => {
              const answeredKeys = new Set((j.application?.answers ?? []).map((a) => a.key));
              const unanswered = (j.application?.formFields ?? []).filter((f) => !answeredKeys.has(f.path));
              if (!unanswered.length) return null;
              return (
                <div className="space-y-1.5">
                  <div className="text-xs font-medium text-muted-foreground">
                    Unanswered form questions ({unanswered.length})
                  </div>
                  <ul className="divide-y rounded-md border bg-muted/15 text-xs">
                    {unanswered.map((f) => (
                      <li key={f.path} className="flex items-center justify-between gap-2 px-3 py-1.5">
                        <span className="min-w-0 truncate text-foreground/90">
                          {f.title || f.path}
                          {f.required && <span className="ml-1 text-destructive">*</span>}
                        </span>
                        <span className="shrink-0 font-mono text-[11px] text-muted-foreground">{f.type}</span>
                      </li>
                    ))}
                  </ul>
                </div>
              );
            })()}

            {hasCoverLetterPdf && (
              <div>
                <div className="flex flex-wrap items-center gap-2">
                  {j.application.coverLetter && (
                    <>
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        onClick={() => setShowCoverLetter((v) => !v)}
                      >
                        {showCoverLetter ? "Hide cover letter" : "Show cover letter"}
                      </Button>
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        onClick={() => copyText(j.application!.coverLetter!, "cover letter")}
                      >
                        <Copy className="size-3.5" aria-hidden /> Copy text
                      </Button>
                    </>
                  )}
                  <Button type="button" variant="secondary" size="sm" onClick={copyCoverLetterPdfPath}>
                    <Copy className="size-3.5" aria-hidden /> Copy cover letter PDF
                  </Button>
                  <Button variant="outline" size="sm" asChild>
                    <a href={api.coverLetterPdfUrl(j.id)} target="_blank" rel="noreferrer">
                      <FileText className="size-3.5" aria-hidden /> Preview PDF
                      <span className="sr-only">(opens in new tab)</span>
                    </a>
                  </Button>
                </div>
                {j.application.coverLetter && showCoverLetter && (
                  <div className="mt-2 rounded-md border bg-muted/20 p-3 text-sm leading-relaxed whitespace-pre-wrap select-text">
                    {j.application.coverLetter}
                  </div>
                )}
              </div>
            )}
          </div>
        ) : (
          <p className="text-sm text-muted-foreground">
            No application metadata or prepared answers staged yet. Click <span className="font-medium text-foreground">Prepare with AI</span> or run{" "}
            <code className="rounded bg-muted px-1 py-0.5 font-mono text-xs">jobhunt app prepare {j.id}</code>.
          </p>
        )}
      </Section>

      {!!j.emails?.length && (
        <Section title={`Emails (${j.emails.length})`}>
          <ul className="divide-y rounded-md border">
            {j.emails.map((em) => (
              <li key={em.id} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-sm">
                <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
                  <InboxLabelBadge label={em.label} confidence={em.confidence} />
                  {em.archived && (
                    <Badge variant="secondary" className="rounded-md px-1.5 text-[11px] font-medium">
                      Archived
                    </Badge>
                  )}
                  <span className="num text-xs text-muted-foreground" title={em.receivedAt}>
                    {em.receivedAt}
                  </span>
                  {em.evidence && (
                    <span className="truncate font-mono text-xs text-muted-foreground">&ldquo;{em.evidence}&rdquo;</span>
                  )}
                </div>
                {em.hasEmail && (
                  <Button type="button" variant="outline" size="sm" onClick={() => setViewingEmail(em)}>
                    <MailOpen className="size-3.5" aria-hidden />
                    Read email
                  </Button>
                )}
              </li>
            ))}
          </ul>
        </Section>
      )}

      <Section title="Timeline">
        <form
          className="mb-4 flex flex-col gap-2"
          onSubmit={async (e) => {
            e.preventDefault();
            if (note.trim() && (await run(api.addNote(j.id, note), "Note added"))) setNote("");
          }}
        >
          <label htmlFor={`note-${j.id}`} className="sr-only">
            Note
          </label>
          <Textarea
            id={`note-${j.id}`}
            value={note}
            onChange={(e) => setNote(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) e.currentTarget.form?.requestSubmit();
            }}
            rows={2}
            maxLength={5000}
            placeholder="Add a note (recruiter call, salary range, contact…)  ⌘/Ctrl+Enter to save"
            className="min-h-14 text-sm"
          />
          <div className="flex justify-end">
            <Button type="submit" variant="outline" size="sm" disabled={busy || !note.trim()}>
              <MessageSquarePlus className="size-3.5" aria-hidden /> Add note
            </Button>
          </div>
        </form>
        <ol className="space-y-2.5">
          {j.events.map((e) => (
            <li key={e.id} className="grid grid-cols-[7.5rem_1fr] gap-3 text-sm">
              <time className="num pt-0.5 text-xs text-muted-foreground" title={e.atRel}>
                {e.at}
              </time>
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-1.5">
                  <Badge
                    variant="outline"
                    className={cn(
                      "rounded-md px-1.5 text-xs font-semibold capitalize",
                      e.kind === "note"
                        ? "border-amber-500/35 bg-amber-500/12 text-amber-800 dark:text-amber-300"
                        : e.kind === "status"
                          ? "border-blue-500/35 bg-blue-500/12 text-blue-700 dark:text-blue-300"
                          : e.kind === "inbox"
                            ? "border-rose-500/35 bg-rose-500/12 text-rose-700 dark:text-rose-300"
                            : "border-border bg-muted text-muted-foreground",
                    )}
                  >
                    {e.kind}
                  </Badge>
                  <span className="text-xs text-muted-foreground">{e.actor}</span>
                </div>
                <p className={cn("mt-0.5 break-words whitespace-pre-wrap", e.kind === "triage" && "line-clamp-2 text-xs text-muted-foreground")}>
                  {e.detail}
                </p>
              </div>
            </li>
          ))}
          {!j.events.length && <li className="text-sm text-muted-foreground">No events.</li>}
        </ol>
      </Section>

      <Section title="Description">
        {j.description ? (
          <div className="max-w-prose space-y-3 text-sm leading-relaxed break-words whitespace-pre-line text-foreground/90">
            {j.description
              .split(/\n{2,}/)
              .filter((p) => p.trim())
              .map((p, i) => (
                <p key={i}>{p.trim()}</p>
              ))}
          </div>
        ) : (
          <p className="text-sm text-muted-foreground">No description stored.</p>
        )}
      </Section>

      <Section title={`Sightings (${j.sightings.length})`}>
        <ul className="space-y-1.5 text-sm">
          {j.sightings.map((s) => (
            <li key={s.id} className="flex items-baseline gap-3">
              <span className="w-28 shrink-0 font-mono text-xs text-muted-foreground">{s.source}</span>
              <span className="num w-32 shrink-0 text-xs text-muted-foreground">{s.seen}</span>
              {s.url ? (
                <a href={s.url} target="_blank" rel="noopener noreferrer" className="truncate py-0.5 text-xs text-primary underline-offset-4 hover:underline">
                  {s.url}
                </a>
              ) : (
                <span className="truncate text-xs text-muted-foreground">{s.rawUrl}</span>
              )}
            </li>
          ))}
        </ul>
      </Section>
      <EmailViewerDialog item={viewingEmail} onClose={() => setViewingEmail(null)} />
    </article>
  );
}

function CompanyHistory({ company, prior, open }: { company: string; prior: RelatedJobView[]; open: RelatedJobView[] }) {
  if (!prior.length && !open.length) {
    return (
      <Section title="Company history">
        <p className="text-sm text-muted-foreground">No other applications or open roles at {company}.</p>
      </Section>
    );
  }
  return (
    <Section title="Company history">
      {!!prior.length && (
        <Alert className="mb-3 border-orange-500/35 bg-orange-500/8 text-orange-900 dark:text-orange-200">
          <History className="size-4 text-orange-600 dark:text-orange-400" aria-hidden />
          <AlertTitle className="font-semibold">
            You have applied to {company} before ({prior.length})
          </AlertTitle>
          <AlertDescription className="mt-1.5 text-foreground">
            <RelatedList rows={prior} />
          </AlertDescription>
        </Alert>
      )}
      {!!open.length && (
        <div>
          <div className="mb-1.5 text-xs font-medium text-muted-foreground">Other open roles at {company}</div>
          <RelatedList rows={open} />
        </div>
      )}
    </Section>
  );
}

function RelatedList({ rows }: { rows: RelatedJobView[] }) {
  return (
    <ul className="space-y-1.5">
      {rows.map((r) => (
        <li key={r.id} className="flex min-h-7 items-center gap-2 text-sm">
          <ScoreBadge score={r.score} />
          <Link href={`/jobs/${r.id}`} className="min-w-0 flex-1 truncate py-0.5 hover:underline">
            {r.title}
          </Link>
          <StatusBadge status={r.status} />
          <span className="num w-20 text-right text-xs text-muted-foreground">{r.when}</span>
          <span className="num w-14 text-right text-xs text-muted-foreground">#{r.id}</span>
        </li>
      ))}
    </ul>
  );
}

interface AnswerDraft {
  id: string;
  key: string;
  label: string;
  value: string;
  originalType?: "boolean" | "json" | "string";
}

function buildInitialAnswerDrafts(job: JobDetailView): AnswerDraft[] {
  const drafts: AnswerDraft[] = [];
  const seen = new Set<string>();
  for (const ans of job.application?.answers ?? []) {
    seen.add(ans.key);
    let valueStr = "";
    let originalType: AnswerDraft["originalType"] = "string";
    if (typeof ans.value === "boolean") {
      valueStr = ans.value ? "true" : "false";
      originalType = "boolean";
    } else if (typeof ans.value === "string") {
      valueStr = ans.value;
    } else if (ans.value != null) {
      valueStr = JSON.stringify(ans.value);
      originalType = "json";
    }
    drafts.push({
      id: `existing-${ans.key}`,
      key: ans.key,
      label: ans.question,
      value: valueStr,
      originalType,
    });
  }
  for (const f of job.application?.formFields ?? []) {
    if (seen.has(f.path)) continue;
    drafts.push({
      id: `schema-${f.path}`,
      key: f.path,
      label: f.title ? `${f.title}${f.required ? " *" : ""}` : f.path,
      value: "",
      originalType: "string",
    });
  }
  return drafts;
}

function ApplicationEditor({
  job,
  busy,
  onCancel,
  onSave,
}: {
  job: JobDetailView;
  busy: boolean;
  onCancel: () => void;
  onSave: (patch: ApplicationPatch) => Promise<void>;
}) {
  const app = job.application;
  const [applyUrl, setApplyUrl] = useState(app?.applyUrl ?? "");
  const [atsType, setAtsType] = useState(app?.atsType ?? "");
  const [emailAlias, setEmailAlias] = useState(app?.emailAlias ?? "");
  const [salaryAsk, setSalaryAsk] = useState(app?.salaryAsk ?? "");
  const [cvVariant, setCvVariant] = useState(app?.cvVariant ?? "");
  const [notes, setNotes] = useState(app?.notes ?? "");
  const [coverLetter, setCoverLetter] = useState(app?.coverLetter ?? "");
  const [answers, setAnswers] = useState<AnswerDraft[]>(() => buildInitialAnswerDrafts(job));

  function addCustomAnswer() {
    setAnswers((prev) => [
      ...prev,
      { id: `custom-${Date.now()}-${prev.length}`, key: "", label: "", value: "", originalType: "string" },
    ]);
  }

  function updateAnswer(id: string, field: "key" | "value", val: string) {
    setAnswers((prev) => prev.map((a) => (a.id === id ? { ...a, [field]: val } : a)));
  }

  function removeAnswer(id: string) {
    setAnswers((prev) => prev.filter((a) => a.id !== id));
  }

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    const answersMap: Record<string, unknown> = {};
    for (const row of answers) {
      const k = row.key.trim();
      const v = row.value.trim();
      if (!k || !v) continue;
      if (row.originalType === "boolean" && (v === "true" || v === "false")) {
        answersMap[k] = v === "true";
      } else if (row.originalType === "json") {
        try {
          answersMap[k] = JSON.parse(v);
        } catch {
          answersMap[k] = row.value;
        }
      } else {
        answersMap[k] = row.value;
      }
    }
    await onSave({
      applyUrl: applyUrl.trim(),
      atsType: atsType.trim(),
      emailAlias: emailAlias.trim(),
      salaryAsk: salaryAsk.trim(),
      cvVariant: cvVariant.trim(),
      notes: notes.trim(),
      coverLetter: coverLetter.trim(),
      answers: answersMap,
      replaceAnswers: true,
    });
  }

  return (
    <form onSubmit={handleSubmit} className="space-y-3 text-sm">
      <div className="grid gap-2.5 sm:grid-cols-2">
        <div className="space-y-1 sm:col-span-2">
          <Label htmlFor={`app-url-${job.id}`} className="text-xs">
            Direct apply URL
          </Label>
          <Input
            id={`app-url-${job.id}`}
            type="url"
            value={applyUrl}
            onChange={(e) => setApplyUrl(e.target.value)}
            placeholder={job.url ?? "https://..."}
            className="h-8 text-xs"
          />
        </div>
        <div className="space-y-1">
          <Label htmlFor={`app-ats-${job.id}`} className="text-xs">
            ATS type
          </Label>
          <Input
            id={`app-ats-${job.id}`}
            value={atsType}
            onChange={(e) => setAtsType(e.target.value)}
            placeholder="ashby, greenhouse, lever…"
            className="h-8 font-mono text-xs"
          />
        </div>
        <div className="space-y-1">
          <Label htmlFor={`app-alias-${job.id}`} className="text-xs">
            Email alias
          </Label>
          <Input
            id={`app-alias-${job.id}`}
            value={emailAlias}
            onChange={(e) => setEmailAlias(e.target.value)}
            placeholder="company@example.com"
            className="h-8 font-mono text-xs"
          />
        </div>
        <div className="space-y-1">
          <Label htmlFor={`app-salary-${job.id}`} className="text-xs">
            Salary ask
          </Label>
          <Input
            id={`app-salary-${job.id}`}
            value={salaryAsk}
            onChange={(e) => setSalaryAsk(e.target.value)}
            placeholder="€110,000 gross/yr"
            className="h-8 text-xs"
          />
        </div>
        <div className="space-y-1">
          <Label htmlFor={`app-cv-${job.id}`} className="text-xs">
            CV variant
          </Label>
          <Input
            id={`app-cv-${job.id}`}
            value={cvVariant}
            onChange={(e) => setCvVariant(e.target.value)}
            placeholder="cv-backend-go.pdf"
            className="h-8 font-mono text-xs"
          />
        </div>
      </div>

      <div className="space-y-1">
        <Label htmlFor={`app-notes-${job.id}`} className="text-xs">
          Prep notes
        </Label>
        <Textarea
          id={`app-notes-${job.id}`}
          rows={2}
          value={notes}
          onChange={(e) => setNotes(e.target.value)}
          placeholder="Comp context, referral, recruiter notes…"
          className="min-h-14 text-xs"
        />
      </div>

      <div className="space-y-2">
        <div className="flex items-center justify-between gap-2">
          <Label className="text-xs">Prepared answers</Label>
          <Button type="button" variant="ghost" size="sm" className="h-6 px-2 text-xs" onClick={addCustomAnswer}>
            <Plus className="size-3" aria-hidden /> Add answer
          </Button>
        </div>
        {answers.length > 0 ? (
          <div className="space-y-2">
            {answers.map((row) => (
              <div key={row.id} className="space-y-1.5 rounded-md border bg-muted/20 p-2.5">
                <div className="flex items-center gap-2">
                  {row.label && row.label !== row.key ? (
                    <div className="min-w-0 flex-1">
                      <div className="text-xs font-medium text-foreground">{row.label}</div>
                      <div className="truncate font-mono text-[11px] text-muted-foreground">{row.key}</div>
                    </div>
                  ) : (
                    <Input
                      value={row.key}
                      onChange={(e) => updateAnswer(row.id, "key", e.target.value)}
                      placeholder="Question / field key"
                      aria-label="Answer key"
                      className="h-7 flex-1 font-mono text-xs"
                    />
                  )}
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    className="size-6 shrink-0 text-muted-foreground hover:text-destructive"
                    onClick={() => removeAnswer(row.id)}
                    aria-label={`Remove answer ${row.label || row.key}`}
                  >
                    <Trash2 className="size-3.5" aria-hidden />
                  </Button>
                </div>
                <Textarea
                  rows={2}
                  value={row.value}
                  onChange={(e) => updateAnswer(row.id, "value", e.target.value)}
                  placeholder="Prepared answer…"
                  aria-label={`Answer for ${row.label || row.key || "field"}`}
                  className="min-h-12 bg-background text-xs"
                />
              </div>
            ))}
          </div>
        ) : (
          <p className="text-xs text-muted-foreground">No answers staged yet.</p>
        )}
      </div>

      <div className="space-y-1">
        <Label htmlFor={`app-cl-${job.id}`} className="text-xs">
          Cover letter
        </Label>
        <Textarea
          id={`app-cl-${job.id}`}
          rows={3}
          value={coverLetter}
          onChange={(e) => setCoverLetter(e.target.value)}
          placeholder="Optional cover letter…"
          className="min-h-16 text-xs"
        />
      </div>

      <div className="flex items-center justify-end gap-2 pt-1">
        <Button type="button" variant="ghost" size="sm" disabled={busy} onClick={onCancel}>
          <X className="size-3.5" aria-hidden /> Cancel
        </Button>
        <Button type="submit" size="sm" disabled={busy}>
          <Check className="size-3.5" aria-hidden /> Save application
        </Button>
      </div>
    </form>
  );
}
