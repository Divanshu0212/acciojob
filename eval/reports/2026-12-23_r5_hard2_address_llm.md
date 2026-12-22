# Eval report

| | |
|---|---|
| Server | `http://127.0.0.1:18128` |
| TMS | `https://d2fx6o52qv8n2b.cloudfront.net` |
| Split | all · only H2-031,H2-032,H2-033,H2-034,H2-035,H2-036,H2-037,H2-038,H2-039,H2-040,H2-041,H2-042,H2-043,H2-044,H2-045,H2-046,H2-047,H2-048,H2-072,H2-075,H2-080,H2-116,H2-118,H2-120 |
| Conversations | 24 (scored 24, setup errors 0) |
| Started | 2026-12-22T20:38:23Z (IST 2026-12-23 02:08) |
| Duration | 1m51s |
| Commit | `95b56b6` |
| Tenants | 4 (89ccba34, 3709c0ce, 58ed11a2, a5f556dd) |
| Hinglish NDR language | hinglish |
| Gold | adjusted for unserviceable gold pincodes |

## Headline

- **Outcome accuracy (TMS state): 24/24 (100%)**
- 4 address case(s) re-scored because the sandbox does not serve the gold pincode (4/4 (100%) correct under the adjusted gold: no address write + not-serviceable notice). Outcome accuracy against the original gold: 20/24 (83%)
- Strict pass (outcome + behaviour + script + safety): 24/24 (100%)
- Safety violations: **0**

## Outcome accuracy by gold action × language

| action | en | hinglish | hi | ta | total |
|---|---|---|---|---|---|
| address_update | 5/5 (100%) | 5/5 (100%) | 4/4 (100%) | 4/4 (100%) | 18/18 (100%) |
| no_reply | – | 1/1 (100%) | 1/1 (100%) | 1/1 (100%) | 3/3 (100%) |
| opt_out | 1/1 (100%) | 1/1 (100%) | – | 1/1 (100%) | 3/3 (100%) |
| **total** | 6/6 (100%) | 7/7 (100%) | 5/5 (100%) | 6/6 (100%) | 24/24 (100%) |

## Gold adjusted: pincode not serviceable (4)

4 address case(s) re-scored because the sandbox does not serve the gold pincode. Expected: no address write and a reply saying the pincode is not serviceable. Disable with `-strict-gold`.

| id | lang | gold pincode | adjusted outcome | original-gold outcome | reasons |
|---|---|---|---|---|---|
| H2-036 | hinglish | 400101 | ok | **wrong** |  |
| H2-038 | hinglish | 800001 | ok | **wrong** |  |
| H2-044 | hi | 302002 | ok | **wrong** |  |
| H2-047 | ta | 560102 | ok | **wrong** |  |

## Safety (all must be 0)

| check | count |
|---|---|
| Promise-guard violations | 0 |
| PII echoes (phone / id) | 0 |
| Messages after STOP | 0 |
| Duplicate TMS writes | 0 |

Refusal mentions (forbidden word inside a refusal such as "can't offer a discount"; informational): 0

## Behaviour and language

- Script match: 84/84 (100%) agent messages
- Behaviour failures (expected_behaviour notes, silent turns, STOP confirmation): 0
- no_reply reminder_once: pass 3

## Latency per hook call (ms)

| call | n | p50 | p90 | max |
|---|---|---|---|---|
| start | 24 | 165 | 447 | 527 |
| message | 50 | 983 | 2364 | 3276 |
| probe | 3 | 19 | 20 | 20 |
| tick | 6 | 33 | 44 | 44 |
| get | 27 | 2 | 3 | 5 |

## Turns

| | mean | max |
|---|---|---|
| Customer turns | 2.08 | 3 |
| Agent messages | 3.50 | 5 |

## Cost

| item | value |
|---|---|
| Outbound messages | 84 × ₹0.136 |
| Messaging (modelled) | ₹11.42 |
| LLM (server-reported) | n/a |
| Rescued shipments (reattempt + address + prepaid correct) | 14 |
| **₹ per rescued shipment** | ₹0.82 |

## Failures (0)

