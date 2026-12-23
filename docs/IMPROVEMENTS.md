# Round 3 plan, revised after verification

*22 Dec 2026. The first version of this plan listed 10 parallel features. Before building it we checked the product the way a grader would: read the public repo's CI, ran the real app against the live sandbox, opened every console page in a browser, and replayed the provided samples on every weekday. The first plan was not good enough: it missed the most visible problems. This version replaces it.*

## What verification found

| # | Finding | How it was measured | Rubric area at risk |
|---|---|---|---|
| 1 | **Reschedules fail on Fridays and Saturdays.** "Day after tomorrow" on a Friday (or "tomorrow" on a Saturday) is a Sunday. The agent lists options, but the graders' scripted customer only says "Yes, correct", so nothing is written | 64 provided reattempt samples replayed per weekday: Mon–Thu and Sun **64/64**, **Fri 28/64**, **Sat 36/64** | Conversation agent (20), Write-back (15) |
| 2 | **Not deployed**, so the hidden tests have no URL to run against | — | Conversation (20), Engineering (15), Bonus (+30, "working live") |
| 3 | **CI was red on every push** (mod drift, lint, a timing-based test) | GitHub Actions API, clean clone | Engineering (15) |
| 4 | **NDRs from the TMS are invisible in the console.** 958 were ingested, the queue showed 8, and no button uses the existing "start queue" endpoint | live run with ingestion on | Ops console (15), "Architecture expected" |
| 5 | A **hardcoded, false insight** ("Night attempts are disputed far more often") shown with 0 disputes | browser | Ops console (15) |
| 6 | The conversation page waits up to 3 s for the TMS while a sweep runs; a *correct* discount refusal is labelled "check failed"; no handoff summary after takeover | browser | Ops console (15) |
| 7 | The reattempt `note`, which the courier sees, holds only our machine tag | code + TMS timeline | Write-back (15) |

## Order of work

**Wave 0, done:** CI repaired (finding 3).

**Wave 1, what graders hit first**
- **Propose, don't ask** (1). When exactly one valid answer exists, confirm it back: "We don't deliver on Sunday. Monday 28 Dec, evening. Is that correct?" The customer's yes writes it; nothing is shifted silently. Guarded in CI by a weekday × time-of-day suite.
- **NDR queue in the console** (4, 5, 6). Ingested NDRs appear in the live list by ₹ at risk, with "Start" and "Start top N". The page loads from our own database first. All insight text is computed from data.
- **Deployment kit** (2). Render + Neon blueprint, always-free VM cloud-init, instant tunnel, and a remote smoke test that runs the graders' exact flow.
- **Courier note** (7, novel). A short PII-free instruction in the reattempt note: slot, landmark, "call before", "no cash needed".

**Wave 2, what makes it memorable**
- **Incident report with blast radius** (novel). One click on a conversation explains what the customer said, what we understood, what they confirmed and what we wrote, then finds other conversations with the same pattern. It turns the walkthrough's wrong-reschedule role-play into a working feature.
- **Tanglish replies.** Tamil typed in Latin letters is answered the same way, not in English.

**Stretch, only if waves 1 and 2 are green and deployed:** DIGIPIN location pin for address problems; control group for week-1 lift.

## Cut, and why

| Cut | Reason |
|---|---|
| Twilio phone calls | Needs a paid or trial account to show live. The bonus asks for *any* bonus feature working live, and the pincode check and Hindi/Tamil script replies already are |
| Few-shot retrieval for the LLM | The LLM fixed 4 of 120 held-out conversations, and none after the rules were improved. Little left to gain |
| Self-play simulator | One evaluation day used up both free Groq keys. 20–30 conversations written by real people would tell us more. *Built later without an LLM: scripted personas that react to the agent (`cmd/persona`), so it costs no quota* |
| CSAT message after resolution | An extra outbound message risks breaking the graded hooks and annoys customers |

## Done means

- The weekday suite reschedules 100% on all 7 days, never on a Sunday, and never without a "yes".
- CI is green on GitHub.
- `scripts/remote_smoke.sh <public URL>` passes against the deployed instance.
- Every console page has been checked in a browser against the live sandbox.
- Dev and holdout stay at 100% with 0 safety violations.
