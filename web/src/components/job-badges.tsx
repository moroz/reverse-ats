import { Badge } from "@/components/ui/badge";
import type { RemoteMode, Status, TriageResult } from "@/lib/types";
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

export function CompanyFlags({ prior, open }: { prior: number; open: number }) {
  return (
    <>
      {prior > 0 && (
        <Badge
          variant="outline"
          className="rounded-md border-orange-500/35 bg-orange-500/12 px-1.5 font-semibold text-orange-700 dark:text-orange-300"
          title={`${prior} earlier application${prior > 1 ? "s" : ""} at this company`}
        >
          Reapply ×{prior}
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
