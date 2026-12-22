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
- Moving to WhatsApp means a channel adapter plus template registration. A formal adapter interface and Telegram/WhatsApp adapters are **next** (not built).
