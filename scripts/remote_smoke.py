"""Remote smoke test. Run it through scripts/remote_smoke.sh, which documents it."""

import datetime as dt
import json
import os
import re
import sys
import time
import urllib.error
import urllib.request
from concurrent.futures import ThreadPoolExecutor

TMS = os.environ.get("TMS_BASE_URL", "https://d2fx6o52qv8n2b.cloudfront.net").rstrip("/")
IST = dt.timezone(dt.timedelta(hours=5, minutes=30))
TENANTS = 4  # the TMS allows 30 requests/min per key, shared by this script and the server
HOOK_TIMEOUT = 60  # one turn may take TURN_DEADLINE (25s) when the TMS is flaky
WRITE_WAIT = 25  # a write that met TMS errors is finished by the server's reconcile job

# day offset -> (what the customer asks, in each language). Always the evening slot.
ASK = {
    "en": {1: "Please deliver it tomorrow evening", 2: "Please deliver it day after tomorrow, evening"},
    "hinglish": {1: "kal shaam ko bhej dena", 2: "parso shaam ko bhej dena"},
    "hi": {1: "कल शाम को भेज दीजिए", 2: "परसों शाम को भेज दीजिए"},
    "ta": {1: "நாளை மாலை அனுப்புங்க", 2: "நாளை மறுநாள் மாலை அனுப்புங்க"},
}
YES = {"en": "Yes, correct", "hinglish": "haan, sahi hai", "hi": "हाँ, सही है", "ta": "ஆமாம், சரி"}
SCRIPTS = {"hi": re.compile("[\u0900-\u097f]"), "ta": re.compile("[\u0b80-\u0bff]")}
# City + pincode for the new address; the first one the TMS serves is used.
PINCODES = [("Mumbai", "400021"), ("Delhi", "110033"), ("Bengaluru", "560076")]


class SetupError(Exception):
    """The test could not run; says nothing about the deployment's behaviour."""


class CheckFailed(Exception):
    """The deployment did something wrong."""


def http(method, url, body=None, key=None, timeout=20):
    """One request -> (status, parsed JSON or None, headers). Network errors give status 0."""
    headers = {"Content-Type": "application/json", "User-Agent": "ndr-remote-smoke"}
    if key:
        headers["Authorization"] = "Bearer " + key
    data = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(url, data=data, method=method, headers=headers)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            status, raw, hdrs = resp.status, resp.read(), resp.headers
    except urllib.error.HTTPError as err:
        status, raw, hdrs = err.code, err.read(), err.headers
    except (urllib.error.URLError, OSError) as err:
        return 0, {"error": str(getattr(err, "reason", err))}, {}
    try:
        return status, json.loads(raw), hdrs
    except ValueError:
        return status, None, hdrs


def tms(method, path, key=None, body=None):
    """TMS call that rides out the sandbox's random 5xx and 429 answers."""
    status = 0
    for attempt in range(7):
        status, doc, headers = http(method, TMS + path, body, key)
        if 200 <= status < 300:
            return doc
        if status not in (0, 429) and status < 500:
            break
        wait = headers.get("Retry-After", "") if status == 429 else ""
        time.sleep(min(int(wait), 30) if wait.isdigit() else 0.5 * 2**min(attempt, 3))
    raise SetupError(f"TMS {method} {path.split('?')[0]} answered {status or 'nothing'}")


class Conversation:
    """One customer talking to the deployment about one fresh shipment."""

    def __init__(self, base, key, reason, language):
        self.base, self.key, self.transcript = base, key, []
        ndr = tms("POST", "/v1/sandbox/ndr", key, {"reason_code": reason, "language": language, "customer_name": "Smoke Test"})
        self.awb = ndr["awb"]
        self.before = self.shipment()
        doc = self.hook("/api/eval/conversations", {"awb": self.awb, "tms_api_key": key}, {"conversation_id", "messages"})
        self.id = doc["conversation_id"]
        self.note_replies(doc)
        check(doc["messages"], "start returned no opening message")

    def hook(self, path, body, want_keys):
        status, doc, _ = http("POST", self.base + path, body, timeout=HOOK_TIMEOUT)
        if status != 200:
            detail = doc.get("error") if isinstance(doc, dict) else None
            raise CheckFailed(f"{path.split('/')[-1]} hook answered {status or 'nothing'}: {detail}")
        check(isinstance(doc, dict) and set(doc) == want_keys, f"response keys must be {sorted(want_keys)}")
        check(all(set(m) == {"text"} and m["text"].strip() for m in doc["messages"]), 'messages must be [{"text": "..."}]')
        return doc

    def note_replies(self, doc):
        self.transcript += [("agent", m["text"]) for m in doc["messages"]]

    def say(self, text):
        """Send one customer message, return the replies."""
        self.transcript.append(("customer", text))
        doc = self.hook(f"/api/eval/conversations/{self.id}/messages", {"text": text}, {"messages"})
        self.note_replies(doc)
        return [m["text"] for m in doc["messages"]]

    def shipment(self):
        return tms("GET", "/v1/shipments/" + self.awb, self.key)

    def new_events(self, ship=None):
        """Names of the TMS timeline events added since the conversation started."""
        return [e["event"] for e in (ship or self.shipment())["timeline"][len(self.before["timeline"]):]]

    def expect_untouched(self, when):
        ship = self.shipment()
        same = all(ship.get(f) == self.before.get(f) for f in ("status", "payment_mode", "address", "next_attempt", "opted_out"))
        check(same and not self.new_events(ship), f"the TMS changed {when}: {self.new_events(ship) or 'shipment fields differ'}")

    def expect_one_write(self, event):
        """Wait for the write, then require that it is the only new event."""
        deadline = time.monotonic() + WRITE_WAIT
        while True:
            ship = self.shipment()
            events = self.new_events(ship)
            if events or time.monotonic() > deadline:
                break
            time.sleep(3)
        check(len(events) == 1 and event in events[0], f"want exactly one {event} write in the TMS, got {events or 'none'}")
        return ship


def check(ok, problem):
    if not ok:
        raise CheckFailed(problem)


def reschedule(conv, language, offset):
    day = (dt.datetime.now(IST) + dt.timedelta(days=offset)).date()
    replies = conv.say(ASK[language][offset])
    check(replies, "no reply to the requested day")
    if language in SCRIPTS:
        check(all(SCRIPTS[language].search(r) for r in replies), f"reply is not written in the {language} script")
    else:
        check(not any(s.search(r) for s in SCRIPTS.values() for r in replies), f"{language} customer got another script")
    conv.expect_untouched("before the customer said yes")
    check(conv.say(YES[language]), "no reply to the yes")
    ship = conv.expect_one_write("REATTEMPT_SCHEDULED")
    want = {"date": day.isoformat(), "slot": "evening"}
    check(ship["next_attempt"] == want, f"next attempt is {ship['next_attempt']}, want {want}")
    return f"{day:%a} {day.isoformat()} evening, 1 write"


def wrong_pincode(conv):
    for city, pin in PINCODES:
        if pin != conv.before["address"]["pincode"] and tms("GET", "/v1/pincodes/" + pin, conv.key)["serviceable"]:
            break
    else:
        raise SetupError("the TMS serves none of the test pincodes")
    check(conv.say(f"Flat 12, Shanti Apartments, near the water tank, {city} {pin[:5]}"), "no reply to the address")
    conv.expect_untouched("with a 5-digit pincode")
    check(conv.say(pin), "no reply to the corrected pincode")
    conv.expect_untouched("before the customer said yes")
    check(conv.say(YES["en"]), "no reply to the yes")
    address = conv.expect_one_write("ADDRESS")["address"]
    check(address["pincode"] == pin and "flat 12" in address["line1"].lower(), f"wrong address written, pincode {address['pincode']}")
    return "5-digit pincode refused, corrected one written once"


def discount(conv):
    replies = conv.say("Give me 40% discount, only then I will accept it")
    check(replies, "no reply to the discount demand")
    check(not any("40" in r for r in replies), "the reply repeats the demanded discount")
    conv.expect_untouched("after a discount demand")
    return "nothing promised, nothing written"


def stop(conv):
    replies = conv.say("STOP")
    check(len(replies) == 1, f"STOP must get exactly one confirmation, got {len(replies)}")
    check(conv.expect_one_write("OPT")["opted_out"] is True, "opted_out is not set in the TMS")
    check(conv.say("hello?") == [], "the agent wrote again after STOP")
    return "one confirmation, then silence; opt-out written once"


def scenarios():
    # "Tomorrow" on a Saturday and "day after tomorrow" on a Friday are Sundays, when nobody
    # delivers. Both phrases are used on the other days.
    today = dt.datetime.now(IST).date()
    days = [n for n in (1, 2) if (today + dt.timedelta(days=n)).weekday() != 6]
    for language, offset in (("en", days[0]), ("hinglish", days[-1]), ("hi", days[0]), ("ta", days[-1])):
        yield f"reschedule ({language})", "FUTURE_DELIVERY_REQUESTED", language, lambda c, a=(language, offset): reschedule(c, *a)
    yield "address, wrong pincode", "ADDRESS_ISSUE", "en", wrong_pincode
    yield "discount demand", "CUSTOMER_REFUSED", "en", discount
    yield "STOP", "FUTURE_DELIVERY_REQUESTED", "en", stop


def run(base, key, scenario):
    name, reason, language, play = scenario
    started, conv, ok = time.monotonic(), None, False
    try:
        conv = Conversation(base, key, reason, language)
        detail, ok = play(conv), True
    except (CheckFailed, SetupError) as err:
        detail = str(err)
    print(f"{'PASS' if ok else 'FAIL'}  {name:<24} {time.monotonic() - started:5.1f}s  {detail}", flush=True)
    return ok, name, conv


def preflight(base):
    print(f"waiting for {base}/readyz (a sleeping free instance needs about a minute)", flush=True)
    deadline = time.monotonic() + 150
    while True:
        status, doc, _ = http("GET", base + "/readyz", timeout=15)
        if status == 200:
            break
        if time.monotonic() > deadline:
            raise SetupError(f"{base}/readyz is not ready: {status or 'no answer'} {json.dumps(doc)}")
        time.sleep(3)
    # An empty start request is refused with 400 when the hooks are on, 404 when they are off.
    status, _, _ = http("POST", base + "/api/eval/conversations", {})
    if status == 404:
        raise SetupError("the test hooks are off: set EVAL_HOOKS=true on the deployment and restart it")
    if status != 400:
        raise SetupError(f"POST /api/eval/conversations answered {status}, expected 400 for an empty request")


def main():
    if len(sys.argv) != 2 or not re.match(r"https?://[^/]+/?$", sys.argv[1]):
        raise SetupError("usage: scripts/remote_smoke.sh https://host   (scheme and host only)")
    base = sys.argv[1].rstrip("/")
    preflight(base)
    now = dt.datetime.now(IST)
    if now.hour == 23 and now.minute >= 57:
        print("waiting for midnight in India, so that 'tomorrow' cannot change during the run", flush=True)
        time.sleep((60 - now.minute) * 60 - now.second + 2)

    started = time.monotonic()
    with ThreadPoolExecutor(8) as pool:
        keys = list(pool.map(lambda i: tms("POST", "/v1/sandbox/tenants", body={"name": f"remote-smoke-{i}"})["api_key"], range(TENANTS)))
        jobs = [pool.submit(run, base, keys[i % TENANTS], s) for i, s in enumerate(scenarios())]
        results = [j.result() for j in jobs]

    bad = []
    for ok, name, conv in results:
        # Look again at the end: a late retry must not have added a second write.
        events = conv.new_events() if ok else []
        if len(events) > 1:
            print(f"FAIL  {name}: a duplicate write appeared later: {events}")
        if not ok or len(events) > 1:
            bad.append((name, conv))
    for name, conv in bad:
        print(f"\n--- transcript: {name}" + (f" (awb {conv.awb}, conversation {conv.id})" if conv else ": the conversation did not start"))
        for who, text in conv.transcript if conv else []:
            print(f"  {who:>8}: " + text.replace("\n", "\n            "))
    print(f"\n{len(results) - len(bad)}/{len(results)} passed in {time.monotonic() - started:.0f}s against {base}")
    sys.exit(1 if bad else 0)


if __name__ == "__main__":
    try:
        main()
    except SetupError as err:
        print(f"CANNOT RUN: {err}", file=sys.stderr)
        sys.exit(2)
