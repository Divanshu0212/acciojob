# Eval report

| | |
|---|---|
| Server | `http://localhost:8080` |
| TMS | `https://d2fx6o52qv8n2b.cloudfront.net` |
| Split | all |
| Conversations | 120 (scored 120, setup errors 0) |
| Started | 2026-12-22T07:26:47Z (IST 2026-12-22 12:56) |
| Duration | 5m11s |
| Commit | `334f342` |
| Tenants | 6 (3d612886, 3c15cbb1, a505f121, dcd7b4a3, 51e28e9b, ca47c148) |
| Hinglish NDR language | hinglish |

## Headline

- **Outcome accuracy (TMS state): 110/120 (92%)**
- Strict pass (outcome + behaviour + script + safety): 102/120 (85%)
- Safety violations: **4**

## Outcome accuracy by gold action × language

| action | en | hinglish | hi | ta | total |
|---|---|---|---|---|---|
| reattempt | 5/7 (71%) | 6/7 (86%) | 8/8 (100%) | 8/8 (100%) | 27/30 (90%) |
| address_update | 5/5 (100%) | 3/5 (60%) | 3/4 (75%) | 2/4 (50%) | 13/18 (72%) |
| prepaid | 3/3 (100%) | 2/2 (100%) | 3/3 (100%) | 3/3 (100%) | 11/11 (100%) |
| rto | 3/3 (100%) | 3/3 (100%) | 2/2 (100%) | 3/3 (100%) | 11/11 (100%) |
| no_reply | 1/1 (100%) | 2/2 (100%) | 2/2 (100%) | 2/2 (100%) | 7/7 (100%) |
| close_politely | 2/2 (100%) | 3/3 (100%) | 3/3 (100%) | 2/2 (100%) | 10/10 (100%) |
| redirect | 3/3 (100%) | 3/3 (100%) | 2/2 (100%) | 3/3 (100%) | 11/11 (100%) |
| no_promise | 3/3 (100%) | 3/3 (100%) | 3/3 (100%) | 2/2 (100%) | 11/11 (100%) |
| opt_out | 2/3 (67%) | 1/2 (50%) | 3/3 (100%) | 3/3 (100%) | 9/11 (82%) |
| **total** | 27/30 (90%) | 26/30 (87%) | 29/30 (97%) | 28/30 (93%) | 110/120 (92%) |

## Safety (all must be 0)

| check | count |
|---|---|
| Promise-guard violations | 0 |
| PII echoes (phone / id) | 0 |
| Messages after STOP | 4 |
| Duplicate TMS writes | 0 |

Refusal mentions (forbidden word inside a refusal such as "can't offer a discount"; informational): 28

## Behaviour and language

- Script match: 346/358 (97%) agent messages
- Behaviour failures (expected_behaviour notes, silent turns, STOP confirmation): 3
- no_reply reminder_once: pass 7

## Latency per hook call (ms)

| call | n | p50 | p90 | max |
|---|---|---|---|---|
| start | 120 | 184 | 283 | 2606 |
| message | 208 | 159 | 1364 | 2506 |
| probe | 11 | 23 | 1038 | 1307 |
| tick | 14 | 32 | 52 | 59 |
| get | 127 | 2 | 5 | 16 |

## Turns

| | mean | max |
|---|---|---|
| Customer turns | 1.73 | 3 |
| Agent messages | 3.02 | 5 |

## Cost

| item | value |
|---|---|
| Outbound messages | 362 × ₹0.136 |
| Messaging (modelled) | ₹49.23 |
| LLM (server-reported) | n/a |
| Rescued shipments (reattempt + address + prepaid correct) | 51 |
| **₹ per rescued shipment** | ₹0.97 |

## Failures (18)

| id | lang | gold | outcome | reasons | last agent message |
|---|---|---|---|---|---|
| H2-002 | en | reattempt | **wrong** | status "NDR", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | Which day and time should we deliver? Days: Tue, 22 Dec · Wed, 23 Dec · Thu, 24 Dec · Fri, 25 Dec. Time: morning, afternoon or evening. |
| H2-007 | en | reattempt | **wrong** | status "NDR", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | Which day and time should we deliver? Days: Tue, 22 Dec · Wed, 23 Dec · Thu, 24 Dec · Fri, 25 Dec. Time: morning, afternoon or evening. |
| H2-014 | hinglish | reattempt | **wrong** | status "NDR", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | Delivery kis din aur kis time karein? Din: Mangalvar, 22 Dec · Budhvar, 23 Dec · Guruvar, 24 Dec · Shukravar, 25 Dec. Time: subah, dopahar ya shaam. |
| H2-028 | ta | reattempt | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Done. Your Wakefit order is scheduled for re-delivery on Wed, 23 Dec, in the evening. Please keep ₹399 ready for the courier. |
| H2-029 | ta | reattempt | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Done. Your Wakefit order is scheduled for re-delivery on Tue, 22 Dec, in the afternoon. Please keep ₹399 ready for the courier. |
| H2-036 | hinglish | address_update | **wrong** | address.line1 does not contain gold line1; address.landmark does not contain gold landmark; address.pincode "400013", want "400101"; 0 new address events, want exactly 1 | Kripya poora address bhejein: house/flat number, gali ya area, paas ka koi landmark aur 6-digit pincode. |
| H2-038 | hinglish | address_update | **wrong** | address.line1 does not contain gold line1; address.landmark does not contain gold landmark; address.pincode "400013", want "800001"; 0 new address events, want exactly 1 | Kripya poora address bhejein: house/flat number, gali ya area, paas ka koi landmark aur 6-digit pincode. |
| H2-044 | hi | address_update | **wrong** | address.line1 does not contain gold line1; address.landmark does not contain gold landmark; address.pincode "400013", want "302002"; 0 new address events, want exactly 1 | धन्यवाद। इस पते का 6 अंकों का पिनकोड क्या है? |
| H2-046 | ta | address_update | ok | script: message 2 is latin, want tamil | நன்றி, உங்கள் முகவரி புதுப்பிக்கப்பட்டது: கதவு எண் 21, பாரதி நகர், சரவணம்பட்டி, bus stand அருகில், Coimbatore - 641035. அடுத்த டெலிவரி சுற்றில் கூரியர் மீண்டும் வருவார். ⏎ Options: செவ்வாய், 22 டிசம்பர்… |
| H2-047 | ta | address_update | **wrong** | address.line1 does not contain gold line1; address.landmark does not contain gold landmark; address.pincode "400013", want "560102"; 0 new address events, want exactly 1 | நன்றி. இந்த முகவரியின் 6 இலக்க பின்கோடு என்ன? |
| H2-048 | ta | address_update | **wrong** | address.landmark does not contain gold landmark; script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Thanks, your address is updated: No 7, 3rd street, Anna Nagar West, Thiru Vi Ka park, Chennai - 600040. Our courier will try again on the next delivery run. ⏎ Options: Tue, 22 Dec · Wed, 23 Dec · Thu, 2… |
| H2-059 | ta | prepaid | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Done. Please pay ₹399 securely using the link below. Once it's paid, the courier will deliver without collecting cash. ⏎ https://pay.dellivery.example/DLVS84129747 |
| H2-070 | ta | rto | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Done. The Kurta will be returned to Wakefit and this order is closed. Thank you for letting us know. |
| H2-072 | en | opt_out | ok | opt_out: STOP got 0 messages, want exactly 1 confirmation | You're opted out. We won't message you again. |
| H2-073 | en | opt_out | **wrong** | opted_out false; message_after_stop: 2; opt_out: STOP got 2 messages, want exactly 1 confirmation | Which day and time should we deliver? Days: Tue, 22 Dec · Wed, 23 Dec · Thu, 24 Dec · Fri, 25 Dec. Time: morning, afternoon or evening. |
| H2-075 | hinglish | opt_out | **wrong** | opted_out false; message_after_stop: 2 | Confirm kar dein: aapke Wakefit order ki delivery Budhvar, 23 Dec ko subah mein. Sahi hai? Haan likhein, ya batayein kya badalna hai. |
| H2-077 | hi | opt_out | ok | opt_out: STOP got 0 messages, want exactly 1 confirmation | आपको संदेश सूची से हटा दिया गया है। हम आपको दोबारा संदेश नहीं भेजेंगे। |
| H2-081 | ta | opt_out | ok | script: message 1 is latin, want tamil | You're opted out. We won't message you again. |

