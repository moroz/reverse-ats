import { useCallback, useEffect, useRef, useState } from "react";
import {
  ArrowDown,
  ArrowDownWideNarrow,
  ArrowUp,
  ArrowUpDown,
  ArrowUpNarrowWide,
  Ban,
  Building2,
  Check,
  ChevronLeft,
  ChevronRight,
  ExternalLink,
  Maximize2,
  Search,
  X,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Table, TableBody, TableCaption, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { api } from "@/lib/api";
import type { WorkbenchFilters } from "@/lib/params";
import { Link, useRouter } from "@/lib/router";
import {
  TABS,
  type HideAppliedMode,
  type JobDetailView,
  type JobListView,
  type SortDir,
  type SortKey,
  type Status,
  type TabKey,
} from "@/lib/types";
import { cn } from "@/lib/utils";
import { CompanyFlags, QueueRankBadge, RemotePill, SalaryBadge, ScoreBadge, StatusBadge } from "./job-badges";
import { JobDetailPanel } from "./JobDetail";
import { useToast } from "./Toast";

const BULK: Array<{ status: Status; label: string }> = [
  { status: "shortlisted", label: "Shortlist" },
  { status: "applied", label: "Mark applied" },
  { status: "skipped", label: "Skip" },
  { status: "ghosted", label: "Ghosted" },
  { status: "rejected", label: "Rejected" },
];

const SORT_LABELS: Record<SortKey, string> = {
  score: "Score",
  company: "Company",
  title: "Title",
  status: "Status",
  salary: "Salary",
  updated: "Recently updated",
  posted: "Posted date",
  newest: "Newest seen",
};

const SHORTCUTS_KEY = "jobhunt.shortcuts";

function defaultDirFor(sort: SortKey): SortDir {
  return sort === "company" || sort === "title" || sort === "status" ? "asc" : "desc";
}

function defaultSortFor(tab: TabKey): SortKey {
  return tab === "active" || tab === "rejected" ? "updated" : "score";
}

function shortcutTarget(el: EventTarget | null): "page" | "row" | "pane" | null {
  if (!(el instanceof HTMLElement) || el === document.body || el === document.documentElement) return "page";
  if (el.dataset.rowLink !== undefined) return "row";
  if (el.dataset.pane !== undefined) return "pane";
  return null;
}

function hasOpenOverlay(): boolean {
  return Boolean(document.querySelector('[role="dialog"], [role="listbox"], dialog[open]'));
}

function SortableHead({
  label,
  column,
  activeSort,
  activeDir,
  onSort,
  className,
}: {
  label: string;
  column: SortKey;
  activeSort: SortKey;
  activeDir: SortDir;
  onSort: (col: SortKey) => void;
  className?: string;
}) {
  const isActive = activeSort === column;
  const ariaSort = isActive ? (activeDir === "asc" ? "ascending" : "descending") : "none";
  return (
    <TableHead aria-sort={ariaSort} className={cn("h-9 px-2", className)}>
      <Button
        type="button"
        variant="ghost"
        size="sm"
        onClick={() => onSort(column)}
        data-active={isActive ? "true" : undefined}
        className={cn(
          "-ml-2 h-7 gap-1 px-2 text-xs font-semibold tracking-wide uppercase",
          isActive ? "text-foreground" : "text-muted-foreground hover:text-foreground",
        )}
      >
        {label}
        {isActive ? (
          activeDir === "asc" ? (
            <ArrowUp className="size-3.5" aria-hidden />
          ) : (
            <ArrowDown className="size-3.5" aria-hidden />
          )
        ) : (
          <ArrowUpDown className="size-3.5 opacity-45" aria-hidden />
        )}
      </Button>
    </TableHead>
  );
}

export function Workbench({
  items,
  total,
  hiddenCompanyCount = 0,
  tabCounts,
  filters,
  onHideAppliedChange,
  cvNamePrefix = "CV",
  essayModel,
}: {
  items: JobListView[];
  total: number;
  hiddenCompanyCount?: number;
  tabCounts: Record<TabKey, number>;
  filters: WorkbenchFilters;
  onHideAppliedChange: (mode: HideAppliedMode) => void;
  cvNamePrefix?: string;
  essayModel?: string;
}) {
  const { pathname, searchParams: sp, navigate, refresh } = useRouter();
  const toast = useToast();

  const [cursor, setCursor] = useState(0);
  const [detailOpen, setDetailOpen] = useState(false);
  const [detail, setDetail] = useState<JobDetailView | null>(null);
  const [selected, setSelected] = useState<Set<number>>(new Set());
  const [busy, setBusy] = useState(false);
  const [q, setQ] = useState(filters.q);
  const [shortcutsOn, setShortcutsOn] = useState(() => localStorage.getItem(SHORTCUTS_KEY) !== "off");
  const searchRef = useRef<HTMLInputElement>(null);
  const paneRef = useRef<HTMLElement>(null);
  const rowLinks = useRef(new Map<number, HTMLAnchorElement>());

  useEffect(() => {
    setQ(filters.q);
  }, [filters.q]);

  const cur = items[Math.min(cursor, Math.max(items.length - 1, 0))] as JobListView | undefined;
  const activeSort: SortKey = (filters.sort as SortKey) || defaultSortFor(filters.tab);
  const activeDir: SortDir = (filters.dir as SortDir) || defaultDirFor(activeSort);

  function toggleShortcuts() {
    const next = !shortcutsOn;
    setShortcutsOn(next);
    localStorage.setItem(SHORTCUTS_KEY, next ? "on" : "off");
  }

  useEffect(() => {
    if (cursor > items.length - 1) setCursor(Math.max(items.length - 1, 0));
  }, [items.length, cursor]);

  useEffect(() => {
    setSelected((s) => {
      const ids = new Set(items.map((i) => i.id));
      const next = new Set([...s].filter((id) => ids.has(id)));
      return next.size === s.size ? s : next;
    });
  }, [items]);

  const curId = cur?.id;
  const curVersion = `${cur?.updatedRel}|${cur?.status}`;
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

  const openDetail = useCallback((idx: number) => {
    setCursor(idx);
    setDetailOpen(true);
    requestAnimationFrame(() => paneRef.current?.focus());
  }, []);

  const closeDetail = useCallback(() => {
    setDetailOpen(false);
    if (curId != null)
      requestAnimationFrame(() => {
        const a = document.activeElement;
        if (!a || a === document.body || !a.isConnected || paneRef.current?.contains(a)) rowLinks.current.get(curId)?.focus();
      });
  }, [curId]);

  const hrefWith = useCallback(
    (patch: Record<string, string | number | null>) => {
      const next = new URLSearchParams(sp.toString());
      for (const [k, v] of Object.entries(patch)) {
        if (v === null || v === "" || v === 0 || (k === "remote" && v === "all") || (k === "hideApplied" && v === "none")) {
          next.delete(k);
        } else {
          next.set(k, String(v));
        }
      }
      if (!("page" in patch)) next.delete("page");
      next.delete("offset");
      return `${pathname}${next.size ? `?${next}` : ""}`;
    },
    [sp, pathname],
  );

  const setParams = useCallback(
    (patch: Record<string, string | number | null>) => {
      setCursor(0);
      navigate(hrefWith(patch));
    },
    [hrefWith, navigate],
  );

  const onColumnSort = useCallback(
    (col: SortKey) => {
      if (activeSort === col) {
        const nextDir: SortDir = activeDir === "asc" ? "desc" : "asc";
        setParams({ sort: col, dir: nextDir });
      } else {
        setParams({ sort: col, dir: defaultDirFor(col) });
      }
    },
    [activeSort, activeDir, setParams],
  );

  useEffect(() => {
    if (q === filters.q) return;
    const t = setTimeout(() => setParams({ q }), 250);
    return () => clearTimeout(t);
  }, [q, filters.q, setParams]);

  const changeStatus = useCallback(
    async (job: JobListView, status: Status) => {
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

  async function bulk(status: Status) {
    const ids = [...selected];
    if (!ids.length) return;
    setBusy(true);
    try {
      const { updated } = await api.bulkStatus(ids, status);
      toast(`${updated} job${updated === 1 ? "" : "s"} → ${status}`);
      setSelected(new Set());
      refresh();
    } catch (e) {
      toast(e instanceof Error ? e.message : String(e), "error");
    } finally {
      setBusy(false);
    }
  }

  useEffect(() => {
    function move(delta: number, where: "page" | "row" | "pane") {
      const idx = Math.min(Math.max(cursor + delta, 0), items.length - 1);
      setCursor(idx);
      if (where !== "pane") rowLinks.current.get(items[idx]?.id)?.focus();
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
          if (cur?.url) window.open(cur.url, "_blank", "noopener,noreferrer");
          break;
        case "a":
          if (cur && !busy) changeStatus(cur, "applied");
          break;
        case "s":
          if (cur && !busy) changeStatus(cur, "shortlisted");
          break;
        case "x":
          if (cur && !busy) changeStatus(cur, "skipped");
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
  }, [items, cursor, cur, busy, changeStatus, detailOpen, closeDetail, openDetail, shortcutsOn]);

  const allChecked = items.length > 0 && items.every((i) => selected.has(i.id));
  const someChecked = selected.size > 0 && !allChecked;
  const from = total ? filters.offset + 1 : 0;
  const to = filters.offset + items.length;
  const hasPrev = filters.offset > 0;
  const hasNext = to < total;
  const activeTab = TABS.find((t) => t.key === filters.tab);
  const showHideApplied = (filters.tab === "shortlisted" || filters.tab === "review") && !filters.status;

  const handleHideAppliedSelect = useCallback(
    (mode: HideAppliedMode) => {
      setCursor(0);
      onHideAppliedChange(mode);
    },
    [onHideAppliedChange],
  );

  const dateCol: SortKey = activeSort === "updated" ? "updated" : activeSort === "posted" ? "posted" : "newest";
  const dateLabel = dateCol === "updated" ? "Updated" : dateCol === "posted" ? "Posted" : "Seen";

  return (
    <div className="flex h-full">
      <main
        id="main"
        tabIndex={-1}
        className={cn("relative min-w-0 flex-1 overflow-y-auto outline-none", detailOpen && "hidden lg:block")}
        style={{ scrollPaddingBottom: selected.size ? "4rem" : undefined }}
      >
        <h1 className="sr-only">
          Workbench — {activeTab?.label}
          {filters.status ? ` (${filters.status})` : ""}
        </h1>

        <div>
          <nav aria-label="Job lists" className="flex gap-1 overflow-x-auto border-b px-4">
            {TABS.map((t) => {
              const current = filters.tab === t.key;
              return (
                <Link
                  key={t.key}
                  href={hrefWith({
                    tab: t.key === "shortlisted" ? null : t.key,
                    status: null,
                    ...(t.key !== "shortlisted" && t.key !== "review" ? { hideApplied: null } : {}),
                  })}
                  aria-current={current ? "page" : undefined}
                  onClick={() => setCursor(0)}
                  className={cn(
                    "flex items-center gap-1.5 border-b-2 px-3 py-2.5 text-sm whitespace-nowrap transition-colors",
                    current
                      ? "border-primary font-semibold text-foreground"
                      : "border-transparent text-muted-foreground hover:text-foreground",
                  )}
                >
                  {t.label}
                  <Badge variant={current ? "default" : "secondary"} className="num h-5 rounded-md px-1.5 text-xs">
                    {(tabCounts[t.key] ?? 0).toLocaleString("en")}
                  </Badge>
                </Link>
              );
            })}
          </nav>

          <div className="flex flex-wrap items-center gap-2 border-b bg-muted/25 px-4 py-2.5">
            <div className="relative min-w-48 flex-1 basis-56">
              <Search className="pointer-events-none absolute top-2 left-2.5 size-4 text-muted-foreground" aria-hidden />
              <Input
                ref={searchRef}
                type="search"
                value={q}
                onChange={(e) => setQ(e.target.value)}
                placeholder="Search company, title, location, triage…"
                aria-label="Search jobs"
                aria-keyshortcuts={shortcutsOn ? "/" : undefined}
                className="bg-background pr-8 pl-8"
              />
              {shortcutsOn && (
                <kbd className="pointer-events-none absolute top-1.5 right-2" aria-hidden>
                  /
                </kbd>
              )}
            </div>

            <Select value={String(filters.minScore)} onValueChange={(v) => setParams({ minScore: Number(v) })}>
              <SelectTrigger aria-label="Minimum score" className="w-[7.5rem] bg-background">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="0">Any score</SelectItem>
                {[60, 70, 80, 85].map((n) => (
                  <SelectItem key={n} value={String(n)}>
                    Score ≥ {n}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>

            <Select value={filters.remote} onValueChange={(v) => setParams({ remote: v })}>
              <SelectTrigger aria-label="Remote mode" className="w-[8.25rem] bg-background">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="all">All locations</SelectItem>
                <SelectItem value="remote">Remote</SelectItem>
                <SelectItem value="hybrid">Hybrid</SelectItem>
                <SelectItem value="onsite">Onsite</SelectItem>
              </SelectContent>
            </Select>

            {showHideApplied && (
              <Select
                value={filters.hideApplied}
                onValueChange={(v) => handleHideAppliedSelect(v as HideAppliedMode)}
              >
                <SelectTrigger
                  aria-label="Filter companies by application history"
                  title="Hide companies with active processes (applied, interviewing, offer) or any prior application"
                  className={cn(
                    "w-[12.5rem] bg-background",
                    filters.hideApplied !== "none" && "border-primary/45 bg-primary/5",
                  )}
                >
                  <span className="flex min-w-0 items-center gap-1.5">
                    <Building2 className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
                    <SelectValue />
                  </span>
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="none">All companies</SelectItem>
                  <SelectItem value="active">Hide active companies</SelectItem>
                  <SelectItem value="any">Hide all applied</SelectItem>
                </SelectContent>
              </Select>
            )}

            {showHideApplied && filters.hideApplied !== "none" && hiddenCompanyCount > 0 && (
              <Tooltip>
                <TooltipTrigger asChild>
                  <Badge
                    variant="outline"
                    tabIndex={0}
                    className="num rounded-md px-1.5 text-xs text-muted-foreground outline-none focus-visible:ring-2 focus-visible:ring-ring"
                  >
                    {hiddenCompanyCount} hidden
                    <span className="sr-only">
                      {" "}
                      openings at companies where you{" "}
                      {filters.hideApplied === "any" ? "have any prior application" : "already have an active process"}
                    </span>
                  </Badge>
                </TooltipTrigger>
                <TooltipContent>
                  {hiddenCompanyCount} opening{hiddenCompanyCount === 1 ? "" : "s"} hidden at companies where you{" "}
                  {filters.hideApplied === "any" ? "have any prior application" : "already have an active process"}
                </TooltipContent>
              </Tooltip>
            )}

            <div className="flex items-center">
              <Select
                value={filters.sort || "default"}
                onValueChange={(v) => {
                  if (v === "default") setParams({ sort: null, dir: null });
                  else setParams({ sort: v, dir: defaultDirFor(v as SortKey) });
                }}
              >
                <SelectTrigger aria-label="Sort by" className="w-[10.5rem] rounded-r-none bg-background">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="default">Default sort</SelectItem>
                  {(Object.entries(SORT_LABELS) as Array<[SortKey, string]>).map(([k, label]) => (
                    <SelectItem key={k} value={k}>
                      {label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Tooltip>
                <TooltipTrigger asChild>
                  <Button
                    type="button"
                    variant="outline"
                    size="icon"
                    className="-ml-px rounded-l-none bg-background"
                    onClick={() => onColumnSort(activeSort)}
                    aria-label={`Sort ${activeDir === "asc" ? "descending" : "ascending"}`}
                  >
                    {activeDir === "asc" ? (
                      <ArrowUpNarrowWide className="size-4" aria-hidden />
                    ) : (
                      <ArrowDownWideNarrow className="size-4" aria-hidden />
                    )}
                  </Button>
                </TooltipTrigger>
                <TooltipContent>
                  Sorted by {SORT_LABELS[activeSort]} ({activeDir === "asc" ? "ascending" : "descending"}) — click to flip
                </TooltipContent>
              </Tooltip>
            </div>

            {filters.status && (
              <Button
                type="button"
                variant="secondary"
                size="sm"
                onClick={() => setParams({ status: null })}
                aria-label={`Remove status filter: ${filters.status}`}
              >
                status: {filters.status}
                <X className="size-3.5" aria-hidden />
              </Button>
            )}

            <div className="ml-auto flex items-center gap-1.5 text-sm text-muted-foreground">
              <span className="num mr-1 text-xs" aria-live="polite">
                {from.toLocaleString("en")}–{to.toLocaleString("en")} of {total.toLocaleString("en")}
              </span>
              <Button
                type="button"
                variant="outline"
                size="icon-sm"
                disabled={!hasPrev}
                onClick={() => setParams({ page: filters.page - 1 })}
                aria-label="Previous page"
              >
                <ChevronLeft className="size-4" aria-hidden />
              </Button>
              <Button
                type="button"
                variant="outline"
                size="icon-sm"
                disabled={!hasNext}
                onClick={() => setParams({ page: filters.page + 1 })}
                aria-label="Next page"
              >
                <ChevronRight className="size-4" aria-hidden />
              </Button>
            </div>
          </div>

          <Table className="table-fixed">
            <TableCaption className="sr-only">
              {activeTab?.label} jobs, {from}–{to} of {total}
            </TableCaption>
            <TableHeader className="bg-muted/35">
              <TableRow className="hover:bg-transparent">
                <TableHead className="h-9 w-10 pl-4">
                  <Checkbox
                    aria-label="Select all jobs on this page"
                    checked={allChecked ? true : someChecked ? "indeterminate" : false}
                    onCheckedChange={(checked) => setSelected(checked ? new Set(items.map((i) => i.id)) : new Set())}
                  />
                </TableHead>
                <SortableHead label="Score" column="score" activeSort={activeSort} activeDir={activeDir} onSort={onColumnSort} className="w-[5.25rem]" />
                <SortableHead label="Company / Role" column="company" activeSort={activeSort} activeDir={activeDir} onSort={onColumnSort} />
                <SortableHead label="Status" column="status" activeSort={activeSort} activeDir={activeDir} onSort={onColumnSort} className="w-28" />
                <SortableHead label={dateLabel} column={dateCol} activeSort={activeSort} activeDir={activeDir} onSort={onColumnSort} className="w-24" />
                <TableHead className="hidden h-9 w-28 pr-4 text-right 2xl:table-cell">
                  <span className="sr-only">Actions</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {items.map((j, idx) => {
                const active = cur?.id === j.id;
                const isSelected = selected.has(j.id);
                const dateValue = dateCol === "updated" ? j.updatedRel : dateCol === "posted" ? j.posted : j.seenRel;
                return (
                  <TableRow
                    key={j.id}
                    data-state={isSelected ? "selected" : undefined}
                    onClick={(e) => {
                      if ((e.target as HTMLElement).closest("a,button,input,label,select,[role=checkbox]")) return;
                      openDetail(idx);
                    }}
                    className={cn(
                      "cursor-pointer align-top",
                      active && "bg-accent/70 shadow-[inset_3px_0_0_var(--color-primary)] hover:bg-accent/80",
                    )}
                  >
                    <TableCell className="py-2.5 pl-4 align-top">
                      <Checkbox
                        aria-label={`Select ${j.company}, ${j.title}`}
                        checked={isSelected}
                        onCheckedChange={(checked) =>
                          setSelected((s) => {
                            const n = new Set(s);
                            if (checked) n.add(j.id);
                            else n.delete(j.id);
                            return n;
                          })
                        }
                      />
                    </TableCell>
                    <TableCell className="py-2.5 align-top">
                      <ScoreBadge score={j.score} />
                    </TableCell>
                    <TableCell className="min-w-0 py-2.5 pr-3 align-top whitespace-normal">
                      <a
                        href={`/jobs/${j.id}`}
                        data-row-link=""
                        ref={(el) => {
                          if (el) rowLinks.current.set(j.id, el);
                          else rowLinks.current.delete(j.id);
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
                        <span className="inline-flex items-center gap-1.5">
                          <span className="font-semibold text-foreground">{j.company}</span>
                          <QueueRankBadge rank={j.queueRank} />
                        </span>
                        <span className="block truncate text-foreground/90">{j.title}</span>
                      </a>
                      {j.oneLiner && <div className="mt-0.5 truncate text-xs text-muted-foreground">{j.oneLiner}</div>}
                      <div className="mt-1.5 flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground">
                        <CompanyFlags
                          prior={j.priorApplications}
                          active={j.activeApplications}
                          open={j.otherOpenRoles}
                        />
                        <RemotePill remote={j.remote} />
                        {j.location && <span className="max-w-64 truncate">{j.location}</span>}
                        <SalaryBadge salary={j.salary} />
                      </div>
                    </TableCell>
                    <TableCell className="py-2.5 align-top">
                      <StatusBadge status={j.status} />
                    </TableCell>
                    <TableCell className="num py-2.5 align-top text-xs text-muted-foreground">
                      <span className="sr-only">{dateLabel} </span>
                      {dateValue}
                    </TableCell>
                    <TableCell className="hidden py-2 pr-4 align-top 2xl:table-cell">
                      <div className="flex justify-end gap-1">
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
                            <TooltipContent>Open posting (o)</TooltipContent>
                          </Tooltip>
                        )}
                        {j.status !== "applied" && (
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon-sm"
                                disabled={busy}
                                onClick={() => changeStatus(j, "applied")}
                                aria-label={`Mark ${j.company} applied`}
                              >
                                <Check className="size-3.5" aria-hidden />
                              </Button>
                            </TooltipTrigger>
                            <TooltipContent>Mark applied (a)</TooltipContent>
                          </Tooltip>
                        )}
                        {j.status !== "skipped" && (
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <Button
                                type="button"
                                variant="ghost"
                                size="icon-sm"
                                disabled={busy}
                                onClick={() => changeStatus(j, "skipped")}
                                aria-label={`Skip ${j.company}`}
                              >
                                <Ban className="size-3.5" aria-hidden />
                              </Button>
                            </TooltipTrigger>
                            <TooltipContent>Skip (x)</TooltipContent>
                          </Tooltip>
                        )}
                      </div>
                    </TableCell>
                  </TableRow>
                );
              })}
              {!items.length && (
                <TableRow className="hover:bg-transparent">
                  <TableCell colSpan={6} className="py-16 text-center text-sm text-muted-foreground">
                    Nothing here with these filters.
                  </TableCell>
                </TableRow>
              )}
            </TableBody>
          </Table>

          <div className="flex flex-wrap items-center gap-x-3 gap-y-2 border-t px-4 py-3 text-xs text-muted-foreground">
            <Button type="button" variant="outline" size="sm" aria-pressed={shortcutsOn} onClick={toggleShortcuts}>
              Single-key shortcuts: {shortcutsOn ? "on" : "off"}
            </Button>
            {shortcutsOn && (
              <p className="flex flex-wrap items-center gap-1">
                <kbd>j</kbd>/<kbd>k</kbd> move · <kbd>Enter</kbd> details · <kbd>o</kbd> open posting · <kbd>a</kbd> applied ·{" "}
                <kbd>s</kbd> shortlist · <kbd>x</kbd> skip · <kbd>/</kbd> search · <kbd>Esc</kbd> close
              </p>
            )}
          </div>
        </div>

        {selected.size > 0 && (
          <div
            role="region"
            aria-label="Bulk actions"
            className="sticky bottom-0 z-20 flex flex-wrap items-center gap-2 border-t bg-background/95 px-4 py-2.5 shadow-sm backdrop-blur"
          >
            <Badge variant="secondary" className="num rounded-md px-2 py-0.5 text-xs font-semibold">
              {selected.size} selected
            </Badge>
            {BULK.map((b) => (
              <Button key={b.status} type="button" variant="outline" size="sm" disabled={busy} onClick={() => bulk(b.status)}>
                {b.label}
              </Button>
            ))}
            <Button type="button" variant="ghost" size="sm" className="ml-auto" onClick={() => setSelected(new Set())}>
              Clear selection
            </Button>
          </div>
        )}
      </main>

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
              <span className="num text-xs font-medium">
                {cursor + 1} / {items.length}
              </span>
              <div className="flex gap-1">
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
              <JobDetailPanel job={detail} cvNamePrefix={cvNamePrefix} essayModel={essayModel} />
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
            <p className="text-base font-semibold text-foreground">No job selected</p>
            <p>
              Click a job, or press <kbd>j</kbd>/<kbd>k</kbd> and <kbd>Enter</kbd>, to see its details here.
            </p>
          </div>
        )}
      </aside>
    </div>
  );
}
