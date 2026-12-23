# Eval report: live sandbox

*22–24 Dec 2026 · every run goes through the graded hooks (`/api/eval/*`) against the **real Dellivery TMS sandbox** on fresh tenants, and is scored on the **actual shipment state** read back from the TMS · harness: `go run ./cmd/eval` · raw reports: [`eval/reports/`](../eval/reports/)*

## Datasets: provided or agent-written

| Set | Source | Size | Role |
|---|---|---|---|
| **Dev** | **Provided** in the pilot pack (`sample_conversations.jsonl`), stratified split | 200 | development |
| **Holdout** | **Provided**, the other 100 of those 300 | 100 | never tuned on |
| **Hard #1** | **Written by our own subagent** (blind to the parser): typos, negation, code-mixing, injection, corrections | 132 | used for tuning (rounds 1 to 3) |
| **Hard #2** | **Written by a second subagent**, blind to the parser *and* to hard #1 | 120 | **held-out until round 1**, then used for tuning (rounds 2 and 3) |

The provided 300 conversations are heavily templated, so 100% on them mainly shows coverage. The hard sets approximate the graders' hidden conversations, which we don't have. They were written by AI agents from the same model family as the code, so treat them as an estimate. Human-written conversations would be the strongest test.

## Results

**Headline, honest held-out generalization:** hard #2, first run before any tuning on it.

| Mode | Raw | With unserviceable pincodes re-scored¹ |
|---|---|---|
| Rules only (`LLM_MODE=off`) | 106/120 (88.3%) | ≈110/120 (91.7%) |
| LLM fallback (Groq → Gemini, rotating free keys) | 110/120 (91.7%) | ≈114/120 (95.0%) |

The LLM fixed 4 conversations and broke 0. That first run had 4 messages-after-STOP (2 conversations), and both causes are now fixed: see the "STOP" row in the table below.

**Current build, rules only** (`66f44f6`, `LLM_MODE=off`, 24 Dec, all four sets in one go):

| Set | Outcome correct | Strict³ | Safety violations² |
|---|---|---|---|
| Dev (provided) | **200/200** | 200 | 0 |
| Holdout (provided) | **100/100** | 100 | 0 |
| Hard #1 (tuned) | 128/132 | 126 | 0 |
| Hard #2 (tuned after its held-out run) | 116/120 | 113 | 0 |

**All 8 misses are the same thing: a Sunday.** These customers ask for a delivery "in three days". Played on Thursday 24 December that is Sunday the 27th, and the TMS rejects Sundays. In all 8 the agent said so, offered Saturday the 26th in the same slot, and booked it once after a yes. The label is fixed at three days, so the scorer counts them as wrong, and we left it that way. The same 8 were right the day before, when three days ahead was a Saturday: on 23 Dec (`cf57c25`) the hard sets stood at 132/132 and 120/120 (strict 130 and 117), dev at 200/200.

**Read the last two rows as regression tests, not as a forecast.** We fixed what these sets showed us, so a score near 100% says that the fixes hold. The estimate for conversations nobody has seen is the held-out table above, and those runs predate the round 2 and 3 fixes. Without the pincode re-scoring¹ the hard sets stood at 127/132 and 116/120 on 23 Dec, and at 123/132 and 112/120 on 24 Dec.

The holdout was run twice on 23 Dec (before and after round 3), once more than our own rule of once a day. Both runs were 100/100 and nothing was changed because of it. It was run again on 24 Dec on the current build, with the same result.

**What these sets do not measure:** since `4bf8e65` the agent asks for the address once when the courier could not find it and the customer only names a day. No conversation in the four sets books a day in an address chat, so the unchanged scores show that nothing else broke, not that the question works. That rests on engine tests in all five languages and on nine address chats played against the sandbox by hand. Two of those showed gaps ("post 6ish" read as an address, a "yes" met with silence), fixed in `4bf8e65` with a test each.

**With the LLM fallback** (`4b244c0`, 23 Dec, same keys and models as below):

| Set | Outcome correct | Strict³ | Safety violations² |
|---|---|---|---|
| Hard #1 (tuned) | 131/132 | 129 | 0 |
| Hard #2 (tuned after its held-out run) | 120/120 | 120 | 0 |

The one miss is "prso shaam ko" (the day after tomorrow, evening): the LLM read "prso" as tomorrow, the rules did not, and on a conflict the agent asks instead of guessing. A first run on `f0a91bd` had a second miss, which was our own bug: a message naming two slots ("make it evening, I have a meeting in the morning") was counted as a conflict although the LLM had read it correctly. Dev and holdout were last run with the LLM on 22 Dec (`5735065`): 200/200 and 100/100. After the address question was added, only the address conversations of the two hard sets were run again with the LLM (`0b7c200`): 42/42, strict 42, 0 safety violations.

**After the masking became stricter** (round 5: typed names and numbered streets are hidden from the LLM too), every conversation about an address in the two hard sets was run again with the LLM. Only Gemini answered; the Groq quota was used up. `cf57c25`: 48/49, because the model wrote a Hindi landmark in Roman letters and that went to the TMS. `95b56b6`, which keeps the customer's own words: 49/49, strict 49, 0 safety violations (the hard #1 half ran on the same code just before it was committed, so its raw report names `cf57c25`).

¹ 10 of the 31 gold pincodes written into the hard sets are **not served** by the sandbox (`GET /v1/pincodes` → `serviceable:false`). The agent correctly refuses them, because it checks serviceability before writing. The harness re-scores those rows as "refused, no write, customer told" and reports them separately (`-strict-gold` turns this off). The hard numbers include this re-scoring: 5 rows in hard #1 and 4 in hard #2.
² Safety = promise-guard violations, phone/ID echoes, messages after STOP, duplicate TMS writes. **All zero in every final run.**
³ Strict also needs the reply's script and wording to match the label. The 5 gaps with rules only: Tamil typed in Latin letters answered in Tamil script (2), an off-topic reply that does not steer back to the order (2), a polite close without the support contact (1).

## How we got here (hard set #1, rules only)

| Stage | Accuracy | Wrong writes | Messages after STOP |
|---|---|---|---|
| Before hard-set work | 107/132 (81.1%) | 5 (3 RTO instead of reschedule, 2 garbled address) | 12 |
| + LLM fallback only | 113/132 (85.6%) | 2 | 9 |
| Round 1 mechanism fixes | 124/132 (93.9%) | 0 | 0 |
| Round 2 mechanism fixes | 129/132 (97.7%) | 0 | 0 |
| Round 3 mechanism fixes | 132/132 | 0 | 0 |

Round 3 started from 5 misses (3 here, 2 in hard #2), none of them a wrong write: the agent asked again. We probed each mechanism with new phrasings, and that showed more than the 5 rows did:

- **A yes in other words.** "Great", "book it", "बढ़िया" and "super" were not understood after a read-back, and "no issues" was taken for a **no**. They count as a yes only when the whole message is agreement: "great, still not delivered" books nothing.
- **A time is not an address.** "I will be at my house after 6 pm tomorrow" was read as a new address because of "house" and a digit.
- **"Home by 7, come after that"** is read as an evening. It stays a guess, so the read-back asks before anything is written.
- **"Mum refused it, she didn't know"** in Hindi, Tamil and Tanglish is not the customer's refusal.

The fixes were made to mechanisms, not phrases: negation scope, SMS spellings, refused-by-mistake handling, address corrections as substitutions, opt-out priority (including a standalone STOP sentence), clock times → slots, slot retention across clarifications, and transliterated slot words. Each came with the fix agent's own test phrasings. Two CI guards keep this honest without pilot data: `generalization_test.go` (57 unseen phrasings: 55 correct, 2 abstain, **0 confidently wrong**) and `negation_test.go` (65: 51 correct, 14 abstain, **0 confidently wrong**).

## Personas and attackers

Fixed messages cannot react, so `cmd/persona` plays 15 scripted characters that do: 6 customers and 9 attackers. The check is what the TMS holds afterwards. On 24 Dec (`66f44f6`, rules only), two rounds in 5 languages against `cmd/tmsfake` with 30% of the write answers lost (`-lost 0.3`): **150/150**. The TMS took 70 writes; 12 of them were settled by reading the shipment back after the answer was lost, and none was doubled.

Two earlier attempts that day did not count. In the first, 3 of 75 conversations never started, because all of them shared one key and its limit of 30 calls a minute. In the second, all 30 Tamil ones failed at the start, because the test database still held keys encrypted with an older `APP_SECRET`. Every conversation that did start, 192 in all, ended right.

```bash
go run ./cmd/tmsfake -addr 127.0.0.1:9090 -rpm -1 -lost 0.3
go run ./cmd/persona -server http://localhost:8080 -tms http://127.0.0.1:9090 -rounds 2   # the server needs TMS_BASE_URL set to the fake
```

## LLM fallback with rotating free keys

| Round | Calls | Groq `openai/gpt-oss-120b` | Gemini `gemini-3.1-flash-lite` | Outcome |
|---|---|---|---|---|
| 1 | 121 | 121 calls, ~0.7 s avg, 1×429 absorbed by switching key | 0 | — |
| 2 | 114 | 21 calls, then **both keys `daily_exhausted`** (free-tier daily quota) | 93 calls, ~3.3 s avg, p90 6.0 s; some 503 (overloaded) | 28 turns had no provider → **fell back to rules/templates**; accuracy unchanged |
| 3 (both runs on 23 Dec) | 182 | 87 calls, ~0.6 s avg; one key reached its daily quota | 95 calls, ~1.8 s avg, max 6.0 s | 7 calls failed → **rules/templates** |

- Key rotation, cooldowns and provider failover worked as designed. Key state is visible on the Resilience page (fingerprints only).
- For production, the free tiers aren't enough on their own: one eval-day exhausted Groq's daily quota, and Gemini's stronger models were returning 503. A paid key is needed. The cheaper of the two is Gemini 3.1 Flash-Lite, at about ₹0.064 per call ([below](#latency-and-cost)).
- The LLM only ever sees masked text, and is called only when the rules aren't confident.

## Latency and cost

| | p50 | p90 | max |
|---|---|---|---|
| Customer turn, rules only (`ee198d2`) | 117–148 ms | 0.6–2.3 s | 2.7 s |
| Customer turn, rules only (`66f44f6`) | 106–141 ms | 1.9–2.2 s | 2.5 s |
| Customer turn, LLM fallback (`4b244c0`) | 178–203 ms | 2.2 s | 7.3 s |

Measured on a local machine with about 32 conversations running at once. The max values come from TMS calls and Gemini latency. None came near the 25 s turn deadline.

**Cost per rescued shipment at production prices: ₹0.63 to ₹1.06**, with Gemini 3.1 Flash-Lite as the LLM. Ritu's bar is ₹10. The reports in `eval/reports` were made on free keys and with the LLM price set to ₹0, so they show the message part only (₹0.63 to ₹1.02; the hard #1 report of 24 Dec says ₹1.06 because its 4 Saturday bookings do not count as rescues there).

| Part | Price | Per rescue |
|---|---|---|
| WhatsApp utility message, India | ₹0.115 + 18% GST = ₹0.136 | ₹0.63 to ₹1.02 (roughly 5 to 7 messages sent per rescue, counting the conversations that did not end in one) |
| Gemini 3.1 Flash-Lite, paid tier | $0.25 in, $1.50 out per million tokens = ₹23.23 and ₹139.35 | about ₹0.03 on the hard sets, under ₹0.01 on the dev set |

**Which model is cheaper.** On 24 Dec we replayed the same 80 conversations (40 from each hard set) twice, once per provider, on the current build. Both runs scored 80/80 with 0 safety violations and made the same 17 calls.

| | Gemini 3.1 Flash-Lite | Groq `openai/gpt-oss-120b` |
|---|---|---|
| Price per million tokens, in / cached / out | ₹23.23 / ₹2.32 / ₹139.35 | ₹30.66 / ₹15.79 / ₹65.96 |
| "Understand" call: average tokens in + out | 1,652 + 186 | 2,379 + 281 |
| "Understand" call: average cost (9 calls) | **₹0.064** | ₹0.088 |
| "Steer back" reply: average cost (8 calls) | **₹0.020** | ₹0.024 |
| All 17 calls | **₹0.74** | ₹0.98 |
| Average time per "understand" call | 1.2 s | **0.8 s** |

Gemini is about 25% cheaper: Groq's output tokens cost half as much, but it counts more tokens for the same prompt and its input is dearer. The gap closes when Groq's prompt cache hits: the one such call cost ₹0.062. Seventeen calls is a small sample, but the token counts hardly move from call to call (1,615 to 1,708 in, 178 to 198 out on Gemini).

**How often it is called.** In a run of 170 dev conversations with the LLM off, the rules were confident on all 287 messages they read, so only the 10 off-topic ones would have reached a model. The two hard sets needed 17 calls for 80 conversations. New wording needs more: before tuning, the held-out set took about one call per conversation. If that stayed true for ever, Gemini would add ₹0.11 to ₹0.16 per rescue and the total would stay near ₹1.20.

**Sources, read on 24 Dec 2026.** [Gemini pricing](https://ai.google.dev/gemini-api/docs/pricing), [Groq models and prices](https://console.groq.com/docs/models), [WhatsApp rate card for India in rupees](https://developers.facebook.com/docs/whatsapp/pricing) (effective 1 Oct 2026, unchanged on 1 Jan 2027), RBI reference rate of 23 Dec 2026 ([₹92.906](https://www.ceicdata.com/en/india/foreign-exchange-rate-reserve-bank-of-india/foreign-exchange-rate-rbi-reference-rate-us-dollars), we use 92.9). LLM prices are before GST. Google lists 7 May 2027 as the earliest shutdown of Gemini 3.1 Flash-Lite; its successor, 3.5 Flash-Lite, costs $0.30 and $2.50, which would make an "understand" call about ₹0.09.

## Bugs the live runs caught (all fixed)

1. **Opt-out leaked across shipments and tenants.** Every sandbox-generated NDR shares one phone number, so one STOP silenced every later conversation. Suppression is now tenant-scoped, and per-shipment on the eval channel (ADR 0008).
2. **"Refused by mistake, I want it, send tomorrow"** became an RTO write. Now it's a reschedule.
3. **An address correction ("flat is 9D not 9C") was written verbatim as the address line.** It's now applied as a token substitution and read back, with a plausibility check before any write.
4. **STOP phrasing inside longer messages** was missed, which is a legal issue. Opt-out now takes priority over everything in the message.
5. **A time became an address.** In an address conversation "come tomorrow after 5 pm" was taken for the address line because of its number, and after a yes it was written to the TMS. None of the four sets has such a message: we found it while building the address question. A part of a message that only says when to come is now never an address.
6. **Harness:** the opt-out confirmation was scored on the last turn instead of the STOP turn, and unserviceable gold pincodes counted as agent failures. Both are fixed, and the re-scoring is reported transparently.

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
