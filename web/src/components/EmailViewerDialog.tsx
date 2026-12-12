import { Fragment, useEffect, useState } from "react";
import { Check, Code2, FileText, Lock, MailOpen, Sparkles, X } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Separator } from "@/components/ui/separator";
import { Skeleton } from "@/components/ui/skeleton";
import { api } from "@/lib/api";
import { Link } from "@/lib/router";
import type { InboxEmailView, InboxItemView, Status } from "@/lib/types";
import { cn } from "@/lib/utils";
import { StatusBadge } from "./job-badges";

const URL_RE = /(https?:\/\/[^\s<>()]+[^\s<>().,;:!?'"\]])/g;

function LinkifiedText({ text }: { text: string }) {
  const parts = text.split(URL_RE);
  return (
    <div className="whitespace-pre-wrap break-words font-sans text-sm leading-relaxed select-text text-foreground/95">
      {parts.map((part, i) =>
        i % 2 === 1 ? (
          <a
            key={i}
            href={part}
            target="_blank"
            rel="noopener noreferrer"
            className="text-primary underline underline-offset-3 hover:opacity-80"
          >
            {part}
          </a>
        ) : (
          <Fragment key={i}>{part}</Fragment>
        ),
      )}
    </div>
  );
}

export function InboxLabelBadge({
  label,
  confidence,
}: {
  label: InboxItemView["label"];
  confidence: InboxItemView["confidence"];
}) {
  const cfg =
    label === "next_step"
      ? {
          text: confidence === "low" ? "Possible next step" : "Interview / Next step",
          cls:
            confidence === "low"
              ? "border-amber-500/35 bg-amber-500/12 text-amber-800 dark:text-amber-300"
              : "border-cyan-500/35 bg-cyan-500/12 text-cyan-700 dark:text-cyan-300",
        }
      : label === "rejected"
        ? {
            text: confidence === "low" ? "Possible rejection" : "Rejected",
            cls:
              confidence === "low"
                ? "border-amber-500/35 bg-amber-500/12 text-amber-800 dark:text-amber-300"
                : "border-rose-500/35 bg-rose-500/12 text-rose-700 dark:text-rose-300",
          }
        : label === "received"
          ? {
              text: "Confirmation",
              cls: "border-emerald-500/35 bg-emerald-500/12 text-emerald-700 dark:text-emerald-300",
            }
          : {
              text: "Needs review",
              cls: "border-violet-500/35 bg-violet-500/12 text-violet-700 dark:text-violet-300",
            };
  return (
    <Badge variant="outline" className={cn("rounded-md px-2 font-semibold", cfg.cls)}>
      {cfg.text}
    </Badge>
  );
}

export function EmailViewerDialog({
  item,
  onClose,
  onResolve,
}: {
  item: InboxItemView | null;
  onClose: () => void;
  onResolve?: (item: InboxItemView, actionState: "open" | "done" | "dismissed", jobStatus?: Status) => Promise<void> | void;
}) {
  const [email, setEmail] = useState<InboxEmailView | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [mode, setMode] = useState<"text" | "html">("text");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!item) {
      setEmail(null);
      setError(null);
      setMode("text");
      return;
    }
    let cancelled = false;
    setLoading(true);
    setError(null);
    setEmail(null);
    setMode("text");
    api
      .inboxEmail(item.id)
      .then((res) => {
        if (!cancelled) setEmail(res);
      })
      .catch((e) => {
        if (!cancelled) setError(e instanceof Error ? e.message : String(e));
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [item]);

  async function handleResolve(actionState: "open" | "done" | "dismissed", jobStatus?: Status) {
    if (!item || !onResolve) return;
    setBusy(true);
    try {
      await onResolve(item, actionState, jobStatus);
      onClose();
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog open={item !== null} onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="flex max-h-[85vh] flex-col gap-3 overflow-hidden sm:max-w-3xl">
        <DialogHeader className="pr-8">
          <div className="flex flex-wrap items-center gap-2">
            {item && <InboxLabelBadge label={item.label} confidence={item.confidence} />}
            {item && (
              <Link
                href={`/jobs/${item.jobId}`}
                onClick={onClose}
                className="text-sm font-semibold hover:underline"
              >
                {item.company}
              </Link>
            )}
            {item && <StatusBadge status={item.jobStatus} />}
            <Badge variant="secondary" className="gap-1 rounded-md px-1.5 text-[11px] font-normal">
              <Lock className="size-3" aria-hidden />
              Decrypted locally
            </Badge>
          </div>
          <DialogTitle className="mt-1 text-base leading-snug">
            {email?.subject || (loading ? "Decrypting email…" : item?.title || "Email")}
          </DialogTitle>
          <DialogDescription className="space-y-0.5 text-xs">
            {email ? (
              <>
                <span className="block">
                  <strong className="font-medium text-foreground">From:</strong>{" "}
                  {email.fromName ? `${email.fromName} <${email.from}>` : email.from || "—"}
                </span>
                {!!email.to?.length && (
                  <span className="block">
                    <strong className="font-medium text-foreground">To:</strong> {email.to.join(", ")}
                  </span>
                )}
                <span className="num block">
                  <strong className="font-medium text-foreground">Received:</strong> {email.receivedAt}
                </span>
              </>
            ) : (
              item && (
                <span className="num">
                  {item.title} · {item.receivedAt}
                </span>
              )
            )}
          </DialogDescription>
        </DialogHeader>

        {email?.htmlBody && (
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-1">
              <Button
                type="button"
                size="sm"
                variant={mode === "text" ? "secondary" : "ghost"}
                onClick={() => setMode("text")}
              >
                <FileText className="size-3.5" aria-hidden />
                Plain text
              </Button>
              <Button
                type="button"
                size="sm"
                variant={mode === "html" ? "secondary" : "ghost"}
                onClick={() => setMode("html")}
              >
                <Code2 className="size-3.5" aria-hidden />
                HTML (sandboxed)
              </Button>
            </div>
            {email.evidence && (
              <span className="truncate font-mono text-[11px] text-muted-foreground">
                matched: &ldquo;{email.evidence}&rdquo;
              </span>
            )}
          </div>
        )}

        <Separator />

        <div className="min-h-40 flex-1 overflow-y-auto pr-1">
          {loading && (
            <div className="space-y-2 py-2">
              <Skeleton className="h-4 w-3/4" />
              <Skeleton className="h-4 w-full" />
              <Skeleton className="h-4 w-5/6" />
              <Skeleton className="h-4 w-2/3" />
            </div>
          )}
          {error && (
            <div className="rounded-lg border border-destructive/30 bg-destructive/5 p-3 text-sm text-destructive">
              {error}
            </div>
          )}
          {!loading && !error && email && mode === "text" && (
            email.textBody ? (
              <LinkifiedText text={email.textBody} />
            ) : (
              <p className="text-sm text-muted-foreground">(Empty plain-text body)</p>
            )
          )}
          {!loading && !error && email && mode === "html" && email.htmlBody && (
            <iframe
              sandbox=""
              srcDoc={email.htmlBody}
              title={`HTML email from ${email.company}`}
              className="h-[52vh] w-full rounded-md border bg-white"
            />
          )}
        </div>

        <DialogFooter showCloseButton={!onResolve}>
          {onResolve && item && (
            <div className="flex w-full flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-1.5">
                {item.jobStatus !== "interviewing" && (
                  <Button
                    type="button"
                    size="sm"
                    disabled={busy}
                    onClick={() => handleResolve("done", "interviewing")}
                  >
                    <Sparkles className="size-3.5" aria-hidden />
                    Interviewing
                  </Button>
                )}
                {item.jobStatus !== "rejected" && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={busy}
                    onClick={() => handleResolve("done", "rejected")}
                  >
                    Rejected
                  </Button>
                )}
                {item.actionState === "open" && (
                  <>
                    <Button
                      type="button"
                      size="sm"
                      variant="secondary"
                      disabled={busy}
                      onClick={() => handleResolve("done")}
                    >
                      <Check className="size-3.5" aria-hidden />
                      Done
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      disabled={busy}
                      onClick={() => handleResolve("dismissed")}
                    >
                      <X className="size-3.5" aria-hidden />
                      Dismiss
                    </Button>
                  </>
                )}
              </div>
              <Button type="button" size="sm" variant="outline" onClick={onClose}>
                <MailOpen className="size-3.5" aria-hidden />
                Close
              </Button>
            </div>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
