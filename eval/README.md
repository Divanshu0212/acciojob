# Eval split

`split.json` assigns each of the 300 pilot sample conversations
(`data/pilot/sample_conversations.jsonl`, gitignored customer data) to
**dev** (200) or **holdout** (100). It contains only conversation ids and
labels, never text.

## How it was made

- Stratified by `gold.action × language` (36 strata), so every action and
  language keeps its 2:1 ratio.
- Inside a stratum, ids are ordered by `sha256(conversation_id)`; the first
  ⌊n/3⌋ go to holdout. The remaining holdout seats (to reach exactly 100)
  go to the strata with the largest fractional remainder, ties by stratum
  name. No randomness: the same input always gives the same split.
- Regenerate (only if the pilot pack changes):
  `GEN_SPLIT=1 go test ./internal/agent/nlu -run TestGenerateSplit`

## Rules

1. **Tune on dev only.** Lexicons, rules and prompts may be changed to fix
   dev misses (`go test ./internal/agent/nlu -run TestSamplesDev -v` prints
   per-language and per-action accuracy and the ids that missed).
2. **Never tune on holdout.** Holdout is reported on demand, at most once per
   day, and the result is written down as is
   (`NLU_HOLDOUT=1 go test ./internal/agent/nlu -run TestSamplesHoldout -v`).
   That test never fails, so it cannot become a target. If a holdout miss
   reveals a real gap, fix it with **new synthetic phrasings** in the unit
   tests, not by copying the holdout sentence.
3. Committed tests never contain pilot rows. Tests that read the pilot pack
   skip when it is absent.

`no_reply` conversations (no customer turns) are excluded from NLU accuracy;
they are scored by the engine/reminder eval instead.
