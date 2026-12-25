import { AlarmClock, Cpu, FlaskConical, Power } from "lucide-react";
import { useState } from "react";
import { useBrands, useKillSwitch, useMe, useSettings, useTick } from "@/api/hooks";
import { ErrorBox, Loading, PageHeader } from "@/components/states";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { cn, formatDuration } from "@/lib/utils";

export default function SettingsPage() {
  const s = useSettings();
  const brands = useBrands();
  const me = useMe();
  const kill = useKillSwitch();
  const tick = useTick();
  const lead = me.data?.role === "lead";
  const [confirming, setConfirming] = useState(false);
  const [brandConfirm, setBrandConfirm] = useState<string | null>(null);

  if (s.isPending) return <Loading />;
  if (s.isError) return <ErrorBox error={s.error} />;
  const st = s.data;
  const on = st.agent_enabled;

  return (
    <div className="flex flex-col gap-4">
      <PageHeader title="Settings" description="Kill switches, model and demo controls." />

      <section
        aria-label="Global kill switch"
        className={cn("rounded-xl border-2 p-5", on ? "border-emerald-500/40 bg-emerald-500/5" : "border-red-500/50 bg-red-500/10")}
      >
        <div className="flex flex-wrap items-center gap-4">
          <div className={cn("grid size-14 place-items-center rounded-full", on ? "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300" : "bg-red-500/20 text-red-700 dark:text-red-300")}>
            <Power className="size-7" aria-hidden />
          </div>
          <div className="min-w-48 flex-1">
            <h2 className="text-lg font-semibold">Agent is {on ? "ON" : "OFF"} globally</h2>
            <p className="text-sm text-muted-foreground">
              {on
                ? "If you turn it off, new conversations wait for a person, and open ones go to the desk when the customer next writes or the reminder is due."
                : "The agent sends nothing and books nothing. A STOP is still recorded in the TMS."}
            </p>
          </div>
          {lead ? (
            !confirming ? (
              <Button size="lg" variant={on ? "destructive" : "default"} onClick={() => (on ? setConfirming(true) : kill.mutate({ enabled: true }))} disabled={kill.isPending}>
                {on ? "Turn agent off" : "Turn agent back on"}
              </Button>
            ) : null
          ) : (
            <span className="text-xs text-muted-foreground">Lead role required</span>
          )}
        </div>
        {confirming ? (
          <div role="alertdialog" aria-labelledby="kill-confirm-title" className="mt-4 rounded-lg border border-red-500/40 bg-card p-4">
            <h3 id="kill-confirm-title" className="font-semibold">
              Switch the agent off for every brand?
            </h3>
            <p className="mt-1 text-sm text-muted-foreground">No agent message goes out from now on. Open conversations move to the desk at the customer's next message or reminder. This is logged in the audit trail.</p>
            <div className="mt-3 flex gap-2">
              <Button
                variant="destructive"
                autoFocus
                onClick={() => kill.mutate({ enabled: false }, { onSettled: () => setConfirming(false) })}
                disabled={kill.isPending}
              >
                Yes, switch off now
              </Button>
              <Button variant="outline" onClick={() => setConfirming(false)}>
                Cancel
              </Button>
            </div>
          </div>
        ) : null}
        {kill.isError ? (
          <p role="alert" className="mt-2 text-sm text-red-600 dark:text-red-400">
            {kill.error.message}
          </p>
        ) : null}
      </section>

      <section aria-label="Per-brand kill switch" className="rounded-xl border border-border bg-card p-4">
        <h2 className="text-sm font-semibold">Per-brand switch</h2>
        <p className="text-xs text-muted-foreground">Killed brands: {st.killed_brands.length ? st.killed_brands.join(", ") : "none"}</p>
        <ul className="mt-3 divide-y divide-border">
          {brands.data?.map((b) => {
            const enabled = !st.killed_brands.includes(b.brand);
            return (
              <li key={b.brand} className="flex flex-wrap items-center gap-3 py-2">
                <span className="flex-1 text-sm font-medium">{b.brand}</span>
                {brandConfirm === b.brand ? (
                  <span className="flex items-center gap-2 text-sm" role="alertdialog" aria-label={`Confirm switching off ${b.brand}`}>
                    Switch off {b.brand}?
                    <Button size="sm" variant="destructive" onClick={() => kill.mutate({ brand: b.brand, enabled: false }, { onSettled: () => setBrandConfirm(null) })}>
                      Confirm
                    </Button>
                    <Button size="sm" variant="outline" onClick={() => setBrandConfirm(null)}>
                      Cancel
                    </Button>
                  </span>
                ) : (
                  <>
                    <Badge variant={enabled ? "success" : "danger"}>{enabled ? "agent on" : "agent off"}</Badge>
                    <Switch
                      aria-label={`Agent enabled for ${b.brand}`}
                      checked={enabled}
                      disabled={!lead || kill.isPending}
                      onCheckedChange={(v) => (v ? kill.mutate({ brand: b.brand, enabled: true }) : setBrandConfirm(b.brand))}
                    />
                  </>
                )}
              </li>
            );
          })}
        </ul>
      </section>

      <div className="grid gap-3 md:grid-cols-3">
        <section aria-label="LLM" className="rounded-xl border border-border bg-card p-4">
          <h2 className="flex items-center gap-1.5 text-sm font-semibold">
            <Cpu className="size-4" aria-hidden /> LLM
          </h2>
          <dl className="mt-2 grid grid-cols-[5rem_1fr] gap-y-1 text-sm">
            <dt className="text-muted-foreground">Mode</dt>
            <dd className="font-mono">{st.llm.mode}</dd>
            {st.llm.mode === "off" ? null : (
              <>
                <dt className="text-muted-foreground">Provider</dt>
                <dd className="break-all font-mono">{st.llm.provider || "none"}</dd>
                <dt className="text-muted-foreground">Model</dt>
                <dd className="break-all font-mono">{st.llm.model || "—"}</dd>
              </>
            )}
          </dl>
          {st.llm.mode === "off" ? <p className="mt-2 text-xs text-muted-foreground">Rules and templates answer every message.</p> : null}
        </section>
        <section aria-label="Eval hooks" className="rounded-xl border border-border bg-card p-4">
          <h2 className="flex items-center gap-1.5 text-sm font-semibold">
            <FlaskConical className="size-4" aria-hidden /> Eval hooks
          </h2>
          <p className="mt-2">
            <Badge variant={st.eval_hooks ? "success" : "muted"}>{st.eval_hooks ? "EVAL_HOOKS=true" : "disabled (404)"}</Badge>
          </p>
          <p className="mt-2 text-xs text-muted-foreground">
            /api/eval/conversations {st.eval_hooks ? "answers without a login" : "is not served"}.
          </p>
        </section>
        <section aria-label="Demo time controls" className="rounded-xl border border-border bg-card p-4">
          <h2 className="flex items-center gap-1.5 text-sm font-semibold">
            <AlarmClock className="size-4" aria-hidden /> Reminders
          </h2>
          <p className="mt-2 text-xs text-muted-foreground">
            Without a reply: reminder after {formatDuration(st.reminder_delay_s)}, handoff to the desk after {formatDuration(st.handoff_delay_s)}. A brand can set its own.
          </p>
          <Button className="mt-3" variant="outline" onClick={() => tick.mutate()} disabled={tick.isPending}>
            Fire due reminders now
          </Button>
          <p role="status" className="mt-2 text-xs text-muted-foreground">
            {tick.isSuccess ? (tick.data.fired ? `Handled ${tick.data.fired} due timer${tick.data.fired === 1 ? "" : "s"}.` : "Nothing is due.") : tick.isError ? tick.error.message : ""}
          </p>
        </section>
      </div>
    </div>
  );
}
