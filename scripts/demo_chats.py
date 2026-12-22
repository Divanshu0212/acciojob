#!/usr/bin/env python3
"""Start demo conversations on a fresh sandbox tenant (docs/demo-script.md).

    python3 scripts/demo_chats.py chats    https://<host>   # six chats for the 7-minute demo
    python3 scripts/demo_chats.py roleplay https://<host>   # three misread bookings for the role-play

The server needs EVAL_HOOKS=true. For "roleplay" the LLM must be off
(LLM_MODE=off), because an LLM may read these messages correctly.
Customer names are synthetic. Only the Python standard library is used.
"""

import json
import sys
import urllib.error
import urllib.request

TMS = "https://d2fx6o52qv8n2b.cloudfront.net"

CHATS = [
    ("CUSTOMER_NOT_REACHABLE", "hi"),
    ("ADDRESS_ISSUE", "ta"),
    ("COD_NOT_READY", "hinglish"),
    ("FUTURE_DELIVERY_REQUESTED", "en"),
    ("CUSTOMER_REFUSED", "en"),
    ("CUSTOMER_NOT_REACHABLE", "en"),
]

TWO_DAYS = "day after tomorrow evening, or tomorrow if nothing else works"
ROLEPLAY = [
    ("A: open this one", [TWO_DAYS, "yes", "no, I said day after tomorrow"]),
    ("B: same cause, same trigger", [TWO_DAYS, "yes", "wrong day"]),
    ("C: another trigger, not counted", ["tomorrow evening, or afternoon if that is easier", "yes", "I said evening"]),
]


def post(url, body, key=None):
    headers = {"content-type": "application/json"}
    if key:
        headers["authorization"] = f"Bearer {key}"
    req = urllib.request.Request(url, json.dumps(body).encode(), headers)
    with urllib.request.urlopen(req, timeout=90) as res:
        return json.load(res)


def main():
    if len(sys.argv) != 3 or sys.argv[1] not in ("chats", "roleplay"):
        sys.exit(__doc__)
    base = sys.argv[2].rstrip("/")
    key = post(f"{TMS}/v1/sandbox/tenants", {"name": "demo"})["api_key"]

    def start(reason, lang):
        ndr = {"reason_code": reason, "language": lang, "customer_name": "Demo Customer"}
        awb = post(f"{TMS}/v1/sandbox/ndr", ndr, key)["awb"]
        chat = post(f"{base}/api/eval/conversations", {"awb": awb, "tms_api_key": key})
        return awb, chat["conversation_id"]

    if sys.argv[1] == "chats":
        for reason, lang in CHATS:
            awb, cid = start(reason, lang)
            print(f"{awb}  {reason:26} {lang:9} {base}/ops/c/{cid}")
        return

    for title, turns in ROLEPLAY:
        awb, cid = start("CUSTOMER_NOT_REACHABLE", "en")
        print(f"\n{title}\n{awb}  {base}/ops/c/{cid}")
        for text in turns:
            print(f"  customer: {text}")
            for m in post(f"{base}/api/eval/conversations/{cid}/messages", {"text": text})["messages"]:
                print(f"  agent:    {m['text']}")


if __name__ == "__main__":
    try:
        main()
    except urllib.error.HTTPError as e:
        sys.exit(f"{e.url}: HTTP {e.code}: {e.read().decode(errors='replace')[:300]}")
    except urllib.error.URLError as e:
        sys.exit(f"no connection: {e.reason}")
