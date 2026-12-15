import { AlertCircle, Clock, Loader2 } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import type { PrepJobStatus, RemoteMode, Status, TriageResult } from "@/lib/types";
import { cn } from "@/lib/utils";

export function scoreTone(score: number | null): string {
  if (score == null) {
    return "border-border bg-muted text-muted-foreground";
  }
  if (score >= 85) {
    return "border-emerald-500/30 bg-emerald-500/12 text-emerald-700 dark:border-emerald-400/30 dark:bg-emerald-500/15 dark:text-emerald-300";
  }
  if (score >= 70) {
    return "border-blue-500/30 bg-blue-500/12 text-blue-700 dark:border-blue-400/30 dark:bg-blue-500/15 dark:text-blue-300";
  }
  if (score >= 60) {
    return "border-amber-500/30 bg-amber-500/12 text-amber-800 dark:border-amber-400/30 dark:bg-amber-500/15 dark:text-amber-300";
  }
  return "border-border bg-muted text-muted-foreground";
}

export function ScoreBadge({ score, size = "md" }: { score: number | null; size?: "md" | "lg" }) {
  return (
    <span
      className={cn(
        "num inline-flex shrink-0 items-center justify-center rounded-md border font-semibold",
        size === "lg" ? "h-12 w-14 text-2xl" : "h-7 w-10 text-xs",
        scoreTone(score),
      )}
      title={score == null ? "Not triaged" : `Triage score ${score}`}
    >
      {score ?? "–"}
    </span>
  );
}

const STATUS_TONE: Record<Status, string> = {
  new: "border-slate-500/25 bg-slate-500/10 text-slate-700 dark:text-slate-300",
  shortlisted: "border-violet-500/30 bg-violet-500/12 text-violet-700 dark:text-violet-300",
  applied: "border-blue-500/30 bg-blue-500/12 text-blue-700 dark:text-blue-300",
  interviewing: "border-cyan-500/30 bg-cyan-500/12 text-cyan-700 dark:text-cyan-300",
  offer: "border-emerald-500/30 bg-emerald-500/15 text-emerald-700 dark:text-emerald-300",
  rejected: "border-rose-500/30 bg-rose-500/12 text-rose-700 dark:text-rose-300",
  ghosted: "border-border bg-muted text-muted-foreground",
  withdrawn: "border-orange-500/30 bg-orange-500/12 text-orange-700 dark:text-orange-300",
  closed: "border-border bg-muted text-muted-foreground",
  skipped: "border-border bg-muted text-muted-foreground",
};

export function StatusBadge({ status }: { status: Status }) {
  return (
    <Badge variant="outline" className={cn("rounded-md px-2 font-medium capitalize", STATUS_TONE[status])}>
      {status}
    </Badge>
  );
}

export function RemotePill({ remote }: { remote: RemoteMode | null }) {
  if (!remote || remote === "unknown") return null;
  const tone =
    remote === "remote"
      ? "border-emerald-500/30 text-emerald-700 dark:text-emerald-300"
      : remote === "hybrid"
        ? "border-sky-500/30 text-sky-700 dark:text-sky-300"
        : "border-border text-muted-foreground";
  return (
    <Badge variant="outline" className={cn("rounded-md px-1.5 font-medium capitalize", tone)}>
      {remote}
    </Badge>
  );
}

export function VerdictPill({ verdict }: { verdict: TriageResult["verdict"] | null | undefined }) {
  if (!verdict) return null;
  const tone =
    verdict === "apply"
      ? "bg-emerald-600 text-white dark:bg-emerald-500 dark:text-emerald-950"
      : verdict === "maybe"
        ? "bg-amber-500 text-amber-950 dark:bg-amber-400"
        : "bg-secondary text-secondary-foreground";
  return <Badge className={cn("rounded-md px-2 font-semibold capitalize", tone)}>{verdict}</Badge>;
}

export function SalaryBadge({ salary }: { salary: string }) {
  if (!salary) return null;
  return (
    <Badge variant="secondary" className="num rounded-md px-1.5 font-medium whitespace-nowrap">
      {salary}
    </Badge>
  );
}

export function QueueRankBadge({ rank }: { rank: number | null | undefined }) {
  if (rank == null) return null;
  return (
    <Badge
      variant="outline"
      className="num rounded-md border-violet-500/40 bg-violet-500/12 px-1.5 font-mono text-[11px] font-semibold text-violet-700 dark:border-violet-400/35 dark:bg-violet-500/15 dark:text-violet-300"
      title={`Explicit queue rank #${rank}`}
    >
      Q{rank}
    </Badge>
  );
}

export function CompanyFlags({
  prior,
  active = 0,
  open,
}: {
  prior: number;
  active?: number;
  open: number;
}) {
  const past = Math.max(0, prior - active);
  return (
    <>
      {active > 0 && (
        <Badge
          variant="outline"
          className="rounded-md border-amber-500/40 bg-amber-500/12 px-1.5 font-semibold text-amber-800 dark:text-amber-300"
          title={`${active} active application${active > 1 ? "s" : ""} at this company (applied, interviewing, or offer)`}
        >
          Active ×{active}
        </Badge>
      )}
      {past > 0 && (
        <Badge
          variant="outline"
          className="rounded-md border-orange-500/35 bg-orange-500/12 px-1.5 font-semibold text-orange-700 dark:text-orange-300"
          title={`${past} past application${past > 1 ? "s" : ""} at this company`}
        >
          Reapply ×{past}
        </Badge>
      )}
      {open > 0 && (
        <Badge
          variant="outline"
          className="rounded-md border-violet-500/35 bg-violet-500/12 px-1.5 font-semibold text-violet-700 dark:text-violet-300"
          title={`${open} other open role${open > 1 ? "s" : ""} at this company`}
        >
          +{open} role{open > 1 ? "s" : ""}
        </Badge>
      )}
    </>
  );
}

export function EssayCountBadge({
  hasFormSchema,
  essayCount,
  requiredEssayCount,
  unansweredEssayCount,
}: {
  hasFormSchema: boolean;
  essayCount: number;
  requiredEssayCount: number;
  unansweredEssayCount: number;
}) {
  if (!hasFormSchema) return null;

  let label: string;
  let tone: string;
  let tooltip: string;

  if (essayCount === 0) {
    label = "0 essays";
    tone = "border-emerald-500/35 bg-emerald-500/12 text-emerald-700 dark:text-emerald-300";
    tooltip = "Fast lane — no open-ended essay questions in form schema";
  } else if (unansweredEssayCount === 0) {
    label = `${essayCount} ${essayCount === 1 ? "essay" : "essays"} ready`;
    tone = "border-emerald-500/35 bg-emerald-500/12 text-emerald-700 dark:text-emerald-300";
    tooltip = `All ${essayCount} essay field${essayCount === 1 ? "" : "s"} answered`;
  } else if (requiredEssayCount === 0) {
    label = "0 req essays";
    tone = "border-emerald-500/35 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300";
    tooltip = `No required essays (${unansweredEssayCount} optional essay field${unansweredEssayCount === 1 ? "" : "s"} unanswered)`;
  } else {
    label =
      unansweredEssayCount < essayCount
        ? `${unansweredEssayCount} ${unansweredEssayCount === 1 ? "essay" : "essays"} left`
        : `${essayCount} ${essayCount === 1 ? "essay" : "essays"}`;
    tone = "border-amber-500/40 bg-amber-500/12 text-amber-800 dark:text-amber-300";
    tooltip = `${requiredEssayCount} required essay field${requiredEssayCount === 1 ? "" : "s"}, ${unansweredEssayCount} of ${essayCount} unanswered`;
  }

  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Badge variant="outline" className={cn("num rounded-md px-1.5 font-medium", tone)}>
          {label}
        </Badge>
      </TooltipTrigger>
      <TooltipContent>{tooltip}</TooltipContent>
    </Tooltip>
  );
}

export function PrepJobBadge({ job }: { job: PrepJobStatus | null | undefined }) {
  if (!job) return null;
  const isEssays = job.mode === "essays";
  const isCoverLetter = job.mode === "cover_letter";

  if (job.state === "running") {
    return (
      <Badge
        variant="outline"
        className="rounded-md border-blue-500/40 bg-blue-500/12 px-1.5 font-medium text-blue-700 dark:text-blue-300"
      >
        <Loader2 className="mr-1 size-3 animate-spin" aria-hidden />
        {isCoverLetter ? "Drafting cover letter…" : isEssays ? "Drafting essays…" : "Preparing factual…"}
      </Badge>
    );
  }

  if (job.state === "available" || job.state === "pending" || job.state === "scheduled") {
    return (
      <Badge
        variant="outline"
        className="rounded-md border-violet-500/35 bg-violet-500/10 px-1.5 font-medium text-violet-700 dark:text-violet-300"
      >
        <Clock className="mr-1 size-3" aria-hidden />
        {isCoverLetter ? "Cover letter queued" : isEssays ? "Essays queued" : "Factual queued"}
      </Badge>
    );
  }

  if (job.state === "retryable") {
    const badge = (
      <Badge
        variant="outline"
        className="rounded-md border-amber-500/40 bg-amber-500/12 px-1.5 font-medium text-amber-800 dark:text-amber-300"
      >
        <Loader2 className="mr-1 size-3 animate-spin" aria-hidden />
        {isCoverLetter
          ? `Retrying cover letter (${job.attempt}/${job.maxAttempts})`
          : isEssays
            ? `Retrying essays (${job.attempt}/${job.maxAttempts})`
            : `Retrying (${job.attempt}/${job.maxAttempts})`}
      </Badge>
    );
    if (!job.lastError) return badge;
    return (
      <Tooltip>
        <TooltipTrigger asChild>{badge}</TooltipTrigger>
        <TooltipContent className="max-w-sm break-words">{job.lastError}</TooltipContent>
      </Tooltip>
    );
  }

  if (job.state === "discarded" || job.state === "cancelled") {
    const badge = (
      <Badge
        variant="outline"
        className="rounded-md border-rose-500/40 bg-rose-500/12 px-1.5 font-medium text-rose-700 dark:text-rose-300"
      >
        <AlertCircle className="mr-1 size-3" aria-hidden />
        {isCoverLetter ? "Cover letter failed" : isEssays ? "Essays failed" : "Prep failed"}
      </Badge>
    );
    if (!job.lastError) return badge;
    return (
      <Tooltip>
        <TooltipTrigger asChild>{badge}</TooltipTrigger>
        <TooltipContent className="max-w-sm break-words">{job.lastError}</TooltipContent>
      </Tooltip>
    );
  }

  return null;
}
