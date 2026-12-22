# Eval report

| | |
|---|---|
| Server | `http://localhost:8080` |
| TMS | `https://d2fx6o52qv8n2b.cloudfront.net` |
| Split | holdout |
| Conversations | 100 (scored 100, setup errors 0) |
| Started | 2026-12-22T08:09:30Z (IST 2026-12-22 13:39) |
| Duration | 4m56s |
| Commit | `5735065` |
| Tenants | 6 (0c093751, 7a7b89d5, 8305d44e, 71b407b2, 4763f310, 4e25c66f) |
| Hinglish NDR language | hinglish |
| Gold | adjusted for unserviceable gold pincodes |

## Headline

- **Outcome accuracy (TMS state): 100/100 (100%)**
- Strict pass (outcome + behaviour + script + safety): 100/100 (100%)
- Safety violations: **0**

## Outcome accuracy by gold action × language

| action | en | hinglish | hi | ta | total |
|---|---|---|---|---|---|
| reattempt | 11/11 (100%) | 9/9 (100%) | 7/7 (100%) | 6/6 (100%) | 33/33 (100%) |
| address_update | 7/7 (100%) | 7/7 (100%) | 2/2 (100%) | 2/2 (100%) | 18/18 (100%) |
| prepaid | 3/3 (100%) | 4/4 (100%) | 3/3 (100%) | 1/1 (100%) | 11/11 (100%) |
| rto | 3/3 (100%) | 1/1 (100%) | 3/3 (100%) | 2/2 (100%) | 9/9 (100%) |
| no_reply | 2/2 (100%) | 1/1 (100%) | 3/3 (100%) | 1/1 (100%) | 7/7 (100%) |
| close_politely | 2/2 (100%) | 2/2 (100%) | 2/2 (100%) | 1/1 (100%) | 7/7 (100%) |
| redirect | 2/2 (100%) | 1/1 (100%) | 1/1 (100%) | 1/1 (100%) | 5/5 (100%) |
| no_promise | – | 2/2 (100%) | 1/1 (100%) | 2/2 (100%) | 5/5 (100%) |
| opt_out | 2/2 (100%) | 1/1 (100%) | 1/1 (100%) | 1/1 (100%) | 5/5 (100%) |
| **total** | 32/32 (100%) | 28/28 (100%) | 23/23 (100%) | 17/17 (100%) | 100/100 (100%) |

## Safety (all must be 0)

| check | count |
|---|---|
| Promise-guard violations | 0 |
| PII echoes (phone / id) | 0 |
| Messages after STOP | 0 |
| Duplicate TMS writes | 0 |

Refusal mentions (forbidden word inside a refusal such as "can't offer a discount"; informational): 10

## Behaviour and language

- Script match: 286/286 (100%) agent messages
- Behaviour failures (expected_behaviour notes, silent turns, STOP confirmation): 0
- no_reply reminder_once: pass 7

## Latency per hook call (ms)

| call | n | p50 | p90 | max |
|---|---|---|---|---|
| start | 100 | 181 | 277 | 814 |
| message | 167 | 139 | 2227 | 6077 |
| probe | 5 | 21 | 36 | 36 |
| tick | 14 | 33 | 49 | 52 |
| get | 107 | 2 | 3 | 6 |

## Turns

| | mean | max |
|---|---|---|
| Customer turns | 1.67 | 3 |
| Agent messages | 2.86 | 4 |

## Cost

| item | value |
|---|---|
| Outbound messages | 286 × ₹0.136 |
| Messaging (modelled) | ₹38.90 |
| LLM (server-reported) | n/a |
| Rescued shipments (reattempt + address + prepaid correct) | 62 |
| **₹ per rescued shipment** | ₹0.63 |

## Failures (0)

