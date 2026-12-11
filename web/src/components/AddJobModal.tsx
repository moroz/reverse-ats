import { useState } from "react";
import { AlertCircle, Plus } from "lucide-react";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Textarea } from "@/components/ui/textarea";
import { api } from "@/lib/api";
import { useRouter } from "@/lib/router";
import { useToast } from "./Toast";

export function AddJobButton() {
  const { navigate, refresh } = useRouter();
  const toast = useToast();
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [remote, setRemote] = useState("auto");
  const [status, setStatus] = useState("shortlisted");
  const [salaryPeriod, setSalaryPeriod] = useState("year");

  function resetForm() {
    setError(null);
    setRemote("auto");
    setStatus("shortlisted");
    setSalaryPeriod("year");
  }

  async function submit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const formData = new FormData(e.currentTarget);
    const data: Record<string, FormDataEntryValue> = Object.fromEntries(formData.entries());
    data.remote = remote === "auto" ? "" : remote;
    data.status = status;
    data.salaryPeriod = salaryPeriod;

    if (!data.salaryMin && !data.salaryMax) {
      delete data.salaryCurrency;
      delete data.salaryPeriod;
    }

    setBusy(true);
    setError(null);
    try {
      const res = await api.createJob(data);
      toast(res.merged ? `Merged into existing job #${res.id}` : `Added job #${res.id}`);
      setOpen(false);
      resetForm();
      refresh();
      navigate(`/jobs/${res.id}`);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (!next) resetForm();
      }}
    >
      <DialogTrigger asChild>
        <Button type="button">
          <Plus className="size-3.5" aria-hidden />
          Add job
        </Button>
      </DialogTrigger>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>Add job manually</DialogTitle>
          <DialogDescription>Add a posting to your jobhunt database. Duplicate URLs merge automatically.</DialogDescription>
        </DialogHeader>
        <form id="add-job-form" onSubmit={submit} className="grid grid-cols-2 gap-3">
          <div className="col-span-2 grid gap-1.5">
            <Label htmlFor="add-url">URL *</Label>
            <Input id="add-url" name="url" type="url" required autoFocus placeholder="https://jobs.ashbyhq.com/…" />
          </div>
          <div className="grid gap-1.5">
            <Label htmlFor="add-company">Company *</Label>
            <Input id="add-company" name="company" required />
          </div>
          <div className="grid gap-1.5">
            <Label htmlFor="add-title">Title *</Label>
            <Input id="add-title" name="title" required />
          </div>
          <div className="grid gap-1.5">
            <Label htmlFor="add-location">Location</Label>
            <Input id="add-location" name="location" placeholder="Amsterdam, NL" />
          </div>
          <div className="grid gap-1.5">
            <Label htmlFor="add-remote">Remote</Label>
            <Select value={remote} onValueChange={setRemote}>
              <SelectTrigger id="add-remote" className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="auto">Detect from location</SelectItem>
                <SelectItem value="remote">Remote</SelectItem>
                <SelectItem value="hybrid">Hybrid</SelectItem>
                <SelectItem value="onsite">Onsite</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div className="grid gap-1.5">
            <Label htmlFor="add-status">Initial status</Label>
            <Select value={status} onValueChange={setStatus}>
              <SelectTrigger id="add-status" className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="shortlisted">Shortlisted</SelectItem>
                <SelectItem value="applied">Applied</SelectItem>
                <SelectItem value="new">New</SelectItem>
                <SelectItem value="interviewing">Interviewing</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div className="col-span-2 grid grid-cols-4 gap-2">
            <div className="grid gap-1.5">
              <Label htmlFor="add-sal-min">Salary min</Label>
              <Input id="add-sal-min" name="salaryMin" type="number" min={0} step="any" />
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="add-sal-max">Salary max</Label>
              <Input id="add-sal-max" name="salaryMax" type="number" min={0} step="any" />
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="add-sal-cur">Currency</Label>
              <Input id="add-sal-cur" name="salaryCurrency" maxLength={3} defaultValue="EUR" className="uppercase" />
            </div>
            <div className="grid gap-1.5">
              <Label htmlFor="add-sal-period">Period</Label>
              <Select value={salaryPeriod} onValueChange={setSalaryPeriod}>
                <SelectTrigger id="add-sal-period" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="year">/ year</SelectItem>
                  <SelectItem value="month">/ month</SelectItem>
                  <SelectItem value="hour">/ hour</SelectItem>
                </SelectContent>
              </Select>
            </div>
          </div>
          <div className="col-span-2 grid gap-1.5">
            <Label htmlFor="add-description">Description</Label>
            <Textarea id="add-description" name="description" rows={4} />
          </div>
          {error && (
            <Alert variant="destructive" className="col-span-2">
              <AlertCircle className="size-4" aria-hidden />
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          )}
        </form>
        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => setOpen(false)}>
            Cancel
          </Button>
          <Button type="submit" form="add-job-form" disabled={busy}>
            {busy ? "Saving…" : "Add job"}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
