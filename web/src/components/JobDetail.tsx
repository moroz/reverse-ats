import { useState } from "react";
import { AlertTriangle, Check, Copy, ExternalLink, History, MailOpen, MessageSquarePlus, Minus, Plus } from "lucide-react";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Progress } from "@/components/ui/progress";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Separator } from "@/components/ui/separator";
import { Textarea } from "@/components/ui/textarea";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { api } from "@/lib/api";
import { Link, useRouter } from "@/lib/router";
import { cvFilename } from "@/lib/safe";
import { STATUSES, type InboxItemView, type JobDetailView, type RelatedJobView, type Status } from "@/lib/types";
import { cn } from "@/lib/utils";
import { EmailViewerDialog, InboxLabelBadge } from "./EmailViewerDialog";
import { RemotePill, SalaryBadge, ScoreBadge, StatusBadge, VerdictPill } from "./job-badges";
import { useToast } from "./Toast";

const QUICK: Array<{ status: Status; label: string }> = [
  { status: "applied", label: "Mark applied" },
  { status: "interviewing", label: "Interviewing" },
  { status: "rejected", label: "Rejected" },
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
  onChanged,
  headingLevel = 2,
}: {
  job: JobDetailView;
  cvNamePrefix?: string;
  onChanged?: (j: JobDetailView) => void;
  headingLevel?: 1 | 2;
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
  const [viewingEmail, setViewingEmail] = useState<InboxItemView | null>(null);
  const [showCoverLetter, setShowCoverLetter] = useState(false);

  if (job !== prevJob) {
    setPrevJob(job);
    setCurrent(job);
    setStatusDraft(job.status);
  }
  const j = current;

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

  async function copyCvName() {
    const name = cvFilename(j.title, j.company, cvNamePrefix);
    try {
      await navigator.clipboard.writeText(name);
      toast(`Copied ${name}`);
    } catch {
      toast(name);
    }
  }

  const t = j.triage;
  const cvName = cvFilename(j.title, j.company, cvNamePrefix);

  return (
    <article className="flex flex-col pb-10">
      <div className="flex flex-col gap-3.5 px-5 pt-5 pb-4">
        <div className="flex items-start gap-3">
          <ScoreBadge score={j.score} size="lg" />
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2 text-sm text-muted-foreground">
              <span className="font-semibold text-foreground">{j.company}</span>
              <span className="num text-xs">#{j.id}</span>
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

        <div className="flex flex-wrap items-center gap-2">
          {j.application?.applyUrl || j.url ? (
            <Button size="sm" asChild>
              <a href={(j.application?.applyUrl ?? j.url)!} target="_blank" rel="noopener noreferrer">
                Apply <ExternalLink className="size-3.5" aria-hidden />
                <span className="sr-only">(opens in new tab)</span>
              </a>
            </Button>
          ) : (
            <Badge variant="destructive">No safe http(s) URL</Badge>
          )}
          {QUICK.filter((q) => q.status !== j.status).map((q) => (
            <Button key={q.status} type="button" variant="outline" size="sm" disabled={busy} onClick={() => setStatus(q.status)}>
              {q.label}
            </Button>
          ))}
          <Tooltip>
            <TooltipTrigger asChild>
              <Button type="button" variant="secondary" size="sm" onClick={copyCvName}>
                <Copy className="size-3.5" aria-hidden /> CV filename
              </Button>
            </TooltipTrigger>
            <TooltipContent>{cvName}</TooltipContent>
          </Tooltip>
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

      {j.application && (
        <Section
          title="Application record"
          right={<span className="num text-xs text-muted-foreground">updated {j.application.updatedAt}</span>}
        >
          <div className="space-y-3 text-sm">
            <div className="flex flex-wrap items-center gap-2 text-xs">
              {j.application.atsType && (
                <Badge variant="secondary" className="rounded-md px-1.5 font-mono uppercase">
                  {j.application.atsType}
                </Badge>
              )}
              {j.application.emailAlias && (
                <Badge variant="outline" className="rounded-md px-2 font-mono">
                  {j.application.emailAlias}
                </Badge>
              )}
              {j.application.salaryAsk && (
                <Badge variant="outline" className="rounded-md border-emerald-500/35 bg-emerald-500/10 px-2 font-medium text-emerald-700 dark:text-emerald-300">
                  Ask: {j.application.salaryAsk}
                </Badge>
              )}
              {j.application.cvVariant && (
                <Badge variant="outline" className="rounded-md px-2 font-mono text-muted-foreground">
                  {j.application.cvVariant}
                </Badge>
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
                  {j.application.answers.map((ans) => (
                    <div key={ans.key} className="space-y-1 px-3 py-2.5">
                      <dt className="text-xs font-semibold text-foreground">{ans.question}</dt>
                      <dd className="text-sm leading-relaxed break-words whitespace-pre-wrap text-foreground/90 select-text">
                        {typeof ans.value === "boolean"
                          ? ans.value
                            ? "Yes"
                            : "No"
                          : typeof ans.value === "string"
                            ? ans.value
                            : JSON.stringify(ans.value)}
                      </dd>
                    </div>
                  ))}
                </dl>
              </div>
            )}

            {j.application.coverLetter && (
              <div>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  onClick={() => setShowCoverLetter((v) => !v)}
                >
                  {showCoverLetter ? "Hide cover letter" : "Show cover letter"}
                </Button>
                {showCoverLetter && (
                  <div className="mt-2 rounded-md border bg-muted/20 p-3 text-sm leading-relaxed whitespace-pre-wrap select-text">
                    {j.application.coverLetter}
                  </div>
                )}
              </div>
            )}
          </div>
        </Section>
      )}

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
