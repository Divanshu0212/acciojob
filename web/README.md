# Dellivery web (customer chat + ops console)

React SPA served by the Go binary: `vite build` writes `web/dist`, which `web/embed.go` embeds (`//go:embed all:dist`). The API it talks to is specified in `docs/api-contract.md`.

## Run

```bash
cd web
npm install

# 1. Mock mode: no backend needed. Fake data, fake SSE, fake voice call.
npm run dev:mock          # http://localhost:5173/ops  (login ritu/pass = lead, fatima/pass = ops)
                          # customer chat: http://localhost:5173/c/c-1001?t=demo-c-1001

# 2. Against the Go backend on :8080 (Vite proxies /api, SSE included)
npm run dev

# 3. Production build, embedded by the Go server
npm run build             # tsc + vite build → web/dist (+ recreates dist/.gitkeep)

npm run typecheck         # tsc --noEmit (strict)
npm run lint              # eslint (flat config)
npm test                  # vitest + Testing Library
```

Mock mode is enabled by `VITE_MOCK=1`. The mock modules (`src/mocks/*`) load only through dynamic imports guarded by `import.meta.env.VITE_MOCK`, so they are left out of the production bundle (checked: no mock strings in `dist/assets`).

Mock data lives in each browser tab: a message sent in the chat tab does not show up in an ops tab. The exception is **Call customer**, which is bridged across tabs with a BroadcastChannel, so the customer chat open in another tab will ring. The chat header also has a **Simulate call** button in mock mode.

## Routes

| Route | What |
|---|---|
| `/c/:id?t=` | Customer chat (WhatsApp look). Chips are quick replies, the payment card opens in a new tab, optimistic bubbles with ticks, typing indicator, SSE. The incoming-call screen uses the Web Speech API (Chrome) |
| `/login` | Ops login (HttpOnly cookie set by the backend) |
| `/ops` | Queue: tabs with live counts (waiting, scheduled, in progress, needs human, done), why each row ranks where it does, Start per row and "Start top N" (lead), filters, server-side order and paging, SLA countdown; cards on phones |
| `/ops/c/:id` | Workbench: transcript, Timeline (merged with TMS, drift highlighted), Decision Trace, Outcome & Writes, takeover, quick actions, handoff card, approve, call |
| `/ops/c/:id/incident` | "What happened?": result, what was said and done, why, who else is affected, what to do now; copies as text for an email |
| `/ops/metrics` | KPIs, funnel, TTR histogram, breakdowns, cost meter vs the ₹10 target |
| `/ops/resilience` | Token gauges, lane depths, breaker, calls by status, write counters, duplicate writes prevented, recent calls, Chaos panel (lead only) |
| `/ops/insights` | Computed finding on disputed attempts, heatmap and chart by hour, pincode table, address hotspots, recommendations |
| `/ops/brands` | BrandConfig editor with the autonomy dial (lead only edits) |
| `/ops/settings` | Global kill switch with a confirm step on the page, per-brand kill switches, eval hooks, LLM, "Fire due reminders now" |
| `/ops/privacy/:id` | Raw vs masked LLM payloads, PII canary (lead only) |

## Structure

```
src/
  api/        types.ts (contract types) · client.ts (fetch + ApiError + mock switch)
              sse.ts (EventSource hook, reconnect, Last-Event-ID) · cache.ts (pure SSE→cache reducers)
              hooks.ts (TanStack Query hooks per endpoint) · changes.ts (row-flash tracker)
  mocks/      db.ts (seeded state + rules mini-agent) · server.ts (every endpoint)
              sse.ts (fake event bus + tickers) · metrics.ts · strings.ts (en/hinglish/hi/ta)
  components/ ui/* (shadcn-style on Radix) · Layout · badges · KpiStrip · charts
  lib/        dates.ts (IST window, Sunday rule) · speech.ts (TTS/STT) · labels · utils
  pages/chat  ChatPage · ChatView · PayCard · CallScreen · i18n
  pages/ops   one file per page, queue/* for the queue's cells, start bar and texts,
              conversation/* for the workbench tabs and dialogs
  test/       cache, chips/pay card, reschedule dates, mock API smoke, route smoke
```

Theme: light/dark follows `prefers-color-scheme`. Fonts: Noto Sans, Noto Sans Devanagari and Noto Sans Tamil (Google Fonts) with system fallbacks, chosen per bubble through `lang`.

## Contract notes (frontend assumptions)

- `outcome=rescued` is used as a list filter alias for `reattempt|address_update|prepaid`. The "Rescued today" view adds `resolved_from` = today (IST).
- `state=` may be a comma-separated list.
- `Write.status` values the UI styles: `SUCCEEDED`, `SUCCEEDED_RECONCILED`, `PENDING`, `REJECTED`, plus `AWAITING_APPROVAL` for `approve_writes` brands (the Approve button appears on that status).
- Chat POST `{messages}` holds agent replies only. The customer's own message comes back over SSE `message` (`direction:"in"`) and replaces the optimistic bubble with the same text. Everything is deduplicated by `id`.
- SSE: the backend should send `id:` lines. If the connection is closed for good, the client reconnects with `?last_event_id=` (a new EventSource cannot set headers).
- Privacy: `llm_calls[].raw_prompt` is an optional extension. Without it, the page shows the raw customer messages next to the masked prompts.
- Rows move live: `queue.updated` adds waiting NDRs in their sorted place, and a `conversation.updated` whose `ndr_event_id` matches a waiting row replaces it (`src/api/cache.ts`). `sortKey` there mirrors the server's order.
- Decision Trace checks (`src/lib/trace.ts`): `ok: false` from a guard (promise refused, opt-out respected, ...) reads as handled; only failed validation or writes read as failed, and so does any check name the page does not know.
- Drift (`detectDrift` in `TimelineTab.tsx`) is judged only on a TMS answer newer than our write: a written outcome expects its TMS event as the latest meaningful one: reattempt → `REATTEMPT_SCHEDULED`, prepaid → `PAYMENT_LINK_SENT`, rto → `RTO_CONFIRMED`. Any other later event, or no event at all, is flagged (`NDR`, `OUT_FOR_DELIVERY`, `PICKED_UP`, `IN_TRANSIT` are neutral). Address updates and opt-outs are not checked here: they are verified from shipment state (`address`, `opted_out`) on the backend.
- Speech languages: `hi → hi-IN`, `ta → ta-IN`, `en/hinglish/tanglish → en-IN`, so that Roman text comes back for the rules NLU.

## Demo screenshot checklist

1. Phone-width customer chat (`/c/c-1001`): Hindi script, day/slot chips, double ticks, date separator.
2. Tamil chat (`/c/c-1002`) asking again after a 5-digit pincode.
3. COD chat with the payment-link card (find a resolved COD_NOT_READY row).
4. Incoming-call screen with Accept/Decline, then live captions.
5. Queue: KPI strip, the "Needs human" tab, Start on a waiting row, flag icons, a red SLA countdown, a row flashing on a live update.
6. Workbench `c-1001`: Decision Trace with the LLM step open (validation ✓/✗, TMS calls with idempotency keys).
7. Outcome & Writes: a `SUCCEEDED_RECONCILED` write with 2 attempts.
8. Timeline drift banner (`c-1008`).
9. Takeover on `c-1003`: handoff card, "Use" suggested reply, Reschedule dialog with no Sunday.
10. Resilience with chaos on: duplicate writes prevented climbing, breaker badge, recent calls in red.
11. Metrics: funnel, cost meter against the ₹10 line.
12. Insights heatmap with night hours dark, plus recommendation cards.
13. Brands autonomy dial; Settings kill switch confirm step; Privacy raw vs masked with the canary PASS badge.
