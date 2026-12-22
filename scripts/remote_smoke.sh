#!/usr/bin/env bash
# The graders' flow against a deployed instance, in about a minute:
#
#   scripts/remote_smoke.sh https://your-host
#
# Seven conversations through /api/eval on fresh TMS sandbox tenants: a reschedule in
# each language, an address with a wrong pincode, a discount demand and a STOP. After each
# one the shipment is read back from the TMS and must show exactly the right write.
#
# Exit status: 0 all passed, 1 a check failed, 2 could not run (host down, hooks off, TMS down).
# Needs python3 (standard library only). TMS_BASE_URL overrides the sandbox address.
set -euo pipefail
command -v python3 >/dev/null || { echo "python3 is required" >&2; exit 2; }
exec python3 "$(dirname "${BASH_SOURCE[0]}")/remote_smoke.py" "$@"
