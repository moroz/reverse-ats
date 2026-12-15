import { useCallback, useEffect, useMemo, useState } from "react";
import { ArrowLeft } from "lucide-react";
import { InterviewCalendarPage } from "@/components/Interviews";
import { Dashboard } from "@/components/Dashboard";
import { Header } from "@/components/Header";
import { JobDetailPanel } from "@/components/JobDetail";
import { PipelineBoard } from "@/components/PipelineBoard";
import { QueueView } from "@/components/QueueView";
import { useToast } from "@/components/Toast";
import { Workbench } from "@/components/Workbench";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { Toaster } from "@/components/ui/sonner";
import { TooltipProvider } from "@/components/ui/tooltip";
import { api } from "@/lib/api";
import {
  getSavedQueueHideApplied,
  getSavedWorkbenchHideApplied,
  parseFilters,
  parseHideApplied,
  saveQueueHideApplied,
  saveWorkbenchHideApplied,
} from "@/lib/params";
import { Link, RouterProvider, useRouter } from "@/lib/router";
import { ThemeProvider } from "@/lib/theme";
import type {
  HideAppliedMode,
  InboxDashboardResponse,
  JobDetailView,
  JobsPageResponse,
  MetaResponse,
  PipelineResponse,
  QueueResponse,
  StatsResponse,
  TabKey,
} from "@/lib/types";

const EMPTY_TABS: Record<TabKey, number> = {
  shortlisted: 0,
  review: 0,
  active: 0,
  rejected: 0,
  skipped: 0,
  all: 0,
};

function WorkbenchPage({
  stats,
  cvNamePrefix,
  essayModel,
}: {
  stats: StatsResponse | null;
  cvNamePrefix: string;
  essayModel?: string;
}) {
  const { pathname, search, searchParams, navigate, refreshTick } = useRouter();
  const toast = useToast();
  const [savedHideApplied, setSavedHideApplied] = useState<HideAppliedMode>(() => getSavedWorkbenchHideApplied());
  const parsedFilters = useMemo(() => parseFilters(searchParams), [searchParams]);
  const explicitHideApplied = searchParams.has("hideApplied");
  const canUseHideApplied =
    (parsedFilters.tab === "shortlisted" || parsedFilters.tab === "review") && !parsedFilters.status;
  const effectiveHideApplied: HideAppliedMode = !canUseHideApplied
    ? "none"
    : explicitHideApplied
      ? parsedFilters.hideApplied
      : savedHideApplied;
  const filters = useMemo(
    () =>
      parsedFilters.hideApplied === effectiveHideApplied
        ? parsedFilters
        : { ...parsedFilters, hideApplied: effectiveHideApplied },
    [parsedFilters, effectiveHideApplied],
  );
  const apiSearch = useMemo(() => {
    const next = new URLSearchParams(searchParams.toString());
    if (effectiveHideApplied === "none") next.delete("hideApplied");
    else next.set("hideApplied", effectiveHideApplied);
    const qs = next.toString();
    return qs ? `?${qs}` : "";
  }, [searchParams, effectiveHideApplied]);
  const [page, setPage] = useState<JobsPageResponse | null>(null);

  const handleHideAppliedChange = useCallback(
    (mode: HideAppliedMode) => {
      saveWorkbenchHideApplied(mode);
      setSavedHideApplied(mode);
      const next = new URLSearchParams(searchParams.toString());
      if (mode === "none") next.delete("hideApplied");
      else next.set("hideApplied", mode);
      next.delete("page");
      next.delete("offset");
      const target = `${pathname}${next.size ? `?${next}` : ""}`;
      if (target !== `${pathname}${search}`) {
        navigate(target);
      }
    },
    [pathname, search, searchParams, navigate],
  );

  useEffect(() => {
    let cancelled = false;
    api
      .jobs(apiSearch)
      .then((res) => !cancelled && setPage(res))
      .catch((e) => !cancelled && toast(e instanceof Error ? e.message : String(e), "error"));
    return () => {
      cancelled = true;
    };
  }, [apiSearch, refreshTick, toast]);

  return (
    <Workbench
      items={page?.items ?? []}
      total={page?.total ?? 0}
      hiddenCompanyCount={page?.hiddenCompanyCount ?? 0}
      tabCounts={stats?.tabs ?? EMPTY_TABS}
      filters={filters}
      onHideAppliedChange={handleHideAppliedChange}
      cvNamePrefix={cvNamePrefix}
      essayModel={essayModel}
    />
  );
}

function DashboardPage() {
  const { refreshTick } = useRouter();
  const toast = useToast();
  const [data, setData] = useState<InboxDashboardResponse | null>(null);

  useEffect(() => {
    let cancelled = false;
    api
      .inbox()
      .then((res) => !cancelled && setData(res))
      .catch((e) => !cancelled && toast(e instanceof Error ? e.message : String(e), "error"));
    return () => {
      cancelled = true;
    };
  }, [refreshTick, toast]);

  if (!data) {
    return (
      <div className="mx-auto max-w-6xl space-y-4 p-5">
        <Skeleton className="h-10 w-64" />
        <div className="grid grid-cols-4 gap-3">
          <Skeleton className="h-24 rounded-xl" />
          <Skeleton className="h-24 rounded-xl" />
          <Skeleton className="h-24 rounded-xl" />
          <Skeleton className="h-24 rounded-xl" />
        </div>
        <Skeleton className="h-56 w-full rounded-xl" />
      </div>
    );
  }
  return <Dashboard data={data} />;
}

function QueuePage({ cvNamePrefix, essayModel }: { cvNamePrefix: string; essayModel?: string }) {
  const { pathname, search, searchParams, navigate, refreshTick } = useRouter();
  const toast = useToast();
  const [savedHideApplied, setSavedHideApplied] = useState<HideAppliedMode>(() => getSavedQueueHideApplied());
  const includeDuplicatesParam =
    searchParams.get("includeDuplicates") === "1" || searchParams.get("includeDuplicates") === "true";
  const hideApplied: HideAppliedMode = searchParams.has("hideApplied")
    ? parseHideApplied(searchParams.get("hideApplied"), "active")
    : includeDuplicatesParam
      ? "none"
      : savedHideApplied;
  const [data, setData] = useState<QueueResponse | null>(null);

  const handleHideAppliedChange = useCallback(
    (mode: HideAppliedMode) => {
      saveQueueHideApplied(mode);
      setSavedHideApplied(mode);
      const target = mode === "active" ? "/queue" : `/queue?hideApplied=${mode}`;
      if (target !== `${pathname}${search}`) {
        navigate(target);
      }
    },
    [pathname, search, navigate],
  );

  useEffect(() => {
    let cancelled = false;
    api
      .queue({ limit: 200, hideApplied })
      .then((res) => !cancelled && setData(res))
      .catch((e) => !cancelled && toast(e instanceof Error ? e.message : String(e), "error"));
    return () => {
      cancelled = true;
    };
  }, [hideApplied, refreshTick, toast]);

  if (!data) {
    return (
      <div className="space-y-3 p-5">
        <Skeleton className="h-10 w-80" />
        <Skeleton className="h-10 w-full" />
        <Skeleton className="h-20 w-full rounded-lg" />
        <Skeleton className="h-20 w-full rounded-lg" />
        <Skeleton className="h-20 w-full rounded-lg" />
      </div>
    );
  }
  return (
    <QueueView
      data={data}
      onHideAppliedChange={handleHideAppliedChange}
      cvNamePrefix={cvNamePrefix}
      essayModel={essayModel}
    />
  );
}

function PipelinePage() {
  const { searchParams, refreshTick } = useRouter();
  const toast = useToast();
  const showClosed = searchParams.get("closed") === "1" || searchParams.get("closed") === "true";
  const [data, setData] = useState<PipelineResponse | null>(null);

  useEffect(() => {
    let cancelled = false;
    api
      .pipeline(showClosed)
      .then((res) => !cancelled && setData(res))
      .catch((e) => !cancelled && toast(e instanceof Error ? e.message : String(e), "error"));
    return () => {
      cancelled = true;
    };
  }, [showClosed, refreshTick, toast]);

  if (!data) {
    return (
      <div className="flex gap-3 p-4">
        <Skeleton className="h-96 w-80 rounded-xl" />
        <Skeleton className="h-96 w-80 rounded-xl" />
        <Skeleton className="h-96 w-80 rounded-xl" />
      </div>
    );
  }
  return <PipelineBoard columns={data.columns} showClosed={data.showClosed} />;
}

function JobPage({ id, cvNamePrefix, essayModel }: { id: number; cvNamePrefix: string; essayModel?: string }) {
  const { refreshTick } = useRouter();
  const [job, setJob] = useState<JobDetailView | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    setError(null);
    api
      .job(id)
      .then((res) => !cancelled && setJob(res))
      .catch((e) => !cancelled && setError(e instanceof Error ? e.message : String(e)));
    return () => {
      cancelled = true;
    };
  }, [id, refreshTick]);

  return (
    <main id="main" tabIndex={-1} className="h-full overflow-y-auto outline-none">
      <div className="mx-auto max-w-4xl">
        <div className="flex items-center gap-2 px-5 pt-4">
          <Button variant="ghost" size="sm" asChild>
            <Link href="/">
              <ArrowLeft className="size-3.5" aria-hidden /> Back to workbench
            </Link>
          </Button>
        </div>
        {error ? (
          <div className="p-5 text-sm text-destructive">{error}</div>
        ) : job && job.id === id ? (
          <JobDetailPanel job={job} cvNamePrefix={cvNamePrefix} essayModel={essayModel} headingLevel={1} />
        ) : (
          <div className="space-y-4 p-5">
            <Skeleton className="h-12 w-64" />
            <Skeleton className="h-40 w-full" />
          </div>
        )}
      </div>
    </main>
  );
}

function Shell() {
  const { pathname, refreshTick } = useRouter();
  const [stats, setStats] = useState<StatsResponse | null>(null);
  const [meta, setMeta] = useState<MetaResponse | null>(null);

  useEffect(() => {
    api.meta().then(setMeta).catch(() => {});
  }, []);

  useEffect(() => {
    let cancelled = false;
    api
      .stats()
      .then((s) => !cancelled && setStats(s))
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [refreshTick]);

  const cvNamePrefix = meta?.cvNamePrefix || "CV";
  const essayModel = meta?.essayModel || undefined;
  const jobMatch = pathname.match(/^\/jobs\/(\d+)$/);

  return (
    <div className="flex h-dvh flex-col overflow-hidden">
      <Header stats={stats} />
      <div className="min-h-0 flex-1 overflow-hidden">
        {pathname.startsWith("/dashboard") || pathname.startsWith("/inbox") ? (
          <DashboardPage />
        ) : pathname === "/calendar" ? (
          <InterviewCalendarPage />
        ) : pathname.startsWith("/queue") ? (
          <QueuePage cvNamePrefix={cvNamePrefix} essayModel={essayModel} />
        ) : pathname.startsWith("/pipeline") ? (
          <PipelinePage />
        ) : jobMatch ? (
          <JobPage id={Number(jobMatch[1])} cvNamePrefix={cvNamePrefix} essayModel={essayModel} />
        ) : (
          <WorkbenchPage stats={stats} cvNamePrefix={cvNamePrefix} essayModel={essayModel} />
        )}
      </div>
      <Toaster richColors closeButton />
    </div>
  );
}

export function App() {
  return (
    <ThemeProvider>
      <TooltipProvider delayDuration={300}>
        <RouterProvider>
          <Shell />
        </RouterProvider>
      </TooltipProvider>
    </ThemeProvider>
  );
}
