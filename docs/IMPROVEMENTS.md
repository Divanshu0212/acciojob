# Round 3: accuracy, problem-statement gaps, novel features

*22 Dec 2026 · written after the live-sandbox eval ([eval_report.md](eval_report.md))*

## 1. Re-check against the problem statement

| Item | Status | Gap / action |
|---|---|---|
| M1 discovery.md | ✅ 950 words | — |
| M2 TMS client (retries, limits, pagination, idempotent writes) | ✅ | — |
| M3 conversation agent (right flow per reason, language, structured outcome, confirm-back, 1 reminder, polite close) | ✅ | Robustness to **scripted** hidden customers (see A1, A2) |
| M4 write-back + timeline | ✅ | Courier app should *see* the outcome. The reattempt `note` currently holds only our machine tag (C1) |
| M5 ops console | ✅ | — |
| M6 safety | ✅ | — |
| G1 eval harness + ₹/rescue | ✅ | Add self-play generation of new hidden-style tests (A4) |
| G2 per-brand config | ✅ | — |
| Bonus: pincode serviceability | ✅ | — |
| Bonus: Tamil/Hindi script replies | ✅ | Romanized-Tamil (Tanglish) customers get English replies (A3) |
| Bonus: **outbound voice call** for non-responders | ⚠️ simulated in the browser chat only | Real outbound phone call via a telephony adapter (B2) |
| Engineering: **deployment** with test hooks behind an env flag | ❌ **not deployed** | One-command deploy kits + instant public tunnel + remote smoke test (B1). The graders need a URL to run hidden tests |
| Public GitHub repo | ⚠️ 96 local commits, not pushed | Needs the owner's GitHub login |
| Walkthrough: wrong-reschedule role-play, trade-offs, week-1 metrics | ✅ demo script | Make the role-play a product feature (C2) and the week-1 metrics measurable in-product (C4) |

## 2. Accuracy improvements

The hidden tests are **scripted**: fixed customer turns, as in the 300 samples ("…", "Yes, correct"). A scripted customer cannot answer an open clarifying question, so any turn where the agent asks instead of proposing fails, even though asking is "safe".

- **A1. Propose, don't ask, when exactly one valid answer exists.**
  - Sunday / beyond-window / slot already passed → confirm-back of the *single nearest valid* day/slot ("Sunday deliveries aren't possible: shall we come **Monday 28 Dec, evening**?"). The customer's "yes" then writes it.
  - "Latest you can do" → last valid day.
  - Never shift silently; the proposal is always confirmed.
  - Add a **weekday × time-of-day robustness suite**: replay all 300 sample conversations with the clock at every weekday (Mon–Sun) and at 08:00, 14:00 and 20:30 IST against the fake TMS. Today the samples only ever ran on the actual run day.
- **A2. Ask the right single question.** When exactly one field is missing (e.g. a date but no slot), ask only for that field with chips. Today some paths re-ask the full question.
- **A3. Tanglish replies.** Add a Romanized-Tamil template catalogue so Romanized Tamil customers get answers in their own script.
- **A4. Self-play simulator** (`cmd/simulate`). LLM personas (polite, terse, typo-heavy, code-mixing, angry, injection, changes-mind) are given a hidden goal and chat with the real eval hooks. The run is judged on TMS state versus the goal, and failures are saved as new regression cases. This gives an unlimited supply of new hidden-style tests without hand-writing them.
- **A5. Retrieval few-shot for the LLM fallback.** A committed bank of synthetic, labelled examples (never taken from the eval sets). The nearest examples by token overlap are put into the extraction prompt after the cached system block.

## 3. Problem-statement gaps

- **B1. Deployment kits.**
  - `deploy/render.yaml` (Render + Neon), `deploy/fly.toml`.
  - `deploy/cloud-init.yaml` for an always-free VM (Docker + Caddy).
  - A GitHub Actions workflow publishing the image to GHCR (free for public repos).
  - `scripts/tunnel.sh`: a Cloudflare quick tunnel for an instant public HTTPS URL from any machine, with no account needed.
  - `scripts/remote_smoke.sh`: runs the exact grader hook sequence against any URL.
- **B2. Real outbound voice call.**
  - A `VoiceProvider` interface with a Twilio Programmable Voice adapter (TwiML `<Gather input="speech">` with `hi-IN` / `ta-IN` / `en-IN`).
  - A River job calls customers who stayed silent after the reminder, only if the brand allows voice, with a 09:00–21:00 IST hard window (TRAI).
  - STOP/suppression is checked before dialling. Each speech turn goes through the same engine, and the result is written once through the ledger.
  - Fully tested with a fake Twilio; live use needs the owner's Twilio trial credentials.

## 4. Novel features

- **C1. Courier instruction note.** The brief says the outcome must reach the courier app on the next run, and the TMS shows the reattempt `note` on the timeline.
  - Write a short, PII-free rider note in Hindi + English: slot, landmark, "call before arriving", "customer disputes last attempt", "payment: prepaid link sent".
  - Our note tag is kept so reconciliation is unchanged.
  - This targets the brief's ">70% re-attempt success" metric directly.
- **C2. Incident Explainer + blast radius.** The walkthrough's wrong-reschedule role-play becomes a product feature: one click on any conversation gives
  - a plain-language incident report (what the customer said, what we parsed, what they confirmed, what we wrote, idempotency key, TMS evidence);
  - the likely failure class;
  - a **blast-radius query** of other conversations with the same signature in the last 7 days;
  - the recommended fix.
- **C3. DIGIPIN location share.** About 23% of NDRs are address problems, many "could not locate, landmark needed".
  - The chat gets a "Share location" button that encodes the GPS fix as India Post's open **DIGIPIN** (≈4 m grid).
  - It's added to the landmark the courier sees, offline, with no paid geocoder.
- **C4. Week-1 measurement built in.**
  - A deterministic control-group assignment (X% of NDRs stay with the manual desk) and a lift panel in the console (RTO rate, rescue rate, time to resolve: treatment vs control).
  - A 1-tap CSAT after resolution.
  - This answers "what would you measure in week 1" with a working experiment, not just a slide.

## 5. How it's built

- **Workflow, phase 1:** one agent per workstream, each in its own git worktree, each with focused commits.
- **Phase 2:** a single integrator cherry-picks the commits onto `main` in a fixed order and runs the full race-test suite after each one.
- **Phase 3:** three adversarial reviewers (safety/legal, exactly-once/correctness, grader contract). Then a fixer applies the confirmed findings.
- **After that:** live-sandbox eval re-run (dev, holdout, hard sets; rules and LLM).
