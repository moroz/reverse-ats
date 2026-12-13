import { BriefcaseBusiness } from "lucide-react";
import { Separator } from "@/components/ui/separator";
import { Link } from "@/lib/router";
import type { StatsResponse } from "@/lib/types";
import { cn } from "@/lib/utils";
import { AddJobButton } from "./AddJobModal";
import { ExportMenu } from "./ExportMenu";
import { NavLinks } from "./NavLinks";
import { ThemeToggle } from "./ThemeToggle";

function Kpi({ label, value, href, tone }: { label: string; value: React.ReactNode; href?: string; tone?: string }) {
  const body = (
    <>
      <div className={cn("num text-sm leading-none font-semibold", tone)}>{value}</div>
      <div className="mt-1 text-[11px] leading-none font-medium whitespace-nowrap text-muted-foreground">{label}</div>
    </>
  );
  const cls = "rounded-md px-2 py-1 transition-colors";
  return href ? (
    <Link href={href} className={cn(cls, "hover:bg-accent hover:text-accent-foreground")}>
      {body}
    </Link>
  ) : (
    <div className={cls}>{body}</div>
  );
}

export function Header({ stats }: { stats: StatsResponse | null }) {
  const c = stats?.counts;
  return (
    <header className="z-30 shrink-0 border-b bg-background/95 backdrop-blur supports-backdrop-filter:bg-background/80">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-2">
        <Link href="/" className="flex items-center gap-2 font-semibold tracking-tight">
          <span className="flex size-7 items-center justify-center rounded-md bg-primary text-primary-foreground">
            <BriefcaseBusiness className="size-4" aria-hidden />
          </span>
          <span>jobhunt</span>
          <span className="hidden text-xs font-normal text-muted-foreground 2xl:inline">reverse ATS</span>
        </Link>

        <NavLinks actionableInbox={stats?.actionableInbox ?? 0} queueCount={stats?.queueCount ?? 0} />

        <nav aria-label="Pipeline funnel" className="flex flex-wrap items-center gap-0.5">
          <Kpi label="Shortlisted" value={c?.shortlisted ?? "–"} href="/?tab=shortlisted" tone="text-violet-600 dark:text-violet-400" />
          <Separator orientation="vertical" className="h-6" />
          <Kpi label="Applied" value={c?.applied ?? "–"} href="/?tab=active&status=applied" tone="text-blue-600 dark:text-blue-400" />
          <Separator orientation="vertical" className="h-6" />
          <Kpi label="Interviewing" value={c?.interviewing ?? "–"} href="/?tab=active&status=interviewing" tone="text-cyan-600 dark:text-cyan-400" />
          <Separator orientation="vertical" className="h-6" />
          <Kpi label="Offer" value={c?.offer ?? "–"} href="/?tab=active&status=offer" tone="text-emerald-600 dark:text-emerald-400" />
          <Separator orientation="vertical" className="h-6" />
          <Kpi
            label="Rej / Ghost"
            value={c ? `${c.rejected} / ${c.ghosted}` : "–"}
            href="/?tab=rejected"
            tone="text-rose-600 dark:text-rose-400"
          />
          <Separator orientation="vertical" className="h-6" />
          <Kpi label="Applied 7d" value={stats?.appliedLast7Days ?? "–"} />
          <Separator orientation="vertical" className="h-6" />
          <Kpi label="Added 7d" value={stats?.addedLast7Days ?? "–"} />
          <Separator orientation="vertical" className="h-6" />
          <Kpi label="Avg score" value={stats?.avgShortlistScore ?? "–"} />
        </nav>

        <div className="ml-auto flex items-center gap-1.5">
          <ExportMenu />
          <ThemeToggle />
          <AddJobButton />
        </div>
      </div>
    </header>
  );
}
