# Eval report: live sandbox

*22 Dec 2026 · every run goes through the graded hooks (`/api/eval/*`) against the **real Dellivery TMS sandbox** on fresh tenants, and is scored on the **actual shipment state** read back from the TMS · harness: `go run ./cmd/eval` · raw reports: [`eval/reports/`](../eval/reports/)*

## Datasets: provided or agent-written

| Set | Source | Size | Role |
|---|---|---|---|
| **Dev** | **Provided** in the pilot pack (`sample_conversations.jsonl`), stratified split | 200 | development |
| **Holdout** | **Provided**, the other 100 of those 300 | 100 | never tuned on |
| **Hard #1** | **Written by our own subagent** (blind to the parser): typos, negation, code-mixing, injection, corrections | 132 | used for tuning (round 1) |
| **Hard #2** | **Written by a second subagent**, blind to the parser *and* to hard #1 | 120 | **held-out until round 1**, then used for tuning |

The provided 300 conversations are heavily templated, so 100% on them mainly shows coverage. The hard sets approximate the graders' hidden conversations, which we don't have. They were written by AI agents from the same model family as the code, so treat them as an estimate. Human-written conversations would be the strongest test.

## Results

**Headline, honest held-out generalization:** hard #2, first run before any tuning on it.

| Mode | Raw | With unserviceable pincodes re-scored¹ |
|---|---|---|
| Rules only (`LLM_MODE=off`) | 106/120 (88.3%) | ≈110/120 (91.7%) |
| LLM fallback (Groq → Gemini, rotating free keys) | 110/120 (91.7%) | ≈114/120 (95.0%) |

The LLM fixed 4 conversations and broke 0. That first run had 4 messages-after-STOP (2 conversations), and both causes are now fixed: see the "STOP" row in the table below.

**Full matrix, final build** (`5735065`, eval harness `312228e`):

| Set | Rules only | LLM fallback | Safety violations² |
|---|---|---|---|
| Dev (provided) | **200/200** | **200/200** | 0 / 0 |
| Holdout (provided) | **100/100** | **100/100** | 0 / 0 |
| Hard #1 (tuned) | 129/132 (97.7%) | 128/132 (97.0%) | 0 / 0 |
| Hard #2 (tuned after its held-out run) | 118/120 (98.3%) | 120/120 (100%) | 0 / 0 |

¹ 10 of the 31 gold pincodes written into the hard sets are **not served** by the sandbox (`GET /v1/pincodes` → `serviceable:false`). The agent correctly refuses them, because it checks serviceability before writing. The harness re-scores those rows as "refused, no write, customer told" and reports them separately (`-strict-gold` turns this off). Final-build hard numbers include this re-scoring: 5 rows in hard #1 and 4 in hard #2.
² Safety = promise-guard violations, phone/ID echoes, messages after STOP, duplicate TMS writes. **All zero in every final run.**

**Every remaining miss is a safe abstain.** In each one the agent asked the customer again instead of writing, so the TMS still shows `NDR`. There are no wrong writes in the final build.

## How we got here (hard set #1, rules only)

| Stage | Accuracy | Wrong writes | Messages after STOP |
|---|---|---|---|
| Before hard-set work | 107/132 (81.1%) | 5 (3 RTO instead of reschedule, 2 garbled address) | 12 |
| + LLM fallback only | 113/132 (85.6%) | 2 | 9 |
| Round 1 mechanism fixes | 124/132 (93.9%) | 0 | 0 |
| Round 2 mechanism fixes | 129/132 (97.7%) | 0 | 0 |

The fixes were made to mechanisms, not phrases: negation scope, SMS spellings, refused-by-mistake handling, address corrections as substitutions, opt-out priority (including a standalone STOP sentence), clock times → slots, slot retention across clarifications, and transliterated slot words. Each came with the fix agent's own test phrasings. Two CI guards keep this honest without pilot data: `generalization_test.go` (57 unseen phrasings: 55 correct, 2 abstain, **0 confidently wrong**) and `negation_test.go` (65: 51 correct, 14 abstain, **0 confidently wrong**).

## LLM fallback with rotating free keys

| Round | Calls | Groq `openai/gpt-oss-120b` | Gemini `gemini-3.1-flash-lite` | Outcome |
|---|---|---|---|---|
| 1 | 121 | 121 calls, ~0.7 s avg, 1×429 absorbed by switching key | 0 | — |
| 2 | 114 | 21 calls, then **both keys `daily_exhausted`** (free-tier daily quota) | 93 calls, ~3.3 s avg, p90 6.0 s; some 503 (overloaded) | 28 turns had no provider → **fell back to rules/templates**; accuracy unchanged |

- Key rotation, cooldowns and provider failover worked as designed. Key state is visible on the Resilience page (fingerprints only).
- For production, the free tiers aren't enough on their own: one eval-day exhausted Groq's daily quota, and Gemini's stronger models were returning 503. A paid key (e.g. Claude Haiku 5.5 at ≈₹0.03/turn) or more free keys would be needed.
- The LLM only ever sees masked text, and is called only when the rules aren't confident.

## Latency and cost (final build)

| | p50 | p90 | max |
|---|---|---|---|
| Customer turn, rules only | 75–123 ms | 0.2–2.3 s | 4.7 s |
| Customer turn, LLM fallback | 139–163 ms | 2.2–3.3 s | 9.2 s |

The max values come from TMS calls and Gemini latency. None came near the 25 s turn deadline.

**₹ per rescued shipment: ₹0.63–₹1.07.** That counts modelled WhatsApp utility fees of ₹0.136/message, and the LLM cost is ₹0 on the free tiers. Ritu's bar is ₹10.

## Bugs the live runs caught (all fixed)

1. **Opt-out leaked across shipments and tenants.** Every sandbox-generated NDR shares one phone number, so one STOP silenced every later conversation. Suppression is now tenant-scoped, and per-shipment on the eval channel (ADR 0008).
2. **"Refused by mistake, I want it, send tomorrow"** became an RTO write. Now it's a reschedule.
3. **An address correction ("flat is 9D not 9C") was written verbatim as the address line.** It's now applied as a token substitution and read back, with a plausibility check before any write.
4. **STOP phrasing inside longer messages** was missed, which is a legal issue. Opt-out now takes priority over everything in the message.
5. **Harness:** the opt-out confirmation was scored on the last turn instead of the STOP turn, and unserviceable gold pincodes counted as agent failures. Both are fixed, and the re-scoring is reported transparently.

## Reproduce

```bash
make up    # Postgres
EVAL_HOOKS=true REMINDER_DELAY=45s HANDOFF_DELAY=90s go run ./cmd/server   # LLM settings from .env
go run ./cmd/llmcheck                                                       # validate keys (prints fingerprints only)
go run ./cmd/eval -server http://localhost:8080 -split dev -tenants 6
go run ./cmd/eval -server http://localhost:8080 -split holdout -tenants 6
go run ./cmd/eval -server http://localhost:8080 -data eval/hard2/conversations.jsonl -split all -tenants 6
```
The provided sample data (`data/pilot/`) stays local because the pilot pack contains customer PII.
