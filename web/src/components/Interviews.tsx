import { useEffect, useState } from "react";
import { CalendarDays, ChevronLeft, ChevronRight, Clock3, Mail, Plus, RefreshCw } from "lucide-react";
import { toast } from "sonner";
import { api } from "@/lib/api";
import { Link, useRouter } from "@/lib/router";
import type { Interview, InterviewCalendar, InterviewRole } from "@/lib/types";
import { Button } from "./ui/button";

const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
const day = new Intl.DateTimeFormat("en-GB", { weekday: "short", day: "numeric", month: "short", year: "numeric" });
const clock = new Intl.DateTimeFormat("en-GB", { hour: "2-digit", minute: "2-digit" });
const key = (d: Date) =>
  [d.getFullYear(), String(d.getMonth() + 1).padStart(2, "0"), String(d.getDate()).padStart(2, "0")].join("-");
const localDay = (s: string) => key(new Date(s));
const upcoming = (e: Interview, now: number) => Date.parse(e.end || e.start) >= now;
const inputClass = "h-9 w-full min-w-0 rounded-md border bg-background px-2 text-sm";
function when(e: Interview) {
  const start = new Date(e.start);
  const end = e.end ? new Date(e.end) : null;
  return (
    day.format(start) +
    " · " +
    clock.format(start) +
    (end ? " – " + (key(start) === key(end) ? "" : day.format(end) + " ") + clock.format(end) : "")
  );
}

function useInterviews() {
  const { refreshTick } = useRouter();
  const [data, setData] = useState<InterviewCalendar>();
  const [error, setError] = useState(false);
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    let alive = true;
    const load = () => {
      setNow(Date.now());
      api
        .interviews()
        .then((d) => {
          if (alive) {
            setData(d);
            setError(false);
          }
        })
        .catch(() => {
          if (alive) setError(true);
        });
    };
    load();
    const timer = window.setInterval(load, 60000);
    window.addEventListener("focus", load);
    return () => {
      alive = false;
      clearInterval(timer);
      window.removeEventListener("focus", load);
    };
  }, [refreshTick]);
  return { data, error, now };
}

export function RoleInterviews({ jobId, active }: { jobId: number; active: boolean }) {
  const { data, error, now } = useInterviews();
  const events = data?.events.filter((e) => e.jobId === jobId && upcoming(e, now)) ?? [];
  if (error) return <p className="text-sm text-destructive">Could not check upcoming interviews.</p>;
  if (!events.length)
    return active && data ? (
      <Link
        className="inline-flex items-center gap-2 self-start text-sm text-muted-foreground hover:underline"
        href={`/calendar?add=${jobId}`}
      >
        <CalendarDays className="size-4" />
        Add interview
      </Link>
    ) : null;
  return (
    <section className="space-y-2">
      {events.map((e) => (
        <Link
          key={e.id}
          href={`/calendar?day=${localDay(e.start)}`}
          className="flex items-center gap-3 rounded-lg border border-cyan-600/30 bg-cyan-500/5 p-3 text-sm hover:bg-cyan-500/10"
        >
          <CalendarDays className="size-5 text-cyan-600" />
          <div>
            <strong>
              {e.review
                ? "Possible interview · check details"
                : Date.parse(e.start) <= now
                  ? "Interview in progress"
                  : "Upcoming interview"}
            </strong>
            <div>
              <time dateTime={e.start}>{when(e)}</time> · {zone}
            </div>
          </div>
          <ChevronRight className="ml-auto size-4" />
        </Link>
      ))}
    </section>
  );
}

function RoleSelect({ roles, value, set }: { roles: InterviewRole[]; value: number; set: (id: number) => void }) {
  return (
    <select
      required
      aria-label="Application"
      className={inputClass}
      value={value || ""}
      onChange={(e) => set(Number(e.target.value))}
    >
      <option value="">Choose an application</option>
      {roles.map((r) => (
        <option key={r.jobId} value={r.jobId}>
          {r.company} · {r.title} (#{r.jobId})
        </option>
      ))}
    </select>
  );
}

function Entry({ event: e, roles }: { event: Interview; roles: InterviewRole[] }) {
  const [editing, setEditing] = useState(false);
  const [job, setJob] = useState(e.jobId);
  const { refresh } = useRouter();
  async function change(hide: boolean) {
    if (
      hide &&
      !window.confirm("Remove this interview from the calendar? The email and application will stay unchanged.")
    )
      return;
    try {
      await api.changeInterview(e.id, hide ? { hidden: true } : { jobId: job });
      setEditing(false);
      refresh();
    } catch {
      toast.error("Could not save interview");
    }
  }
  return (
    <article className="min-w-0 space-y-2 border-b py-4 last:border-0">
      <div className="flex items-center gap-2 text-xs font-medium text-cyan-700 dark:text-cyan-300">
        <Clock3 className="size-3.5" />
        <time dateTime={e.start}>{when(e)}</time>
      </div>
      <Link href={`/jobs/${e.jobId}`} className="block text-sm hover:underline">
        <strong>{e.company}</strong>
        <div>{e.title}</div>
      </Link>
      {e.review && (
        <p className="text-xs text-amber-700 dark:text-amber-300">Check the role and time against the invitation.</p>
      )}
      {editing && <RoleSelect roles={roles} value={job} set={setJob} />}
      <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
        <span className="mr-auto">
          {e.source === "manual" ? "Added manually" : e.source === "invite" ? "Calendar invite" : "From email"}
        </span>
        {(editing || e.review) && (
          <Button size="xs" onClick={() => change(false)}>
            {editing ? "Save" : "Confirm"}
          </Button>
        )}
        <Button
          size="xs"
          variant="outline"
          onClick={() => {
            setJob(e.jobId);
            setEditing(!editing);
          }}
        >
          {editing ? "Cancel" : "Change role"}
        </Button>
        <Button size="xs" variant="ghost" onClick={() => change(true)}>
          Remove
        </Button>
      </div>
    </article>
  );
}

export function InterviewCalendarPage() {
  const { searchParams, refresh, navigate } = useRouter();
  const { data, error, now } = useInterviews();
  const today = key(new Date(now));
  const selected = searchParams.get("day") || "";
  const date = new Date((selected || today) + "T12:00");
  const [month, setMonth] = useState(new Date(isNaN(+date) ? now : date));
  const [job, setJob] = useState(Number(searchParams.get("add")));
  const [adding, setAdding] = useState(!!job);
  const [busy, setBusy] = useState(false);
  const year = month.getFullYear(),
    m = month.getMonth();
  const offset = (new Date(year, m, 1).getDay() + 6) % 7;
  const cells = Array.from({ length: 42 }, (_, i) => new Date(year, m, 1 - offset + i));
  const events = data?.events ?? [];
  const visible = events.filter((e) => (selected ? localDay(e.start) === selected : upcoming(e, now)));
  const select = (value: string) => navigate(value ? "/calendar?day=" + value : "/calendar", { replace: true });
  async function scan() {
    setBusy(true);
    try {
      await api.scanCalendar();
      refresh();
      toast.success("Checked the last 60 days for invitations");
    } catch {
      toast.error("Could not scan invitations. Check your inbox connection.");
    } finally {
      setBusy(false);
    }
  }
  async function add(form: HTMLFormElement) {
    const fields = new FormData(form);
    const start = new Date(String(fields.get("start")));
    const end = fields.get("end") ? new Date(String(fields.get("end"))) : undefined;
    if (end && end <= start) return toast.error("Choose an end after the start");
    setBusy(true);
    try {
      await api.schedule(job, start.toISOString(), end?.toISOString());
      setMonth(start);
      select(key(start));
      setAdding(false);
      refresh();
    } catch {
      toast.error("Could not add interview");
    } finally {
      setBusy(false);
    }
  }
  return (
    <main className="h-full overflow-y-auto" id="main">
      <div className="mx-auto max-w-7xl space-y-5 p-4 md:p-7">
        <div className="flex flex-wrap items-center gap-3">
          <div className="mr-auto">
            <h1 className="text-2xl font-semibold tracking-tight">Interviews</h1>
            <p className="text-sm text-muted-foreground">Times shown in {zone}</p>
          </div>
          <Button variant="outline" onClick={scan} disabled={busy}>
            {busy ? <RefreshCw className="animate-spin" /> : <Mail />} Scan invitations
          </Button>
          <Button onClick={() => setAdding(!adding)}>
            {adding ? (
              "Cancel"
            ) : (
              <>
                <Plus />
                Add interview
              </>
            )}
          </Button>
        </div>
        {error && (
          <p role="alert" className="text-sm text-destructive">
            Could not load the calendar.{" "}
            <button className="underline" onClick={refresh}>
              Retry
            </button>
          </p>
        )}
        {adding && (
          <form
            onSubmit={(e) => {
              e.preventDefault();
              add(e.currentTarget);
            }}
            className="grid items-end gap-3 rounded-xl border bg-muted/30 p-4 text-sm md:grid-cols-[minmax(0,1fr)_auto_auto_auto]"
          >
            <label>
              Application
              <RoleSelect roles={data?.roles ?? []} value={job} set={setJob} />
            </label>
            <label>
              Start
              <input
                className={inputClass}
                type="datetime-local"
                name="start"
                required
                defaultValue={(selected || today) + "T10:00"}
              />
            </label>
            <label>
              End (optional)
              <input className={inputClass} type="datetime-local" name="end" />
            </label>
            <Button disabled={busy} type="submit">
              Save interview
            </Button>
          </form>
        )}
        <div className="grid items-start gap-5 lg:grid-cols-[minmax(0,1fr)_360px]">
          <section className="overflow-hidden rounded-xl border bg-card">
            <div className="flex items-center gap-1 p-3">
              <h2 className="mr-auto pl-1 font-semibold">
                {month.toLocaleString("en-GB", { month: "long", year: "numeric" })}
              </h2>
              <Button
                size="sm"
                variant="outline"
                onClick={() => {
                  setMonth(new Date());
                  select(today);
                }}
              >
                Today
              </Button>
              {[-1, 1].map((n) => (
                <Button
                  key={n}
                  size="icon-sm"
                  variant="ghost"
                  aria-label={n === 1 ? "Next month" : "Previous month"}
                  onClick={() => {
                    setMonth(new Date(year, m + n, 1));
                    select("");
                  }}
                >
                  {n === 1 ? <ChevronRight /> : <ChevronLeft />}
                </Button>
              ))}
            </div>
            <div className="grid grid-cols-7 border-t text-xs">
              {["Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"].map((w) => (
                <div key={w} className="bg-muted/40 py-2 text-center font-medium text-muted-foreground">
                  {w}
                </div>
              ))}
              {cells.map((d) => {
                const k = key(d),
                  list = events.filter((e) => localDay(e.start) === k);
                return (
                  <button
                    key={k}
                    aria-label={day.format(d) + ", " + list.length + " interviews"}
                    aria-pressed={selected === k}
                    onClick={() => {
                      setMonth(d);
                      select(k);
                    }}
                    className={`flex min-h-14 min-w-0 flex-col items-center gap-1 border-t border-r p-1 text-left hover:bg-muted sm:min-h-24 sm:items-start sm:p-2 ${selected === k ? "bg-cyan-500/10 ring-1 ring-cyan-600 ring-inset" : d.getMonth() !== m ? "bg-muted/20 text-muted-foreground" : ""}`}
                  >
                    <span
                      className={`grid size-6 place-items-center rounded-full ${today === k ? "bg-primary font-bold text-primary-foreground" : ""}`}
                    >
                      {d.getDate()}
                    </span>
                    {list.length > 0 && (
                      <span className="rounded-full bg-cyan-600 px-1.5 text-white sm:hidden">{list.length}</span>
                    )}
                    {list.slice(0, 2).map((e) => (
                      <span
                        key={e.id}
                        className={`hidden w-full truncate rounded px-1 py-0.5 sm:block ${e.review ? "bg-amber-500/15 text-amber-800 dark:text-amber-300" : "bg-cyan-500/15 text-cyan-800 dark:text-cyan-200"}`}
                      >
                        {clock.format(new Date(e.start))} {e.company}
                      </span>
                    ))}
                    {list.length > 2 && <span className="hidden sm:block">+{list.length - 2} more</span>}
                  </button>
                );
              })}
            </div>
          </section>
          <aside className="min-w-0 rounded-xl border bg-card px-4 py-4">
            <div className="flex items-center justify-between">
              <h2 className="font-semibold">{selected && !isNaN(+date) ? day.format(date) : "Upcoming"}</h2>
              {selected && (
                <Button variant="ghost" size="xs" onClick={() => select("")}>
                  All upcoming
                </Button>
              )}
            </div>
            {!data && !error && <p className="py-6 text-sm">Loading interviews…</p>}
            {data && !visible.length && (
              <div className="space-y-2 py-10 text-center text-sm text-muted-foreground">
                <CalendarDays className="mx-auto size-6" />
                <p>{selected ? "No interviews on this day." : "No upcoming interviews."}</p>
                {!selected && <p>Scan the last 60 days of email or add a time manually.</p>}
              </div>
            )}
            {visible.map((e) => (
              <Entry key={e.id} event={e} roles={data?.roles ?? []} />
            ))}
          </aside>
        </div>
      </div>
    </main>
  );
}
