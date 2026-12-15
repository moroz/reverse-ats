import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AppWindow,
  ArrowUpToLine,
  Building2,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  CircleOff,
  Copy,
  ExternalLink,
  FileCheck2,
  FileText,
  ListOrdered,
  Loader2,
  Maximize2,
  PinOff,
  RotateCw,
  Search,
  Sparkles,
  ThumbsDown,
  Trash2,
  X,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCaption, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { api } from "@/lib/api";
import { saveQueueHideApplied } from "@/lib/params";
import { Link, useRouter } from "@/lib/router";
import {
  isPrepJobActive,
  isPrepJobFailed,
  type ApplyStageResult,
  type HideAppliedMode,
  type JobDetailView,
  type PrepareMode,
  type QueueItemView,
  type QueueResponse,
  type RemoteMode,
  type Status,
} from "@/lib/types";
import { cn } from "@/lib/utils";
import {
  CompanyFlags,
  EssayCountBadge,
  PrepJobBadge,
  QueueRankBadge,
  RemotePill,
  SalaryBadge,
  ScoreBadge,
  StatusBadge,
} from "./job-badges";
import { JobDetailPanel } from "./JobDetail";
import { useToast } from "./Toast";

const SHORTCUTS_KEY = "jobhunt.shortcuts";

type ReadinessFilter = "all" | "ready" | "no_essays" | "pinned" | "schema" | "needs_prep";

function shortcutTarget(el: EventTarget | null): "page" | "row" | "pane" | null {
  if (!(el instanceof HTMLElement) || el === document.body || el === document.documentElement) return "page";
  if (el.dataset.rowLink !== undefined) return "row";
  if (el.dataset.pane !== undefined) return "pane";
  return null;
}

function hasOpenOverlay(): boolean {
  return Boolean(document.querySelector('[role="dialog"], [role="listbox"], dialog[open]'));
}

export function QueueView({
  data,
  cvNamePrefix = "CV",
  essayModel,
}: {
  data: QueueResponse;
  cvNamePrefix?: string;
  essayModel?: string;
}) {
  const { navigate, refresh } = useRouter();
  const toast = useToast();

  const [cursor, setCursor] = useState(0);
  const [detailOpen, setDetailOpen] = useState(() =>
    typeof window !== "undefined" ? window.innerWidth >= 1024 : true,
  );
  const [detail, setDetail] = useState<JobDetailView | null>(null);
  const [busy, setBusy] = useState(false);
  const [preparingIds, setPreparingIds] = useState<Set<number>>(() => new Set());
  const [applyingIds, setApplyingIds] = useState<Set<number>>(() => new Set());
  const [stageResults, setStageResults] = useState<Record<number, ApplyStageResult>>({});
  const [q, setQ] = useState("");
  const [readiness, setReadiness] = useState<ReadinessFilter>("all");
  const [atsFilter, setAtsFilter] = useState<string>("all");
  const [remoteFilter, setRemoteFilter] = useState<RemoteMode | "all">("all");
  const [shortcutsOn, setShortcutsOn] = useState(() => localStorage.getItem(SHORTCUTS_KEY) !== "off");

  const searchRef = useRef<HTMLInputElement>(null);
  const paneRef = useRef<HTMLElement>(null);
  const rowLinks = useRef(new Map<number, HTMLAnchorElement>());

  const atsOptions = useMemo(() => {
    const set = new Set<string>();
    for (const item of data.items) {
      const ats = (item.application?.atsType || item.detectedAts || "").trim().toLowerCase();
      if (ats) set.add(ats);
    }
    return [...set].sort();
  }, [data.items]);

  const filteredItems = useMemo(() => {
    const needle = q.trim().toLowerCase();
    return data.items.filter((item) => {
      if (readiness === "ready" && !item.ready) return false;
      if (readiness === "no_essays" && !(item.application?.hasFormSchema && item.application.requiredEssayCount === 0)) {
        return false;
      }
      if (readiness === "pinned" && !item.explicit) return false;
      if (readiness === "schema" && !item.application?.hasFormSchema) return false;
      if (
        readiness === "needs_prep" &&
        (item.ready || item.application?.hasFormSchema || (item.application?.answerCount ?? 0) > 0)
      ) {
        return false;
      }
      if (atsFilter !== "all") {
        const ats = (item.application?.atsType || item.detectedAts || "").trim().toLowerCase();
        if (atsFilter === "unknown") {
          if (ats) return false;
        } else if (ats !== atsFilter) {
          return false;
        }
      }
      if (remoteFilter !== "all" && item.remote !== remoteFilter) return false;
      if (needle) {
        const hay = [
          item.company,
          item.title,
          String(item.id),
          item.location ?? "",
          item.oneLiner ?? "",
          item.detectedAts ?? "",
          item.application?.atsType ?? "",
          item.application?.emailAlias ?? "",
          item.application?.salaryAsk ?? "",
          item.application?.cvVariant ?? "",
        ]
          .join(" ")
          .toLowerCase();
        if (!hay.includes(needle)) return false;
      }
      return true;
    });
  }, [data.items, q, readiness, atsFilter, remoteFilter]);

  const explicitIds = useMemo(
    () => data.items.filter((i) => i.explicit).map((i) => i.id),
    [data.items],
  );

  const activePrepCount = useMemo(
    () => data.items.filter((i) => isPrepJobActive(i.prepJob)).length,
    [data.items],
  );

  const cur = filteredItems[Math.min(cursor, Math.max(filteredItems.length - 1, 0))] as QueueItemView | undefined;
  const curId = cur?.id;
  const curVersion = `${cur?.updatedRel}|${cur?.status}|${cur?.queueRank ?? ""}|${cur?.application?.updatedAt ?? ""}|${cur?.prepJob?.id ?? ""}|${cur?.prepJob?.state ?? ""}|${cur?.prepJob?.attempt ?? ""}|${cur?.prepJob?.finalizedAt ?? ""}`;

  useEffect(() => {
    if (activePrepCount === 0) return;
    const timer = window.setInterval(() => {
      refresh();
    }, 2000);
    return () => window.clearInterval(timer);
  }, [activePrepCount, refresh]);

  const lastFocusRefreshRef = useRef(0);
  useEffect(() => {
    const triggerRefresh = () => {
      if (document.visibilityState !== "visible") return;
      const now = Date.now();
      if (now - lastFocusRefreshRef.current < 600) return;
      lastFocusRefreshRef.current = now;
      refresh();
    };
    window.addEventListener("focus", triggerRefresh);
    document.addEventListener("visibilitychange", triggerRefresh);
    return () => {
      window.removeEventListener("focus", triggerRefresh);
      document.removeEventListener("visibilitychange", triggerRefresh);
    };
  }, [refresh]);

  const prevActivePrepRef = useRef(new Map<number, { company: string; mode?: PrepareMode }>());
  useEffect(() => {
    const prev = prevActivePrepRef.current;
    const next = new Map<number, { company: string; mode?: PrepareMode }>();
    for (const item of data.items) {
      if (isPrepJobActive(item.prepJob)) {
        next.set(item.id, { company: item.company, mode: item.prepJob?.mode });
      } else if (prev.has(item.id)) {
        const prevEntry = prev.get(item.id);
        const mode = item.prepJob?.mode ?? prevEntry?.mode;
        if (item.prepJob?.state === "completed") {
          toast(
            mode === "cover_letter"
              ? `Drafted cover letter for #${item.id} ${item.company}`
              : mode === "essays"
                ? `Drafted essays for #${item.id} ${item.company}`
                : `Prepared factual fields for #${item.id} ${item.company}`,
          );
        } else if (isPrepJobFailed(item.prepJob)) {
          toast(
            mode === "cover_letter"
              ? `Cover letter drafting failed for #${item.id} ${item.company}`
              : mode === "essays"
                ? `Essay drafting failed for #${item.id} ${item.company}`
                : `Factual prep failed for #${item.id} ${item.company}`,
            "error",
          );
        }
      }
    }
    prevActivePrepRef.current = next;
  }, [data.items, toast]);

  useEffect(() => {
    if (cursor > filteredItems.length - 1) setCursor(Math.max(filteredItems.length - 1, 0));
  }, [filteredItems.length, cursor]);

  useEffect(() => {
    if (!detailOpen || curId == null) return;
    let cancelled = false;
    api
      .job(curId)
      .then((d) => !cancelled && setDetail(d))
      .catch((e) => !cancelled && toast(String(e), "error"));
    return () => {
      cancelled = true;
    };
  }, [detailOpen, curId, curVersion, toast]);

  useEffect(() => {
    if (curId != null) rowLinks.current.get(curId)?.scrollIntoView({ block: "nearest" });
  }, [curId]);

  function toggleShortcuts() {
    const next = !shortcutsOn;
    setShortcutsOn(next);
    localStorage.setItem(SHORTCUTS_KEY, next ? "on" : "off");
  }

  const openDetail = useCallback((idx: number) => {
    setCursor(idx);
    setDetailOpen(true);
    requestAnimationFrame(() => paneRef.current?.focus());
  }, []);

  const closeDetail = useCallback(() => {
    setDetailOpen(false);
    if (curId != null) {
      requestAnimationFrame(() => {
        const a = document.activeElement;
        if (!a || a === document.body || !a.isConnected || paneRef.current?.contains(a)) {
          rowLinks.current.get(curId)?.focus();
        }
      });
    }
  }, [curId]);

  const changeStatus = useCallback(
    async (job: QueueItemView, status: Status) => {
      if (job.status === status) return;
      setBusy(true);
      try {
        await api.setStatus(job.id, status);
        toast(`#${job.id} ${job.company} → ${status}`);
        refresh();
      } catch (e) {
        toast(e instanceof Error ? e.message : String(e), "error");
      } finally {
        setBusy(false);
      }
    },
    [refresh, toast],
  );

  const pinToTop = useCallback(
    async (job: QueueItemView) => {
      setBusy(true);
      try {
        await api.addToQueue([job.id], true);
        toast(`Pinned #${job.id} ${job.company} to Q1`);
        refresh();
      } catch (e) {
        toast(e instanceof Error ? e.message : String(e), "error");
      } finally {
        setBusy(false);
      }
    },
    [refresh, toast],
  );

  const unpin = useCallback(
    async (job: QueueItemView) => {
      setBusy(true);
      try {
        await api.removeFromQueue(job.id);
        toast(`Unpinned #${job.id} ${job.company} from explicit queue`);
        refresh();
      } catch (e) {
        toast(e instanceof Error ? e.message : String(e), "error");
      } finally {
        setBusy(false);
      }
    },
    [refresh, toast],
  );

  const moveExplicit = useCallback(
    async (jobId: number, delta: -1 | 1) => {
      const idx = explicitIds.indexOf(jobId);
      if (idx < 0) return;
      const target = idx + delta;
      if (target < 0 || target >= explicitIds.length) return;
      const next = [...explicitIds];
      [next[idx], next[target]] = [next[target], next[idx]];
      setBusy(true);
      try {
        await api.setQueue(next);
        toast(`Moved #${jobId} to Q${target + 1}`);
        refresh();
      } catch (e) {
        toast(e instanceof Error ? e.message : String(e), "error");
      } finally {
        setBusy(false);
      }
    },
    [explicitIds, refresh, toast],
  );

  const clearPins = useCallback(async () => {
    setBusy(true);
    try {
      await api.clearQueue();
      toast("Cleared all explicit queue pins");
      refresh();
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), "error");
    } finally {
      setBusy(false);
    }
  }, [refresh, toast]);

  const applyJob = useCallback(
    async (job: QueueItemView) => {
      setApplyingIds((prev) => new Set(prev).add(job.id));
      try {
        const res = await api.applyJob(job.id);
        setStageResults((prev) => ({ ...prev, [job.id]: res }));
        toast(
          `Staged #${res.jobId} ${res.company} in Brave (${res.filledCount} filled, ${res.manualCount} manual)`,
        );
      } catch (e) {
        toast(e instanceof Error ? e.message : String(e), "error");
      } finally {
        setApplyingIds((prev) => {
          const next = new Set(prev);
          next.delete(job.id);
          return next;
        });
      }
    },
    [toast],
  );

  const prepareJob = useCallback(
    async (job: QueueItemView, mode: PrepareMode = "factual") => {
      setPreparingIds((prev) => new Set(prev).add(job.id));
      try {
        const res = await api.prepareJob(job.id, mode);
        if (res.duplicate && res.state !== "available") {
          toast(`#${job.id} ${job.company} is already ${res.state}`);
        } else {
          toast(
            mode === "cover_letter"
              ? `Queued cover letter drafting for #${job.id} ${job.company}`
              : mode === "essays"
                ? `Queued essay drafting for #${job.id} ${job.company}`
                : `Queued factual prep for #${job.id} ${job.company}`,
          );
        }
        refresh();
      } catch (e) {
        toast(e instanceof Error ? e.message : String(e), "error");
      } finally {
        setPreparingIds((prev) => {
          const next = new Set(prev);
          next.delete(job.id);
          return next;
        });
      }
    },
    [refresh, toast],
  );

  const copyText = useCallback(
    async (text: string, label: string) => {
      try {
        await navigator.clipboard.writeText(text);
        toast(`Copied ${label}: ${text}`);
      } catch {
        toast(text);
      }
    },
    [toast],
  );

  const copyCvPath = useCallback(
    async (jobId: number) => {
      try {
        const res = await api.ensureCvPath(jobId);
        await copyText(res.path, "CV path");
      } catch (e) {
        toast((e as Error).message, "error");
      }
    },
    [copyText, toast],
  );

  const copyCoverLetterPdfPath = useCallback(
    async (jobId: number) => {
      try {
        const res = await api.ensureCoverLetterPdfPath(jobId);
        await copyText(res.path, "cover letter PDF path");
      } catch (e) {
        toast((e as Error).message, "error");
      }
    },
    [copyText, toast],
  );

  const hideApplied: HideAppliedMode = data.hideApplied ?? (data.includeDuplicates ? "none" : "active");
  const hiddenCompanyCount =
    data.skippedAppliedCompanies ?? (hideApplied === "active" ? data.skippedActiveCompanies : 0);

  function onHideAppliedChange(mode: HideAppliedMode) {
    saveQueueHideApplied(mode);
    navigate(mode === "active" ? "/queue" : `/queue?hideApplied=${mode}`);
  }

  useEffect(() => {
    function move(delta: number, where: "page" | "row" | "pane") {
      const idx = Math.min(Math.max(cursor + delta, 0), filteredItems.length - 1);
      setCursor(idx);
      if (where !== "pane") rowLinks.current.get(filteredItems[idx]?.id)?.focus();
    }
    function onKey(e: KeyboardEvent) {
      if (e.metaKey || e.ctrlKey || e.altKey) return;
      if (e.key === "Escape") {
        if (hasOpenOverlay()) return;
        const t = e.target as HTMLElement;
        if (["INPUT", "TEXTAREA", "SELECT"].includes(t.tagName)) t.blur();
        else if (detailOpen) closeDetail();
        return;
      }
      if (!shortcutsOn || hasOpenOverlay()) return;
      const where = shortcutTarget(e.target);
      if (!where) return;
      switch (e.key) {
        case "j":
          move(1, where);
          break;
        case "k":
          move(-1, where);
          break;
        case "Enter":
          if (where === "row") return;
          if (cur) openDetail(cursor);
          break;
        case "o":
          if (cur?.effectiveUrl) window.open(cur.effectiveUrl, "_blank", "noopener,noreferrer");
          break;
        case "a":
          if (cur && !busy) changeStatus(cur, "applied");
          break;
        case "c":
          if (cur && !busy) changeStatus(cur, "closed");
          break;
        case "r":
          if (cur && !busy) changeStatus(cur, "rejected");
          break;
        case "x":
          if (cur && !busy) changeStatus(cur, "skipped");
          break;
        case "p":
          if (cur && !busy) {
            if (cur.explicit) unpin(cur);
            else pinToTop(cur);
          }
          break;
        case "/":
          searchRef.current?.focus();
          searchRef.current?.select();
          break;
        default:
          return;
      }
      e.preventDefault();
    }
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [filteredItems, cursor, cur, busy, changeStatus, pinToTop, unpin, detailOpen, closeDetail, openDetail, shortcutsOn]);

  const hasFilters = Boolean(q.trim() || readiness !== "all" || atsFilter !== "all" || remoteFilter !== "all");

  return (
    <div className="flex h-full">
      <main
        id="main"
        tabIndex={-1}
        className={cn("relative min-w-0 flex-1 overflow-y-auto outline-none", detailOpen && "hidden lg:block")}
      >
        {/* Header & Summary Strip */}
        <div className="flex flex-wrap items-start justify-between gap-3 border-b px-4 py-3.5">
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <h1 className="flex items-center gap-2 text-base font-semibold tracking-tight">
                <ListOrdered className="size-4 text-primary" aria-hidden />
                Application Queue
              </h1>
              <Badge variant="secondary" className="num rounded-md px-1.5 text-xs">
                {data.total} queued
              </Badge>
              {data.explicitCount > 0 && (
                <Badge
                  variant="outline"
                  className="num rounded-md border-violet-500/35 bg-violet-500/10 px-1.5 text-xs font-medium text-violet-700 dark:text-violet-300"
                >
                  {data.explicitCount} pinned
                </Badge>
              )}
              <Badge
                variant="outline"
                className="num rounded-md border-emerald-500/35 bg-emerald-500/10 px-1.5 text-xs font-medium text-emerald-700 dark:text-emerald-300"
              >
                {data.readyCount} ready
              </Badge>
              {activePrepCount > 0 && (
                <Badge
                  variant="outline"
                  className="num rounded-md border-blue-500/40 bg-blue-500/12 px-1.5 text-xs font-medium text-blue-700 dark:text-blue-300"
                >
                  <Loader2 className="mr-1 size-3 animate-spin" aria-hidden />
                  {activePrepCount} preparing
                </Badge>
              )}
              {hiddenCompanyCount > 0 && hideApplied !== "none" && (
                <Badge variant="outline" className="num rounded-md px-1.5 text-xs text-muted-foreground">
                  {hiddenCompanyCount} {hideApplied === "any" ? "applied" : "active"}-company hidden
                </Badge>
              )}
            </div>
            <p className="mt-0.5 text-xs text-muted-foreground">
              Same priority order as <code className="rounded bg-muted px-1 py-0.5 font-mono">jobhunt next</code> — explicit{" "}
              <code className="rounded bg-muted px-1 py-0.5 font-mono">Q#</code> ranks first, then shortlisted roles by score.
            </p>
          </div>

          <div className="flex flex-wrap items-center gap-1.5">
            {cur && cur.effectiveUrl && (
              <Button
                type="button"
                variant="default"
                size="sm"
                disabled={busy || applyingIds.has(cur.id)}
                onClick={() => applyJob(cur)}
                title={`Open & prefill #${cur.id} ${cur.company} in Brave`}
              >
                {applyingIds.has(cur.id) ? (
                  <Loader2 className="size-3.5 animate-spin" aria-hidden />
                ) : (
                  <AppWindow className="size-3.5" aria-hidden />
                )}
                {applyingIds.has(cur.id) ? `Staging #${cur.id}…` : `Apply #${cur.id}`}
              </Button>
            )}
            {cur && (
              <Button
                type="button"
                variant={cur.effectiveUrl ? "secondary" : "default"}
                size="sm"
                disabled={
                  busy ||
                  preparingIds.has(cur.id) ||
                  (isPrepJobActive(cur.prepJob) && cur.prepJob?.state !== "retryable")
                }
                onClick={() => prepareJob(cur)}
                title={`Prepare application answers for #${cur.id} ${cur.company}`}
              >
                {preparingIds.has(cur.id) || isPrepJobActive(cur.prepJob) ? (
                  <Loader2 className="size-3.5 animate-spin" aria-hidden />
                ) : isPrepJobFailed(cur.prepJob) ? (
                  <RotateCw className="size-3.5" aria-hidden />
                ) : (
                  <Sparkles className="size-3.5" aria-hidden />
                )}
                {isPrepJobActive(cur.prepJob)
                  ? `Preparing #${cur.id}…`
                  : isPrepJobFailed(cur.prepJob)
                    ? `Retry #${cur.id}`
                    : cur.application
                      ? `Re-prepare #${cur.id}`
                      : `Prepare #${cur.id}`}
              </Button>
            )}
            <Select value={hideApplied} onValueChange={(v) => onHideAppliedChange(v as HideAppliedMode)}>
              <SelectTrigger
                aria-label="Applied company filter"
                className={cn(
                  "w-[12.5rem] bg-background text-xs",
                  hideApplied !== "none" && "border-primary/45 bg-primary/5",
                )}
              >
                <span className="flex min-w-0 items-center gap-1.5">
                  <Building2 className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
                  <SelectValue />
                </span>
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="active">Hide active companies</SelectItem>
                <SelectItem value="any">Hide all applied</SelectItem>
                <SelectItem value="none">Show all companies</SelectItem>
              </SelectContent>
            </Select>
            {data.explicitCount > 0 && (
              <Button type="button" variant="ghost" size="sm" disabled={busy} onClick={clearPins}>
                <Trash2 className="size-3.5" aria-hidden />
                Clear pins
              </Button>
            )}
          </div>
        </div>

        {/* Filter Bar */}
        <div className="flex flex-wrap items-center gap-2 border-b bg-muted/25 px-4 py-2.5">
          <div className="relative min-w-44 flex-1 basis-52">
            <Search className="pointer-events-none absolute top-2 left-2.5 size-4 text-muted-foreground" aria-hidden />
            <Input
              ref={searchRef}
              type="search"
              value={q}
              onChange={(e) => {
                setQ(e.target.value);
                setCursor(0);
              }}
              placeholder="Filter company, title, ATS, alias, ask…"
              aria-label="Filter queue"
              aria-keyshortcuts={shortcutsOn ? "/" : undefined}
              className="bg-background pr-8 pl-8"
            />
            {shortcutsOn && (
              <kbd className="pointer-events-none absolute top-1.5 right-2" aria-hidden>
                /
              </kbd>
            )}
          </div>

          <Select
            value={readiness}
            onValueChange={(v) => {
              setReadiness(v as ReadinessFilter);
              setCursor(0);
            }}
          >
            <SelectTrigger aria-label="Prep status" className="w-[9.5rem] bg-background">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">All queued</SelectItem>
              <SelectItem value="ready">Ready / prepped</SelectItem>
              <SelectItem value="no_essays">No essays</SelectItem>
              <SelectItem value="pinned">Pinned (Q#)</SelectItem>
              <SelectItem value="schema">Has form schema</SelectItem>
              <SelectItem value="needs_prep">Needs prep</SelectItem>
            </SelectContent>
          </Select>

          <Select
            value={atsFilter}
            onValueChange={(v) => {
              setAtsFilter(v);
              setCursor(0);
            }}
          >
            <SelectTrigger aria-label="ATS platform" className="w-[8.25rem] bg-background">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">All ATS</SelectItem>
              {atsOptions.map((ats) => (
                <SelectItem key={ats} value={ats} className="capitalize">
                  {ats}
                </SelectItem>
              ))}
              <SelectItem value="unknown">Other / unknown</SelectItem>
            </SelectContent>
          </Select>

          <Select
            value={remoteFilter}
            onValueChange={(v) => {
              setRemoteFilter(v as RemoteMode | "all");
              setCursor(0);
            }}
          >
            <SelectTrigger aria-label="Remote mode" className="w-[8rem] bg-background">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="all">All locations</SelectItem>
              <SelectItem value="remote">Remote</SelectItem>
              <SelectItem value="hybrid">Hybrid</SelectItem>
              <SelectItem value="onsite">Onsite</SelectItem>
            </SelectContent>
          </Select>

          {hasFilters && (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => {
                setQ("");
                setReadiness("all");
                setAtsFilter("all");
                setRemoteFilter("all");
                setCursor(0);
              }}
            >
              <X className="size-3.5" aria-hidden /> Reset
            </Button>
          )}

          <span className="num ml-auto text-xs text-muted-foreground" aria-live="polite">
            {filteredItems.length} of {data.items.length}
            {data.total > data.items.length ? ` (${data.total} total)` : ""}
          </span>
        </div>

        {/* Queue Table */}
        <Table className="table-fixed">
          <TableCaption className="sr-only">Application queue, {filteredItems.length} roles</TableCaption>
          <TableHeader className="bg-muted/35">
            <TableRow className="hover:bg-transparent">
              <TableHead className="h-9 w-24 pl-4 text-xs font-semibold tracking-wide uppercase">Rank</TableHead>
              <TableHead className="h-9 w-16 text-xs font-semibold tracking-wide uppercase">Score</TableHead>
              <TableHead className="h-9 text-xs font-semibold tracking-wide uppercase">Role &amp; Application Prep</TableHead>
              <TableHead className="hidden h-9 w-24 text-xs font-semibold tracking-wide uppercase sm:table-cell">Status</TableHead>
              <TableHead className="h-9 w-52 pr-4 text-right text-xs font-semibold tracking-wide uppercase">Actions</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {filteredItems.map((item, idx) => {
              const active = cur?.id === item.id;
              const explicitIdx = item.explicit ? explicitIds.indexOf(item.id) : -1;
              const ats = (item.application?.atsType || item.detectedAts || "").trim();
              const app = item.application;
              const isNext = item.position === 1;

              return (
                <TableRow
                  key={item.id}
                  onClick={(e) => {
                    if ((e.target as HTMLElement).closest("a,button,input,label,select,[role=checkbox]")) return;
                    openDetail(idx);
                  }}
                  className={cn(
                    "cursor-pointer align-top",
                    active && "bg-accent/70 shadow-[inset_3px_0_0_var(--color-primary)] hover:bg-accent/80",
                    !active && isNext && "bg-emerald-500/[0.04]",
                  )}
                >
                  {/* Rank / Position + Reorder */}
                  <TableCell className="py-2.5 pl-4 align-top">
                    <div className="flex flex-col items-start gap-1">
                      <div className="flex items-center gap-1">
                        <span className="num text-xs font-semibold text-muted-foreground">#{item.position}</span>
                        {item.explicit ? (
                          <QueueRankBadge rank={item.queueRank} />
                        ) : (
                          <span className="text-[10px] font-medium tracking-wide text-muted-foreground/80 uppercase">
                            Auto
                          </span>
                        )}
                      </div>
                      {isNext && (
                        <Badge className="h-4 rounded px-1 text-[10px] font-semibold tracking-wide bg-emerald-600 text-white uppercase dark:bg-emerald-500 dark:text-emerald-950">
                          Next
                        </Badge>
                      )}
                      <div className="flex items-center gap-0.5 pt-0.5">
                        {item.explicit ? (
                          <>
                            <Tooltip>
                              <TooltipTrigger asChild>
                                <Button
                                  type="button"
                                  variant="ghost"
                                  size="icon-sm"
                                  className="size-5 text-muted-foreground"
                                  disabled={busy || explicitIdx <= 0}
                                  onClick={() => moveExplicit(item.id, -1)}
                                  aria-label={`Move ${item.company} up in queue`}
                                >
                                  <ChevronUp className="size-3.5" aria-hidden />
                                </Button>
                              </TooltipTrigger>
                              <TooltipContent>Move up</TooltipContent>
                            </Tooltip>
                            <Tooltip>
                              <TooltipTrigger asChild>
                                <Button
                                  type="button"
                                  variant="ghost"
                                  size="icon-sm"
                                  className="size-5 text-muted-foreground"
                                  disabled={busy || explicitIdx < 0 || explicitIdx >= explicitIds.length - 1}
                                  onClick={() => moveExplicit(item.id, 1)}
                                  aria-label={`Move ${item.company} down in queue`}
                                >
                                  <ChevronDown className="size-3.5" aria-hidden />
                                </Button>
                              </TooltipTrigger>
                              <TooltipContent>Move down</TooltipContent>
                            </Tooltip>
                            <Tooltip>
                              <TooltipTrigger asChild>
                                <Button
                                  type="button"
                                  variant="ghost"
                                  size="icon-sm"
                                  className="size-5 text-muted-foreground"
                                  disabled={busy}
                                  onClick={() => unpin(item)}
                                  aria-label={`Unpin ${item.company} from explicit queue`}
                                >
                                  <PinOff className="size-3" aria-hidden />
                                </Button>
                              </TooltipTrigger>
                              <TooltipContent>Unpin from explicit queue (p)</TooltipContent>
                            </Tooltip>
                          </>
                        ) : (
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon-sm"
                                className="size-5 text-muted-foreground"
                                disabled={busy}
                                onClick={() => pinToTop(item)}
                                aria-label={`Pin ${item.company} to top of queue`}
                              >
                                <ArrowUpToLine className="size-3" aria-hidden />
                              </Button>
                            </TooltipTrigger>
                            <TooltipContent>Pin to Q1 (p)</TooltipContent>
                          </Tooltip>
                        )}
                      </div>
                    </div>
                  </TableCell>

                  {/* Score */}
                  <TableCell className="py-2.5 align-top">
                    <ScoreBadge score={item.score} />
                  </TableCell>

                  {/* Role & Application Prep Metadata */}
                  <TableCell className="min-w-0 py-2.5 pr-3 align-top whitespace-normal">
                    <a
                      href={`/jobs/${item.id}`}
                      data-row-link=""
                      ref={(el) => {
                        if (el) rowLinks.current.set(item.id, el);
                        else rowLinks.current.delete(item.id);
                      }}
                      aria-current={active && detailOpen ? "true" : undefined}
                      onFocus={() => setCursor(idx)}
                      onClick={(e) => {
                        if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return;
                        e.preventDefault();
                        openDetail(idx);
                      }}
                      className="-mx-1 block rounded px-1 hover:underline"
                    >
                      <span className="font-semibold text-foreground">{item.company}</span>
                      <span className="num ml-1.5 text-xs text-muted-foreground">#{item.id}</span>
                      <span className="block truncate text-foreground/90">{item.title}</span>
                    </a>

                    {item.oneLiner && (
                      <div className="mt-0.5 truncate text-xs text-muted-foreground">{item.oneLiner}</div>
                    )}

                    {/* Role & Company Metadata */}
                    <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                      {item.activeCompany && !(item.activeApplications ?? 0) && (
                        <Badge
                          variant="outline"
                          className="rounded-md border-amber-500/40 bg-amber-500/12 px-1.5 font-semibold text-amber-800 dark:text-amber-300"
                          title="Company already has an active application (applied, interviewing, or offer)"
                        >
                          Active company
                        </Badge>
                      )}
                      <CompanyFlags
                        prior={item.priorApplications}
                        active={item.activeApplications}
                        open={item.otherOpenRoles}
                      />
                      <RemotePill remote={item.remote} />
                      {item.location && <span className="max-w-52 truncate">{item.location}</span>}
                      <SalaryBadge salary={item.salary} />
                    </div>

                    {/* Application Readiness & Staged Metadata */}
                    <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-[11px]">
                      <PrepJobBadge job={item.prepJob} />

                      {ats && (
                        <Badge variant="secondary" className="rounded-md px-1.5 font-mono text-[10px] uppercase">
                          {ats}
                        </Badge>
                      )}

                      {app && app.answerCount > 0 && (
                        <Badge
                          variant="outline"
                          className="rounded-md border-emerald-500/35 bg-emerald-500/12 px-1.5 font-medium text-emerald-700 dark:text-emerald-300"
                        >
                          <CheckCircle2 className="mr-0.5 size-3" aria-hidden />
                          {app.answerCount} {app.answerCount === 1 ? "answer" : "answers"}
                        </Badge>
                      )}

                      {app?.hasFormSchema && (
                        <Badge
                          variant="outline"
                          className="rounded-md border-sky-500/35 bg-sky-500/10 px-1.5 font-medium text-sky-700 dark:text-sky-300"
                        >
                          <FileCheck2 className="mr-0.5 size-3" aria-hidden />
                          Schema{app.formFieldCount > 0 ? ` (${app.formFieldCount})` : ""}
                        </Badge>
                      )}

                      {app?.hasFormSchema && (
                        <EssayCountBadge
                          hasFormSchema={app.hasFormSchema}
                          essayCount={app.essayCount}
                          requiredEssayCount={app.requiredEssayCount}
                          unansweredEssayCount={app.unansweredEssayCount}
                        />
                      )}

                      {app?.hasCoverLetter && (
                        <Badge variant="outline" className="rounded-md px-1.5 font-medium text-foreground/80">
                          <FileText className="mr-0.5 size-3" aria-hidden />
                          Cover letter
                        </Badge>
                      )}

                      {app?.salaryAsk && (
                        <Badge
                          variant="outline"
                          className="num rounded-md border-emerald-500/35 bg-emerald-500/10 px-1.5 font-medium text-emerald-700 dark:text-emerald-300"
                        >
                          Ask: {app.salaryAsk}
                        </Badge>
                      )}

                      {app?.emailAlias && (
                        <button
                          type="button"
                          onClick={() => copyText(app.emailAlias!, "email alias")}
                          className="inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
                          title="Click to copy email alias"
                        >
                          {app.emailAlias}
                          <Copy className="size-2.5" aria-hidden />
                        </button>
                      )}

                      {app?.cvVariant && (
                        <button
                          type="button"
                          onClick={() => copyCvPath(item.id)}
                          className="inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
                          title="Click to copy full absolute CV path for file picker"
                        >
                          CV: {app.cvVariant}
                          <Copy className="size-2.5" aria-hidden />
                        </button>
                      )}

                      {(app?.hasCoverLetter || app?.hasCoverLetterPdfSource) && (
                        <button
                          type="button"
                          onClick={() => copyCoverLetterPdfPath(item.id)}
                          className="inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 font-mono text-[11px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground"
                          title="Compile cover letter PDF and copy full absolute path for file picker"
                        >
                          Cover PDF
                          <Copy className="size-2.5" aria-hidden />
                        </button>
                      )}

                      {!app && !item.prepJob && (
                        <span className="text-[11px] text-muted-foreground/75">Not prepped yet</span>
                      )}
                    </div>
                  </TableCell>

                  {/* Status */}
                  <TableCell className="hidden py-2.5 align-top sm:table-cell">
                    <StatusBadge status={item.status} />
                  </TableCell>

                  {/* Quick Actions */}
                  <TableCell className="py-2 pr-4 align-top">
                    <div className="flex justify-end gap-0.5">
                      {item.effectiveUrl && (
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <Button
                              type="button"
                              variant="ghost"
                              size="icon-sm"
                              disabled={busy || applyingIds.has(item.id)}
                              onClick={() => applyJob(item)}
                              aria-label={`Apply in Brave for ${item.company}`}
                            >
                              {applyingIds.has(item.id) ? (
                                <Loader2 className="size-3.5 animate-spin text-primary" aria-hidden />
                              ) : (
                                <AppWindow className="size-3.5 text-primary" aria-hidden />
                              )}
                            </Button>
                          </TooltipTrigger>
                          <TooltipContent>
                            {applyingIds.has(item.id) ? "Staging in Brave…" : "Apply in Brave"}
                          </TooltipContent>
                        </Tooltip>
                      )}
                      {(() => {
                        const prepActive = isPrepJobActive(item.prepJob);
                        const prepFailed = isPrepJobFailed(item.prepJob);
                        const prepRetryable = item.prepJob?.state === "retryable";
                        const prepDisabled = busy || preparingIds.has(item.id) || (prepActive && !prepRetryable);
                        return (
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon-sm"
                                disabled={prepDisabled}
                                onClick={() => prepareJob(item)}
                                aria-label={
                                  prepFailed || prepRetryable
                                    ? `Retry preparation for ${item.company}`
                                    : `Prepare application for ${item.company}`
                                }
                              >
                                {preparingIds.has(item.id) || (prepActive && !prepRetryable) ? (
                                  <Loader2 className="size-3.5 animate-spin text-blue-600 dark:text-blue-400" aria-hidden />
                                ) : prepFailed || prepRetryable ? (
                                  <RotateCw className="size-3.5 text-amber-600 dark:text-amber-400" aria-hidden />
                                ) : (
                                  <Sparkles className="size-3.5 text-violet-600 dark:text-violet-400" aria-hidden />
                                )}
                              </Button>
                            </TooltipTrigger>
                            <TooltipContent>
                              {prepActive && !prepRetryable
                                ? item.prepJob?.mode === "cover_letter"
                                  ? `Cover letter drafting ${item.prepJob?.state}…`
                                  : item.prepJob?.mode === "essays"
                                    ? `Essay drafting ${item.prepJob?.state}…`
                                    : `Factual prep ${item.prepJob?.state}…`
                                : prepFailed || prepRetryable
                                  ? "Retry preparation"
                                  : item.application
                                    ? "Re-run factual prep (fast)"
                                    : "Prepare factual fields (fast)"}
                            </TooltipContent>
                          </Tooltip>
                        );
                      })()}
                      {item.effectiveUrl && (
                        <Tooltip>
                          <TooltipTrigger asChild>
                            <Button variant="ghost" size="icon-sm" asChild>
                              <a
                                href={item.effectiveUrl}
                                target="_blank"
                                rel="noopener noreferrer"
                                aria-label={`Open apply URL for ${item.company} (new tab)`}
                              >
                                <ExternalLink className="size-3.5" aria-hidden />
                              </a>
                            </Button>
                          </TooltipTrigger>
                          <TooltipContent>
                            {item.application?.applyUrl ? "Open direct apply URL (o)" : "Open posting (o)"}
                          </TooltipContent>
                        </Tooltip>
                      )}
                      <Tooltip>
                        <TooltipTrigger asChild>
                          <Button
                            type="button"
                            variant="ghost"
                            size="icon-sm"
                            disabled={busy}
                            onClick={() => changeStatus(item, "applied")}
                            aria-label={`Mark ${item.company} applied`}
                          >
                            <Check className="size-3.5 text-emerald-600 dark:text-emerald-400" aria-hidden />
                          </Button>
                        </TooltipTrigger>
                        <TooltipContent>Mark applied (a)</TooltipContent>
                      </Tooltip>
                      <Tooltip>
                        <TooltipTrigger asChild>
                          <Button
                            type="button"
                            variant="ghost"
                            size="icon-sm"
                            disabled={busy}
                            onClick={() => changeStatus(item, "closed")}
                            aria-label={`Mark ${item.company} closed`}
                          >
                            <CircleOff className="size-3.5" aria-hidden />
                          </Button>
                        </TooltipTrigger>
                        <TooltipContent>Mark closed (c)</TooltipContent>
                      </Tooltip>
                      <Tooltip>
                        <TooltipTrigger asChild>
                          <Button
                            type="button"
                            variant="ghost"
                            size="icon-sm"
                            disabled={busy}
                            onClick={() => changeStatus(item, "rejected")}
                            aria-label={`Mark ${item.company} rejected`}
                          >
                            <ThumbsDown className="size-3.5 text-rose-600 dark:text-rose-400" aria-hidden />
                          </Button>
                        </TooltipTrigger>
                        <TooltipContent>Mark rejected (r)</TooltipContent>
                      </Tooltip>
                    </div>
                  </TableCell>
                </TableRow>
              );
            })}

            {!filteredItems.length && (
              <TableRow className="hover:bg-transparent">
                <TableCell colSpan={5} className="py-16 text-center text-sm text-muted-foreground">
                  {data.items.length === 0 ? (
                    <div className="space-y-1">
                      <p className="font-medium text-foreground">Application queue is empty</p>
                      <p className="text-xs">
                        Shortlist jobs in the{" "}
                        <Link href="/?tab=review" className="text-primary underline-offset-4 hover:underline">
                          Workbench
                        </Link>{" "}
                        or pin roles with <code className="rounded bg-muted px-1 py-0.5 font-mono">jobhunt queue add</code>.
                      </p>
                    </div>
                  ) : (
                    "No queued jobs match the current filters."
                  )}
                </TableCell>
              </TableRow>
            )}
          </TableBody>
        </Table>

        {/* Keyboard Shortcuts Footer */}
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2 border-t px-4 py-3 text-xs text-muted-foreground">
          <Button type="button" variant="outline" size="sm" aria-pressed={shortcutsOn} onClick={toggleShortcuts}>
            Single-key shortcuts: {shortcutsOn ? "on" : "off"}
          </Button>
          {shortcutsOn && (
            <p className="flex flex-wrap items-center gap-1">
              <kbd>j</kbd>/<kbd>k</kbd> move · <kbd>Enter</kbd> details · <kbd>o</kbd> apply URL · <kbd>a</kbd> applied ·{" "}
              <kbd>c</kbd> closed · <kbd>r</kbd> rejected · <kbd>x</kbd> skip · <kbd>p</kbd> pin/unpin · <kbd>/</kbd> filter ·{" "}
              <kbd>Esc</kbd> close
            </p>
          )}
        </div>
      </main>

      {/* Split-Pane Job Detail & Application Panel */}
      <aside
        ref={paneRef}
        tabIndex={-1}
        data-pane=""
        className={cn(
          "relative h-full shrink-0 overflow-y-auto border-l bg-background lg:block lg:w-[min(46rem,55vw)]",
          detailOpen && cur ? "w-full" : "hidden",
        )}
        aria-label={detailOpen && cur ? `Details: ${cur.company}, ${cur.title}` : "Job details"}
      >
        {detailOpen && cur ? (
          <>
            <div className="sticky top-0 z-10 flex items-center justify-between border-b bg-background/95 px-5 py-2 text-sm text-muted-foreground backdrop-blur">
              <div className="flex items-center gap-2">
                <span className="num text-xs font-medium">
                  Queue #{cur.position} ({cursor + 1} / {filteredItems.length})
                </span>
                <QueueRankBadge rank={cur.queueRank} />
              </div>
              <div className="flex items-center gap-1">
                {cur.effectiveUrl && (
                  <Button
                    type="button"
                    variant="default"
                    size="sm"
                    className="h-7 px-2.5 text-xs"
                    disabled={busy || applyingIds.has(cur.id)}
                    onClick={() => applyJob(cur)}
                  >
                    {applyingIds.has(cur.id) ? (
                      <Loader2 className="size-3.5 animate-spin" aria-hidden />
                    ) : (
                      <AppWindow className="size-3.5" aria-hidden />
                    )}
                    {applyingIds.has(cur.id) ? "Staging…" : "Apply in Brave"}
                  </Button>
                )}
                <Tooltip>
                  <TooltipTrigger asChild>
                    <Button variant="ghost" size="icon-sm" asChild>
                      <Link href={`/jobs/${cur.id}`} aria-label="Open as full page">
                        <Maximize2 className="size-3.5" aria-hidden />
                      </Link>
                    </Button>
                  </TooltipTrigger>
                  <TooltipContent>Open as full page</TooltipContent>
                </Tooltip>
                <Tooltip>
                  <TooltipTrigger asChild>
                    <Button type="button" variant="ghost" size="icon-sm" onClick={closeDetail} aria-label="Close details">
                      <X className="size-3.5" aria-hidden />
                    </Button>
                  </TooltipTrigger>
                  <TooltipContent>Close (Esc)</TooltipContent>
                </Tooltip>
              </div>
            </div>
            {detail && detail.id === cur.id ? (
              <JobDetailPanel
                job={detail}
                cvNamePrefix={cvNamePrefix}
                essayModel={essayModel}
                onChanged={(next) => setDetail(next)}
                stageResult={stageResults[detail.id] ?? null}
                onStageResult={(res) => {
                  setStageResults((prev) => {
                    const next = { ...prev };
                    if (res) next[detail.id] = res;
                    else delete next[detail.id];
                    return next;
                  });
                }}
              />
            ) : (
              <div className="space-y-4 p-5" role="status" aria-label={`Loading #${cur.id}`}>
                <div className="flex items-start gap-3">
                  <Skeleton className="h-12 w-14 rounded-md" />
                  <div className="flex-1 space-y-2">
                    <Skeleton className="h-4 w-40" />
                    <Skeleton className="h-6 w-3/4" />
                    <Skeleton className="h-4 w-1/2" />
                  </div>
                </div>
                <div className="flex gap-2">
                  <Skeleton className="h-8 w-24" />
                  <Skeleton className="h-8 w-28" />
                  <Skeleton className="h-8 w-24" />
                </div>
                <Skeleton className="h-28 w-full rounded-lg" />
                <Skeleton className="h-40 w-full rounded-lg" />
              </div>
            )}
          </>
        ) : (
          <div className="flex h-full flex-col items-center justify-center gap-2 p-8 text-center text-sm text-muted-foreground">
            <p className="text-base font-semibold text-foreground">No queued job selected</p>
            <p>
              Click a queued job, or press <kbd>j</kbd>/<kbd>k</kbd> and <kbd>Enter</kbd>, to inspect triage and prepared
              application answers.
            </p>
          </div>
        )}
      </aside>
    </div>
  );
}
