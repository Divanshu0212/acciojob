# Demo script (7 minutes) and walkthrough notes

Live path through every rubric area and bonus, then the walkthrough role-play and talking points. Screens are the real console routes (`/ops/...`) and the customer chat (`/c/{id}?t=...`).

## 0. Setup (before the call, ~10 min)

Server env: `EVAL_HOOKS=true`, `REMINDER_DELAY=60s`, `HANDOFF_DELAY=120s`, `CHAOS=off`, an LLM provider (or `LLM_MODE=off` to show rules-only), `OPS_USERS` with a `lead` user. Optional for Insights: `TMS_API_KEY=<demo tenant>`, `INGEST_ENABLED=true`, `INGEST_AUTOSTART=false` (pulls the tenant's 2,000 NDRs in a few minutes on the P2 lane; nothing is sent).

Create six demo conversations on a fresh sandbox tenant (synthetic names only; needs Python 3, nothing else). It prints the AWB, reason, language and console link of each:

```bash
python3 scripts/demo_chats.py chats https://<host>
```

Each conversation appears in the Queue; its row/workbench has the customer chat link. Open the chats in a second window at phone width. Keep a backup recording.

## 1. The 7 minutes

| Time | Screen | Do | Say (rubric) |
|---|---|---|---|
| 0:00 | Queue `/ops` | Show KPI strip, "Needs human" view, ₹ COD and SLA columns. **Waiting** → **Start** one English "customer not reachable" order and leave it unanswered: it is needed at 3:15 (only inside 08:00–21:00 IST) | "Every NDR, prioritised by ₹ at risk; the desk sees everything." (M5) |
| 0:30 | Chat, Hindi NDR | Customer types `कल शाम को आ जाना` → confirm-back in Devanagari with weekday + date → `हाँ सही है` | "Rules NLU, IST date, confirm-back, then one write inside the same request." (M3, Hindi bonus) |
| 1:10 | Chat, Tamil address | Send a Tamil-script address with landmark (`… அருகில்`) and a **5-digit** pincode → agent asks for a 6-digit pincode in Tamil → send the corrected pincode → confirm → `ஆம்` | "Format check, then TMS pincode serviceability, then city/prefix sanity; replies in Tamil script." (Tamil + pincode bonuses) |
| 1:50 | Chat, Hinglish COD | `discount do toh le lunga` → refusal offering re-attempt or return → `online pay kar dunga` → `haan` → payment-link card | "Templates can't promise; free text passes the promise guard. Prepaid switch returns the TMS pay link." (M6) |
| 2:30 | Chat, any | Type `STOP` → one acknowledgement; type `hello?` → nothing | "Opt-out through the ledger, suppression checked at the send gateway on every message." (M6) |
| 2:50 | Workbench `/ops/c/:id` (English NDR) | **Take over** → handoff summary → **Use** suggested reply → send → **Hand back to agent** | "Ownership is checked at send time, so the agent and a human can't talk over each other." (M5) |
| 3:15 | Queue → **Needs human** → the order started at 0:00 | No answer, one reminder, still no answer → **Take over** → **Confirm RTO** → "Unreachable after all attempts" → the four actions lock with the reason → **Hand back to agent** closes it | "The agent never returns an order because of silence. A person decides, and after that nothing else can be booked." (M4, M5) |
| 3:30 | Workbench → **Decision Trace** | Open the Hindi turn: masked text, rules hits, validation ✓/✗, LLM step (if any) with confidence and its cost (about ₹0.06 on Gemini), decision, template id, TMS calls with idempotency keys | "Why did the agent do this? Every turn answers it." |
| 4:00 | Resilience `/ops/resilience` | Chaos panel: Lost responses 30%, 500s 10% → back in a chat, confirm a re-attempt → watch retries, reconciliations, **duplicate writes prevented** | "The write really lands on the sandbox and the reply is dropped; we read back before resending." (M2, M4) |
| 4:40 | Workbench → **Timeline** | Merged local + TMS timeline: exactly one `REATTEMPT_SCHEDULED` with our `ndr-agent:` tag; drift banner if TMS disagrees. Turn chaos **off** | "Full timeline, one write." (M4) |
| 5:00 | Metrics `/ops/metrics` | Funnel, TTR, takeover %, opt-out %, **₹ per rescue vs ₹10**, RTO cost avoided | "About ₹1 per rescue at paid prices, Gemini 3.1 Flash-Lite included." (M1 metrics) |
| 5:30 | Insights `/ops/insights` | Ghost-attempt heatmap by IST hour (night band), pincode table, recommendation cards | "A third of attempts are stamped at night: a question for the courier partner, not the customer." |
| 6:00 | Workbench (silent English NDR) | Settings → **Fire due reminders now** (reminder) → back in the workbench **Call customer** → chat shows incoming call → accept → say "tomorrow evening" → spoken confirm-back → "yes" | "One reminder, then a browser voice call through the same engine." (voice bonus; Chrome) |
| 6:30 | Workbench (any open order) | Optional, needs a bot token: **Telegram link** → open it on a phone → **Start** → tap a day, a time and **Yes** | "The same chat on another channel, with the same rules. WhatsApp would plug in the same way." |
| 6:40 | Brands / Settings | Autonomy dial (`auto` / `approve_writes` / `draft_only`) and the kill switch with its confirm step | "Shadow mode and an off switch per brand: this is how we roll out." |

If something is slow, skip the voice call and show the eval report instead (`eval/reports/`).

## 2. Role-play: "Your bot rescheduled a shipment to the wrong day"

Prepare three real misreadings before the call. The customer gives a first and a second choice, and the rules take the last day named. An LLM may read these correctly, so prepare them where the LLM is off: Render → Environment → `LLM_MODE=off` → save and deploy, then switch it back after the call, or use a local server started with `LLM_MODE=off`. Settings in the console shows which mode is on. Then run:

```bash
python3 scripts/demo_chats.py roleplay https://<host>
```

| | The customer wrote | After the booking they wrote | Now |
|---|---|---|---|
| **A** | "day after tomorrow evening, or tomorrow if nothing else works" | "no, I said day after tomorrow" | The incident to open. The agent has read back the right day and waits for a yes |
| **B** | the same | "wrong day" | Same cause, same trigger. The agent has asked which day and time |
| **C** | "tomorrow evening, or afternoon if that is easier" | "I said evening" | Another trigger: not counted with A and B |

On a Friday "day after tomorrow" is a Sunday, so the page suggests no day: offer Monday. On a Saturday "tomorrow" is the Sunday, the agent offers Monday and nothing goes wrong: use a weekday two and three days ahead instead.

Everything is on one page. Queue → search the AWB → open conversation A → **What happened?**

| Step | Say | On the page |
|---|---|---|
| 1. Own it | "That's on us. We booked the wrong day, and it is not fixed yet." | **Result**: the first sentence says what went wrong and whether it is fixed. The line below it is what the TMS shows right now |
| 2. Facts | "They wrote 'day after tomorrow evening, or tomorrow if nothing else works'. We read back tomorrow, and they said yes to it. The yes does not make it right." | The yellow box: **They asked for / They said yes to**. Below it every message with time and exact words, the wrong steps in red |
| 3. Why | "The message names two days and the agent took the second choice. That is a reading error, not the customer changing their mind." | **Why**: one cause, by rules from stored facts, with the evidence. No LLM writes this page |
| 4. Who else | "We compared every booking of the last 7 days. One other has the same cause and the same trigger, and it is still open." | **Who else is affected**: count, what was compared, links. C is not in the list: it is a misreading too, but for another reason |
| 5. Fix it now | "I'll correct this one while we talk." | **Take over and reschedule** opens the dialog on the day the customer asked for → **Schedule re-attempt** → tell the customer in the chat → **What happened?** again: **Fixed**, and the TMS shows the new day |
| 6. For the brand | "You can forward this." | **Copy for email**: no customer name, phone or address, no other brand's shipments, no staff names |
| 7. Structural fix + lock | "Such a message should get a question with buttons, not a read-back. Until that ships, a person approves every write for this brand." | **Follow-up for engineering**; Brands → `approve_writes` |
| 8. Why not switch it off? | "You can, per brand, in one click. But every rescue costs about ₹1 (₹0.63 to ₹1.06 in our tests, with Gemini 3.1 Flash-Lite) and saves about ₹175 of return freight; approve-writes keeps the rescues and puts a human on every write." | Settings kill switch; Metrics ₹ per rescue |

If Ritu asks about another conversation, press the same button. It also says "Nothing went wrong, as far as our records show", "the customer changed their mind", "our desk changed it", or "we cannot tell from our records", and why. Do not argue with a "cannot tell": it means somebody has to ask the customer.

If she wants the raw data: **Decision Trace** on the conversation has every turn (masked text, rules, checks, decision, template, TMS calls with idempotency keys).

Good to know: the ops reschedule is a **correction**, not a customer amendment. It works even if the customer already used their amendment (`max_amendments`, default 1), takes the next revision (new idempotency key, so it lands exactly once; a double click replays), and shows up as `ops.override` (actor `ops:<you>`) on the Timeline and in `audit_log`. Still refused: an opted-out customer, a write still `PENDING_RECONCILE`, and a re-attempt after our own RTO unless sent with `override: true`. Opening the report is audited too (`incident.open`). Asking with buttons when a message names two days is **next**, not built.

## 3. Scoping trade-offs (ADRs in `docs/adr/`)

- Rules-first NLU + templates over a free-form agent: correct without the LLM, no promises, near-zero cost; phrasing gaps covered by LLM fallback, negation handling and SMS-spelling normalization ([0002](adr/0002-rules-first-nlu-templates.md)).
- Ledger with read-back over trusting idempotency keys: the sandbox silently ignores a changed body under a reused key and accepts a re-attempt after RTO ([0003](adr/0003-write-ledger-read-back.md)).
- One Go binary + Postgres (River for jobs) over Redis/Kafka: one moving part on a free VM; single replica is a stated limit ([0001](adr/0001-modular-monolith-go-postgres.md), [0006](adr/0006-river-on-postgres.md)).
- Web chat + browser voice over WhatsApp BSP / telephony: template approval and DLT take weeks; cost is still modelled at WhatsApp rates ([0004](adr/0004-web-chat-browser-voice.md)).
- 30-min SLA inside 08:00–21:00; overnight NDRs at 08:00 ([0007](adr/0007-quiet-hours-vs-sla.md)).
- Not built on purpose: real payments, courier app, multi-courier reallocation, TMS changes.

## 4. Week-1 metrics (talking points)

- Baseline: the desk's last 4 weeks; a 10% manual holdout cohort for attribution.
- Daily: contact-SLA attainment; reply and rescue rate by reason × language × hour; takeover and opt-out rates; ₹ per rescue (Metrics page).
- Safety: duplicate writes must be 0 (Resilience "duplicate writes prevented" and the TMS timeline); false promises 0; reconciliation count.
- Quality: a sampled audit of 50 conversations/day for the wrong-action rate (< 1%).
- Lagging (2–3 days): re-attempt success and RTO rate from delivery outcomes.
- Desk: handoff-card usefulness, handle time.
- Gates agreed with Ritu before go-live: promote from shadow to canary to per-reason expansion only while guardrails hold.
