import { CalendarDays, Inbox, KanbanSquare, ListOrdered, Rows3 } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Link, useRouter } from "@/lib/router";
import { cn } from "@/lib/utils";

export function NavLinks({ actionableInbox = 0, queueCount = 0 }: { actionableInbox?: number; queueCount?: number }) {
  const { pathname } = useRouter();
  const items = [
    {
      href: "/dashboard",
      label: "Dashboard",
      icon: Inbox,
      active: pathname.startsWith("/dashboard") || pathname.startsWith("/inbox"),
      badge: actionableInbox,
      badgeTone: "bg-cyan-600 text-white dark:bg-cyan-500 dark:text-cyan-950",
    },
    {
      href: "/calendar",
      label: "Calendar",
      icon: CalendarDays,
      active: pathname === "/calendar",
      badge: 0,
      badgeTone: "",
    },
    {
      href: "/queue",
      label: "Queue",
      icon: ListOrdered,
      active: pathname.startsWith("/queue"),
      badge: queueCount,
      badgeTone: "bg-violet-600/15 text-violet-700 dark:bg-violet-500/20 dark:text-violet-300",
    },
    {
      href: "/",
      label: "Workbench",
      icon: Rows3,
      active: pathname === "/" || pathname.startsWith("/jobs"),
      badge: 0,
      badgeTone: "",
    },
    {
      href: "/pipeline",
      label: "Pipeline",
      icon: KanbanSquare,
      active: pathname.startsWith("/pipeline"),
      badge: 0,
      badgeTone: "",
    },
  ] as const;
  return (
    <nav
      className="inline-flex max-w-full overflow-x-auto h-8 items-center rounded-lg bg-muted p-0.5 text-muted-foreground"
      aria-label="View"
    >
      {items.map(({ href, label, icon: Icon, active, badge, badgeTone }) => (
        <Link
          key={href}
          href={href}
          title={label}
          aria-current={active ? "page" : undefined}
          className={cn(
            "inline-flex shrink-0 h-7 items-center gap-1.5 rounded-md px-2.5 text-sm font-medium transition-colors",
            active ? "bg-background text-foreground shadow-xs" : "hover:text-foreground",
          )}
        >
          <Icon className="size-3.5" aria-hidden />
          <span className={active ? "" : "max-sm:sr-only"}>{label}</span>
          {badge > 0 && (
            <Badge className={cn("num h-4 min-w-4 rounded-full px-1 text-[10px] font-semibold", badgeTone)}>
              {badge}
            </Badge>
          )}
        </Link>
      ))}
    </nav>
  );
}
