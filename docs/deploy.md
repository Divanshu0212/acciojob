# Deploy

The graders need a public HTTPS URL with `EVAL_HOOKS=true`. Every path below sets that.

| Path | Cost | Your time | Use it when |
|---|---|---|---|
| **1. Render + Neon** (recommended) | free, no VM to run | ~10 min | Default |
| 2. Cloud VM | free tier, card needed at sign-up | ~10 min + VM creation | It must stay up for more than two weeks, or never sleep |
| 3. Laptop tunnel | free, no account | 1 min | Demo, or the others are down |

Then, for any path, run the [check](#check-any-deployment) and put the URL in the README.

## 1. Render + Neon

1. **Database.** [neon.com](https://neon.com) → new project → region **AWS Singapore**. Press *Connect*, switch **Connection pooling off** and copy the string. The host must not contain `-pooler`: the job queue uses `LISTEN` and session locks, which Neon's pooler does not support.
2. **Sandbox tenant** for the console queue. Copy `api_key` from the answer:
   ```bash
   curl -sX POST https://d2fx6o52qv8n2b.cloudfront.net/v1/sandbox/tenants \
     -H 'Content-Type: application/json' -d '{"name":"ndr-rescue-console"}'
   ```
3. **Service.** Open <https://render.com/deploy?repo=https://github.com/Divanshu0212/acciojob>, sign in with GitHub and fill in the three values it asks for:

   | Variable | Value |
   |---|---|
   | `DATABASE_URL` | the Neon string from step 1 |
   | `OPS_USERS` | `ritu:lead:<password>,fatima:ops:<password>` with your own passwords |
   | `TMS_API_KEY` | the key from step 2 |

   Confirm. `render.yaml` does the rest. The first build takes several minutes.
4. **Keep it awake.** A free service sleeps after 15 quiet minutes. While it starts again, Render can answer 502 for up to a minute, which could fail a grader's first call. Let a free cron service such as [cron-job.org](https://cron-job.org) request `https://<service>.onrender.com/healthz` (time zone Asia/Kolkata). The database limit below allows one of these per calendar month, not both:

   | For | Schedule | Result |
   |---|---|---|
   | Up to 16 days in the month | `*/10 * * * *`, day and night | Always ready on those days |
   | The whole month | `*/10 9-19 * * *`, 09:00 to 20:00 | 88 of Neon's 100 compute-hours in a month of 31 days. At night the first visitor waits for the start |

   The `keepalive` workflow in GitHub (variable `KEEPALIVE_URL`) is only a backup: it asks for a run every 5 minutes, but in our repository GitHub started one every 4 to 7 hours.

**Free-tier limits**
- **Neon: 100 compute-hours a month**, which is 400 hours at the smallest size (0.25 CU), or about 16 days without a break. Our job queue keeps the database awake whenever the server is awake. Set the largest compute size to 0.25 in Neon too, so that it never uses more, and watch *Usage* in its console.
- **Render: 750 instance-hours a month** for the whole workspace, enough for this one service.
- Open the URL shortly before a live demo, in case it is asleep.

## 2. Cloud VM

Any Ubuntu 22.04 or 24.04 VM, x86-64 or ARM64. Free: Oracle Always Free (`VM.Standard.A1.Flex`, or `VM.Standard.E2.1.Micro` when A1 has no capacity) or GCP `e2-micro` in a US free-tier region.

1. Create the VM, allow inbound **TCP 80 and 443** in the cloud firewall (Oracle: subnet *security list*; GCP: tick *Allow HTTP / HTTPS traffic*), and paste [`deploy/cloud-init.yaml`](../deploy/cloud-init.yaml) as *cloud-init script* / *user data*.
2. Wait 5 minutes with the prebuilt image, or up to 20 when the VM has to build it. The site is `https://<public-ip-with-dashes>.sslip.io`, for example `https://203-0-113-7.sslip.io`. No domain is needed.
3. Read the generated console logins:
   ```bash
   sudo grep OPS_USERS /opt/ndr-rescue/.env
   ```

The script installs Docker, clones the repo, generates all secrets on the VM, creates a sandbox tenant and starts the server, Postgres and Caddy (HTTPS). Everything starts again after a reboot.

- **VM already exists:** install the packages listed in `cloud-init.yaml`, clone the repo, run `make prod`.
- **Own domain:** point it at the VM first and set `DOMAIN=` in the `write_files` part of `cloud-init.yaml`, or run `DOMAIN=ndr.example.org make prod`.
- **Update:** `sudo ndr-update`. Secrets and data are kept.
- **No answer?** `tail -50 /var/log/cloud-init-output.log`, then `cd /opt/ndr-rescue && sudo docker compose --profile prod logs caddy api`. No certificate almost always means port 80 or 443 is still closed.
- **Prebuilt image:** the `release` workflow publishes `ghcr.io/divanshu0212/acciojob:latest` for both CPU types after each green CI run on `main`. The package is public, so the VM can pull it without logging in; if a pull ever fails, the VM builds from source.

## 3. Laptop tunnel

```bash
make env       # first time only; then change APP_SECRET and the OPS_USERS passwords in .env
make tunnel    # starts the stack if needed and prints an https://….trycloudflare.com address
```

The address is temporary: it stops when the script ends, the laptop sleeps or the network drops, and changes on every start. Quick tunnels do not carry server-sent events, so the console does not update live through it; the graders' hooks work normally.

## Check any deployment

```bash
make smoke URL=https://<host>
```

This plays the graders' flow in under a minute, on fresh sandbox tenants: a reschedule in each of the 4 languages, an address with a wrong pincode, a discount demand and a STOP. It reads every shipment back from the TMS and requires exactly the right write, none before the customer's yes and silence after STOP. `7/7 passed` means ready. Exit status 1 is a wrong result (the transcript is printed), 2 means it could not run and says why, for example `EVAL_HOOKS` off.

Then open `https://<host>/ops`, log in, and check that the queue fills within a few minutes.

## Settings

[`deploy/env.prod.example`](../deploy/env.prod.example) explains every variable. For grading, the no-reply reminder comes after 1 minute and the handoff to the desk after 2; a real pilot would use hours.

The agent works without an LLM, and the blueprint starts that way. With one, the LLM reads the messages the rules are unsure about (masked text only), and the Privacy page has prompts to show. To switch it on, add these under *Environment* on Render, or to `/opt/ndr-rescue/.env` on the VM followed by `sudo ndr-update`:

| Variable | Value |
|---|---|
| `LLM_PROVIDER` | `groq,gemini` (tried in this order). With paid keys use `gemini,groq`: Gemini 3.1 Flash-Lite is the cheaper one, about ₹0.064 per call |
| `GROQ_MODEL`, `GEMINI_MODEL` | `openai/gpt-oss-120b`, `gemini-3.1-flash-lite` |
| `GROQ_API_KEYS`, `GEMINI_API_KEYS` | one or more keys, separated by commas |
| `LLM_KEY_RPM` | requests a minute per key, e.g. `gemini=10,groq=25` |

Check the keys first: `go run ./cmd/llmcheck -env <file>`. When every key is out of quota the rules carry on alone. *Settings* in the console names the provider in use.
