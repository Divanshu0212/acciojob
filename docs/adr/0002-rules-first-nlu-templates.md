# ADR 0002: Rules-first NLU and approved templates; LLM as fallback

**Status:** accepted · 21 Dec 2026

## Context
Graders score TMS outcomes, not prose. Sample chats show turn 1 usually carries every slot, the next turn is "yes, correct", and a wrong follow-up question fails the case. Brands forbid promises. Free LLM tiers rate-limit; paid ones cost money per turn. Customers write in English, Hinglish, Hindi (Devanagari) and Tamil (often mixed script).

## Decision
- `internal/agent/nlu` parses every message deterministically: Unicode tokenizer (no ASCII `\b`), language/script detection, lexicons per language, longest-match relative dates, slots, yes/no, address and pincode, clause-level negation ("kal nahi parso", "not tomorrow, day after"; conditional negation stays non-confident) and SMS-spelling normalization of Latin tokens (`lexicons/normalize.yaml`, "tmrw", "nhi").
- The LLM is called only when the rules are not confident (`LLM_MODE=fallback`), on masked text, for a structured extraction. Its reading is used only at confidence ≥ 0.7; a confident rules reading always wins; a rules/LLM date or slot conflict triggers a clarifying question with chips. Two failed clarifications hand off to ops.
- Every transactional reply is a template (`internal/agent/templates`, 4 languages, 3 tones). The LLM may write only short steer-back replies on off-topic turns and handoff summaries, both promise-guarded.

## Consequences
- Correct with `LLM_MODE=off`; cost near zero; same input gives the same output (testable, replayable).
- Rigid phrasing coverage: mitigated by the LLM fallback, a generalization test on unseen phrasings and a dev/holdout split (`eval/split.json`) to avoid tuning on test data.
- Templates still need native-speaker review (`internal/agent/templates/REVIEW.md` is the review sheet; review not yet recorded).
