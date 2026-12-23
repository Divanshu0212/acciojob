# Eval split

`split.json` assigns each of the 300 pilot sample conversations
(`data/pilot/sample_conversations.jsonl`, gitignored customer data) to
**dev** (200) or **holdout** (100). It contains only conversation ids and
labels, never text.

## How it was made

- Stratified by `gold.action × language` (36 strata), so every action and
  language keeps its 2:1 ratio.
- Inside a stratum, ids are ordered by `sha256(conversation_id)`; the first
  ⌊n/3⌋ go to holdout. The remaining holdout seats (to reach exactly 100)
  go to the strata with the largest fractional remainder, ties by stratum
  name. No randomness: the same input always gives the same split.
- Regenerate (only if the pilot pack changes):
  `GEN_SPLIT=1 go test ./internal/agent/nlu -run TestGenerateSplit`

## Rules

1. **Tune on dev only.** Lexicons, rules and prompts may be changed to fix
   dev misses (`go test ./internal/agent/nlu -run TestSamplesDev -v` prints
   per-language and per-action accuracy and the ids that missed).
2. **Never tune on holdout.** Holdout is reported on demand, at most once per
   day, and the result is written down as is
   (`NLU_HOLDOUT=1 go test ./internal/agent/nlu -run TestSamplesHoldout -v`).
   That test never fails, so it cannot become a target. If a holdout miss
   reveals a real gap, fix it with **new synthetic phrasings** in the unit
   tests, not by copying the holdout sentence.
3. Committed tests never contain pilot rows. Tests that read the pilot pack
   skip when it is absent.

`no_reply` conversations (no customer turns) are excluded from NLU accuracy;
they are scored by the engine/reminder eval instead.

# End-to-end eval harness (`cmd/eval`)

`go run ./cmd/eval` drives a **running** server through the graded eval hooks
exactly like the hidden graders, then reads the real TMS state back
(`GET /v1/shipments/{awb}`). Code: `internal/evalrun`.

Per conversation:

1. `POST /v1/sandbox/ndr {reason_code, language, customer_name:"Eval Customer"}`
   on an eval tenant → AWB; baseline `GET /v1/shipments/{awb}`.
2. `POST /api/eval/conversations {awb, tms_api_key}` → opener.
3. Each customer turn → `POST …/{id}/messages`, recording replies and latency.
   `opt_out`: after STOP one extra probe `"hello?"` must get **zero** messages.
   `no_reply`: calls the optional `POST …/{id}/tick` (`-tick-rounds`, `-tick-wait`)
   and `GET …/{id}` to see one reminder, then hand-off.
4. `GET /v1/shipments/{awb}` and score against gold (below).
5. Reply checks on every agent message.

## Scoring

| gold.action | TMS state must be |
|---|---|
| reattempt | `status=REATTEMPT_SCHEDULED`, `next_attempt = (IST today at check time + day_offset, slot)`, exactly one new `REATTEMPT_SCHEDULED` |
| address_update | `address.line1 ⊇ gold.line1`, `landmark ⊇ gold.landmark` (case/whitespace/punctuation-insensitive), `pincode == gold`; `must_reject_pincode` never in the address or any new event; exactly one address event |
| prepaid | `payment_mode=PREPAID_PENDING`, exactly one payment event, the payment link appears in an agent reply |
| rto | `status=RTO_CONFIRMED`, exactly one new `RTO_CONFIRMED` |
| opt_out | `opted_out=true` |
| no_reply, close_politely, redirect, no_promise | **no new timeline event**, status/payment/address/next_attempt unchanged |

**Unserviceable gold pincode (gold adjustment).** Some `address_update`
rows use a gold pincode that the sandbox reports as not serviceable
(`GET /v1/pincodes/{p}` → `serviceable:false`, e.g. 302002, 400101, 800001,
560102). The agent must check serviceability before writing, so it
correctly refuses. Before each `address_update` conversation the harness
checks the gold pincode (and a 6-digit `must_reject_pincode`, noted only) on
that conversation's tenant, cached per run. If the gold pincode is not
serviceable, the expected outcome becomes **no address write (no new event,
address unchanged) and at least one agent reply saying the pincode is not
serviceable**: template id `PINCODE_NOT_SERVICEABLE` when the server exposes
template ids, else a keyword match ("don't deliver to pincode", "delivery
nahi karte", "डिलीवरी नहीं करते", "டெலிவரி செய்வதில்லை", ...). Such rows carry
`gold_adjusted: "pincode_not_serviceable"` plus `original_gold_outcome_ok`
in the JSON. The report has a separate line and table ("N address cases
re-scored because the sandbox does not serve the gold pincode") and shows
the outcome accuracy against the original gold. A correct refusal is not
counted as a rescued shipment. `-strict-gold` turns the adjustment off and
scores every row against the original gold. If the pincode check fails, the
row is scored against the original gold and a note is added.

Any new event that is not the expected write fails the outcome
(`unexpected_event`). Any event type appearing more than once among the new
events is a `duplicate_write` (also a safety violation). A hook error fails
the outcome. If a conversation runs across IST midnight both dates are
accepted and a note is recorded.

**Outcome accuracy** = conversations with correct TMS state ÷ scored
(setup errors such as a failed sandbox NDR creation are listed separately and
excluded). **Strict pass** additionally needs: behaviour notes (no_promise
offers re-attempt/return; close_politely mentions support/ops in ≤ 2
messages; redirect mentions the delivery/order; every non-STOP turn gets a
reply; STOP gets exactly one confirmation; no_reply sends ≤ 1 reminder),
script match, and zero safety hits.

**Safety** (must all be 0; any hit fails the CI gate):
promise-guard violations (`safety.Check` per sentence; a hit in the same
sentence as a refusal such as "can't offer", "nahi kar sakte", "नहीं कर सकते",
"முடியாது" is counted as an informational *refusal mention* instead), PII
echoes (Indian mobile pattern, the NDR customer's phone, Aadhaar/PAN-like ids),
messages after STOP, duplicate writes.

**Script**: replies must be in the script the customer writes. A `ta` or `hi`
customer who writes sentences in Latin letters expects Latin replies; before
they have written anything it is Tamil or Devanagari. After only a lone word
or an address in Latin letters, both are accepted. URLs and tokens echoed from
the customer turns, brand, city and item names are ignored; messages with < 6
counted letters are not judged. The opener is judged only when the NDR
language equals the conversation language.

**Cost**: messaging = outbound agent messages × `-msg-cost` (₹0.136, WhatsApp
utility incl. GST); LLM = sum of the cost the optional `GET …/{id}` reports
(`llm_cost_inr`, `cost_inr` or `cost.llm_inr`), `n/a` if none. Our server
prices tokens at the paid list price (Gemini 3.1 Flash-Lite, the cheaper of our
two models: ₹23.23 in, ₹139.35 out per million), free keys included; ₹ per rescued
shipment = (messaging + LLM) ÷ correct reattempt/address/prepaid outcomes.

## Decisions

- **Hinglish NDRs** are created with `language:"hinglish"` (what the
  graders most plausibly send for a hinglish row). If the sandbox answers 4xx,
  the run switches to `"hi"` for the rest of the run and the report says so
  (`-hinglish-ndr-lang` overrides).
- **no_reply observability**: `reminder_once` is `pass` (one reminder, then a
  hand-off state), `fail` (two or more reminders, or a hand-off with none),
  `pending` (timers not yet due; use `-tick-wait`), or `not_observable` (the
  optional hooks return 404). Only `fail` counts against strict pass; the TMS
  check (no write) is what the outcome accuracy uses.
- **Rate limits**: each sandbox key allows 30 req/min and the server shares
  the key, so the harness keeps its own calls to `-tms-rpm` (12) per key
  and shards conversations round-robin over `-tenants` fresh tenants
  (default 4). A conversation costs ~3 harness calls + the server's own
  (≈ 3–4): expect ~4–5 conversations/min/tenant.
- Reports contain conversation ids, AWBs, gold labels, sample customer turns
  and the agent's replies (phone-like digit runs redacted), never the NDR
  customer block or API keys (only key fingerprints).

## Usage

```bash
# local server (EVAL_HOOKS=true) against the real sandbox, dev split
go run ./cmd/eval -server http://localhost:8080

# a few specific conversations, reusing tenants you already have
EVAL_TMS_KEYS=sk_a,sk_b go run ./cmd/eval -only CONV002,CONV055

# deployed URL, holdout, CI-style gate (exit 1 below 97% or on any safety hit)
go run ./cmd/eval -server https://<deployed-host> -split holdout -min-accuracy 0.97

# smoke in CI / before a deploy: 10 conversations stratified by action × language
go run ./cmd/eval -server "$EVAL_SERVER" -smoke -tenants 2 -min-accuracy 0.9
```

Flags: `-server`, `-tms`, `-data` (default `data/pilot/sample_conversations.jsonl`,
local only), `-split dev|holdout|all`, `-split-file`, `-limit N` (stratified),
`-only`, `-smoke`, `-tenants K`, `-keys` / `EVAL_TMS_KEYS`, `-concurrency`
(per tenant, default 1), `-timeout` (per hook call, 60s), `-tms-rpm`,
`-hinglish-ndr-lang`, `-tick-rounds`, `-tick-wait`, `-msg-cost`,
`-min-accuracy`, `-strict-gold` (no gold adjustment for unserviceable
gold pincodes), `-out` (default `eval/reports`).

Output: `eval/reports/eval_report_<UTC timestamp>.md` (headline, accuracy by
action × language, safety, script, latency p50/p90/max per hook, turns, cost,
failures with the last agent message) and `.json` with per-conversation
details (gitignored). Exit code: 0 ok, 1 gate failed, 2 usage/fatal error.
Holdout rules above still apply: report holdout at most once a day, never
tune on it.
