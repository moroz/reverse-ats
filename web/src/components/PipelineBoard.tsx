import { useState } from "react";
import { ArrowRight, ExternalLink } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { api } from "@/lib/api";
import { Link, useRouter } from "@/lib/router";
import { STATUSES, type JobListView, type PipelineColumn, type Status } from "@/lib/types";
import { cn } from "@/lib/utils";
import { CompanyFlags, SalaryBadge, ScoreBadge, StatusBadge } from "./job-badges";
import { useToast } from "./Toast";

const NEXT: Partial<Record<Status, Status>> = { shortlisted: "applied", applied: "interviewing", interviewing: "offer" };
const STALE_DAYS = 21;

export function PipelineBoard({ columns, showClosed }: { columns: PipelineColumn[]; showClosed: boolean }) {
  const { refresh } = useRouter();
  const toast = useToast();
  const [busyId, setBusyId] = useState<number | null>(null);
  const [draft, setDraft] = useState<Record<number, Status>>({});

  async function move(job: JobListView, status: Status) {
    setBusyId(job.id);
    try {
      await api.setStatus(job.id, status);
      setDraft(({ [job.id]: _, ...rest }) => rest);
      toast(`#${job.id} ${job.company} → ${status}`);
      refresh();
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), "error");
    } finally {
      setBusyId(null);
    }
  }

  return (
    <main id="main" tabIndex={-1} className="flex h-full flex-col outline-none">
      <div className="flex flex-wrap items-center gap-3 px-4 py-2.5 text-sm text-muted-foreground">
        <h1 className="text-sm font-semibold text-foreground">Pipeline</h1>
        <span>Open a card by its title; the arrow advances it one stage.</span>
        <Button variant="outline" size="sm" asChild className="ml-auto">
          <Link href={showClosed ? "/pipeline" : "/pipeline?closed=1"}>
            {showClosed ? "Hide" : "Show"} rejected / ghosted
          </Link>
        </Button>
      </div>
      <div className="flex min-h-0 flex-1 gap-3 overflow-x-auto px-4 pb-4">
        {columns.map((col) => (
          <section
            key={col.status}
            aria-label={`${col.status}: ${col.total}`}
            className="flex w-80 shrink-0 flex-col rounded-xl border bg-muted/40"
          >
            <header className="flex items-center gap-2 border-b px-3 py-2.5">
              <StatusBadge status={col.status} />
              <Badge variant="secondary" className="num rounded-md px-1.5 text-xs font-semibold">
                {col.total}
              </Badge>
              {col.total > col.items.length && <span className="text-xs text-muted-foreground">showing {col.items.length}</span>}
            </header>
            <ol className="relative flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto p-2">
              {col.items.map((j) => {
                const stale = j.status === "applied" && (j.daysInStage ?? 0) >= STALE_DAYS;
                const next = NEXT[j.status];
                return (
                  <li key={j.id}>
                    <Card
                      size="sm"
                      className={cn(
                        "gap-2 py-2.5 shadow-xs",
                        stale && "ring-amber-500/60 dark:ring-amber-400/50",
                      )}
                    >
                      <CardContent className="space-y-2 px-3">
                        <div className="flex items-start gap-2">
                          <ScoreBadge score={j.score} />
                          <Link href={`/jobs/${j.id}`} className="min-w-0 flex-1 hover:underline">
                            <div className="flex flex-wrap items-center gap-1 text-sm font-semibold text-foreground">
                              {j.company}{" "}
                              <CompanyFlags
                                prior={j.priorApplications}
                                active={j.activeApplications}
                                open={j.otherOpenRoles}
                              />
                            </div>
                            <div className="line-clamp-2 text-xs text-muted-foreground">{j.title}</div>
                          </Link>
                        </div>
                        <div className="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                          <span className={cn("num whitespace-nowrap", stale && "font-semibold text-amber-700 dark:text-amber-300")}>
                            {j.daysInStage == null ? "—" : `${j.daysInStage}d`} {j.status === "applied" ? "since applied" : "in stage"}
                          </span>
                          <SalaryBadge salary={j.salary} />
                        </div>
                        <div className="flex items-center justify-end gap-1">
                          {j.url && (
                            <Tooltip>
                              <TooltipTrigger asChild>
                                <Button variant="ghost" size="icon-sm" asChild>
                                  <a
                                    href={j.url}
                                    target="_blank"
                                    rel="noopener noreferrer"
                                    aria-label={`Open posting for ${j.company} (new tab)`}
                                  >
                                    <ExternalLink className="size-3.5" aria-hidden />
                                  </a>
                                </Button>
                              </TooltipTrigger>
                              <TooltipContent>Open posting</TooltipContent>
                            </Tooltip>
                          )}
                          {stale && (
                            <Button
                              type="button"
                              variant="outline"
                              size="sm"
                              disabled={busyId === j.id}
                              onClick={() => move(j, "ghosted")}
                            >
                              Ghosted
                            </Button>
                          )}
                          <Select
                            value={draft[j.id] ?? j.status}
                            disabled={busyId === j.id}
                            onValueChange={(v) => setDraft((d) => ({ ...d, [j.id]: v as Status }))}
                          >
                            <SelectTrigger
                              aria-label={`Status for ${j.company}, ${j.title}`}
                              size="sm"
                              className="w-[7.5rem] capitalize"
                            >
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
                          {draft[j.id] && draft[j.id] !== j.status ? (
                            <Button type="button" size="sm" disabled={busyId === j.id} onClick={() => move(j, draft[j.id])}>
                              Move
                            </Button>
                          ) : (
                            next && (
                              <Tooltip>
                                <TooltipTrigger asChild>
                                  <Button
                                    type="button"
                                    variant="outline"
                                    size="icon-sm"
                                    disabled={busyId === j.id}
                                    onClick={() => move(j, next)}
                                    aria-label={`Move ${j.company} to ${next}`}
                                  >
                                    <ArrowRight className="size-3.5" aria-hidden />
                                  </Button>
                                </TooltipTrigger>
                                <TooltipContent>Move to {next}</TooltipContent>
                              </Tooltip>
                            )
                          )}
                        </div>
                      </CardContent>
                    </Card>
                  </li>
                );
              })}
              {!col.items.length && <li className="p-4 text-center text-sm text-muted-foreground">Empty</li>}
            </ol>
          </section>
        ))}
      </div>
    </main>
  );
}
