# Discovery: NDR rescue pilot

*Sources: client brief, kick-off call, 2,000-NDR pack, 300 sample chats, sandbox probes (21 Dec 2026).*

## 1. Problem and economics

- 18% of COD shipments fail the first attempt. The desk reaches ~35% of customers, usually after the RTO mark.
- Each RTO costs the brand ₹150–200 in two-way freight. Pilot brands run 31% RTO; brands are churning.
- Sample: 2,000 NDRs, 100% COD, avg ₹926, **₹18.5 lakh COD at risk**. 51% are already 2nd attempts. Reasons: not reachable 38%, address 23%, future delivery 13.5%, refused 13.3%, COD not ready 12.3%.

## 2. Users

| User | Needs |
|---|---|
| Ritu, ops head | RTO % down, rescues counted, ₹ per rescue (> ₹10 needs a finance story) |
| Fatima's 40-person desk | One screen, take over any chat, abuse handled politely, 4 languages |
| Karan, TMS team | ≤ 30 req/min/key, never a double-booked re-attempt |
| Brands | Their tone; no refunds, discounts or free delivery |
| Customers | Their language and script, on mobile; STOP honoured |
| Couriers | Correct slot/address on the next run |

## 3. Today vs to-be

**Today:** spreadsheet → phone calls → ~35% reached; nothing recorded.

**To-be:** NDR (poll + webhook) → prioritised by ₹ at risk → chat in the customer's language within 30 min (inside the contact window) → confirm back → one idempotent TMS write → one reminder if silent → desk.

## 4. Success metrics

| Metric | Formula | Target |
|---|---|---|
| RTO rate (pilot brands) | RTO'd ÷ shipped COD | 31% → **< 24%** in 4 weeks |
| Re-attempt success | delivered on next attempt ÷ re-attempts the agent scheduled | **> 70%** |
| Median time to resolve | TMS write confirmed − first outbound message | **< 2 h** |
| Contact SLA | NDRs messaged ≤ 30 min after attempt (in window) or by 08:15 (overnight) ÷ NDRs | ≥ 95% |
| Reply rate | conversations with ≥ 1 inbound ÷ contacted | baseline in week 1 |
| Rescue rate | written reattempt + address + prepaid ÷ contacted | baseline in week 1 |
| Wrong-action rate | audited chats with a wrong write ÷ audited | < 1% |

**Guardrails** (breach = pause that brand):

| Guardrail | Formula | Limit |
|---|---|---|
| Duplicate writes | duplicate TMS events ÷ writes | **0** |
| False promises | promise-guard hits that reached a customer | **0** |
| Opt-out rate | STOP ÷ contacted | < 2% |
| Takeover rate | human-handled ÷ contacted | < 15% |
| Cost per rescue | (LLM + messaging + voice) ÷ rescued; ₹0.63 to ₹1.06 in tests with Gemini 3.1 Flash-Lite | < ₹10 |

The Metrics page computes the rest live. Re-attempt success comes from the TMS after the booked day (looked up twice a day for a week). The sandbox never delivers anything, so there it says "no delivery result yet"; it has only been tested against our fake TMS. The RTO rate of a whole month needs the real TMS.

## 5. Scope

**In:** the 5 NDR reasons; English, Hinglish, Hindi, Tamil; web chat (WhatsApp look) plus browser voice call; sandbox TMS; ops console with takeover, metrics, kill switch; eval harness.

**Out (pilot):** WhatsApp BSP and template approval, real payments, courier app changes, multi-courier reallocation, TMS changes, real telephony (needs TRAI DLT headers, DND scrubbing, 09:00–21:00 window).

## 6. Findings to raise with Ritu

1. **Ghost attempts.** 32% of attempts are logged 22:00–06:00 IST ("customer asked to come later" at 03:00). Synthetic, or couriers bulk-closing at shift end? We flag them and chart by hour and pincode.
2. **SLA vs quiet hours.** 45% of attempts fall outside 08:00–21:00. Proposal: the 30-min SLA runs inside the window; overnight NDRs get the first message at 08:00.
3. **31% of NDRs have no preferred language.** We reply in the customer's language and script.
4. **Remark/reason mismatch** (ADDRESS_ISSUE with "Phone switched off"). We follow `reason_code` only.
5. **TMS accepts a re-attempt after RTO.** We block it (ops can override, audited).
6. **Idempotency cache keyed only by key.** A reused key with another body or AWB returns the old response. Our key hashes the payload; we check every response.
7. **Every sandbox NDR shares one phone** (cloned from the first row): a phone-wide STOP silenced all later NDRs. Opt-out scope is now a policy ([ADR 0008](adr/0008-optout-scope.md)): per phone within a tenant in production, per shipment on eval, never cross-tenant.

## 7. Risks and mitigations

| Risk | Mitigation |
|---|---|
| Wrong write | Confirm-back with weekday + date; decision trace; one amendment, then desk |
| Duplicate write | Write ledger, payload-hashed key, read back before resend |
| PII leak to LLM/logs | Masking vault on every LLM prompt; masked logs; canary tests |
| False promise | Templates for all transactional text; promise guard on free text |
| TMS outage / 429 | Token bucket at 24/min, retries, breaker, "confirming" reply + reconcile job |
| Misparse | Rules first; LLM only when unsure; disagreement → ask with chips |
| False "not ordered" | "Reply DELIVER if someone at home ordered it" before RTO |

## 8. Rollout and week 1

1. **Shadow** (brand autonomy `approve_writes`): agent chats and proposes; a desk member clicks Approve before any TMS write. 2–3 days.
2. **10% canary** with a manual holdout cohort (desk as today) for attribution.
3. **Per-reason expansion**: COD-not-ready and future delivery first, address and refused last.

**Week 1 we measure:** contact-SLA attainment; reply and rescue rate by reason × language × hour against the desk's last 4 weeks and the holdout; wrong-action rate from a 50-chat daily audit; takeover and opt-out rates; duplicate writes (must be 0) and reconciliation count; ₹ per rescue; desk feedback on handoff cards. Promotion and rollback gates are agreed with Ritu before go-live.
