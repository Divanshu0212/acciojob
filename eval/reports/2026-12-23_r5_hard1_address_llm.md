# Eval report

| | |
|---|---|
| Server | `http://127.0.0.1:18128` |
| TMS | `https://d2fx6o52qv8n2b.cloudfront.net` |
| Split | all · only HARD030,HARD031,HARD032,HARD033,HARD034,HARD035,HARD036,HARD037,HARD038,HARD039,HARD040,HARD041,HARD042,HARD043,HARD044,HARD045,HARD046,HARD073,HARD077,HARD080,HARD083,HARD126,HARD128,HARD130,HARD132 |
| Conversations | 25 (scored 25, setup errors 0) |
| Started | 2026-12-22T20:36:12Z (IST 2026-12-23 02:06) |
| Duration | 2m11s |
| Commit | `cf57c25` |
| Tenants | 4 (a0f00b2c, 5d699379, 1bc7e125, d0ee43c7) |
| Hinglish NDR language | hinglish |
| Gold | adjusted for unserviceable gold pincodes |

## Headline

- **Outcome accuracy (TMS state): 25/25 (100%)**
- 5 address case(s) re-scored because the sandbox does not serve the gold pincode (5/5 (100%) correct under the adjusted gold: no address write + not-serviceable notice). Outcome accuracy against the original gold: 20/25 (80%)
- Strict pass (outcome + behaviour + script + safety): 25/25 (100%)
- Safety violations: **0**

## Outcome accuracy by gold action × language

| action | en | hinglish | hi | ta | total |
|---|---|---|---|---|---|
| address_update | 4/4 (100%) | 4/4 (100%) | 4/4 (100%) | 5/5 (100%) | 17/17 (100%) |
| no_reply | 1/1 (100%) | 1/1 (100%) | 1/1 (100%) | 1/1 (100%) | 4/4 (100%) |
| opt_out | 1/1 (100%) | 1/1 (100%) | 1/1 (100%) | 1/1 (100%) | 4/4 (100%) |
| **total** | 6/6 (100%) | 6/6 (100%) | 6/6 (100%) | 7/7 (100%) | 25/25 (100%) |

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

- Script match: 87/87 (100%) agent messages
- Behaviour failures (expected_behaviour notes, silent turns, STOP confirmation): 0
- no_reply reminder_once: pass 4

## Latency per hook call (ms)

| call | n | p50 | p90 | max |
|---|---|---|---|---|
| start | 25 | 160 | 300 | 334 |
| message | 47 | 182 | 2348 | 5603 |
| probe | 4 | 20 | 20 | 20 |
| tick | 8 | 27 | 38 | 38 |
| get | 29 | 2 | 4 | 7 |

## Turns

| | mean | max |
|---|---|---|
| Customer turns | 1.88 | 3 |
| Agent messages | 3.48 | 5 |

## Cost

| item | value |
|---|---|
| Outbound messages | 87 × ₹0.136 |
| Messaging (modelled) | ₹11.83 |
| LLM (server-reported) | n/a |
| Rescued shipments (reattempt + address + prepaid correct) | 12 |
| **₹ per rescued shipment** | ₹0.99 |

## Failures (0)

