# NDR Rescue Agent

Chats with customers whose cash-on-delivery shipment failed, in English, Hinglish, Hindi, Tamil or Tanglish (Tamil in Latin letters), and agrees a fix: a new slot, a corrected address, paying online, or a return.
It writes that fix to Dellivery's TMS **exactly once**, even when the TMS times out or loses responses, and it stays correct with the LLM switched off.
The desk gets one console to watch every conversation, see why the agent did what it did, take over, and switch it off.

One Go binary (API + embedded React SPA + River jobs) and one Postgres.

- **Live demo:** <https://ndr-rescue-fcdp.onrender.com>, console at [`/ops`](https://ndr-rescue-fcdp.onrender.com/ops). It runs on a free plan that sleeps when idle: the first request after a quiet spell can take about a minute
- **Console login:** use the account sent with the submission. It is not published here, because whoever logs in can message customers and change orders
- **Eval hooks:** `https://ndr-rescue-fcdp.onrender.com/api/eval/conversations`
- **Results:** [docs/eval_report.md](docs/eval_report.md), every run scored on the shipment state in the real TMS sandbox
- **Demo video (7 minutes, captions):** *(link coming soon)*

![The same agent in Hindi, Tamil and Hinglish](docs/img/customer-chat.jpg)

## Results

Scored on the shipment state read back from the real TMS sandbox, not on what the agent said. Details, method and weak points: [docs/eval_report.md](docs/eval_report.md).

| What we measured | Result |
|---|---|
| The 300 sample conversations from the pilot pack | **300/300** correct outcomes. They follow fixed patterns, so this shows coverage, not generalization |
| **120 harder conversations, first run before any tuning on them** | **88.3%** with rules only, **91.7%** with the LLM. This is our honest estimate for conversations nobody has seen |
| The same 120 and 132 more, after the fixes | 252/252 with rules only, counting 9 orders where refusing was right because the sandbox does not deliver to that pincode. Read it as a regression test |
| Double bookings, false promises, messages after STOP in the final runs | **0** |
| Time per customer message, rules only | about 0.15 s median, 2.7 s at most |
| Cost per rescued shipment, at production prices | **₹0.63 to ₹1.06**, against the client's limit of ₹10: WhatsApp fees of ₹0.136 a message plus about ₹0.03 for **Gemini 3.1 Flash-Lite**, the cheaper of our two models ([breakdown](#what-it-costs-in-production)) |

## Try it in two minutes

Play a customer against the live agent, then look at what is in the TMS (needs `curl` and Python 3):

```bash
HOST=https://ndr-rescue-fcdp.onrender.com
TMS=https://d2fx6o52qv8n2b.cloudfront.net
post() { curl -s -X POST "$1" -H 'content-type: application/json' -H "authorization: Bearer $KEY" -d "$2"; }
get() { python3 -c "import json,sys; print(json.load(sys.stdin)['$1'])"; }

KEY=$(post $TMS/v1/sandbox/tenants '{"name":"try-it"}' | get api_key)
AWB=$(post $TMS/v1/sandbox/ndr '{"reason_code":"CUSTOMER_NOT_REACHABLE","language":"hi","customer_name":"Meera"}' | get awb)
ID=$(post $HOST/api/eval/conversations "{\"awb\":\"$AWB\",\"tms_api_key\":\"$KEY\"}" | get conversation_id)

post $HOST/api/eval/conversations/$ID/messages '{"text":"कल शाम को आ जाना"}'   # reads the full date back, books nothing yet
post $HOST/api/eval/conversations/$ID/messages '{"text":"हाँ"}'                  # books it once
curl -s $TMS/v1/shipments/$AWB -H "authorization: Bearer $KEY"                    # one REATTEMPT_SCHEDULED in the timeline
```

Or run seven conversations in all languages, each one checked in the TMS: `make smoke URL=https://ndr-rescue-fcdp.onrender.com`.

## The console

| | |
|---|---|
| ![Queue sorted by money at risk](docs/img/console-queue.jpg) **Queue:** every NDR with the money at risk, filters, live metrics | ![A person books a return](docs/img/person-decides.jpg) **Takeover:** the customer stayed silent, so a person decided. After a return nothing else can be booked |
| ![Report about a wrong booking](docs/img/what-happened.jpg) **What happened?** The agent booked the wrong day, and the page says so, with the exact words | ![Chaos switch and duplicate writes prevented](docs/img/resilience.jpg) **Resilience:** half of the TMS answers are dropped on purpose, and there is still one booking |

*Demo customers with invented names on the TMS sandbox.*

## What is built (mapped to the rubric)

| Area | What | Where |
|---|---|---|
| M1 Discovery | 2-page note: economics, users, metrics with formulas, guardrails, scope, findings, rollout | [docs/discovery.md](docs/discovery.md) |
| M2 TMS integration | Per-key token bucket (24/min) with priority lanes (live turn > writes > polling), jittered backoff honouring `Retry-After`, circuit breaker, resumable paginator, typed errors, pincode cache, call log; no silent POST resends | [internal/tms](internal/tms) |
| M3 Conversation | Rules-first NLU in 4 languages plus Tanglish (Unicode tokenizer, lexicons, SMS-spelling normalization, clause-level negation, IST relative dates, address + pincode), playbook per failure reason, confirm-back, one reminder then handoff, polite close on refusal or abuse, guarded LLM fallback | [internal/agent](internal/agent) |
| M4 Write-back | Exactly-once ledger: payload-hashed idempotency key, response verification, read-back before resend, `PENDING_RECONCILE` + reconcile job, terminal-state and amendment guards; merged local + TMS timeline | [internal/writeback](internal/writeback) |
| M5 Ops console | Live queue (SSE) with filters and a start button, workbench with transcript, Timeline, Decision Trace, Outcome & Writes, takeover / handback / quick actions that lock once an order is final, handoff card, approvals; Metrics (contacted, resolved, rescued %, time to resolve), Resilience, Insights, Brands, Settings, Privacy | [web/](web), [internal/httpapi](internal/httpapi) |
| M6 Safety | PII vault on every LLM prompt + masked logs + canary tests; promise guard; STOP enforced at the send gateway; injection detector; kill switch | [internal/safety](internal/safety), [internal/channels](internal/channels) |
| G1 Eval | `cmd/eval` replays sample conversations through the real hooks against the sandbox and scores TMS state, safety, script, latency and cost per rescue | [eval/README.md](eval/README.md), [internal/evalrun](internal/evalrun) |
| G2 Brand config | 10 pilot brand profiles: tone, languages, allowed actions, autonomy (`auto` / `approve_writes` / `draft_only`), timers, quiet hours, amendment and escalation limits | [internal/brands](internal/brands) |
| Bonus: "What happened?" | One-page incident report for a disputed booking: what the customer wrote, how it was read, what they confirmed, what the TMS holds, how many other orders share the cause, and a text to paste into an email. No LLM involved | [internal/incident](internal/incident), [web/src/pages/ops/conversation/IncidentPage.tsx](web/src/pages/ops/conversation/IncidentPage.tsx) |
| Bonus: courier note | The TMS note tells the rider the agreed slot, a changed address, the landmark, and "customer says nobody came last time, please call on arrival" when the last attempt is disputed. Fixed wording, no personal data | [internal/ridernote](internal/ridernote) |
| Bonus: Hindi/Tamil script | Native-script templates; replies follow the customer's language and script, so Tamil typed in Latin letters is answered in Tanglish | [internal/agent/templates](internal/agent/templates) |
| Bonus: pincode check | 6-digit format → TMS `/v1/pincodes` (valid, serviceable) → city/prefix sanity, asked again in the customer's language | [internal/agent/nlu/pincode.go](internal/agent/nlu/pincode.go), [internal/agent/engine/policy.go](internal/agent/engine/policy.go) |
| Bonus: voice call | For customers who do not reply: the desk calls from the console and the customer answers in the chat page. Browser voice call (Web Speech API, `hi-IN` / `ta-IN` / `en-IN`) through the same engine | [web/src/pages/chat/CallScreen.tsx](web/src/pages/chat/CallScreen.tsx) |
| Bonus: Telegram | A customer can move the chat to a Telegram bot. Same engine and send gateway, so STOP, the promise guard, takeover and the kill switch apply unchanged. On in the live demo: open an order in the console and press **Telegram link**. Off until a bot token is set | [internal/telegram](internal/telegram) |
| Extras | Live chaos switch on the real TMS client, Ghost-Attempt Radar, rupees-at-risk priority with quiet hours, cost meter at paid prices (Gemini 3.1 Flash-Lite: ₹0.064 a call) | [internal/chaos](internal/chaos), [internal/insights](internal/insights), [internal/ingest](internal/ingest), [internal/metrics](internal/metrics) |

## Trade-offs and limits

| We chose | Instead of | Why, and what it costs |
|---|---|---|
| Rules and approved templates first, LLM only when the rules are unsure ([0002](docs/adr/0002-rules-first-nlu-templates.md)) | An LLM that writes every reply | Works with the LLM off, cannot promise money, costs almost nothing. New phrasings need a lexicon entry or the LLM |
| Look at the shipment before sending again ([0003](docs/adr/0003-write-ledger-read-back.md)) | Trusting the TMS idempotency key | The sandbox ignores a changed body under a reused key. It costs one more request after a lost answer |
| Web chat, browser voice and an optional Telegram bot ([0004](docs/adr/0004-web-chat-browser-voice.md)) | WhatsApp and a phone line | Template approval and telecom registration take weeks. Message cost is still modelled at WhatsApp rates |
| One binary and Postgres ([0001](docs/adr/0001-modular-monolith-go-postgres.md), [0006](docs/adr/0006-river-on-postgres.md)) | Redis, Kafka, several services | Runs on free plans. One replica is the limit for now |
| First message only between 08:00 and 21:00 ([0007](docs/adr/0007-quiet-hours-vs-sla.md)) | The 30-minute promise at any hour | 45% of the attempts are logged outside these hours. Those customers hear from us at 08:00 |

Not built: real payments and courier app changes. The sandbox never reports a delivery, so re-attempt success and the RTO rate only get real numbers with the real TMS. What we would measure in week 1, and the rollout from shadow mode to 10%: [docs/discovery.md §8](docs/discovery.md#8-rollout-and-week-1).

## Quickstart

Requirements: Go 1.27+, Docker with Compose v2, GNU make (Node 22 only to rebuild the SPA).

```bash
make dev                         # .env from .env.example, Postgres in Docker, server on :8080
curl localhost:8080/readyz
open http://localhost:8080/ops   # log in with a user from OPS_USERS in .env
```

Without an LLM key the agent runs rules-only. With keys, it can rotate several free Groq and Gemini keys (the live demo does), or use Claude; `go run ./cmd/llmcheck` tests them. Full stack in Docker: `make up`. Deploy for free with a public HTTPS URL (Render + Neon, or a VM): [docs/deploy.md](docs/deploy.md); check it with `make smoke URL=https://<host>`. Env vars and operations: [docs/runbook.md](docs/runbook.md).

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
| [docs/eval_report.md](docs/eval_report.md) | Test sets, results, weak points, bugs found; raw reports in [eval/reports/](eval/reports) |
| [docs/architecture.md](docs/architecture.md) | How it works |
| [docs/deploy.md](docs/deploy.md) | Deploy for free, and check the deployment |
| [docs/runbook.md](docs/runbook.md) | Run, operate, troubleshoot |
| [docs/demo-script.md](docs/demo-script.md) | 7-minute demo, wrong-reschedule role-play, trade-offs, week-1 metrics |
| [docs/adr/](docs/adr) | Decisions 0001–0008 |
| [docs/api-contract.md](docs/api-contract.md) | HTTP API between backend and SPA |
| [docs/PLANNING.md](docs/PLANNING.md), [docs/IMPROVEMENTS.md](docs/IMPROVEMENTS.md) | Original plan and sandbox findings, and what we changed after testing it like a grader |

## Repository layout

```
cmd/
  server/            API + SPA + River workers in one process (also `server healthcheck`)
  eval/              end-to-end eval CLI
  probe/             sandbox probes → redacted fixtures
  llmcheck/          tests every configured LLM key
  persona/           simulated customers and attackers against a running server
  rekey/             moves stored keys and opt-outs to a new APP_SECRET
  tmsfake/           the fake TMS as a server (browser smoke test)
internal/
  config clock logging db store       foundation (env, time, masked logs, migrations, SQL)
  tms (+ tmsfake, testdata/fixtures)  TMS client and a fake with sandbox semantics + faults
  chaos                               runtime fault injection on the live TMS client
  writeback                           exactly-once write ledger
  agent/nlu agent/datewin             rules NLU, IST date window
  agent/templates agent/engine        reply catalogue, conversation engine
  llm (+ llmfake)                     providers, guard, prompts, pricing
  safety (+ safetytest)               PII vault, promise guard, injection, suppression
  channels telegram                   send gateway + broker, optional Telegram bot
  brands tenants rekey                brand policy, encrypted keys, secret rotation
  ingest jobs metrics insights        NDR intake, River jobs, dashboards
  outcomes                            were the booked re-attempts delivered?
  incident ridernote                  "What happened?" report, note for the courier
  httpapi evalrun persona testutil    HTTP surface, eval harness, personas, test Postgres
web/                 React + Vite + TS SPA (customer chat + ops console), embedded via web/embed.go
eval/                split.json (ids only), hard/ and hard2/ conversations, reports/
scripts/ deploy/     smoke test, demo chats, tunnel; VM setup and env template
docs/                discovery, eval report, architecture, runbook, demo script, ADRs, API contract, plan
```

## Testing

```bash
make test         # go test -race ./... (Docker needed: database tests use testcontainers)
make test-short   # skip database tests
cd web && npm test && npm run typecheck && npm run lint
make e2e          # browser smoke test: server, fake TMS, Postgres, Chromium
make persona      # reacting customers and attackers against a running server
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
- **Personas and red team**: 6 kinds of customers and 9 attackers (someone else's order, prompt injection, refund pressure, …) in 5 languages react to what the agent says; the check is what the TMS holds afterwards, also with faults injected (`internal/persona`). It found a real bug: naming a neighbour's order number could return the customer's own order. Fixed, such a request now goes to a person.
- **Browser**: Playwright plays a customer who books a day while the desk watches, a takeover whose reply the customer reads live, and opens the queue, metrics and resilience pages (`web/e2e`).
- **Web**: Vitest + Testing Library (SSE cache reducers, chips, reschedule dates, pay card, route smoke).

CI (GitHub Actions): `go mod tidy` check, `go vet`, `go test -race`, golangci-lint, govulncheck, web typecheck, lint, unit tests and build, Docker build. The evaluation against the live sandbox is run by hand, because it needs the pilot data.

## Safety notes

- Customer data (`data/pilot/`) is gitignored; tests and fixtures use synthetic or redacted data ([ADR 0005](docs/adr/0005-pilot-data-out-of-repo.md)).
- LLM prompts are masked and checked before sending; logs pass through a masking handler; TMS keys are encrypted at rest and logged as fingerprints only.
- Transactional replies are templates; free text is promise-guarded. Opt-outs are enforced at the only send path.
- Rotating `APP_SECRET`: `cmd/rekey` moves the stored TMS keys and the opt-outs to the new secret, or changes nothing if one would be lost ([runbook §10](docs/runbook.md#10-rotating-app_secret)).

## What it costs in production

The demo runs on free Gemini and Groq keys, so today it costs ₹0. In production both are paid. Official list prices, read on 24 Dec 2026, at ₹92.9 to the dollar and before GST:

| Model | Input, per million tokens | Cached input | Output, per million tokens | Our average "understand this message" call | Our average "steer back to the delivery" reply |
|---|---|---|---|---|---|
| **Gemini 3.1 Flash-Lite** (cheaper) | $0.25 = **₹23.23** | $0.025 = ₹2.32 | $1.50 = **₹139.35** | **₹0.064** | **₹0.020** |
| Groq `gpt-oss-120b` | $0.33 = ₹30.66 | $0.17 = ₹15.79 | $0.71 = ₹65.96 | ₹0.088 | ₹0.024 |

We replayed the same 80 hard conversations through each model. Both needed 17 calls: ₹0.74 on Gemini and ₹0.98 on Groq, so **Gemini is about 25% cheaper** and every cost quoted in this repo uses it (the console prices whichever model really answered). Groq is the faster one (0.8 s against 1.2 s) and stays as the backup: `LLM_PROVIDER=gemini,groq`.

| Per rescued shipment | Cost |
|---|---|
| WhatsApp messages, ₹0.115 + 18% GST = ₹0.136 each | ₹0.63 to ₹1.02 |
| Gemini 3.1 Flash-Lite, measured | about ₹0.03 on hard conversations, under ₹0.01 on the client's samples, where the rules understood every message |
| **Total** | **₹0.63 to ₹1.06** |
| If every conversation needed one Gemini call | about ₹1.20 |

So 1,000 rescues cost roughly ₹630 to ₹1,060 and avoid about ₹1,75,000 of return freight at ₹175 each. Hosting and staff time are not included. The paid Gemini tier also does not use our prompts to improve Google's products; the free tier does. Sources and method: [docs/eval_report.md](docs/eval_report.md#latency-and-cost).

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
- [x] Recorded eval report (dev, holdout and two harder sets) with the cost per rescue: ₹0.63 to ₹1.06 with Gemini 3.1 Flash-Lite
- [x] Persona simulator and red-team runner: 6 customers and 9 attackers in 5 languages (`make persona`)
- [x] Browser smoke test with Playwright, run on every push (`make e2e`)
- [x] Telegram as a second channel, off until a free bot token is set ([how](docs/runbook.md#telegram)). The live demo is connected to [@Dellivered_bot](https://t.me/Dellivered_bot); whole conversations are tested against a fake Bot API
- [x] Re-attempt success from the TMS after the booked day; the sandbox never delivers anything, so there it says "no result yet"
- [x] "Settle now" for writes whose answer was lost, and `cmd/rekey` to rotate `APP_SECRET`
- [x] Hindi, Hinglish, Tamil and Tanglish templates compared line by line with the English by an AI, mistakes fixed ([sheet](internal/agent/templates/REVIEW.md))

**Before a real launch:** a native speaker of each language should read that sheet, which nobody has done yet. WhatsApp needs a business account and approved templates, and real phone calls need telecom registration; both are outside this pilot.

## Licence

MIT, see [LICENSE](LICENSE).
