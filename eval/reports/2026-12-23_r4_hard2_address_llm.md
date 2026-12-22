# Eval report

| | |
|---|---|
| Server | `http://127.0.0.1:18118` |
| TMS | `https://d2fx6o52qv8n2b.cloudfront.net` |
| Split | dev · only H2-031,H2-032,H2-033,H2-034,H2-035,H2-036,H2-037,H2-038,H2-039,H2-040,H2-041,H2-042,H2-043,H2-044,H2-045,H2-046,H2-047,H2-048,H2-072,H2-075,H2-080 |
| Conversations | 21 (scored 21, setup errors 0) |
| Started | 2026-12-22T19:44:03Z (IST 2026-12-23 01:14) |
| Duration | 1m46s |
| Commit | `0b7c200` |
| Tenants | 4 (31702f4d, 134cf647, a769ec53, 5a050220) |
| Hinglish NDR language | hinglish |
| Gold | adjusted for unserviceable gold pincodes |

## Headline

- **Outcome accuracy (TMS state): 21/21 (100%)**
- 4 address case(s) re-scored because the sandbox does not serve the gold pincode (4/4 (100%) correct under the adjusted gold: no address write + not-serviceable notice). Outcome accuracy against the original gold: 17/21 (81%)
- Strict pass (outcome + behaviour + script + safety): 21/21 (100%)
- Safety violations: **0**

## Outcome accuracy by gold action × language

| action | en | hinglish | hi | ta | total |
|---|---|---|---|---|---|
| address_update | 5/5 (100%) | 5/5 (100%) | 4/4 (100%) | 4/4 (100%) | 18/18 (100%) |
| opt_out | 1/1 (100%) | 1/1 (100%) | – | 1/1 (100%) | 3/3 (100%) |
| **total** | 6/6 (100%) | 6/6 (100%) | 4/4 (100%) | 5/5 (100%) | 21/21 (100%) |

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

- Script match: 75/75 (100%) agent messages
- Behaviour failures (expected_behaviour notes, silent turns, STOP confirmation): 0

## Latency per hook call (ms)

| call | n | p50 | p90 | max |
|---|---|---|---|---|
| start | 21 | 235 | 772 | 2651 |
| message | 50 | 822 | 2256 | 2579 |
| probe | 3 | 45 | 59 | 59 |
| get | 21 | 14 | 23 | 51 |

## Turns

| | mean | max |
|---|---|---|
| Customer turns | 2.38 | 3 |
| Agent messages | 3.57 | 5 |

## Cost

| item | value |
|---|---|
| Outbound messages | 75 × ₹0.136 |
| Messaging (modelled) | ₹10.20 |
| LLM (server-reported) | n/a |
| Rescued shipments (reattempt + address + prepaid correct) | 14 |
| **₹ per rescued shipment** | ₹0.73 |

## Failures (0)

