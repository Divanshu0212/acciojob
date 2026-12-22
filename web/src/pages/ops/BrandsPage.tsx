import { useState, type FormEvent } from "react";
import { useBrands, useMe, useSaveBrand, useSettings } from "@/api/hooks";
import type { Autonomy, BrandAction, BrandConfig, Lang } from "@/api/types";
import { ErrorBox, Loading, PageHeader } from "@/components/states";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input, Label, Select, Textarea } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { LANG_LABEL, LANGS } from "@/lib/labels";
import { cn, formatDuration } from "@/lib/utils";

const ACTIONS: { id: BrandAction; label: string }[] = [
  { id: "reattempt", label: "Re-attempt" },
  { id: "address_update", label: "Address update" },
  { id: "prepaid", label: "Switch to prepaid" },
  { id: "rto", label: "Return to origin" },
];

const AUTONOMY: { id: Autonomy; label: string; help: string }[] = [
  { id: "auto", label: "Auto", help: "The agent confirms with the customer and writes to the TMS on its own." },
  { id: "approve_writes", label: "Approve writes (shadow mode)", help: "The agent converses and proposes; a human clicks Approve before anything is written to the TMS." },
  { id: "draft_only", label: "Draft only", help: "The agent drafts replies; humans send every message and perform every action." },
];

export function validateBrand(b: BrandConfig): string[] {
  const errs: string[] = [];
  if (!b.languages.length) errs.push("Pick at least one language.");
  // 0 = use the default delay.
  if (b.reminder_delay_s !== 0 && b.reminder_delay_s < 30) errs.push("Reminder delay must be at least 30 seconds, or empty for the default.");
  if (b.handoff_delay_s !== 0 && b.handoff_delay_s < 30) errs.push("Handoff delay must be at least 30 seconds, or empty for the default.");
  if (b.reminder_delay_s && b.handoff_delay_s && b.handoff_delay_s <= b.reminder_delay_s) errs.push("Handoff delay must be longer than the reminder delay.");
  if (!/^\d{2}:\d{2}$/.test(b.quiet_hours.start) || !/^\d{2}:\d{2}$/.test(b.quiet_hours.end)) errs.push("Quiet hours must be HH:MM.");
  if (b.max_amendments < 0 || b.max_amendments > 5) errs.push("Max amendments must be 0–5.");
  if (b.escalate_if_cod_above !== null && b.escalate_if_cod_above < 0) errs.push("Escalation threshold must be positive.");
  if (!b.ops_contact.trim()) errs.push("Ops contact is required.");
  return errs;
}

/**
 * What the engine will do with these delays (engine.go reminderDelay /
 * handoffDelay): 0 means the default, and a handoff that would not come
 * after the reminder is moved to twice the reminder delay.
 */
export function effectiveDelays(b: Pick<BrandConfig, "reminder_delay_s" | "handoff_delay_s">, def: { reminder_delay_s: number; handoff_delay_s: number }) {
  const reminder = b.reminder_delay_s || def.reminder_delay_s;
  const handoff = b.handoff_delay_s || def.handoff_delay_s;
  return { reminder, handoff: handoff <= reminder ? 2 * reminder : handoff };
}

export default function BrandsPage() {
  const brands = useBrands();
  const [sel, setSel] = useState<string | null>(null);
  const selected = brands.data?.find((b) => b.brand === sel) ?? brands.data?.[0];
  if (brands.isPending) return <Loading />;
  if (brands.isError) return <ErrorBox error={brands.error} />;
  return (
    <div className="flex flex-col gap-4">
      <PageHeader title="Brands" description="Per-brand tone, languages, allowed actions and the autonomy dial." />
      <div className="grid gap-3 lg:grid-cols-[16rem_1fr]">
        <nav aria-label="Brands" className="flex gap-1 overflow-x-auto rounded-xl border border-border bg-card p-2 lg:flex-col">
          {brands.data.map((b) => (
            <button
              key={b.brand}
              type="button"
              onClick={() => setSel(b.brand)}
              aria-current={selected?.brand === b.brand ? "true" : undefined}
              className={cn(
                "flex shrink-0 items-center justify-between gap-2 rounded-md px-3 py-2 text-left text-sm hover:bg-accent",
                selected?.brand === b.brand && "bg-primary/10 font-medium text-primary",
              )}
            >
              <span>{b.brand}</span>
              {b.agent_enabled ? <Badge variant="muted">{b.autonomy.replace("_", " ")}</Badge> : <Badge variant="danger">off</Badge>}
            </button>
          ))}
        </nav>
        {selected ? <BrandEditor key={selected.brand} brand={selected} /> : null}
      </div>
    </div>
  );
}

function BrandEditor({ brand }: { brand: BrandConfig }) {
  const me = useMe();
  const save = useSaveBrand();
  const settings = useSettings();
  const lead = me.data?.role === "lead";
  const [b, setB] = useState<BrandConfig>(brand);
  const [phrases, setPhrases] = useState(brand.forbidden_phrases.join(", "));
  const [errors, setErrors] = useState<string[]>([]);
  const [saved, setSaved] = useState(false);
  const set = <K extends keyof BrandConfig>(k: K, v: BrandConfig[K]) => {
    setSaved(false);
    setB((x) => ({ ...x, [k]: v }));
  };
  const delays = settings.data ? effectiveDelays(b, settings.data) : null;
  const toggle = <T,>(list: T[], v: T) => (list.includes(v) ? list.filter((x) => x !== v) : [...list, v]);

  const submit = (e: FormEvent) => {
    e.preventDefault();
    const next = { ...b, forbidden_phrases: phrases.split(",").map((s) => s.trim()).filter(Boolean) };
    const errs = validateBrand(next);
    setErrors(errs);
    if (errs.length) return;
    save.mutate(next, { onSuccess: (r) => { setB(r); setSaved(true); } });
  };

  return (
    <form onSubmit={submit} className="rounded-xl border border-border bg-card p-4" aria-label={`${brand.brand} configuration`}>
      <fieldset disabled={!lead} className="flex flex-col gap-5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h2 className="text-base font-semibold">{brand.brand}</h2>
          <div className="flex items-center gap-2">
            <Label htmlFor="b-enabled" className="text-sm text-foreground">
              Agent enabled
            </Label>
            <Switch id="b-enabled" checked={b.agent_enabled} onCheckedChange={(v) => set("agent_enabled", v)} disabled={!lead} />
          </div>
        </div>
        {!lead ? <p className="rounded-md bg-muted p-2 text-xs text-muted-foreground">Read-only: only a lead can edit brand configuration.</p> : null}

        <div className="grid gap-4 sm:grid-cols-2">
          <div className="flex flex-col gap-1">
            <Label htmlFor="b-tone">Tone</Label>
            <Select id="b-tone" value={b.tone} onChange={(e) => set("tone", e.target.value as BrandConfig["tone"])}>
              <option value="warm">Warm</option>
              <option value="crisp">Crisp</option>
              <option value="formal">Formal</option>
            </Select>
          </div>
          <div className="flex flex-col gap-1">
            <Label htmlFor="b-contact">Ops contact (shown to customers)</Label>
            <Input id="b-contact" value={b.ops_contact} onChange={(e) => set("ops_contact", e.target.value)} />
          </div>
        </div>

        <fieldset>
          <legend className="mb-1.5 text-xs font-medium text-muted-foreground">Languages</legend>
          <div className="flex flex-wrap gap-3">
            {LANGS.map((l: Lang) => (
              <label key={l} className="inline-flex items-center gap-1.5 text-sm">
                <input type="checkbox" className="size-4 accent-[var(--color-primary)]" checked={b.languages.includes(l)} onChange={() => set("languages", toggle(b.languages, l))} />
                {LANG_LABEL[l]}
              </label>
            ))}
          </div>
        </fieldset>

        <fieldset>
          <legend className="mb-1.5 text-xs font-medium text-muted-foreground">Allowed actions</legend>
          <div className="flex flex-wrap gap-3">
            {ACTIONS.map((a) => (
              <label key={a.id} className="inline-flex items-center gap-1.5 text-sm">
                <input type="checkbox" className="size-4 accent-[var(--color-primary)]" checked={b.allowed_actions.includes(a.id)} onChange={() => set("allowed_actions", toggle(b.allowed_actions, a.id))} />
                {a.label}
              </label>
            ))}
          </div>
        </fieldset>

        <fieldset>
          <legend className="mb-1.5 text-xs font-medium text-muted-foreground">Autonomy dial</legend>
          <div className="grid gap-2 md:grid-cols-3">
            {AUTONOMY.map((a) => (
              <label
                key={a.id}
                className={cn(
                  "flex cursor-pointer flex-col gap-1 rounded-lg border p-3 text-sm has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-ring",
                  b.autonomy === a.id ? "border-primary bg-primary/5" : "border-border",
                )}
              >
                <span className="flex items-center gap-2 font-medium">
                  <input type="radio" name="autonomy" value={a.id} checked={b.autonomy === a.id} onChange={() => set("autonomy", a.id)} className="accent-[var(--color-primary)]" />
                  {a.label}
                </span>
                <span className="text-xs text-muted-foreground">{a.help}</span>
              </label>
            ))}
          </div>
        </fieldset>

        <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
          <DelayField id="b-rem" label="Reminder delay (s)" value={b.reminder_delay_s} fallback={settings.data?.reminder_delay_s} effective={delays?.reminder} onChange={(v) => set("reminder_delay_s", v)} />
          <DelayField id="b-hand" label="Handoff delay (s)" value={b.handoff_delay_s} fallback={settings.data?.handoff_delay_s} effective={delays?.handoff} onChange={(v) => set("handoff_delay_s", v)} />
          <div className="flex flex-col gap-1">
            <Label htmlFor="b-qs">Quiet hours start</Label>
            <Input id="b-qs" type="time" value={b.quiet_hours.start} onChange={(e) => set("quiet_hours", { ...b.quiet_hours, start: e.target.value })} />
          </div>
          <div className="flex flex-col gap-1">
            <Label htmlFor="b-qe">Quiet hours end</Label>
            <Input id="b-qe" type="time" value={b.quiet_hours.end} onChange={(e) => set("quiet_hours", { ...b.quiet_hours, end: e.target.value })} />
          </div>
          <div className="flex flex-col gap-1">
            <Label htmlFor="b-amend">Max amendments</Label>
            <Input id="b-amend" type="number" min={0} max={5} value={b.max_amendments} onChange={(e) => set("max_amendments", Number(e.target.value))} />
          </div>
          <div className="flex flex-col gap-1">
            <Label htmlFor="b-esc">Escalate if COD above (₹)</Label>
            <Input
              id="b-esc"
              type="number"
              min={0}
              placeholder="never"
              value={b.escalate_if_cod_above ?? ""}
              onChange={(e) => set("escalate_if_cod_above", e.target.value === "" ? null : Number(e.target.value))}
            />
            <span className="text-[11px] text-muted-foreground">High-value refusals go to a human</span>
          </div>
        </div>

        <div className="flex flex-col gap-1">
          <Label htmlFor="b-forbid">Forbidden phrases (comma separated)</Label>
          <Textarea id="b-forbid" rows={2} value={phrases} onChange={(e) => setPhrases(e.target.value)} />
        </div>

        {errors.length ? (
          <ul role="alert" className="list-disc rounded-md border border-red-500/30 bg-red-500/10 p-2 pl-6 text-sm text-red-700 dark:text-red-300">
            {errors.map((e) => (
              <li key={e}>{e}</li>
            ))}
          </ul>
        ) : null}
        {save.isError ? (
          <p role="alert" className="text-sm text-red-600 dark:text-red-400">
            {save.error.message}
          </p>
        ) : null}
        {lead ? (
          <div className="flex items-center gap-3">
            <Button type="submit" disabled={save.isPending}>
              {save.isPending ? "Saving…" : "Save changes"}
            </Button>
            {saved ? (
              <span role="status" className="text-sm text-emerald-700 dark:text-emerald-400">
                Saved.
              </span>
            ) : null}
          </div>
        ) : null}
      </fieldset>
    </form>
  );
}

/** A delay in seconds; empty is stored as 0, which means "use the default". */
function DelayField({ id, label, value, fallback, effective, onChange }: { id: string; label: string; value: number; fallback: number | undefined; effective: number | undefined; onChange: (v: number) => void }) {
  return (
    <div className="flex flex-col gap-1">
      <Label htmlFor={id}>{label}</Label>
      <Input id={id} type="number" min={0} placeholder={fallback ? `default (${fallback})` : "default"} value={value || ""} onChange={(e) => onChange(Math.max(0, Number(e.target.value)))} aria-describedby={`${id}-help`} />
      <span id={`${id}-help`} className="text-[11px] text-muted-foreground">
        {effective ? `${formatDuration(effective)} after the first message${value ? "" : ", the default"}` : value ? formatDuration(value) : "The default"}
      </span>
    </div>
  );
}
