# ADR 0004: Web chat and browser voice instead of WhatsApp BSP / telephony

**Status:** accepted · 21 Dec 2026

## Context
The brief asks for chat in the customer's language and the bonus asks for a voice call to non-responders. WhatsApp Business needs a BSP, Meta-approved templates and a business verification; outbound voice in India needs TRAI DLT headers, DND scrubbing and a 09:00–21:00 window. None of that fits a 5-day pilot or a free budget.

## Decision
- Customer channel: a WhatsApp-style web chat (`/c/{id}?t=<HMAC token>`) with chips, payment-link card, ticks and SSE.
- Voice: the console's "Call customer" rings the open chat; the browser speaks via `speechSynthesis` and listens via Web Speech recognition (`hi-IN`, `ta-IN`, `en-IN`); transcripts go through the same engine turn (`POST /api/chat/conversations/{id}/call/{call_id}/turn`).
- The cost meter still models WhatsApp utility pricing (₹0.136 per outbound message, `MSG_COST_INR`) so ₹/rescue is realistic.

## Consequences
- ₹0 channel cost, demoable live, same engine path as production.
- Browser voice works in Chrome only and needs the customer page open; it is a demo of the flow, not real telephony.
- Moving to WhatsApp means a channel adapter plus template registration (out of scope for the pilot).

## Update, 24 Dec 2026: Telegram
`internal/telegram` carries the same conversations over a Telegram bot, which is free and needs no approval. It shows that a new channel is an adapter and not a rewrite: inbound text goes to the same engine turn, and outbound text is only what the gateway already checked and stored, so STOP, the promise guard, takeover and the kill switch apply unchanged. A bot cannot write first, so the customer opens a signed link. It is off unless `TELEGRAM_BOT_TOKEN` is set, and whole conversations are tested against a fake Bot API. The live demo has a bot connected.
