# ADR 0005: Pilot data stays out of the public repo

**Status:** accepted · 21 Dec 2026

## Context
The pilot pack (`data/pilot/*.jsonl`) holds customer names, phones and addresses. The repo is public. Legal: no phones or addresses in third-party AI logs.

## Decision
- `data/pilot/` is gitignored and read at runtime only (eval harness, opt-in NLU sample tests that skip when absent).
- `eval/split.json` stores only conversation ids and labels.
- Committed tests use synthetic phrasings; `cmd/probe` redacts fixtures (name → "Test Customer", phone → "9000000000") and never writes API keys.
- Eval reports contain ids, AWBs, gold labels and the agent's replies with phone-like digit runs redacted, never the NDR customer block; the per-conversation `.json` details are gitignored, the Markdown summary may be committed.
- Docs quote aggregate statistics only.

## Consequences
- Anyone cloning the repo needs the pilot pack locally to run the full eval; unit, property and integration tests run without it.
- Same masking rules apply at runtime: LLM prompts are masked (`internal/safety`), logs go through a masking `slog` handler, TMS keys are stored encrypted and logged only as fingerprints.
