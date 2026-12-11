import { isStatus, TABS, type RemoteMode, type SortDir, type SortKey, type Status, type TabKey } from "./types";

export const PAGE_SIZE = 100;
export const SORTS: readonly SortKey[] = ["score", "company", "title", "status", "salary", "updated", "posted", "newest"] as const;
export const DIRS: readonly SortDir[] = ["asc", "desc"] as const;
export const REMOTES = ["all", "remote", "hybrid", "onsite"] as const;

export interface WorkbenchFilters {
  tab: TabKey;
  status: Status | "";
  q: string;
  minScore: number;
  remote: RemoteMode | "all";
  sort: SortKey | "";
  dir: SortDir | "";
  page: number;
  offset: number;
  limit: number;
}

export function parseFilters(sp: URLSearchParams): WorkbenchFilters {
  const tabRaw = sp.get("tab") ?? undefined;
  const tab = (TABS.find((t) => t.key === tabRaw)?.key ?? "shortlisted") as TabKey;
  const statusRaw = sp.get("status") ?? undefined;
  const sortRaw = sp.get("sort") ?? undefined;
  const dirRaw = sp.get("dir") ?? undefined;
  const remoteRaw = sp.get("remote") ?? undefined;
  const minScoreRaw = Number(sp.get("minScore") ?? 0);
  const page = Math.max(1, Math.trunc(Number(sp.get("page") ?? 1)) || 1);
  const limitRaw = Math.trunc(Number(sp.get("limit") ?? PAGE_SIZE));
  const limit = Number.isFinite(limitRaw) && limitRaw > 0 ? Math.min(limitRaw, 500) : PAGE_SIZE;
  const offsetRaw = sp.get("offset");
  const offset =
    offsetRaw != null && Number.isInteger(Number(offsetRaw)) && Number(offsetRaw) >= 0
      ? Number(offsetRaw)
      : (page - 1) * limit;

  return {
    tab,
    page,
    status: isStatus(statusRaw) ? statusRaw : "",
    q: (sp.get("q") ?? "").slice(0, 200),
    minScore: Number.isFinite(minScoreRaw) && minScoreRaw > 0 ? Math.min(minScoreRaw, 100) : 0,
    remote: (REMOTES as readonly string[]).includes(remoteRaw ?? "") ? (remoteRaw as RemoteMode | "all") : "all",
    sort: (SORTS as readonly string[]).includes(sortRaw ?? "") ? (sortRaw as SortKey) : "",
    dir: (DIRS as readonly string[]).includes(dirRaw ?? "") ? (dirRaw as SortDir) : "",
    limit,
    offset,
  };
}
