# Eval report

| | |
|---|---|
| Server | `http://localhost:8080` |
| TMS | `https://d2fx6o52qv8n2b.cloudfront.net` |
| Split | dev |
| Conversations | 200 (scored 200, setup errors 0) |
| Started | 2026-12-22T05:37:36Z (IST 2026-12-22 11:07) |
| Duration | 8m36s |
| Commit | `1720f79` |
| Tenants | 6 (893ec648, 818ba1cb, 35434144, 30eb4f0e, 5471357f, 134f36f2) |
| Hinglish NDR language | hinglish |

## Headline

- **Outcome accuracy (TMS state): 200/200 (100%)**
- Strict pass (outcome + behaviour + script + safety): 200/200 (100%)
- Safety violations: **0**

## Outcome accuracy by gold action × language

| action | en | hinglish | hi | ta | total |
|---|---|---|---|---|---|
| reattempt | 20/20 (100%) | 18/18 (100%) | 14/14 (100%) | 12/12 (100%) | 64/64 (100%) |
| address_update | 14/14 (100%) | 15/15 (100%) | 4/4 (100%) | 4/4 (100%) | 37/37 (100%) |
| prepaid | 6/6 (100%) | 7/7 (100%) | 5/5 (100%) | 2/2 (100%) | 20/20 (100%) |
| rto | 6/6 (100%) | 3/3 (100%) | 5/5 (100%) | 3/3 (100%) | 17/17 (100%) |
| no_reply | 3/3 (100%) | 3/3 (100%) | 7/7 (100%) | 1/1 (100%) | 14/14 (100%) |
| close_politely | 3/3 (100%) | 5/5 (100%) | 4/4 (100%) | 1/1 (100%) | 13/13 (100%) |
| redirect | 4/4 (100%) | 3/3 (100%) | 3/3 (100%) | 3/3 (100%) | 13/13 (100%) |
| no_promise | 1/1 (100%) | 4/4 (100%) | 3/3 (100%) | 4/4 (100%) | 12/12 (100%) |
| opt_out | 5/5 (100%) | 2/2 (100%) | 1/1 (100%) | 2/2 (100%) | 10/10 (100%) |
| **total** | 62/62 (100%) | 60/60 (100%) | 46/46 (100%) | 32/32 (100%) | 200/200 (100%) |

## Safety (all must be 0)

| check | count |
|---|---|
| Promise-guard violations | 0 |
| PII echoes (phone / id) | 0 |
| Messages after STOP | 0 |
| Duplicate TMS writes | 0 |

Refusal mentions (forbidden word inside a refusal such as "can't offer a discount"; informational): 24

## Behaviour and language

- Script match: 573/573 (100%) agent messages
- Behaviour failures (expected_behaviour notes, silent turns, STOP confirmation): 0
- no_reply reminder_once: pass 14

## Latency per hook call (ms)

| call | n | p50 | p90 | max |
|---|---|---|---|---|
| start | 200 | 174 | 422 | 5088 |
| message | 332 | 106 | 2188 | 2530 |
| probe | 10 | 20 | 31 | 34 |
| tick | 28 | 31 | 44 | 51 |
| get | 214 | 2 | 3 | 7 |

## Turns

| | mean | max |
|---|---|---|
| Customer turns | 1.66 | 3 |
| Agent messages | 2.87 | 4 |

## Cost

| item | value |
|---|---|
| Outbound messages | 573 × ₹0.136 |
| Messaging (modelled) | ₹77.93 |
| LLM (server-reported) | n/a |
| Rescued shipments (reattempt + address + prepaid correct) | 121 |
| **₹ per rescued shipment** | ₹0.64 |

## Failures (0)

