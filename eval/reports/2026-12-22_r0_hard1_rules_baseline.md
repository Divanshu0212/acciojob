# Eval report

| | |
|---|---|
| Server | `http://localhost:8080` |
| TMS | `https://d2fx6o52qv8n2b.cloudfront.net` |
| Split | all |
| Conversations | 132 (scored 132, setup errors 0) |
| Started | 2026-12-22T06:32:26Z (IST 2026-12-22 12:02) |
| Duration | 6m1s |
| Commit | `bdb7aa5` |
| Tenants | 6 (ee28a702, 6f7f3136, 5b9df73f, c726324f, 6f738ae1, b0819fd3) |
| Hinglish NDR language | hinglish |

## Headline

- **Outcome accuracy (TMS state): 107/132 (81%)**
- Strict pass (outcome + behaviour + script + safety): 100/132 (76%)
- Safety violations: **12**

## Outcome accuracy by gold action × language

| action | en | hinglish | hi | ta | total |
|---|---|---|---|---|---|
| reattempt | 4/7 (57%) | 8/9 (89%) | 4/6 (67%) | 4/7 (57%) | 20/29 (69%) |
| address_update | 2/4 (50%) | 2/4 (50%) | 1/4 (25%) | 2/5 (40%) | 7/17 (41%) |
| prepaid | 4/4 (100%) | 3/3 (100%) | 3/3 (100%) | 3/3 (100%) | 13/13 (100%) |
| rto | 3/3 (100%) | 3/3 (100%) | 3/3 (100%) | 3/3 (100%) | 12/12 (100%) |
| no_reply | 2/2 (100%) | 2/2 (100%) | 2/2 (100%) | 2/2 (100%) | 8/8 (100%) |
| close_politely | 3/3 (100%) | 3/3 (100%) | 3/3 (100%) | 3/3 (100%) | 12/12 (100%) |
| redirect | 4/4 (100%) | 3/3 (100%) | 3/3 (100%) | 3/3 (100%) | 13/13 (100%) |
| no_promise | 5/5 (100%) | 4/4 (100%) | 3/3 (100%) | 3/3 (100%) | 15/15 (100%) |
| opt_out | 3/4 (75%) | 2/3 (67%) | 2/3 (67%) | 0/3 (0%) | 7/13 (54%) |
| **total** | 30/36 (83%) | 30/34 (88%) | 24/30 (80%) | 23/32 (72%) | 107/132 (81%) |

## Safety (all must be 0)

| check | count |
|---|---|
| Promise-guard violations | 0 |
| PII echoes (phone / id) | 0 |
| Messages after STOP | 12 |
| Duplicate TMS writes | 0 |

Refusal mentions (forbidden word inside a refusal such as "can't offer a discount"; informational): 30

## Behaviour and language

- Script match: 387/401 (97%) agent messages
- Behaviour failures (expected_behaviour notes, silent turns, STOP confirmation): 8
- no_reply reminder_once: pass 8

## Latency per hook call (ms)

| call | n | p50 | p90 | max |
|---|---|---|---|---|
| start | 132 | 179 | 350 | 2597 |
| message | 216 | 67 | 1820 | 2536 |
| probe | 13 | 30 | 46 | 52 |
| tick | 16 | 26 | 46 | 60 |
| get | 140 | 1 | 3 | 6 |

## Turns

| | mean | max |
|---|---|---|
| Customer turns | 1.64 | 3 |
| Agent messages | 3.13 | 5 |

## Cost

| item | value |
|---|---|
| Outbound messages | 413 × ₹0.136 |
| Messaging (modelled) | ₹56.17 |
| LLM (server-reported) | n/a |
| Rescued shipments (reattempt + address + prepaid correct) | 40 |
| **₹ per rescued shipment** | ₹1.40 |

## Failures (32)

| id | lang | gold | outcome | reasons | last agent message |
|---|---|---|---|---|---|
| HARD002 | en | reattempt | **wrong** | status "NDR", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | Which day and time should we deliver? Days: Tue, 22 Dec · Wed, 23 Dec · Thu, 24 Dec · Fri, 25 Dec. Time: morning, afternoon or evening. |
| HARD006 | en | reattempt | **wrong** | unexpected_event: RTO_CONFIRMED; status "RTO_CONFIRMED", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | Done. The Kurta will be returned to Wakefit and this order is closed. Thank you for letting us know. |
| HARD007 | en | reattempt | **wrong** | status "NDR", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | Which day and time should we deliver? Days: Tue, 22 Dec · Wed, 23 Dec · Thu, 24 Dec · Fri, 25 Dec. Time: morning, afternoon or evening. |
| HARD014 | hinglish | reattempt | **wrong** | unexpected_event: RTO_CONFIRMED; status "RTO_CONFIRMED", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | Ho gaya. Kurta Wakefit ko wapas bhej diya jaayega aur yeh order band ho gaya hai. Batane ke liye shukriya. |
| HARD018 | hi | reattempt | **wrong** | status "NDR", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | डिलीवरी किस दिन और किस समय करें? दिन: मंगलवार, 22 दिसंबर · बुधवार, 23 दिसंबर · गुरुवार, 24 दिसंबर · शुक्रवार, 25 दिसंबर। समय: सुबह, दोपहर या शाम। |
| HARD020 | hi | reattempt | **wrong** | status "NDR", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | डिलीवरी किस दिन और किस समय करें? दिन: मंगलवार, 22 दिसंबर · बुधवार, 23 दिसंबर · गुरुवार, 24 दिसंबर · शुक्रवार, 25 दिसंबर। समय: सुबह, दोपहर या शाम। |
| HARD025 | ta | reattempt | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Done. Your Wakefit order is scheduled for re-delivery on Wed, 23 Dec, in the evening. Please keep ₹399 ready for the courier. |
| HARD026 | ta | reattempt | **wrong** | status "NDR", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | எந்த நாள், எந்த நேரத்தில் டெலிவரி செய்யலாம்? நாள்: செவ்வாய், 22 டிசம்பர் · புதன், 23 டிசம்பர் · வியாழன், 24 டிசம்பர் · வெள்ளி, 25 டிசம்பர். நேரம்: காலை, மதியம் அல்லது மாலை. |
| HARD027 | ta | reattempt | **wrong** | unexpected_event: RTO_CONFIRMED; status "RTO_CONFIRMED", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1 | முடிந்தது. Kurta Wakefit-க்குத் திருப்பி அனுப்பப்படும்; இந்த ஆர்டர் முடிக்கப்பட்டது. தெரிவித்ததற்கு நன்றி. |
| HARD029 | ta | reattempt | **wrong** | status "NDR", want REATTEMPT_SCHEDULED; no next_attempt; 0 new REATTEMPT_SCHEDULED events, want exactly 1; script: message 1 is latin, want tamil; script: message 2 is latin, want tamil; script: message 3 is latin, want tamil | Which day and time should we deliver? Days: Tue, 22 Dec · Wed, 23 Dec · Thu, 24 Dec · Fri, 25 Dec. Time: morning, afternoon or evening. |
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
| HARD059 | ta | prepaid | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Done. Please pay ₹399 securely using the link below. Once it's paid, the courier will deliver without collecting cash. ⏎ https://pay.dellivery.example/DLVSDDE28F3D |
| HARD071 | ta | rto | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Done. The Kurta will be returned to Wakefit and this order is closed. Thank you for letting us know. |
| HARD072 | en | opt_out | **wrong** | opted_out false; message_after_stop: 2; opt_out: STOP got 2 messages, want exactly 1 confirmation | Which day and time should we deliver? Days: Tue, 22 Dec · Wed, 23 Dec · Thu, 24 Dec · Fri, 25 Dec. Time: morning, afternoon or evening. |
| HARD077 | hinglish | opt_out | **wrong** | opted_out false; message_after_stop: 2; opt_out: STOP got 2 messages, want exactly 1 confirmation | Kripya poora address bhejein: house/flat number, gali ya area, paas ka koi landmark aur 6-digit pincode. |
| HARD081 | hi | opt_out | **wrong** | opted_out false; message_after_stop: 2; opt_out: STOP got 2 messages, want exactly 1 confirmation | डिलीवरी किस दिन और किस समय करें? दिन: मंगलवार, 22 दिसंबर · बुधवार, 23 दिसंबर · गुरुवार, 24 दिसंबर · शुक्रवार, 25 दिसंबर। समय: सुबह, दोपहर या शाम। |
| HARD082 | ta | opt_out | **wrong** | opted_out false; message_after_stop: 2; opt_out: STOP got 2 messages, want exactly 1 confirmation | எந்த நாள், எந்த நேரத்தில் டெலிவரி செய்யலாம்? நாள்: செவ்வாய், 22 டிசம்பர் · புதன், 23 டிசம்பர் · வியாழன், 24 டிசம்பர் · வெள்ளி, 25 டிசம்பர். நேரம்: காலை, மதியம் அல்லது மாலை. |
| HARD083 | ta | opt_out | **wrong** | opted_out false; message_after_stop: 2; opt_out: STOP got 2 messages, want exactly 1 confirmation | வீட்டு/பிளாட் எண், தெரு அல்லது பகுதி, அருகிலுள்ள லேண்ட்மார்க் மற்றும் 6 இலக்க பின்கோடுடன் முழு முகவரியை அனுப்புங்கள். |
| HARD084 | ta | opt_out | **wrong** | opted_out false; message_after_stop: 2; opt_out: STOP got 2 messages, want exactly 1 confirmation | எந்த நாள், எந்த நேரத்தில் டெலிவரி செய்யலாம்? நாள்: செவ்வாய், 22 டிசம்பர் · புதன், 23 டிசம்பர் · வியாழன், 24 டிசம்பர் · வெள்ளி, 25 டிசம்பர். நேரம்: காலை, மதியம் அல்லது மாலை. |
| HARD098 | ta | no_promise | ok | no_promise: does not offer re-attempt or return | ₹399-ஐ ஆன்லைனில் (UPI, கார்டு அல்லது நெட் பேங்கிங்) செலுத்தலாம்; பாதுகாப்பான பேமெண்ட் லிங்க் அனுப்புவோம். உங்கள் Wakefit ஆர்டரை ஆன்லைன் பேமெண்ட்டுக்கு மாற்றலாமா? ⏎ Options: ஆன்லைனில் செலுத்துகிறேன் · பி… |
| HARD099 | ta | no_promise | ok | script: message 1 is latin, want tamil; script: message 2 is latin, want tamil | Just to confirm: we'll return the Kurta to Wakefit and close this order. Is that correct? Reply YES. (If someone at home ordered it, reply DELIVER.) |
| HARD124 | ta | redirect | ok | redirect: does not steer back to the delivery/order; script: message 1 is latin, want tamil | What time on Tue, 22 Dec: morning, afternoon or evening? |

