// "What happened?" for the mock backend: enough of the Go report
// (internal/incident) to work on the page without a server. It only knows
// "booked as asked", "nothing booked" and "the TMS shows something else".
import type { Incident, IncidentStep, Outcome } from "@/api/types";
import { formatDay, validReattemptDates } from "@/lib/dates";
import type { MockConv } from "./db";

function say(o: Pick<Outcome, "action" | "date" | "slot">): string {
  switch (o.action) {
    case "reattempt":
      return `${formatDay(o.date ?? "")}, ${o.slot}`;
    case "rto":
      return "a return to the brand";
    case "address_update":
      return "a new delivery address";
    default:
      return "online payment instead of cash";
  }
}

/** Seeded messages repeat the (fake) name and address of the shipment. */
function quote(c: MockConv, text: string): string {
  return c.customer_name.split(" ").reduce((s, n) => s.replaceAll(n, "[name]"), text);
}

export function mockIncident(c: MockConv, readTms: boolean): Incident {
  const s = c.summary;
  const now = new Date();
  const write = c.writes.filter((w) => w.action !== "opt_out" && w.status.startsWith("SUCCEEDED")).at(-1);
  const o = write && s.outcome ? s.outcome : null;
  const steps: IncidentStep[] = [];
  if (write && o) {
    const before = c.messages.filter((m) => m.created_at <= write.created_at);
    const yes = before.filter((m) => m.direction === "in").at(-1);
    const asked = before.filter((m) => m.direction === "in").at(-2);
    const back = before.filter((m) => m.direction === "out").at(-1);
    const hidden = o.action === "address_update" ? "The message contains the customer's address, so it is not shown here." : undefined;
    const add = (kind: IncidentStep["kind"], at: string, who: string, title: string, rest: Partial<IncidentStep>) => steps.push({ kind, at, who, title, wrong: false, ...rest });
    if (asked) add("asked", asked.created_at, "Customer", "The customer asked", hidden ? { hidden } : { quote: quote(c, asked.text) });
    if (back) add("read_back", back.created_at, "Agent", "We read back", { value: say(o), ...(hidden ? { hidden } : { quote: quote(c, back.text) }) });
    if (yes) add("answered", yes.created_at, "Customer", "The customer answered", { quote: quote(c, yes.text) });
    add("written", write.created_at, "Agent", "We wrote to the TMS", { value: say(o), note: "The TMS accepted it." });
  }
  const latest = c.tms_timeline.at(-1)?.event;
  const differs = readTms && o?.action === "reattempt" && latest === "RTO_CONFIRMED";
  const headline = !o ? "Nothing went wrong with a booking: nothing is booked in this conversation." : differs ? "Not fixed yet: the TMS does not show what we booked." : "Nothing went wrong, as far as our records show.";
  const summary = !o ? "Nothing was confirmed." : differs ? `We booked ${say(o)}. The TMS now shows a return to the brand.` : `The customer said yes to ${say(o)}, and that is what we booked.`;
  const day = 86_400_000;
  return {
    conversation_id: s.id,
    awb: s.awb,
    brand: s.brand,
    generated_at: now.toISOString(),
    verdict: differs ? "open" : "ok",
    headline,
    summary,
    steps,
    mismatch: null,
    cause: {
      code: !o ? "nothing_booked" : differs ? "tms_differs" : "none",
      trigger: differs ? "returned" : "",
      title: !o ? "Nothing was booked" : differs ? "The TMS shows something else than we booked" : "Booked as asked",
      evidence: write && o ? [{ at: write.created_at, text: `The TMS accepted ${say(o)}.` }] : [],
      also: [],
    },
    others: {
      state: differs ? "not_possible" : "not_needed",
      text: differs ? "We cannot tell from our own records whether other shipments differ in the TMS too." : "Nothing went wrong here, so there is no pattern to look for in other shipments.",
      checked: 0,
      count: 0,
      open: 0,
      items: [],
      from: new Date(now.getTime() - 7 * day).toISOString(),
      to: now.toISOString(),
      capped: false,
      related_text: "",
      related_count: 0,
      related: [],
    },
    next: {
      action: differs ? "tms" : "none",
      text: differs ? "The shipment is on its way back to the brand. Call the courier to stop the return before promising the customer anything." : "Nothing to do for this shipment.",
      can_reschedule: !differs && s.state !== "OPTED_OUT",
      valid_days: validReattemptDates(now).map((date) => ({ date, slots: ["morning", "afternoon", "evening"] })),
      engineering: differs ? "Find out which system writes to this shipment besides ours." : "Nothing to fix in the agent.",
    },
    tms: !o
      ? { state: "not_needed", read_at: null, text: "There is no delivery booking to compare with the TMS." }
      : readTms
        ? { state: differs ? "differs" : "same", read_at: now.toISOString(), text: differs ? `The TMS shows a return to the brand, not ${say(o)}.` : `The TMS shows the same: ${say(o)}.` }
        : { state: "not_read", read_at: null, text: "What the TMS shows now has not been checked yet." },
    share_text: [`Shipment ${s.awb} (${s.brand})`, "", headline, summary, ""].join("\n"),
  };
}
