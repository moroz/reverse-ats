import { Inbox, KanbanSquare, Rows3 } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Link, useRouter } from "@/lib/router";
import { cn } from "@/lib/utils";

export function NavLinks({ actionableInbox = 0 }: { actionableInbox?: number }) {
  const { pathname } = useRouter();
  const items = [
    { href: "/dashboard", label: "Dashboard", icon: Inbox, active: pathname.startsWith("/dashboard") || pathname.startsWith("/inbox"), badge: actionableInbox },
    { href: "/", label: "Workbench", icon: Rows3, active: pathname === "/" || pathname.startsWith("/jobs"), badge: 0 },
    { href: "/pipeline", label: "Pipeline", icon: KanbanSquare, active: pathname.startsWith("/pipeline"), badge: 0 },
  ] as const;
  return (
    <nav className="inline-flex h-8 items-center rounded-lg bg-muted p-0.5 text-muted-foreground" aria-label="View">
      {items.map(({ href, label, icon: Icon, active, badge }) => (
        <Link
          key={href}
          href={href}
          aria-current={active ? "page" : undefined}
          className={cn(
            "inline-flex h-7 items-center gap-1.5 rounded-md px-2.5 text-sm font-medium transition-colors",
            active ? "bg-background text-foreground shadow-xs" : "hover:text-foreground",
          )}
        >
          <Icon className="size-3.5" aria-hidden />
          {label}
          {badge > 0 && (
            <Badge className="num h-4 min-w-4 rounded-full bg-cyan-600 px-1 text-[10px] font-semibold text-white dark:bg-cyan-500 dark:text-cyan-950">
              {badge}
            </Badge>
          )}
        </Link>
      ))}
    </nav>
  );
}
