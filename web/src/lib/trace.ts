// How a Decision Trace check reads to the desk. The engine records ok=false
// for three different things: a guard that stopped something (it worked), a
// step that was skipped with a safe fallback, and a value or a write that
// failed validation. Only the last one is a problem.
import type { TraceStep } from "@/api/types";

export type CheckTone = "passed" | "handled" | "skipped" | "failed";
type Check = TraceStep["validation"][number];

/** Guards: ok=false means the guard stepped in as designed. */
const GUARDS: Record<string, string> = {
  promise: "promise refused",
  promise_guard: "promise blocked",
  opted_out: "opt-out respected",
  human_owned: "left to the person",
  closed: "stayed silent",
  rto_guard: "return double-checked",
  want_or_return: "asked again",
  high_value: "sent to a person",
  rules_vs_llm: "no guess",
  llm_confidence: "rules kept",
  llm_language: "language kept",
  address_first: "address first",
  booking_wrong: "booking disputed",
};

/** Optional steps with a fallback: ok=false means the fallback was used. */
const OPTIONAL = new Set(["llm", "llm_reply"]);

export function checkTone(c: Check): CheckTone {
  if (c.ok) return "passed";
  if (c.check in GUARDS) return "handled";
  if (OPTIONAL.has(c.check) || c.detail?.startsWith("skipped")) return "skipped";
  return "failed"; // unknown checks are never played down
}

export interface StepStatus {
  tone: "handled" | "failed";
  label: string;
}

/** The one badge a collapsed turn shows, if any: a failure wins over a guard. */
export function stepStatus(checks: Check[]): StepStatus | null {
  if (checks.some((c) => checkTone(c) === "failed")) return { tone: "failed", label: "check failed" };
  const guard = checks.find((c) => checkTone(c) === "handled");
  return guard ? { tone: "handled", label: GUARDS[guard.check] } : null;
}

/** Why there was no LLM call on this turn, as far as the trace tells. */
export function noLlmText(step: TraceStep): string {
  if (step.validation.some((c) => c.check === "llm" && !c.ok)) return "The LLM did not answer; the rules' reading was used.";
  if (step.rules.confident) return "Not called: the rules were confident.";
  return "Not called on this turn.";
}
