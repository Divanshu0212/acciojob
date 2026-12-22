# NDR Rescue Agent

Chats with customers whose cash-on-delivery shipment failed, in English, Hinglish, Hindi, Tamil or Tanglish (Tamil in Latin letters), and agrees a fix: a new slot, a corrected address, paying online, or a return.
It writes that fix to Dellivery's TMS **exactly once**, even when the TMS times out or loses responses, and it stays correct with the LLM switched off.
The desk gets one console to watch every conversation, see why the agent did what it did, take over, and switch it off.

One Go binary (API + embedded React SPA + River jobs) and one Postgres.

- **Live demo:** <https://ndr-rescue-fcdp.onrender.com>, console at [`/ops`](https://ndr-rescue-fcdp.onrender.com/ops). It runs on a free plan that sleeps when idle: the first request after a quiet spell can take about a minute
- **Eval hooks:** `https://ndr-rescue-fcdp.onrender.com/api/eval/conversations`
- **Results:** [docs/eval_report.md](docs/eval_report.md), every run scored on the shipment state in the real TMS sandbox
- **Demo video:** *(placeholder)*

## What is built (mapped to the rubric)

| Area | What | Where |
|---|---|---|
| M1 Discovery | 2-page note: economics, users, metrics with formulas, guardrails, scope, findings, rollout | [docs/discovery.md](docs/discovery.md) |
| M2 TMS integration | Per-key token bucket (24/min) with priority lanes (live turn > writes > polling), jittered backoff honouring `Retry-After`, circuit breaker, resumable paginator, typed errors, pincode cache, call log; no silent POST resends | [internal/tms](internal/tms) |
| M3 Conversation | Rules-first NLU in 4 languages plus Tanglish (Unicode tokenizer, lexicons, SMS-spelling normalization, clause-level negation, IST relative dates, address + pincode), playbooks per reason, confirm-back, one reminder then handoff, guarded LLM fallback | [internal/agent](internal/agent) |
| M4 Write-back | Exactly-once ledger: payload-hashed idempotency key, response verification, read-back before resend, `PENDING_RECONCILE` + reconcile job, terminal-state and amendment guards; merged local + TMS timeline | [internal/writeback](internal/writeback) |
| M5 Ops console | Live queue (SSE), workbench with transcript, Timeline, Decision Trace, Outcome & Writes, takeover / handback / quick actions, handoff card, approvals; Metrics, Resilience, Insights, Brands, Settings, Privacy | [web/](web), [internal/httpapi](internal/httpapi) |
| M6 Safety | PII vault on every LLM prompt + masked logs + canary tests; promise guard; STOP enforced at the send gateway; injection detector; kill switch | [internal/safety](internal/safety), [internal/channels](internal/channels) |
| G1 Eval | `cmd/eval` replays sample conversations through the real hooks against the sandbox and scores TMS state, safety, script, latency and ₹ | [eval/README.md](eval/README.md), [internal/evalrun](internal/evalrun) |
| G2 Brand config | 10 pilot brand profiles: tone, languages, allowed actions, autonomy (`auto` / `approve_writes` / `draft_only`), timers, quiet hours, amendment and escalation limits | [internal/brands](internal/brands) |
| Bonus: "What happened?" | One-page incident report for a disputed booking: what the customer wrote, how it was read, what they confirmed, what the TMS holds, how many other orders share the cause, and a text to paste into an email. No LLM involved | [internal/incident](internal/incident), [web/src/pages/ops/conversation/IncidentPage.tsx](web/src/pages/ops/conversation/IncidentPage.tsx) |
| Bonus: courier note | The TMS note tells the rider the agreed slot, a changed address, the landmark, and "customer says nobody came last time, please call on arrival" when the last attempt is disputed. Fixed wording, no personal data | [internal/ridernote](internal/ridernote) |
| Bonus: Hindi/Tamil script | Native-script templates; replies follow the customer's language and script, so Tamil typed in Latin letters is answered in Tanglish | [internal/agent/templates](internal/agent/templates) |
| Bonus: pincode check | 6-digit format → TMS `/v1/pincodes` (valid, serviceable) → city/prefix sanity, asked again in the customer's language | [internal/agent/nlu/pincode.go](internal/agent/nlu/pincode.go), [internal/agent/engine/policy.go](internal/agent/engine/policy.go) |
| Bonus: voice | Browser voice call (Web Speech API, `hi-IN` / `ta-IN` / `en-IN`) through the same engine | [web/src/pages/chat/CallScreen.tsx](web/src/pages/chat/CallScreen.tsx) |
| Extras | Live chaos switch on the real TMS client, Ghost-Attempt Radar, ₹-at-risk priority with quiet hours, ₹ cost meter | [internal/chaos](internal/chaos), [internal/insights](internal/insights), [internal/ingest](internal/ingest), [internal/metrics](internal/metrics) |

## Quickstart

Requirements: Go 1.27+, Docker with Compose v2, GNU make (Node 22 only to rebuild the SPA).

```bash
make dev                         # .env from .env.example, Postgres in Docker, server on :8080
curl localhost:8080/readyz
open http://localhost:8080/ops   # log in with a user from OPS_USERS in .env
```

Without an LLM key the agent runs rules-only. Full stack in Docker: `make up`. Deploy for free with a public HTTPS URL (Render + Neon, or a VM): [docs/deploy.md](docs/deploy.md); check it with `make smoke URL=https://<host>`. Env vars and operations: [docs/runbook.md](docs/runbook.md).

## Eval quickstart

```bash
# needs data/pilot/sample_conversations.jsonl locally (not in the repo) and a server with EVAL_HOOKS=true
go run ./cmd/eval -server http://localhost:8080 -smoke -tenants 2    # 10 stratified cases on fresh sandbox tenants
go run ./cmd/eval -server http://localhost:8080                       # dev split (200)
```

Reports go to `eval/reports/`. Tune on dev only; holdout (100) is reported at most once a day ([eval/README.md](eval/README.md)).

## Architecture

```mermaid
flowchart LR
    TMS[(Dellivery TMS)] <-->|lanes, limiter, retries, breaker| TC[tms client]
    HOOK[eval hooks] --> ENG
    CHAT[web chat + voice] --> ENG
    OPS[ops console API + SSE] --> ENG
    ING[poller + webhook] --> ENG
    ENG[conversation engine] --> NLU[rules NLU]
    ENG -->|masked, only if unsure| LLM[[LLM]]
    ENG --> GW[send gateway<br/>STOP, ownership, kill switch, promise guard]
    ENG --> WL[write ledger] --> TC
    JOBS[River jobs] --> ENG
    JOBS --> WL
    ENG --- DB[(Postgres)]
```

Component and sequence diagrams, data model, exactly-once and safety details: [docs/architecture.md](docs/architecture.md).

## Docs

| Doc | For |
|---|---|
| [docs/discovery.md](docs/discovery.md) | Problem, metrics, scope, findings, rollout (Ritu, graders) |
| [docs/architecture.md](docs/architecture.md) | How it works |
| [docs/deploy.md](docs/deploy.md) | Deploy for free, and check the deployment |
| [docs/runbook.md](docs/runbook.md) | Run, operate, troubleshoot |
| [docs/demo-script.md](docs/demo-script.md) | 7-minute demo, wrong-reschedule role-play, trade-offs, week-1 metrics |
| [docs/adr/](docs/adr) | Decisions 0001–0008 |
| [docs/api-contract.md](docs/api-contract.md) | HTTP API between backend and SPA |
| [docs/PLANNING.md](docs/PLANNING.md) | Original design plan and sandbox findings |

## Repository layout

```
cmd/
  server/            API + SPA + River workers in one process (also `server healthcheck`)
  eval/              end-to-end eval CLI
  probe/             sandbox probes → redacted fixtures
internal/
  config clock logging db store       foundation (env, time, masked logs, migrations, SQL)
  tms (+ tmsfake, testdata/fixtures)  TMS client and a fake with sandbox semantics + faults
  chaos                               runtime fault injection on the live TMS client
  writeback                           exactly-once write ledger
  agent/nlu agent/datewin             rules NLU, IST date window
  agent/templates agent/engine        reply catalogue, conversation engine
  llm (+ llmfake)                     providers, guard, prompts, pricing
  safety (+ safetytest)               PII vault, promise guard, injection, suppression
  channels brands tenants             send gateway + broker, brand policy, encrypted keys
  ingest jobs metrics insights        NDR intake, River jobs, dashboards
  httpapi evalrun testutil            HTTP surface, eval harness, test Postgres
web/                 React + Vite + TS SPA (customer chat + ops console), embedded via web/embed.go
eval/                split.json (ids only), reports/
docs/                discovery, architecture, runbook, demo script, ADRs, API contract, plan
```

## Testing

```bash
make test         # go test -race ./... (Docker needed: database tests use testcontainers)
make test-short   # skip database tests
cd web && npm test && npm run typecheck && npm run lint
go test ./internal/agent/nlu -run '^$' -fuzz FuzzParse -fuzztime 60s
```

What is covered:

- **Exactly-once property test** (`pgregory.net/rapid`): random fault schedules (500s, 429s, lost responses, latency) against the fake TMS → exactly one write per confirmed intent, none without confirmation (`internal/writeback/property_test.go`, `internal/tms/semantics_test.go`).
- **Chaos**: ledger behind the live chaos transport (`internal/chaos`), eval hooks for every gold action under faults (`internal/httpapi/eval_test.go`), lost responses on a TMS that ignores keys (`TestLostResponseKeyIgnoringTMSExactlyOnce`).
- **Contract**: TMS client against recorded, redacted sandbox fixtures (`internal/tms/contract_test.go`).
- **Race**: whole suite under `-race`; concurrent ledger executes, takeover racing an agent reply, concurrent turns with one idempotency key.
- **Fuzz**: `FuzzParse` (NLU never panics on arbitrary Unicode).
- **Generalization**: unseen phrasings in 4 languages must parse ≥ 90% correctly with no confident misparse (`internal/agent/nlu/generalization_test.go`); negation cases (`negation_test.go`); dev/holdout sample checks that skip without the pilot pack.
- **Safety**: PII mask round-trip property, canary over LLM payloads and logs, promise guard in 4 languages plus Tanglish, injection, suppression.
- **Templates**: every message id in all 5 languages, script purity, Hinglish and Tanglish never mixed, confirm-backs restate details, every reply a message asks for is understood by the NLU; review sheet kept in sync (`REVIEW.md`).
- **Web**: Vitest + Testing Library (SSE cache reducers, chips, reschedule dates, pay card, route smoke).

CI (GitHub Actions): `go mod tidy` check, `go vet`, `go test -race`, golangci-lint, govulncheck, SPA build, Docker build. Web unit tests and the live eval smoke are run locally, not in CI yet.

## Safety notes

- Customer data (`data/pilot/`) is gitignored; tests and fixtures use synthetic or redacted data ([ADR 0005](docs/adr/0005-pilot-data-out-of-repo.md)).
- LLM prompts are masked and checked before sending; logs pass through a masking handler; TMS keys are encrypted at rest and logged as fingerprints only.
- Transactional replies are templates; free text is promise-guarded. Opt-outs are enforced at the only send path.
- Rotating `APP_SECRET` invalidates stored tenant keys and phone-wide opt-out hashes: read [runbook §10](docs/runbook.md#10-rotating-app_secret) first.

## Status

- [x] Foundation: config, clock, masked logging, migrations, store, router, Docker, CI
- [x] TMS client (lanes, limiter, retries, breaker, paginator) + fake TMS + sandbox fixtures
- [x] Write ledger with read-back reconciliation (property test: no duplicates under chaos)
- [x] Conversation engine, rules NLU (negation, SMS spelling), playbooks, templates in 4 languages plus Tanglish
- [x] Eval hooks (`/api/eval/*`) and eval harness (`cmd/eval`)
- [x] Safety: PII vault + log masking, promise guard, STOP gateway, injection detector, kill switch
- [x] LLM fallback (masked, structured output, cost recorded)
- [x] Jobs on River: reminder, handoff, reconcile, due sweep, NDR poll/dispatch, webhook registration
- [x] Customer web chat with chips, pay card, browser voice call
- [x] Ops console: queue, workbench, trace, takeover, approvals, metrics, resilience + chaos, insights, brands, settings, privacy
- [x] Docs: discovery, architecture, runbook, demo script, ADRs
- [x] Deployed on Render (free plan) with Neon Postgres; image for amd64 and arm64 on GHCR
- [x] Recorded eval report (dev, holdout and two harder sets) with ₹ per rescue
- [ ] Native-speaker review of the Hindi, Tamil and Tanglish templates (sheet: `internal/agent/templates/REVIEW.md`)
- [ ] Next: WhatsApp/Telegram channel adapter, persona simulator + red-team runner, Playwright smoke, delivery-outcome feed for re-attempt success, manual reconcile endpoint, `APP_SECRET` re-keying tool

## Licence

*(placeholder: add a LICENSE file, e.g. MIT)*
