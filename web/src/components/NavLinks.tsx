import { KanbanSquare, Rows3 } from "lucide-react";
import { Link, useRouter } from "@/lib/router";
import { cn } from "@/lib/utils";

export function NavLinks() {
  const { pathname } = useRouter();
  const items = [
    { href: "/", label: "Workbench", icon: Rows3, active: pathname === "/" || pathname.startsWith("/jobs") },
    { href: "/pipeline", label: "Pipeline", icon: KanbanSquare, active: pathname.startsWith("/pipeline") },
  ] as const;
  return (
    <nav className="inline-flex h-8 items-center rounded-lg bg-muted p-0.5 text-muted-foreground" aria-label="View">
      {items.map(({ href, label, icon: Icon, active }) => (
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
        </Link>
      ))}
    </nav>
  );
}
