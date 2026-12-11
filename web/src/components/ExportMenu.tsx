import { ClipboardCopy, Download } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useToast } from "./Toast";

export function ExportMenu() {
  const toast = useToast();
  async function copy() {
    try {
      const res = await fetch("/api/shortlist.md", { cache: "no-store" });
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      await navigator.clipboard.writeText(await res.text());
      toast("shortlist.md copied to clipboard");
    } catch (e) {
      toast(`Copy failed: ${e instanceof Error ? e.message : e}`, "error");
    }
  }
  return (
    <div className="inline-flex">
      <Tooltip>
        <TooltipTrigger asChild>
          <Button variant="outline" size="default" asChild className="rounded-r-none">
            <a href="/api/shortlist.md?download">
              <Download className="size-3.5" aria-hidden />
              shortlist.md
            </a>
          </Button>
        </TooltipTrigger>
        <TooltipContent>Download shortlist.md</TooltipContent>
      </Tooltip>
      <Tooltip>
        <TooltipTrigger asChild>
          <Button
            type="button"
            variant="outline"
            size="icon"
            onClick={copy}
            className="-ml-px rounded-l-none"
            aria-label="Copy shortlist.md"
          >
            <ClipboardCopy className="size-3.5" aria-hidden />
          </Button>
        </TooltipTrigger>
        <TooltipContent>Copy shortlist.md to clipboard</TooltipContent>
      </Tooltip>
    </div>
  );
}
