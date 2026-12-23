import { CalendarClock, CreditCard, MapPin, Undo2 } from "lucide-react";
import { useState, type FormEvent, type ReactNode } from "react";
import type { ApiError } from "@/api/client";
import type { ActionBody } from "@/api/hooks";
import type { Slot } from "@/api/types";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTrigger } from "@/components/ui/dialog";
import { Input, Label, Select, Textarea } from "@/components/ui/input";
import { relativeDayLabel, validReattemptDates } from "@/lib/dates";
import { SLOT_LABEL } from "@/lib/labels";
import { cn } from "@/lib/utils";

type Submit = (body: ActionBody, done: () => void) => void;

function ErrorLine({ error }: { error: ApiError | null }) {
  return error ? (
    <p role="alert" className="text-sm text-red-600 dark:text-red-400">
      {error.message}
    </p>
  ) : null;
}

function ActionDialog({ trigger, title, description, children, open, onOpenChange }: { trigger: ReactNode; title: string; description?: string; children: ReactNode; open: boolean; onOpenChange: (o: boolean) => void }) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogTrigger asChild>{trigger}</DialogTrigger>
      <DialogContent title={title} description={description}>
        {children}
      </DialogContent>
    </Dialog>
  );
}

/** A day and time to start the reschedule dialog from (the incident report links here with them). */
export interface Suggested {
  date?: string;
  slot?: Slot;
}

/** Day chips only for valid dates (today..+3 IST, no Sunday) plus a slot select. */
export function RescheduleForm({ now, suggested, onSubmit, pending, error }: { now?: Date; suggested?: Suggested; onSubmit: (b: { date: string; slot: Slot }) => void; pending?: boolean; error?: ApiError | null }) {
  const dates = validReattemptDates(now ?? new Date());
  const [date, setDate] = useState(suggested?.date && dates.includes(suggested.date) ? suggested.date : (dates[0] ?? ""));
  const [slot, setSlot] = useState<Slot>(suggested?.slot ?? "morning");
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (date) onSubmit({ date, slot });
  };
  return (
    <form onSubmit={submit} className="flex flex-col gap-3">
      <fieldset>
        <legend className="mb-1.5 text-xs font-medium text-muted-foreground">Day</legend>
        <div className="flex flex-wrap gap-1.5" role="radiogroup" aria-label="Delivery day">
          {dates.map((d) => (
            <button
              key={d}
              type="button"
              role="radio"
              aria-checked={date === d}
              data-date={d}
              onClick={() => setDate(d)}
              className={cn(
                "rounded-full border px-3 py-1.5 text-sm",
                date === d ? "border-primary bg-primary text-primary-foreground" : "border-border bg-card hover:bg-accent",
              )}
            >
              {relativeDayLabel(d, now ?? new Date())}
            </button>
          ))}
        </div>
        <p className="mt-1 text-[11px] text-muted-foreground">Only valid days are offered: today to +3 days (IST), never Sunday.</p>
      </fieldset>
      <div className="flex flex-col gap-1">
        <Label htmlFor="slot">Slot</Label>
        <Select id="slot" value={slot} onChange={(e) => setSlot(e.target.value as Slot)}>
          {(Object.keys(SLOT_LABEL) as Slot[]).map((s) => (
            <option key={s} value={s}>
              {SLOT_LABEL[s]}
            </option>
          ))}
        </Select>
      </div>
      <ErrorLine error={error ?? null} />
      <Button type="submit" disabled={pending || !date}>
        {pending ? "Writing to TMS…" : "Schedule re-attempt"}
      </Button>
    </form>
  );
}

function AddressForm({ defaultCity, onSubmit, pending, error }: { defaultCity: string; onSubmit: (b: { line1: string; landmark: string; city: string; pincode: string }) => void; pending: boolean; error: ApiError | null }) {
  const [line1, setLine1] = useState("");
  const [landmark, setLandmark] = useState("");
  const [city, setCity] = useState(defaultCity);
  const [pincode, setPincode] = useState("");
  const pinOk = /^[1-9]\d{5}$/.test(pincode);
  return (
    <form
      className="flex flex-col gap-3"
      onSubmit={(e) => {
        e.preventDefault();
        if (pinOk && line1.trim()) onSubmit({ line1: line1.trim(), landmark: landmark.trim(), city: city.trim(), pincode });
      }}
    >
      <div className="flex flex-col gap-1">
        <Label htmlFor="a-line1">House no. and street</Label>
        <Textarea id="a-line1" value={line1} onChange={(e) => setLine1(e.target.value)} required rows={2} />
      </div>
      <div className="flex flex-col gap-1">
        <Label htmlFor="a-landmark">Landmark</Label>
        <Input id="a-landmark" value={landmark} onChange={(e) => setLandmark(e.target.value)} />
      </div>
      <div className="grid grid-cols-2 gap-2">
        <div className="flex flex-col gap-1">
          <Label htmlFor="a-city">City</Label>
          <Input id="a-city" value={city} onChange={(e) => setCity(e.target.value)} required />
        </div>
        <div className="flex flex-col gap-1">
          <Label htmlFor="a-pin">Pincode</Label>
          <Input
            id="a-pin"
            inputMode="numeric"
            maxLength={6}
            value={pincode}
            onChange={(e) => setPincode(e.target.value.replace(/\D/g, ""))}
            aria-invalid={pincode.length > 0 && !pinOk}
            aria-describedby="a-pin-hint"
            required
            className="font-mono"
          />
          <span id="a-pin-hint" className={cn("text-[11px]", pincode && !pinOk ? "text-red-600 dark:text-red-400" : "text-muted-foreground")}>
            6 digits; serviceability is checked with the TMS
          </span>
        </div>
      </div>
      <ErrorLine error={error} />
      <Button type="submit" disabled={pending || !pinOk || !line1.trim()}>
        {pending ? "Writing to TMS…" : "Update address"}
      </Button>
    </form>
  );
}

export function QuickActions({ onAction, pending, error, defaultCity, allowed, locked = "", reset, reschedule }: { onAction: Submit; pending: boolean; error: ApiError | null; defaultCity: string; allowed: string[] | null; locked?: string; reset: () => void; reschedule?: Suggested | null }) {
  const [open, setOpen] = useState<null | "reattempt" | "address" | "prepaid" | "rto">(reschedule && !locked ? "reattempt" : null);
  const [rtoReason, setRtoReason] = useState("");
  const set = (k: typeof open) => (o: boolean) => {
    reset();
    setOpen(o ? k : null);
  };
  const close = () => setOpen(null);
  const can = (a: string) => !locked && (!allowed || allowed.includes(a));
  return (
    <>
      <div className="flex flex-wrap gap-1.5" role="group" aria-label="Quick actions" aria-describedby={locked ? "actions-locked" : undefined}>
        <ActionDialog
          open={open === "reattempt"}
          onOpenChange={set("reattempt")}
          title="Reschedule delivery"
          description="Books a re-attempt through the write ledger (idempotent)."
          trigger={
            <Button size="sm" variant="outline" disabled={!can("reattempt")}>
              <CalendarClock /> Reschedule
            </Button>
          }
        >
          <RescheduleForm suggested={reschedule ?? undefined} pending={pending} error={error} onSubmit={(b) => onAction({ kind: "reattempt", ...b }, close)} />
        </ActionDialog>
        <ActionDialog
          open={open === "address"}
          onOpenChange={set("address")}
          title="Update address"
          trigger={
            <Button size="sm" variant="outline" disabled={!can("address_update")}>
              <MapPin /> Update address
            </Button>
          }
        >
          <AddressForm defaultCity={defaultCity} pending={pending} error={error} onSubmit={(b) => onAction({ kind: "address", ...b }, close)} />
        </ActionDialog>
        <ActionDialog
          open={open === "prepaid"}
          onOpenChange={set("prepaid")}
          title="Switch to prepaid?"
          description="Changes the payment mode in the TMS and sends the customer a secure payment link."
          trigger={
            <Button size="sm" variant="outline" disabled={!can("prepaid")}>
              <CreditCard /> Switch to prepaid
            </Button>
          }
        >
          <div className="flex flex-col gap-3">
            <ErrorLine error={error} />
            <Button onClick={() => onAction({ kind: "prepaid" }, close)} disabled={pending}>
              {pending ? "Writing to TMS…" : "Confirm switch to prepaid"}
            </Button>
          </div>
        </ActionDialog>
        <ActionDialog
          open={open === "rto"}
          onOpenChange={set("rto")}
          title="Confirm return to origin"
          description="The shipment goes back to the brand. This cannot be undone from here."
          trigger={
            <Button size="sm" variant="outline" disabled={!can("rto")}>
              <Undo2 /> Confirm RTO
            </Button>
          }
        >
          <form
            className="flex flex-col gap-3"
            onSubmit={(e) => {
              e.preventDefault();
              if (rtoReason.trim()) onAction({ kind: "rto", reason: rtoReason.trim() }, close);
            }}
          >
            <div className="flex flex-col gap-1">
              <Label htmlFor="rto-reason">Reason</Label>
              <Select id="rto-reason" value={rtoReason} onChange={(e) => setRtoReason(e.target.value)} required>
                <option value="">Choose a reason…</option>
                <option value="customer_declined">Customer declined the order</option>
                <option value="not_ordered">Customer says not ordered</option>
                <option value="unserviceable">Address unserviceable</option>
                <option value="unreachable">Unreachable after all attempts</option>
              </Select>
            </div>
            <ErrorLine error={error} />
            <Button type="submit" variant="destructive" disabled={pending || !rtoReason}>
              {pending ? "Writing to TMS…" : "Confirm RTO"}
            </Button>
          </form>
        </ActionDialog>
      </div>
      {locked ? (
        <p id="actions-locked" className="mt-1.5 text-xs text-muted-foreground">
          {locked}
        </p>
      ) : null}
    </>
  );
}
