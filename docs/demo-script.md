# Demo script (7 minutes) and walkthrough notes

Live path through every rubric area and bonus, then the walkthrough role-play and talking points. Screens are the real console routes (`/ops/...`) and the customer chat (`/c/{id}?t=...`).

## 0. Setup (before the call, ~10 min)

Server env: `EVAL_HOOKS=true`, `REMINDER_DELAY=60s`, `HANDOFF_DELAY=120s`, `CHAOS=off`, an LLM provider (or `LLM_MODE=off` to show rules-only), `OPS_USERS` with a `lead` user. Optional for Insights: `TMS_API_KEY=<demo tenant>`, `INGEST_ENABLED=true`, `INGEST_AUTOSTART=false` (pulls the tenant's 2,000 NDRs in a few minutes on the P2 lane; nothing is sent).

Create demo conversations on a fresh sandbox tenant (synthetic names only):

```bash
TMS=https://d2fx6o52qv8n2b.cloudfront.net; BASE=https://<host>
KEY=$(curl -s -X POST $TMS/v1/sandbox/tenants -H 'content-type: application/json' -d '{"name":"demo"}' | jq -r .api_key)
mk() {  # mk REASON LANG → conversation id (opener already sent)
  AWB=$(curl -s -X POST $TMS/v1/sandbox/ndr -H "Authorization: Bearer $KEY" -H 'content-type: application/json' \
        -d "{\"reason_code\":\"$1\",\"language\":\"$2\",\"customer_name\":\"Demo Customer\"}" | jq -r .awb)
  curl -s -X POST $BASE/api/eval/conversations -H 'content-type: application/json' \
       -d "{\"awb\":\"$AWB\",\"tms_api_key\":\"$KEY\"}" | jq -r .conversation_id
}
mk CUSTOMER_NOT_REACHABLE hi; mk ADDRESS_ISSUE ta; mk COD_NOT_READY hinglish
mk FUTURE_DELIVERY_REQUESTED en; mk CUSTOMER_REFUSED en; mk CUSTOMER_NOT_REACHABLE en
```

Each conversation appears in the Queue; its row/workbench has the customer chat link. Open the chats in a second window at phone width. Keep a backup recording.

## 1. The 7 minutes

| Time | Screen | Do | Say (rubric) |
|---|---|---|---|
| 0:00 | Queue `/ops` | Show KPI strip, "Needs human" view, ₹ COD and SLA columns | "Every NDR, prioritised by ₹ at risk; the desk sees everything." (M5) |
| 0:30 | Chat, Hindi NDR | Customer types `कल शाम को आ जाना` → confirm-back in Devanagari with weekday + date → `हाँ सही है` | "Rules NLU, IST date, confirm-back, then one write inside the same request." (M3, Hindi bonus) |
| 1:10 | Chat, Tamil address | Send a Tamil-script address with landmark (`… அருகில்`) and a **5-digit** pincode → agent asks for a 6-digit pincode in Tamil → send the corrected pincode → confirm → `ஆம்` | "Format check, then TMS pincode serviceability, then city/prefix sanity; replies in Tamil script." (Tamil + pincode bonuses) |
| 1:50 | Chat, Hinglish COD | `discount do toh le lunga` → refusal offering re-attempt or return → `online pay kar dunga` → `haan` → payment-link card | "Templates can't promise; free text passes the promise guard. Prepaid switch returns the TMS pay link." (M6) |
| 2:30 | Chat, any | Type `STOP` → one acknowledgement; type `hello?` → nothing | "Opt-out through the ledger, suppression checked at the send gateway on every message." (M6) |
| 2:50 | Workbench `/ops/c/:id` (English NDR) | **Take over** → handoff summary → **Use** suggested reply → send → **Hand back to agent** | "Ownership is checked at send time, so the agent and a human can't talk over each other." (M5) |
| 3:30 | Workbench → **Decision Trace** | Open the Hindi turn: masked text, rules hits, validation ✓/✗, LLM step (if any) with confidence and ₹, decision, template id, TMS calls with idempotency keys | "Why did the agent do this? Every turn answers it." |
| 4:00 | Resilience `/ops/resilience` | Chaos panel: Lost responses 30%, 500s 10% → back in a chat, confirm a re-attempt → watch retries, reconciliations, **duplicate writes prevented** | "The write really lands on the sandbox and the reply is dropped; we read back before resending." (M2, M4) |
| 4:40 | Workbench → **Timeline** | Merged local + TMS timeline: exactly one `REATTEMPT_SCHEDULED` with our `ndr-agent:` tag; drift banner if TMS disagrees. Turn chaos **off** | "Full timeline, one write." (M4) |
| 5:00 | Metrics `/ops/metrics` | Funnel, TTR, takeover %, opt-out %, **₹ per rescue vs ₹10**, RTO cost avoided | "Ritu's finance story in numbers." (M1 metrics) |
| 5:30 | Insights `/ops/insights` | Ghost-attempt heatmap by IST hour (night band), pincode table, recommendation cards | "A third of attempts are stamped at night: a question for the courier partner, not the customer." |
| 6:00 | Workbench (silent English NDR) | Settings → **Fire due reminders now** (reminder) → back in the workbench **Call customer** → chat shows incoming call → accept → say "tomorrow evening" → spoken confirm-back → "yes" | "One reminder, then a browser voice call through the same engine." (voice bonus; Chrome) |
| 6:40 | Brands / Settings | Autonomy dial (`auto` / `approve_writes` / `draft_only`) and the kill switch with its confirm step | "Shadow mode and an off switch per brand: this is how we roll out." |

If something is slow, skip the voice call and show the eval report instead (`eval/reports/`).

## 2. Role-play: "Your bot rescheduled a shipment to the wrong day"

| Step | Say | Do on screen |
|---|---|---|
| 1. Own it, fix first | "That's on us. Let me fix this shipment now, then show you what happened." | Queue → search the AWB → workbench → **Take over** → **Reschedule delivery** (dialog offers only valid days, no Sunday) → message the customer in their language |
| 2. Facts | "Here is exactly what the customer wrote, what we read, what we showed them and what they confirmed." | **Decision Trace** for each turn (masked text, rules date/slot, checks, decision, template) → transcript shows the confirm-back with weekday and date and the customer's yes → **Outcome & Writes**: key, attempts, status → **Timeline**: TMS event with our tag and time |
| 3. Classify | "Misparse, customer confusion despite confirm-back, window/policy issue, lost-response/duplicate, or a human override?" | Trace shows which; `audit_log` shows any human action |
| 4. Blast radius | "Same signature in the last 7 days:" | SQL below |
| 5. Structural fix + lock | "Confirm-back already shows absolute weekday + date. For this pattern: require chip confirmation (e.g. relative dates after midnight), add the transcript to the eval set, ship behind `approve_writes`." | Brands → set the brand to `approve_writes` for 48 h |
| 6. Why not switch it off? | "You can, per brand, in one click. But it rescues N/day at ₹X each; approve-writes keeps the rescues and puts a human on every write." | Settings kill switch; Metrics ₹ per rescue |

```sql
-- relative dates parsed between 00:00 and 04:00 IST in the last 7 days
SELECT awb, at, masked_payload_json->'rules'->>'date' AS date_expr,
       masked_payload_json->>'decision' AS decision
FROM timeline_events
WHERE type = 'turn.trace' AND at > now() - interval '7 days'
  AND extract(hour FROM at AT TIME ZONE 'Asia/Kolkata') < 4
  AND masked_payload_json->'rules'->>'date' IS NOT NULL;
```

Good to know: the ops reschedule is a **correction**, not a customer amendment. It works even if the customer already used their amendment (`max_amendments`, default 1), takes the next revision (new idempotency key, so it lands exactly once; a double click replays), and shows up as `ops.override` (actor `ops:<you>`) on the Timeline and in `audit_log`. Still refused: an opted-out customer, a write still `PENDING_RECONCILE`, and a re-attempt after our own RTO unless sent with `override: true`. The "midnight chip confirmation" rule is **next**, not built.

## 3. Scoping trade-offs (ADRs in `docs/adr/`)

- Rules-first NLU + templates over a free-form agent: correct without the LLM, no promises, near-zero cost; phrasing gaps covered by LLM fallback, negation handling and SMS-spelling normalization ([0002](adr/0002-rules-first-nlu-templates.md)).
- Ledger with read-back over trusting idempotency keys: the sandbox silently ignores a changed body under a reused key and accepts a re-attempt after RTO ([0003](adr/0003-write-ledger-read-back.md)).
- One Go binary + Postgres (River for jobs) over Redis/Kafka: one moving part on a free VM; single replica is a stated limit ([0001](adr/0001-modular-monolith-go-postgres.md), [0006](adr/0006-river-on-postgres.md)).
- Web chat + browser voice over WhatsApp BSP / telephony: template approval and DLT take weeks; cost is still modelled at WhatsApp rates ([0004](adr/0004-web-chat-browser-voice.md)).
- 30-min SLA inside 08:00–21:00; overnight NDRs at 08:00 ([0007](adr/0007-quiet-hours-vs-sla.md)).
- Not built on purpose: real payments, courier app, multi-courier reallocation, TMS changes, delivery-outcome feed.

## 4. Week-1 metrics (talking points)

- Baseline: the desk's last 4 weeks; a 10% manual holdout cohort for attribution.
- Daily: contact-SLA attainment; reply and rescue rate by reason × language × hour; takeover and opt-out rates; ₹ per rescue (Metrics page).
- Safety: duplicate writes must be 0 (Resilience "duplicate writes prevented" and the TMS timeline); false promises 0; reconciliation count.
- Quality: a sampled audit of 50 conversations/day for the wrong-action rate (< 1%).
- Lagging (2–3 days): re-attempt success and RTO rate from delivery outcomes.
- Desk: handoff-card usefulness, handle time.
- Gates agreed with Ritu before go-live: promote from shadow to canary to per-reason expansion only while guardrails hold.
