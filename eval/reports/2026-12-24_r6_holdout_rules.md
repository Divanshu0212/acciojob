# Eval report

| | |
|---|---|
| Server | `http://127.0.0.1:18156` |
| TMS | `https://d2fx6o52qv8n2b.cloudfront.net` |
| Split | holdout |
| Conversations | 100 (scored 100, setup errors 0) |
| Started | 2026-12-23T20:40:24Z (IST 2026-12-24 02:10) |
| Duration | 4m41s |
| Commit | `66f44f6` |
| Tenants | 6 (cc598e8f, d07105f3, 29ced748, 0cc44c16, 138a0892, c9250fa7) |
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
| start | 100 | 171 | 504 | 2603 |
| message | 167 | 124 | 2248 | 2537 |
| probe | 5 | 17 | 18 | 18 |
| tick | 14 | 36 | 50 | 59 |
| get | 107 | 1 | 4 | 16 |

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
| LLM (server-reported) | ₹0.00 |
| Rescued shipments (reattempt + address + prepaid correct) | 62 |
| **₹ per rescued shipment** | ₹0.63 |

## Failures (0)

