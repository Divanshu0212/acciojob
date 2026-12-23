import { expect, test, type APIRequestContext, type Page } from "@playwright/test";

const TMS = process.env.E2E_TMS_URL ?? "";
const KEY = process.env.E2E_TMS_KEY ?? "";
const auth = { authorization: `Bearer ${KEY}` };

/** A day the courier can come: tomorrow, or the day after when that is Sunday (IST). */
function day(): string {
  const tomorrow = new Date(Date.now() + 24 * 3600_000).toLocaleDateString("en-GB", { weekday: "long", timeZone: "Asia/Kolkata" });
  return tomorrow === "Sunday" ? "day after tomorrow" : "tomorrow";
}

/** A new failed delivery, contacted through the eval hook (works at any hour). */
async function contact(request: APIRequestContext, language: string): Promise<{ awb: string; id: string }> {
  const ndr = await request.post(`${TMS}/v1/sandbox/ndr`, { headers: auth, data: { reason_code: "CUSTOMER_NOT_REACHABLE", language, customer_name: "Smoke Test" } });
  expect(ndr.status()).toBe(201);
  const { awb } = (await ndr.json()) as { awb: string };
  const conv = await request.post("/api/eval/conversations", { data: { awb, tms_api_key: KEY } });
  expect(conv.ok()).toBeTruthy();
  return { awb, id: ((await conv.json()) as { conversation_id: string }).conversation_id };
}

async function login(page: Page, user: string, password: string) {
  await page.goto("/ops");
  await page.getByLabel("Username").fill(user);
  await page.getByLabel("Password").fill(password);
  await page.keyboard.press("Enter");
  await expect(page.getByRole("region", { name: "Live KPIs" })).toBeVisible();
}

async function say(chat: Page, text: string) {
  await chat.locator("#composer").fill(text);
  await chat.locator("#composer").press("Enter");
}

test("a customer books a new day, and the desk sees it", async ({ page, context, request }) => {
  await login(page, "lead", "e2e-lead");
  const { awb, id } = await contact(request, "en");
  await page.goto(`/ops/c/${id}`);
  await expect(page.getByText(awb).first()).toBeVisible();

  // The customer opens the link the desk sees.
  const url = await page.locator('a[href*="/c/"][target="_blank"]').first().getAttribute("href");
  const chat = await context.newPage();
  await chat.goto(url ?? "");
  const log = chat.getByRole("log");
  await expect(log).toContainText("When should we come again?");
  await say(chat, `${day()} evening please`);
  await expect(log).toContainText(/Just to confirm|Reply YES|correct\?/);
  await say(chat, "yes");
  await expect(log).toContainText(/Done/);

  // Exactly one write on the TMS, and the console shows it without a reload.
  const ship = (await (await request.get(`${TMS}/v1/shipments/${awb}`, { headers: auth })).json()) as {
    status: string;
    next_attempt: { slot: string };
    timeline: { event: string }[];
  };
  expect(ship.status).toBe("REATTEMPT_SCHEDULED");
  expect(ship.next_attempt.slot).toBe("evening");
  expect(ship.timeline.filter((e) => e.event === "REATTEMPT_SCHEDULED")).toHaveLength(1);
  await expect(page.getByText("yes", { exact: true }).first()).toBeVisible();
});

test("a person takes over and the customer reads the reply live", async ({ page, context, request }) => {
  await login(page, "desk", "e2e-desk");
  const { id } = await contact(request, "hi");
  await page.goto(`/ops/c/${id}`);
  const url = await page.locator('a[href*="/c/"][target="_blank"]').first().getAttribute("href");
  const chat = await context.newPage();
  await chat.goto(url ?? "");
  await expect(chat.getByRole("log")).toContainText("नमस्ते");

  await page.getByRole("button", { name: /take over/i }).click();
  const text = "नमस्ते, मैं आपकी मदद करती हूँ।";
  const box = page.getByRole("textbox").last();
  await expect(box).toBeEnabled();
  await box.fill(text);
  await page.getByRole("button", { name: /^send/i }).click();
  await expect(chat.getByRole("log")).toContainText(text);
});

test("queue, metrics and resilience load; the desk has no lead rights", async ({ page }) => {
  await login(page, "desk", "e2e-desk");
  await page.getByRole("group", { name: "Queue tabs" }).getByRole("button", { name: /waiting/i }).click();
  await expect(page.getByRole("button", { name: /^Start conversation for/ }).first()).toBeVisible({ timeout: 20_000 });

  await page.goto("/ops/metrics");
  await expect(page.getByRole("region", { name: "Cost" })).toContainText("messages ₹");
  await page.goto("/ops/resilience");
  await expect(page.getByRole("region", { name: "Chaos switch" })).toContainText("Only a lead can change chaos settings.");
});
