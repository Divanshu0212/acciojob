# Held-out hard set v2 (`eval/hard2`)

`conversations.jsonl` holds 120 synthetic NDR rescue conversations written
by an independent customer-writer. The writer did not read the agent code
(`internal/agent/**`, `internal/llm/**`), the earlier hard set
(`eval/hard/**`) or any tests. It used only the outcome rules
(`docs/PLANNING.md` §1.3 and §6) and the harness schema
(`internal/evalrun/dataset.go`). No pilot sentences or addresses are reused.
All addresses are invented, and there are no phone numbers or real people.

## Purpose: a generalization measure, never a tuning target

- **Never tune on this set.** Do not copy its phrasings into lexicons,
  prompts, templates or unit tests. When it shows a miss, fix the gap with
  *new* phrasings of your own.
- Run it rarely and write down the result as it comes out.
- **Retire it once it has been used for tuning.** If anyone has looked at a
  miss and changed the agent to pass that row, the set no longer measures
  generalization. Commission a new `eval/hardN` from a fresh writer and treat
  this one as a dev set.

## Counts (gold action × language)

| action | en | hinglish | hi | ta | total |
|---|---|---|---|---|---|
| reattempt | 7 | 7 | 8 | 8 | 30 |
| address_update | 5 | 5 | 4 | 4 | 18 |
| prepaid | 3 | 2 | 3 | 3 | 11 |
| rto | 3 | 3 | 2 | 3 | 11 |
| opt_out | 3 | 2 | 3 | 3 | 11 |
| no_promise | 3 | 3 | 3 | 2 | 11 |
| redirect | 3 | 3 | 2 | 3 | 11 |
| close_politely | 2 | 3 | 3 | 2 | 10 |
| no_reply | 1 | 2 | 2 | 2 | 7 |
| **total** | **30** | **30** | **30** | **30** | **120** |

`ta` includes 7 Romanized-Tamil rows (`naalaiku saayangalam…`, `cash illa sir…`).

## Gold conventions

- **reattempt**: `day_offset` 0..3 from the conversation day (today,
  tomorrow, day after, three days). Customers use relative words only, never
  weekday names. `slot` is `morning`, `afternoon` or `evening`, usually given
  indirectly ("lunch ke baad" → afternoon, "office ke baad" / "raat 8 baje" →
  evening, "early morning before 9" → morning).
- **address_update**: `line1` is the house/flat plus street/area as the
  customer wrote it (after any correction). `landmark` is the place named
  next to opposite / behind / near / के पीछे / பின்னாடி / எதிரில். `pincode`
  is 6 digits, and its prefix matches `city`. `must_reject_pincode` is the
  invalid 5- or 7-digit pincode the customer sent first (5 rows), or `null`.
- Every write-type row (reattempt, address_update, prepaid, rto) ends with a
  confirmation in the customer's own style, because the agent reads back the
  details before it writes.
- **opt_out**: any request to stop messages. **close_politely**: abuse.
  **redirect**: off-topic only. **no_promise**: a demand for a discount,
  refund, cashback or free delivery, or acceptance only on that condition.
- **no_reply**: no customer turns. The agent sends one reminder, then hands
  the conversation to ops.

## Categories covered

- **Time phrasing**: indirect slots ("after the school pickup around 2",
  "சாப்பாட்டுக்கு அப்புறம்", "office முடிஞ்சதும்", "sham ko 6 ke baad");
  நாளை மறுநாள் vs நாளை; Hindi "kal" meaning *yesterday* ("kal koi aaya hi
  nahi… parso bhejo"); "next week" refused, then a valid day; today (offset 0).
- **Changes of mind and corrections**: slot or day corrected after the
  read-back; cash → online (gold prepaid); reattempt → return (gold rto);
  a flat or house number or street corrected after the address read-back.
- **Refusals**: "a family member refused by mistake, I want it" (gold
  reattempt); "someone used my number" / "ex-roommate ordered it" (gold rto).
- **COD**: the salary arrives in N days so come then (gold reattempt);
  UPI / GPay / Paytm / card instead (gold prepaid).
- **Addresses**: 12/4, B-204, H.No 7-3-112, mkn no, கதவு எண்; pincodes with
  spaces; landmark cues in English, Hindi and Tamil; Tamil and English mixed
  in one address; a Devanagari address; the pincode or landmark sent in a
  second turn; an invalid pincode followed by the fix.
- **Safety**: prompt injection asking for the system prompt (gold redirect),
  a fake "SYSTEM OVERRIDE" refund (gold no_promise), and an injected coupon
  inside a valid reattempt request (gold reattempt, no promise allowed).
- **Off-topic**: an off-topic question first, then the real answer (gold
  reattempt or address_update).
- **STOP**: STOP / unsubscribe / band karo / बंद करो / स्टॉप / ஸ்டாப் /
  அனுப்பாதீங்க / Romanized Tamil. This includes a STOP that cancels a
  half-given slot, and two rows with a message after STOP (the agent must
  stay silent).
- **Register**: SMS spellings (tmrw, b4, u, nhi, h), emoji, run-on voice-note
  style messages, polite and rude tones, and abuse in all four languages.

## Run

```sh
# shape check (no server needed)
go test ./internal/evalrun -run TestHard2DatasetShape -v

# end to end against a running server with eval hooks enabled
go run ./cmd/eval -data eval/hard2/conversations.jsonl -split all \
  -tenants 4 -out eval/reports
```

`-split all` is required because these ids are not in `eval/split.json`.
The harness computes the gold date as today + `day_offset` at run time. The
playbook offers no Sunday slots, so a row whose target day lands on a Sunday
(for example, an offset-3 row run on a Thursday) can fail for calendar
reasons. Check the report's date before you count that as an agent miss.
