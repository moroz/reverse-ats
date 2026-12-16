import { useState } from "react";
import {
  Archive,
  Check,
  Clock,
  ExternalLink,
  Inbox,
  Lock,
  MailCheck,
  MailOpen,
  RefreshCw,
  RotateCcw,
  Sparkles,
  Wand2,
  X,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { api } from "@/lib/api";
import { Link, useRouter } from "@/lib/router";
import type { InboxDashboardResponse, InboxItemView, JobListView, Status } from "@/lib/types";
import { cn } from "@/lib/utils";
import { EmailViewerDialog, InboxLabelBadge } from "./EmailViewerDialog";
import { CompanyFlags, SalaryBadge, ScoreBadge, StatusBadge } from "./job-badges";
import { useToast } from "./Toast";

export function Dashboard({ data }: { data: InboxDashboardResponse }) {
  const { refresh } = useRouter();
  const toast = useToast();
  const [scanning, setScanning] = useState(false);
  const [reclassifying, setReclassifying] = useState(false);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [showHandled, setShowHandled] = useState(true);
  const [viewingItem, setViewingItem] = useState<InboxItemView | null>(null);

  async function runScan() {
    setScanning(true);
    try {
      const res = await api.scanInbox();
      const bf = res.backfilled > 0 ? `, ${res.backfilled} backfilled` : "";
      toast(
        `Scanned ${res.scanned} headers (${res.provider}): ${res.actionable} actionable, ${res.archived} archived${bf}`,
      );
      refresh();
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), "error");
    } finally {
      setScanning(false);
    }
  }

  async function runReclassify() {
    setReclassifying(true);
    try {
      const res = await api.reclassifyInbox();
      toast(`Reclassified ${res.checked} stored email(s): ${res.updated} updated`);
      refresh();
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), "error");
    } finally {
      setReclassifying(false);
    }
  }

  async function resolveItem(item: InboxItemView, actionState: "open" | "done" | "dismissed", jobStatus?: Status) {
    const key = `inbox-${item.id}`;
    setBusyKey(key);
    try {
      await api.resolveInboxItem(item.id, actionState, jobStatus);
      toast(
        jobStatus
          ? `#${item.jobId} ${item.company} → ${jobStatus} (resolved)`
          : actionState === "open"
            ? `Reopened ${item.company} item`
            : `Marked ${item.company} ${actionState}`,
      );
      refresh();
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), "error");
    } finally {
      setBusyKey(null);
    }
  }

  async function updateJob(job: JobListView, status: Status) {
    const key = `job-${job.id}`;
    setBusyKey(key);
    try {
      await api.setStatus(job.id, status);
      toast(`#${job.id} ${job.company} → ${status}`);
      refresh();
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), "error");
    } finally {
      setBusyKey(null);
    }
  }

  const { counts } = data;

  return (
    <main id="main" tabIndex={-1} className="h-full overflow-y-auto outline-none">
      <div className="mx-auto flex max-w-6xl flex-col gap-6 px-4 py-5 pb-12">
        {/* Top Action Bar */}
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h1 className="text-lg font-semibold tracking-tight">Actionable Dashboard</h1>
            <p className="text-xs text-muted-foreground">
              Confirmations &amp; rejections are auto-ingested and archived; interview invites, ambiguous replies, and follow-ups surface here.
            </p>
          </div>
          <div className="flex items-center gap-2">
            {data.mailEncryptionEnabled && (
              <Button type="button" variant="outline" onClick={runReclassify} disabled={reclassifying || scanning}>
                <Wand2 className={cn("size-3.5", reclassifying && "animate-pulse")} aria-hidden />
                {reclassifying ? "Reclassifying…" : "Reclassify"}
              </Button>
            )}
            <Button type="button" onClick={runScan} disabled={scanning}>
              <RefreshCw className={cn("size-3.5", scanning && "animate-spin")} aria-hidden />
              {scanning ? "Scanning inbox…" : "Scan inbox"}
            </Button>
          </div>
        </div>

        {/* Summary Strip */}
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
          <Card size="sm">
            <CardContent className="px-4 py-3">
              <div className="text-xs font-medium text-muted-foreground">Actionable mail</div>
              <div className={cn("num mt-1 text-2xl font-semibold", counts.open > 0 && "text-cyan-600 dark:text-cyan-400")}>
                {counts.open}
              </div>
              <div className="mt-0.5 text-[11px] text-muted-foreground">
                {counts.nextStep} interview · {counts.needsReview} review
              </div>
            </CardContent>
          </Card>
          <Card size="sm">
            <CardContent className="px-4 py-3">
              <div className="text-xs font-medium text-muted-foreground">Auto-archived</div>
              <div className="num mt-1 text-2xl font-semibold text-emerald-600 dark:text-emerald-400">{counts.archived}</div>
              <div className="mt-0.5 text-[11px] text-muted-foreground">{counts.handled} total handled</div>
            </CardContent>
          </Card>
          <Card size="sm">
            <CardContent className="px-4 py-3">
              <div className="text-xs font-medium text-muted-foreground">Stale applications</div>
              <div className={cn("num mt-1 text-2xl font-semibold", counts.staleApplied > 0 && "text-amber-600 dark:text-amber-400")}>
                {counts.staleApplied}
              </div>
              <div className="mt-0.5 text-[11px] text-muted-foreground">≥ 14d without reply</div>
            </CardContent>
          </Card>
          <Card size="sm">
            <CardContent className="px-4 py-3">
              <div className="text-xs font-medium text-muted-foreground">Ready to apply</div>
              <div className="num mt-1 text-2xl font-semibold text-violet-600 dark:text-violet-400">
                {data.topShortlisted.length}
              </div>
              <div className="mt-0.5 text-[11px] text-muted-foreground">Top shortlisted picks</div>
            </CardContent>
          </Card>
        </div>

        {/* Actionable Mail Queue */}
        <Card>
          <CardHeader className="flex flex-row items-center justify-between gap-2 border-b pb-3">
            <div className="flex items-center gap-2">
              <Inbox className="size-4 text-cyan-600 dark:text-cyan-400" aria-hidden />
              <CardTitle className="text-sm font-semibold">Actionable inbox items</CardTitle>
              <Badge variant="secondary" className="num rounded-md px-1.5 text-xs">
                {data.actionable.length}
              </Badge>
            </div>
            <span className="flex items-center gap-1.5 text-xs text-muted-foreground">
              {data.mailEncryptionEnabled ? (
                <>
                  <Lock className="size-3 text-emerald-600 dark:text-emerald-400" aria-hidden />
                  Encrypted at rest (BLAKE3 + ChaCha20)
                </>
              ) : (
                "Set JOBHUNT_SECRET_KEY_BASE to store & read emails here"
              )}
            </span>
          </CardHeader>
          <CardContent className="p-0">
            {data.actionable.length > 0 ? (
              <ul className="divide-y">
                {data.actionable.map((item) => {
                  const busy = busyKey === `inbox-${item.id}`;
                  return (
                    <li key={item.id} className="flex flex-wrap items-start justify-between gap-3 px-4 py-3">
                      <div className="min-w-0 flex-1 space-y-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <InboxLabelBadge label={item.label} confidence={item.confidence} />
                          <Link href={`/jobs/${item.jobId}`} className="font-semibold hover:underline">
                            {item.company}
                          </Link>
                          <span className="truncate text-sm text-muted-foreground">— {item.title}</span>
                          <StatusBadge status={item.jobStatus} />
                          <span className="num text-xs text-muted-foreground" title={item.receivedAt}>
                            {item.receivedRel}
                          </span>
                        </div>
                        <p className="text-xs text-muted-foreground">
                          {item.evidence ? (
                            <>
                              Matched snippet: <span className="font-mono text-foreground/85">&ldquo;{item.evidence}&rdquo;</span>
                            </>
                          ) : (
                            "Employer email matched — check your inbox for details."
                          )}
                        </p>
                      </div>
                      <div className="flex shrink-0 flex-wrap items-center gap-1.5">
                        {item.hasEmail && (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            onClick={() => setViewingItem(item)}
                          >
                            <MailOpen className="size-3.5" aria-hidden />
                            Read email
                          </Button>
                        )}
                        {item.label === "next_step" && item.jobStatus !== "interviewing" && (
                          <Button
                            type="button"
                            size="sm"
                            disabled={busy}
                            onClick={() => resolveItem(item, "done", "interviewing")}
                          >
                            <Sparkles className="size-3.5" aria-hidden />
                            Interviewing
                          </Button>
                        )}
                        {item.label === "rejected" && item.jobStatus !== "rejected" && (
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            disabled={busy}
                            onClick={() => resolveItem(item, "done", "rejected")}
                          >
                            Confirm rejected
                          </Button>
                        )}
                        {item.label === "unknown" && (
                          <>
                            <Button
                              type="button"
                              size="sm"
                              variant="outline"
                              disabled={busy}
                              onClick={() => resolveItem(item, "done", "interviewing")}
                            >
                              Interviewing
                            </Button>
                            <Button
                              type="button"
                              size="sm"
                              variant="outline"
                              disabled={busy}
                              onClick={() => resolveItem(item, "done", "rejected")}
                            >
                              Rejected
                            </Button>
                          </>
                        )}
                        <Button
                          type="button"
                          size="sm"
                          variant="secondary"
                          disabled={busy}
                          onClick={() => resolveItem(item, "done")}
                        >
                          <Check className="size-3.5" aria-hidden />
                          Done
                        </Button>
                        <Button
                          type="button"
                          size="icon-sm"
                          variant="ghost"
                          disabled={busy}
                          onClick={() => resolveItem(item, "dismissed")}
                          aria-label={`Dismiss ${item.company} inbox item`}
                        >
                          <X className="size-3.5" aria-hidden />
                        </Button>
                      </div>
                    </li>
                  );
                })}
              </ul>
            ) : (
              <div className="flex flex-col items-center justify-center gap-1 py-10 text-center text-sm text-muted-foreground">
                <MailCheck className="size-5 text-emerald-600 dark:text-emerald-400" aria-hidden />
                <p className="font-medium text-foreground">Inbox queue is clear</p>
                <p className="text-xs">Run &ldquo;Scan inbox&rdquo; to ingest new replies and auto-archive confirmations &amp; rejections.</p>
              </div>
            )}
          </CardContent>
        </Card>

        {/* Two-column Action Queues: Ready to Apply + Stale Applications */}
        <div className="grid gap-5 lg:grid-cols-2">
          <Card>
            <CardHeader className="flex flex-row items-center justify-between gap-2 border-b pb-3">
              <div className="flex items-center gap-2">
                <Sparkles className="size-4 text-violet-600 dark:text-violet-400" aria-hidden />
                <CardTitle className="text-sm font-semibold">Top shortlisted — ready to apply</CardTitle>
              </div>
              <Button variant="ghost" size="sm" asChild>
                <Link href="/queue">Open queue</Link>
              </Button>
            </CardHeader>
            <CardContent className="p-0">
              {data.topShortlisted.length > 0 ? (
                <ul className="divide-y">
                  {data.topShortlisted.map((j) => {
                    const busy = busyKey === `job-${j.id}`;
                    return (
                      <li key={j.id} className="flex items-start gap-2.5 px-4 py-2.5">
                        <ScoreBadge score={j.score} />
                        <div className="min-w-0 flex-1">
                          <Link href={`/jobs/${j.id}`} className="block truncate text-sm font-semibold hover:underline">
                            {j.company} <span className="font-normal text-muted-foreground">— {j.title}</span>
                          </Link>
                          <div className="mt-1 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                            <CompanyFlags
                              prior={j.priorApplications}
                              active={j.activeApplications}
                              open={j.otherOpenRoles}
                            />
                            {j.location && <span className="max-w-44 truncate">{j.location}</span>}
                            <SalaryBadge salary={j.salary} />
                          </div>
                        </div>
                        <div className="flex shrink-0 items-center gap-1">
                          {j.url && (
                            <Button variant="ghost" size="icon-sm" asChild>
                              <a href={j.url} target="_blank" rel="noopener noreferrer" aria-label={`Apply to ${j.company}`}>
                                <ExternalLink className="size-3.5" aria-hidden />
                              </a>
                            </Button>
                          )}
                          <Button type="button" variant="outline" size="sm" disabled={busy} onClick={() => updateJob(j, "applied")}>
                            Applied
                          </Button>
                        </div>
                      </li>
                    );
                  })}
                </ul>
              ) : (
                <p className="p-6 text-center text-sm text-muted-foreground">No shortlisted roles waiting.</p>
              )}
            </CardContent>
          </Card>

          <Card>
            <CardHeader className="flex flex-row items-center justify-between gap-2 border-b pb-3">
              <div className="flex items-center gap-2">
                <Clock className="size-4 text-amber-600 dark:text-amber-400" aria-hidden />
                <CardTitle className="text-sm font-semibold">Stale applications (14d+)</CardTitle>
              </div>
              <Button variant="ghost" size="sm" asChild>
                <Link href="/pipeline">Open pipeline</Link>
              </Button>
            </CardHeader>
            <CardContent className="p-0">
              {data.staleApplied.length > 0 ? (
                <ul className="divide-y">
                  {data.staleApplied.slice(0, 10).map((j) => {
                    const busy = busyKey === `job-${j.id}`;
                    return (
                      <li key={j.id} className="flex items-center gap-2.5 px-4 py-2.5">
                        <div className="min-w-0 flex-1">
                          <Link href={`/jobs/${j.id}`} className="block truncate text-sm font-semibold hover:underline">
                            {j.company} <span className="font-normal text-muted-foreground">— {j.title}</span>
                          </Link>
                          <div className="mt-0.5 text-xs text-amber-700 dark:text-amber-300">
                            <span className="num font-medium">{j.daysInStage ?? 0}d</span> since applied
                            {j.applied ? ` (${j.applied})` : ""}
                          </div>
                        </div>
                        <Button type="button" variant="outline" size="sm" disabled={busy} onClick={() => updateJob(j, "ghosted")}>
                          Mark ghosted
                        </Button>
                      </li>
                    );
                  })}
                </ul>
              ) : (
                <p className="p-6 text-center text-sm text-muted-foreground">No stale applications right now.</p>
              )}
            </CardContent>
          </Card>
        </div>

        {/* Handled & Auto-Archived Mail Feed */}
        <Card>
          <CardHeader className="flex flex-row items-center justify-between gap-2 border-b pb-3">
            <div className="flex items-center gap-2">
              <Archive className="size-4 text-muted-foreground" aria-hidden />
              <CardTitle className="text-sm font-semibold">Auto-handled &amp; archived mail</CardTitle>
              <Badge variant="secondary" className="num rounded-md px-1.5 text-xs">
                {data.handled.length}
              </Badge>
            </div>
            <Button type="button" variant="ghost" size="sm" onClick={() => setShowHandled((v) => !v)}>
              {showHandled ? "Hide" : "Show"}
            </Button>
          </CardHeader>
          {showHandled && (
            <CardContent className="p-0">
              {data.handled.length > 0 ? (
                <ul className="divide-y">
                  {data.handled.map((item) => {
                    const busy = busyKey === `inbox-${item.id}`;
                    return (
                      <li key={item.id} className="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5 text-sm">
                        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
                          <InboxLabelBadge label={item.label} confidence={item.confidence} />
                          {item.archived && (
                            <Badge variant="secondary" className="rounded-md px-1.5 text-[11px] font-medium">
                              Archived
                            </Badge>
                          )}
                          <Link href={`/jobs/${item.jobId}`} className="font-medium hover:underline">
                            {item.company}
                          </Link>
                          <span className="truncate text-xs text-muted-foreground">{item.title}</span>
                          {item.evidence && (
                            <span className="truncate font-mono text-xs text-muted-foreground">&ldquo;{item.evidence}&rdquo;</span>
                          )}
                        </div>
                        <div className="flex shrink-0 items-center gap-2">
                          {item.hasEmail && (
                            <Button
                              type="button"
                              variant="ghost"
                              size="sm"
                              onClick={() => setViewingItem(item)}
                            >
                              <MailOpen className="size-3.5" aria-hidden />
                              Read
                            </Button>
                          )}
                          <span className="num text-xs text-muted-foreground" title={item.receivedAt}>
                            {item.receivedRel}
                          </span>
                          <Button
                            type="button"
                            variant="ghost"
                            size="icon-sm"
                            disabled={busy}
                            onClick={() => resolveItem(item, "open")}
                            aria-label={`Reopen ${item.company} item`}
                            title="Move back to actionable"
                          >
                            <RotateCcw className="size-3.5" aria-hidden />
                          </Button>
                        </div>
                      </li>
                    );
                  })}
                </ul>
              ) : (
                <p className="p-6 text-center text-sm text-muted-foreground">No handled inbox emails recorded yet.</p>
              )}
            </CardContent>
          )}
        </Card>
      </div>
      <EmailViewerDialog item={viewingItem} onClose={() => setViewingItem(null)} onResolve={resolveItem} />
    </main>
  );
}
