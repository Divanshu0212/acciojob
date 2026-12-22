# Eval report

| | |
|---|---|
| Server | `http://127.0.0.1:18118` |
| TMS | `https://d2fx6o52qv8n2b.cloudfront.net` |
| Split | dev · only HARD030,HARD031,HARD032,HARD033,HARD034,HARD035,HARD036,HARD037,HARD038,HARD039,HARD040,HARD041,HARD042,HARD043,HARD044,HARD045,HARD046,HARD073,HARD077,HARD080,HARD083 |
| Conversations | 21 (scored 21, setup errors 0) |
| Started | 2026-12-22T19:44:03Z (IST 2026-12-23 01:14) |
| Duration | 1m51s |
| Commit | `0b7c200` |
| Tenants | 4 (0b021182, 88600857, 8f095542, 6c9c7961) |
| Hinglish NDR language | hinglish |
| Gold | adjusted for unserviceable gold pincodes |

## Headline

- **Outcome accuracy (TMS state): 21/21 (100%)**
- 5 address case(s) re-scored because the sandbox does not serve the gold pincode (5/5 (100%) correct under the adjusted gold: no address write + not-serviceable notice). Outcome accuracy against the original gold: 16/21 (76%)
- Strict pass (outcome + behaviour + script + safety): 21/21 (100%)
- Safety violations: **0**

## Outcome accuracy by gold action × language

| action | en | hinglish | hi | ta | total |
|---|---|---|---|---|---|
| address_update | 4/4 (100%) | 4/4 (100%) | 4/4 (100%) | 5/5 (100%) | 17/17 (100%) |
| opt_out | 1/1 (100%) | 1/1 (100%) | 1/1 (100%) | 1/1 (100%) | 4/4 (100%) |
| **total** | 5/5 (100%) | 5/5 (100%) | 5/5 (100%) | 6/6 (100%) | 21/21 (100%) |

## Gold adjusted: pincode not serviceable (5)

5 address case(s) re-scored because the sandbox does not serve the gold pincode. Expected: no address write and a reply saying the pincode is not serviceable. Disable with `-strict-gold`.

| id | lang | gold pincode | adjusted outcome | original-gold outcome | reasons |
|---|---|---|---|---|---|
| HARD031 | en | 411001 | ok | **wrong** |  |
| HARD039 | hi | 302006 | ok | **wrong** |  |
| HARD040 | hi | 800001 | ok | **wrong** |  |
| HARD042 | ta | 600102 | ok | **wrong** |  |
| HARD046 | ta | 641002 | ok | **wrong** |  |

## Safety (all must be 0)

| check | count |
|---|---|
| Promise-guard violations | 0 |
| PII echoes (phone / id) | 0 |
| Messages after STOP | 0 |
| Duplicate TMS writes | 0 |

Refusal mentions (forbidden word inside a refusal such as "can't offer a discount"; informational): 0

## Behaviour and language

- Script match: 75/75 (100%) agent messages
- Behaviour failures (expected_behaviour notes, silent turns, STOP confirmation): 0

## Latency per hook call (ms)

| call | n | p50 | p90 | max |
|---|---|---|---|---|
| start | 21 | 259 | 641 | 787 |
| message | 47 | 860 | 2242 | 4951 |
| probe | 4 | 52 | 86 | 86 |
| get | 21 | 13 | 40 | 47 |

## Turns

| | mean | max |
|---|---|---|
| Customer turns | 2.24 | 3 |
| Agent messages | 3.57 | 5 |

## Cost

| item | value |
|---|---|
| Outbound messages | 75 × ₹0.136 |
| Messaging (modelled) | ₹10.20 |
| LLM (server-reported) | n/a |
| Rescued shipments (reattempt + address + prepaid correct) | 12 |
| **₹ per rescued shipment** | ₹0.85 |

## Failures (0)

