import type { ConversationSummary, Flag } from "@/api/types";

/**
 * Why nothing more can be written for this order ("" = it can). The write
 * ledger refuses these writes anyway: this keeps the console from offering them.
 * A booked re-attempt is not final, a person may still correct the day.
 */
export function finalReason(c: Pick<ConversationSummary, "state" | "flags" | "outcome">): string {
  if (c.state === "OPTED_OUT" || c.flags.includes("opted_out")) return "The customer opted out, so this order cannot be changed here.";
  if (c.flags.includes("tms_pending")) return "The last update is still waiting for the TMS. Wait for it before you change anything else.";
  if (c.outcome?.action === "rto" && c.outcome.status === "written") return "The return is booked in the TMS. It is final, so nothing else can be booked.";
  return "";
}

/** The flags worth showing: once a person has the order, it no longer needs one. */
export function shownFlags(c: Pick<ConversationSummary, "flags" | "owner">): Flag[] {
  return c.owner === "human" ? c.flags.filter((f) => f !== "needs_human") : c.flags;
}
