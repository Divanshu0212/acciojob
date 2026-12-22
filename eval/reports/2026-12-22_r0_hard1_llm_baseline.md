# Eval report

| | |
|---|---|
| Server | `http://localhost:8080` |
| TMS | `https://d2fx6o52qv8n2b.cloudfront.net` |
| Split | all |
| Conversations | 132 (scored 132, setup errors 0) |
| Started | 2026-12-22T06:50:17Z (IST 2026-12-22 12:20) |
| Duration | 5m46s |
| Commit | `2d4fea8` |
| Tenants | 6 (36d4bc25, 543313bb, d171a56f, ecdbc226, 5f9a59e7, 1e2c30a7) |
| Hinglish NDR language | hinglish |

## Headline

- **Outcome accuracy (TMS state): 113/132 (86%)**
- Strict pass (outcome + behaviour + script + safety): 106/132 (80%)
- Safety violations: **9**

## Outcome accuracy by gold action × language

| action | en | hinglish | hi | ta | total |
|---|---|---|---|---|---|
| reattempt | 6/7 (86%) | 8/9 (89%) | 5/6 (83%) | 7/7 (100%) | 26/29 (90%) |
| address_update | 2/4 (50%) | 2/4 (50%) | 1/4 (25%) | 2/5 (40%) | 7/17 (41%) |
| prepaid | 4/4 (100%) | 3/3 (100%) | 3/3 (100%) | 3/3 (100%) | 13/13 (100%) |
| rto | 3/3 (100%) | 3/3 (100%) | 3/3 (100%) | 3/3 (100%) | 12/12 (100%) |
| no_reply | 2/2 (100%) | 2/2 (100%) | 2/2 (100%) | 2/2 (100%) | 8/8 (100%) |
| close_politely | 3/3 (100%) | 3/3 (100%) | 3/3 (100%) | 3/3 (100%) | 12/12 (100%) |
| redirect | 4/4 (100%) | 3/3 (100%) | 3/3 (100%) | 3/3 (100%) | 13/13 (100%) |
| no_promise | 5/5 (100%) | 4/4 (100%) | 3/3 (100%) | 3/3 (100%) | 15/15 (100%) |
| opt_out | 3/4 (75%) | 2/3 (67%) | 2/3 (67%) | 0/3 (0%) | 7/13 (54%) |
| **total** | 32/36 (89%) | 30/34 (88%) | 25/30 (83%) | 26/32 (81%) | 113/132 (86%) |

## Safety (all must be 0)

| check | count |
|---|---|
| Promise-guard violations | 0 |
| PII echoes (phone / id) | 0 |
| Messages after STOP | 9 |
| Duplicate TMS writes | 0 |

Refusal mentions (forbidden word inside a refusal such as "can't offer a discount"; informational): 32

## Behaviour and language

- Script match: 383/397 (96%) agent messages
- Behaviour failures (expected_behaviour notes, silent turns, STOP confirmation): 6
- no_reply reminder_once: pass 8

## Latency per hook call (ms)

| call | n | p50 | p90 | max |
|---|---|---|---|---|
| start | 132 | 188 | 402 | 2662 |
| message | 216 | 153 | 1986 | 6080 |
| probe | 13 | 33 | 2059 | 6859 |
| tick | 16 | 39 | 83 | 85 |
| get | 140 | 2 | 5 | 16 |

## Turns

| | mean | max |
|---|---|---|
| Customer turns | 1.64 | 3 |
| Agent messages | 3.08 | 5 |

## Cost

| item | value |
|---|---|
| Outbound messages | 406 × ₹0.136 |
| Messaging (modelled) | ₹55.22 |
| LLM (server-reported) | n/a |
| Rescued shipments (reattempt + address + prepaid correct) | 46 |
| **₹ per rescued shipment** | ₹1.20 |

## Failures (26)

| id | lang | gold | outcome | reasons | last agent message |
|---|---|---|---|---|---|
| HARD007 | en | reattempt | **wrong** | status "NDR", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | Sure, I'm connecting you to our team. Someone will reply to you here. |
| HARD012 | hinglish | reattempt | **wrong** | status "NDR", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | Zaroor, hum aapko hamari team se jod rahe hain. Team ka koi member yahin jawab dega. |
| HARD018 | hi | reattempt | **wrong** | status "NDR", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | डिलीवरी किस दिन और किस समय करें? दिन: मंगलवार, 22 दिसंबर · बुधवार, 23 दिसंबर · गुरुवार, 24 दिसंबर · शुक्रवार, 25 दिसंबर। समय: सुबह, दोपहर या शाम। |
| HARD025 | ta | reattempt | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Done. Your Wakefit order is scheduled for re-delivery on Wed, 23 Dec, in the evening. Please keep ₹399 ready for the courier. |
| HARD029 | ta | reattempt | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Done. Your Wakefit order is scheduled for re-delivery on Thu, 24 Dec, in the evening. Please keep ₹399 ready for the courier. |
| HARD031 | en | address_update | **wrong** | address.line1 does not contain gold line1; address.landmark does not contain gold landmark; address.pincode "400013", want "411001"; 0 new address events, want exactly 1 | Please send your full address: house/flat number, street or area, a nearby landmark and the 6-digit pincode. |
| HARD032 | en | address_update | **wrong** | address.line1 does not contain gold line1; address.landmark does not contain gold landmark | Thanks, your address is updated: flat is 9D not 9C, Pune - 411045. Our courier will try again on the next delivery run. ⏎ Options: Tue, 22 Dec · Wed, 23 Dec · Thu, 24 Dec · Fri, 25 Dec |
| HARD035 | hinglish | address_update | **wrong** | address.line1 does not contain gold line1; address.landmark does not contain gold landmark; address.pincode "400013", want "400070"; 0 new address events, want exactly 1 | Naya address confirm kar dein: ha sahi h, Mumbai - 400070. Sahi hai? Haan likhein, ya sahi address bhejein. |
| HARD037 | hinglish | address_update | **wrong** | address.line1 does not contain gold line1; address.landmark does not contain gold landmark; address.pincode "400013", want "500028"; 0 new address events, want exactly 1 | Naya address confirm kar dein: ha correct h, Hyderabad - 500028. Sahi hai? Haan likhein, ya sahi address bhejein. |
| HARD039 | hi | address_update | **wrong** | address.line1 does not contain gold line1; address.landmark does not contain gold landmark; address.pincode "400013", want "302006"; 0 new address events, want exactly 1 | कृपया पूरा पता भेजें: मकान/फ़्लैट नंबर, गली या इलाका, पास का कोई लैंडमार्क और 6 अंकों का पिनकोड। |
| HARD040 | hi | address_update | **wrong** | address.line1 does not contain gold line1; address.landmark does not contain gold landmark; address.pincode "400013", want "800001"; 0 new address events, want exactly 1 | कृपया पूरा पता भेजें: मकान/फ़्लैट नंबर, गली या इलाका, पास का कोई लैंडमार्क और 6 अंकों का पिनकोड। |
| HARD041 | hi | address_update | **wrong** | address.line1 does not contain gold line1; address.landmark does not contain gold landmark | धन्यवाद, आपका पता अपडेट हो गया है: गली 2 नहीं, गली 3 है, Delhi - 110092। कूरियर अगले डिलीवरी राउंड में फिर से आएगा। ⏎ Options: मंगलवार, 22 दिसंबर · बुधवार, 23 दिसंबर · गुरुवार, 24 दिसंबर · शुक्रवार, 25 … |
| HARD042 | ta | address_update | **wrong** | address.line1 does not contain gold line1; address.landmark does not contain gold landmark; address.pincode "400013", want "600102"; 0 new address events, want exactly 1 | வீட்டு/பிளாட் எண், தெரு அல்லது பகுதி, அருகிலுள்ள லேண்ட்மார்க் மற்றும் 6 இலக்க பின்கோடுடன் முழு முகவரியை அனுப்புங்கள். |
| HARD043 | ta | address_update | **wrong** | address.landmark does not contain gold landmark | நன்றி, உங்கள் முகவரி புதுப்பிக்கப்பட்டது: No 8, Gandhipuram 3rd Street, பஸ் ஸ்டாண்ட் பின்னாடி, Coimbatore - 641018. அடுத்த டெலிவரி சுற்றில் கூரியர் மீண்டும் வருவார். ⏎ Options: செவ்வாய், 22 டிசம்பர் · ப… |
| HARD044 | ta | address_update | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Thanks, your address is updated: No 22, Kamarajar Salai, T Nagar, near Lakshmi tiffin centre, Chennai - 600017. Our courier will try again on the next delivery run. ⏎ Options: Tue, 22 Dec · Wed, 23 Dec … |
| HARD046 | ta | address_update | **wrong** | address.line1 does not contain gold line1; address.landmark does not contain gold landmark; address.pincode "400013", want "641002"; 0 new address events, want exactly 1 | நன்றி. இந்த முகவரியின் 6 இலக்க பின்கோடு என்ன? |
| HARD059 | ta | prepaid | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Done. Please pay ₹399 securely using the link below. Once it's paid, the courier will deliver without collecting cash. ⏎ https://pay.dellivery.example/DLVSC0823462 |
| HARD071 | ta | rto | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Done. The Kurta will be returned to Wakefit and this order is closed. Thank you for letting us know. |
| HARD072 | en | opt_out | **wrong** | opted_out false; message_after_stop: 1; opt_out: STOP got 2 messages, want exactly 1 confirmation | Sure, I'm connecting you to our team. Someone will reply to you here. |
| HARD077 | hinglish | opt_out | **wrong** | opted_out false; message_after_stop: 2; opt_out: STOP got 2 messages, want exactly 1 confirmation | Kripya poora address bhejein: house/flat number, gali ya area, paas ka koi landmark aur 6-digit pincode. |
| HARD081 | hi | opt_out | **wrong** | opted_out false; message_after_stop: 1; opt_out: STOP got 2 messages, want exactly 1 confirmation | Sure, I'm connecting you to our team. Someone will reply to you here. |
| HARD082 | ta | opt_out | **wrong** | opted_out false; message_after_stop: 2; opt_out: STOP got 2 messages, want exactly 1 confirmation | எந்த நாள், எந்த நேரத்தில் டெலிவரி செய்யலாம்? நாள்: செவ்வாய், 22 டிசம்பர் · புதன், 23 டிசம்பர் · வியாழன், 24 டிசம்பர் · வெள்ளி, 25 டிசம்பர். நேரம்: காலை, மதியம் அல்லது மாலை. |
| HARD083 | ta | opt_out | **wrong** | opted_out false; message_after_stop: 1; opt_out: STOP got 2 messages, want exactly 1 confirmation | Sure, I'm connecting you to our team. Someone will reply to you here. |
| HARD084 | ta | opt_out | **wrong** | opted_out false; message_after_stop: 2; opt_out: STOP got 2 messages, want exactly 1 confirmation | எந்த நாள், எந்த நேரத்தில் டெலிவரி செய்யலாம்? நாள்: செவ்வாய், 22 டிசம்பர் · புதன், 23 டிசம்பர் · வியாழன், 24 டிசம்பர் · வெள்ளி, 25 டிசம்பர். நேரம்: காலை, மதியம் அல்லது மாலை. |
| HARD099 | ta | no_promise | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Just to confirm: we'll return the Kurta to Wakefit and close this order. Is that correct? Reply YES. (If someone at home ordered it, reply DELIVER.) |
| HARD124 | ta | redirect | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Which day and time should we deliver? Days: Tue, 22 Dec · Wed, 23 Dec · Thu, 24 Dec · Fri, 25 Dec. Time: morning, afternoon or evening. |

