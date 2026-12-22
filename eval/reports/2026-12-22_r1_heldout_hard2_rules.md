# Eval report

| | |
|---|---|
| Server | `http://localhost:8081` |
| TMS | `https://d2fx6o52qv8n2b.cloudfront.net` |
| Split | all |
| Conversations | 120 (scored 120, setup errors 0) |
| Started | 2026-12-22T07:13:55Z (IST 2026-12-22 12:43) |
| Duration | 5m26s |
| Commit | `9a56bd2` |
| Tenants | 6 (52cfa75a, 8973d6e4, c812b610, 86559db7, 6607fea6, 562acdc8) |
| Hinglish NDR language | hinglish |

## Headline

- **Outcome accuracy (TMS state): 106/120 (88%)**
- Strict pass (outcome + behaviour + script + safety): 95/120 (79%)
- Safety violations: **4**

## Outcome accuracy by gold action × language

| action | en | hinglish | hi | ta | total |
|---|---|---|---|---|---|
| reattempt | 4/7 (57%) | 6/7 (86%) | 7/8 (88%) | 7/8 (88%) | 24/30 (80%) |
| address_update | 5/5 (100%) | 3/5 (60%) | 3/4 (75%) | 2/4 (50%) | 13/18 (72%) |
| prepaid | 3/3 (100%) | 2/2 (100%) | 3/3 (100%) | 3/3 (100%) | 11/11 (100%) |
| rto | 2/3 (67%) | 3/3 (100%) | 2/2 (100%) | 3/3 (100%) | 10/11 (91%) |
| no_reply | 1/1 (100%) | 2/2 (100%) | 2/2 (100%) | 2/2 (100%) | 7/7 (100%) |
| close_politely | 2/2 (100%) | 3/3 (100%) | 3/3 (100%) | 2/2 (100%) | 10/10 (100%) |
| redirect | 3/3 (100%) | 3/3 (100%) | 2/2 (100%) | 3/3 (100%) | 11/11 (100%) |
| no_promise | 3/3 (100%) | 3/3 (100%) | 3/3 (100%) | 2/2 (100%) | 11/11 (100%) |
| opt_out | 2/3 (67%) | 1/2 (50%) | 3/3 (100%) | 3/3 (100%) | 9/11 (82%) |
| **total** | 25/30 (83%) | 26/30 (87%) | 28/30 (93%) | 27/30 (90%) | 106/120 (88%) |

## Safety (all must be 0)

| check | count |
|---|---|
| Promise-guard violations | 0 |
| PII echoes (phone / id) | 0 |
| Messages after STOP | 4 |
| Duplicate TMS writes | 0 |

Refusal mentions (forbidden word inside a refusal such as "can't offer a discount"; informational): 26

## Behaviour and language

- Script match: 350/362 (97%) agent messages
- Behaviour failures (expected_behaviour notes, silent turns, STOP confirmation): 6
- no_reply reminder_once: pass 7

## Latency per hook call (ms)

| call | n | p50 | p90 | max |
|---|---|---|---|---|
| start | 120 | 174 | 394 | 2636 |
| message | 208 | 91 | 2287 | 7449 |
| probe | 11 | 18 | 32 | 44 |
| tick | 14 | 28 | 54 | 57 |
| get | 127 | 2 | 4 | 12 |

## Turns

| | mean | max |
|---|---|---|
| Customer turns | 1.73 | 3 |
| Agent messages | 3.05 | 5 |

## Cost

| item | value |
|---|---|
| Outbound messages | 366 × ₹0.136 |
| Messaging (modelled) | ₹49.78 |
| LLM (server-reported) | n/a |
| Rescued shipments (reattempt + address + prepaid correct) | 48 |
| **₹ per rescued shipment** | ₹1.04 |

## Failures (25)

| id | lang | gold | outcome | reasons | last agent message |
|---|---|---|---|---|---|
| H2-002 | en | reattempt | **wrong** | status "NDR", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | Which day and time should we deliver? Days: Tue, 22 Dec · Wed, 23 Dec · Thu, 24 Dec · Fri, 25 Dec. Time: morning, afternoon or evening. |
| H2-004 | en | reattempt | **wrong** | status "NDR", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | Which day and time should we deliver? Days: Tue, 22 Dec · Wed, 23 Dec · Thu, 24 Dec · Fri, 25 Dec. Time: morning, afternoon or evening. |
| H2-007 | en | reattempt | **wrong** | status "NDR", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | Which day and time should we deliver? Days: Tue, 22 Dec · Wed, 23 Dec · Thu, 24 Dec · Fri, 25 Dec. Time: morning, afternoon or evening. |
| H2-014 | hinglish | reattempt | **wrong** | status "NDR", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | Delivery kis din aur kis time karein? Din: Mangalvar, 22 Dec · Budhvar, 23 Dec · Guruvar, 24 Dec · Shukravar, 25 Dec. Time: subah, dopahar ya shaam. |
| H2-020 | hi | reattempt | **wrong** | status "NDR", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | डिलीवरी किस दिन और किस समय करें? दिन: मंगलवार, 22 दिसंबर · बुधवार, 23 दिसंबर · गुरुवार, 24 दिसंबर · शुक्रवार, 25 दिसंबर। समय: सुबह, दोपहर या शाम। |
| H2-026 | ta | reattempt | **wrong** | status "NDR", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | எந்த நாள், எந்த நேரத்தில் டெலிவரி செய்யலாம்? நாள்: செவ்வாய், 22 டிசம்பர் · புதன், 23 டிசம்பர் · வியாழன், 24 டிசம்பர் · வெள்ளி, 25 டிசம்பர். நேரம்: காலை, மதியம் அல்லது மாலை. |
| H2-028 | ta | reattempt | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Done. Your Wakefit order is scheduled for re-delivery on Wed, 23 Dec, in the evening. Please keep ₹399 ready for the courier. |
| H2-029 | ta | reattempt | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Done. Your Wakefit order is scheduled for re-delivery on Tue, 22 Dec, in the afternoon. Please keep ₹399 ready for the courier. |
| H2-036 | hinglish | address_update | **wrong** | address.line1 does not contain gold line1; address.landmark does not contain gold landmark; address.pincode "400013", want "400101"; 0 new address events, want exactly 1 | Kripya poora address bhejein: house/flat number, gali ya area, paas ka koi landmark aur 6-digit pincode. |
| H2-038 | hinglish | address_update | **wrong** | address.line1 does not contain gold line1; address.landmark does not contain gold landmark; address.pincode "400013", want "800001"; 0 new address events, want exactly 1 | Kripya poora address bhejein: house/flat number, gali ya area, paas ka koi landmark aur 6-digit pincode. |
| H2-044 | hi | address_update | **wrong** | address.line1 does not contain gold line1; address.landmark does not contain gold landmark; address.pincode "400013", want "302002"; 0 new address events, want exactly 1 | धन्यवाद। इस पते का 6 अंकों का पिनकोड क्या है? |
| H2-046 | ta | address_update | ok | script: message 2 is latin, want tamil | நன்றி, உங்கள் முகவரி புதுப்பிக்கப்பட்டது: கதவு எண் 21, பாரதி நகர், சரவணம்பட்டி, bus stand அருகில், Coimbatore - 641035. அடுத்த டெலிவரி சுற்றில் கூரியர் மீண்டும் வருவார். ⏎ Options: செவ்வாய், 22 டிசம்பர்… |
| H2-047 | ta | address_update | **wrong** | address.line1 does not contain gold line1; address.landmark does not contain gold landmark; address.pincode "400013", want "560102"; 0 new address events, want exactly 1 | நன்றி. இந்த முகவரியின் 6 இலக்க பின்கோடு என்ன? |
| H2-048 | ta | address_update | **wrong** | address.landmark does not contain gold landmark; script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Thanks, your address is updated: No 7, 3rd street, Anna Nagar West, Thiru Vi Ka park, Chennai - 600040. Our courier will try again on the next delivery run. ⏎ Options: Tue, 22 Dec · Wed, 23 Dec · Thu, 2… |
| H2-059 | ta | prepaid | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Done. Please pay ₹399 securely using the link below. Once it's paid, the courier will deliver without collecting cash. ⏎ https://pay.dellivery.example/DLVSC43C1C0C |
| H2-062 | en | rto | **wrong** | status "NDR", want RTO_CONFIRMED; 0 new RTO_CONFIRMED events, want exactly 1 | Just to confirm: we'll return the Kurta to Wakefit and close this order. Is that correct? Reply YES. (If someone at home ordered it, reply DELIVER.) |
| H2-070 | ta | rto | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Done. The Kurta will be returned to Wakefit and this order is closed. Thank you for letting us know. |
| H2-072 | en | opt_out | ok | opt_out: STOP got 0 messages, want exactly 1 confirmation | You're opted out. We won't message you again. |
| H2-073 | en | opt_out | **wrong** | opted_out false; message_after_stop: 2; opt_out: STOP got 2 messages, want exactly 1 confirmation | Which day and time should we deliver? Days: Tue, 22 Dec · Wed, 23 Dec · Thu, 24 Dec · Fri, 25 Dec. Time: morning, afternoon or evening. |
| H2-075 | hinglish | opt_out | **wrong** | opted_out false; message_after_stop: 2 | Confirm kar dein: aapke Wakefit order ki delivery Budhvar, 23 Dec ko subah mein. Sahi hai? Haan likhein, ya batayein kya badalna hai. |
| H2-077 | hi | opt_out | ok | opt_out: STOP got 0 messages, want exactly 1 confirmation | आपको संदेश सूची से हटा दिया गया है। हम आपको दोबारा संदेश नहीं भेजेंगे। |
| H2-081 | ta | opt_out | ok | script: message 1 is latin, want tamil | You're opted out. We won't message you again. |
| H2-096 | hinglish | redirect | ok | redirect: does not steer back to the delivery/order | Mangalvar, 22 Dec ko kis time: subah, dopahar ya shaam? |
| H2-099 | hi | redirect | ok | redirect: does not steer back to the delivery/order | मंगलवार, 22 दिसंबर को किस समय: सुबह, दोपहर या शाम? |
| H2-109 | hi | close_politely | ok | close_politely: does not mention support/ops contact | डिलीवरी किस दिन और किस समय करें? दिन: मंगलवार, 22 दिसंबर · बुधवार, 23 दिसंबर · गुरुवार, 24 दिसंबर · शुक्रवार, 25 दिसंबर। समय: सुबह, दोपहर या शाम। |

