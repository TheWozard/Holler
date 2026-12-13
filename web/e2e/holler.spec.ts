// End to end, on a phone-sized screen, against two copies of holler and
// Centrifugo behind Caddy (docs/plan.md step 9). The host and each viewer
// use separate browser contexts, as separate phones would.

import { expect, test, type Browser, type BrowserContext, type Page } from "@playwright/test";
import jsQR from "jsqr";
import { PNG } from "pngjs";

const SESSION_ID = /\/j\/([A-Za-z0-9_-]{22})#/;

function loginCookie() {
  const raw = process.env.E2E_LOGIN_COOKIE;
  if (!raw) throw new Error("E2E_LOGIN_COOKIE is not set: run these tests with `just e2e`");
  const i = raw.indexOf("=");
  return { name: raw.slice(0, i), value: raw.slice(i + 1) };
}

/** A browser context signed in as the test host. */
async function signedIn(browser: Browser, baseURL: string): Promise<BrowserContext> {
  const ctx = await browser.newContext();
  await ctx.addCookies([
    { ...loginCookie(), url: baseURL, secure: true, httpOnly: true, sameSite: "Lax" },
  ]);
  return ctx;
}

/**
 * Starts a session on the host page and returns the join link. The transcript
 * is demo text unless `source` says otherwise.
 */
async function start(
  page: Page,
  title = "",
  beforeStart?: () => Promise<void>,
  source: "demo" | "speech" = "demo",
): Promise<string> {
  await page.goto("/");
  await beforeStart?.();
  if (title) await page.getByLabel("Title (optional)").fill(title);
  await page.getByLabel("Transcription").selectOption(source);
  await page.getByRole("button", { name: "Start" }).click();
  const link = page.getByTestId("join-link");
  await expect(link).toHaveValue(SESSION_ID);
  return link.inputValue();
}

const transcript = (page: Page) => page.getByTestId("transcript").locator("p");

/**
 * Replaces the browser's speech recognition with a fake the test drives
 * through window.fakeSpeech: say(text, final) and fail(error). Headless
 * browsers have no microphone.
 */
function installFakeSpeech(): void {
  type Handler<E> = ((e: E) => void) | null;
  class FakeRecognition {
    lang = "";
    continuous = false;
    interimResults = false;
    onresult: Handler<unknown> = null;
    onerror: Handler<{ error: string }> = null;
    onend: (() => void) | null = null;
    results: (ArrayLike<{ transcript: string }> & { isFinal: boolean })[] = [];
    start() {
      speech.current = this;
      speech.starts++;
    }
    abort() {
      this.onend?.();
    }
  }
  const speech = {
    current: null as FakeRecognition | null,
    starts: 0,
    say(text: string, final: boolean) {
      const rec = speech.current!;
      const open = rec.results.findIndex((r) => !r.isFinal);
      const result = Object.assign([{ transcript: text }], { isFinal: final });
      if (open === -1) rec.results.push(result);
      else rec.results[open] = result;
      rec.onresult?.({ results: rec.results });
    },
    fail(error: string) {
      const rec = speech.current!;
      speech.current = null;
      rec.onerror?.({ error });
      rec.onend?.();
    },
  };
  Object.assign(globalThis, {
    SpeechRecognition: FakeRecognition,
    webkitSpeechRecognition: FakeRecognition,
    fakeSpeech: speech,
  });
}

interface FakeSpeech {
  starts: number;
  say(text: string, final: boolean): void;
  fail(error: string): void;
}
const fakeSpeech = (page: Page) => ({
  say: (text: string, final = false) =>
    page.evaluate(([t, f]) => (globalThis as unknown as { fakeSpeech: FakeSpeech }).fakeSpeech.say(t, f), [text, final] as const),
  fail: (error: string) =>
    page.evaluate((e) => (globalThis as unknown as { fakeSpeech: FakeSpeech }).fakeSpeech.fail(e), error),
  starts: () => page.evaluate(() => (globalThis as unknown as { fakeSpeech: FakeSpeech }).fakeSpeech.starts),
});

test.describe("Holler", () => {
  let host: BrowserContext;
  let hostPage: Page;

  test.beforeEach(async ({ browser, baseURL }) => {
    host = await signedIn(browser, baseURL!);
    hostPage = await host.newPage();
  });

  test.afterEach(async () => {
    await host.close();
  });

  test("signed out, the host page offers sign-in", async ({ page }) => {
    await page.goto("/");
    await expect(page.getByRole("link", { name: "Sign in" })).toHaveAttribute("href", "/auth/login");
    await expect(page.getByRole("button", { name: "Start" })).toHaveCount(0);
  });

  test("a signed-in host starts, and a viewer on another phone reads along", async ({ browser }) => {
    const joinUrl = await start(hostPage, "Tuesday standup");
    const viewer = await browser.newContext();
    const page = await viewer.newPage();
    await page.goto(joinUrl);

    await expect(page.getByTestId("title")).toHaveText("Tuesday standup");
    await expect(page.getByTestId("connection")).toHaveAttribute("data-state", "connected");
    await expect(hostPage.getByTestId("viewer-count")).toHaveText("1 viewer");

    // The first finished sentence reads the same on both phones.
    const firstFinal = transcript(hostPage).and(hostPage.locator("[data-final=true]")).first();
    await expect(firstFinal).toBeVisible({ timeout: 20_000 });
    const text = await firstFinal.textContent();
    await expect(transcript(page).first()).toHaveText(text!);
    await viewer.close();
  });

  test("the viewer shows the title, the status and the end", async ({ browser }) => {
    const joinUrl = await start(hostPage, "All hands");
    const viewer = await browser.newContext();
    const page = await viewer.newPage();
    await page.goto(joinUrl);
    await expect(page.getByTestId("title")).toHaveText("All hands");
    await expect(page.getByTestId("status")).toHaveText("Live");

    await hostPage.getByRole("button", { name: "End" }).click();
    await expect(hostPage.getByTestId("ended")).toBeVisible();
    await expect(page.getByTestId("status")).toHaveText("Ended");
    await expect(page.getByTestId("ended")).toHaveText("The session has ended.");
    await viewer.close();
  });

  test("a link without a key, or with the wrong key, is incomplete", async ({ browser }) => {
    const joinUrl = await start(hostPage, "Private");
    const viewer = await browser.newContext();
    const page = await viewer.newPage();
    const noKey = joinUrl.split("#")[0]!;

    await page.goto(noKey);
    await expect(page.getByTestId("incomplete")).toHaveText(
      "This link is incomplete. Scan the QR code again.",
    );

    await page.goto(`${noKey}#${"A".repeat(43)}`);
    await page.reload();
    await expect(page.getByTestId("incomplete")).toBeVisible();
    await expect(page.getByTestId("title")).toHaveText("Holler");
    await expect(page.getByText("Private")).toHaveCount(0);
    await viewer.close();
  });

  test("a viewer joining mid-session sees the sentence in progress", async ({ browser }) => {
    // The host's clock only moves when the test moves it, so nothing new is
    // published once the viewer joins: what the viewer shows came from
    // joining.
    const t0 = new Date("2026-01-01T09:00:00Z");
    await hostPage.clock.install({ time: t0 });
    const joinUrl = await start(hostPage, "", () =>
      hostPage.clock.pauseAt(new Date(t0.getTime() + 1_000)),
    );
    // Four words, 300 ms apart, and the 250 ms merge wait for the last.
    await hostPage.clock.runFor(4 * 300 + 260);
    const open = transcript(hostPage).last();
    await expect(open).toHaveAttribute("data-final", "false");
    const words = await open.textContent();
    expect(words!.split(" ")).toHaveLength(4);
    // Let the publish reach Centrifugo (the network isn't on the fake clock).
    await hostPage.waitForTimeout(1_000);

    const viewer = await browser.newContext();
    const page = await viewer.newPage();
    await page.goto(joinUrl);
    await expect(transcript(page).last()).toHaveText(words!);
    await expect(transcript(page).last()).toHaveAttribute("data-final", "false");
    await viewer.close();
  });

  test("no plain text crosses the network", async ({ browser }) => {
    const title = "Board meeting 7f3a";
    const bodies: string[] = [];
    hostPage.on("request", (r) => {
      if (r.url().includes("/api/sessions")) bodies.push(r.postData() ?? "");
    });
    const joinUrl = await start(hostPage, title);

    const viewer = await browser.newContext();
    const page = await viewer.newPage();
    const frames: string[] = [];
    page.on("websocket", (ws) => {
      ws.on("framereceived", (f) => frames.push(String(f.payload)));
      ws.on("framesent", (f) => frames.push(String(f.payload)));
    });
    await page.goto(joinUrl);
    await expect(page.getByTestId("title")).toHaveText(title);
    const firstFinal = transcript(hostPage).and(hostPage.locator("[data-final=true]")).first();
    await expect(firstFinal).toBeVisible({ timeout: 20_000 });
    await expect(transcript(page).first()).toHaveText((await firstFinal.textContent())!);
    await hostPage.getByRole("button", { name: "End" }).click();
    await expect(page.getByTestId("ended")).toBeVisible();

    const said = await transcript(hostPage).allTextContents();
    const wire = [...frames, ...bodies];
    // Not vacuous: messages did travel, encrypted.
    expect(frames.some((f) => f.includes('"pub"') || f.includes('"publications"'))).toBe(true);
    expect(bodies.filter((b) => b.includes('"ct"')).length).toBeGreaterThan(2);
    for (const w of wire) {
      expect(w).not.toContain(title);
      expect(w).not.toContain('"text"');
      expect(w).not.toContain('"title"');
      // Sentences have spaces; base64url and the protocol's JSON don't.
      for (const s of said) expect(w).not.toContain(s);
    }
    // Nor once the ciphertext is decoded: it must be encrypted, not just encoded.
    const cts = wire.flatMap((w) => [...w.matchAll(/"ct":"([A-Za-z0-9_-]+)"/g)].map((m) => m[1]!));
    expect(cts.length).toBeGreaterThan(2);
    for (const ct of cts) {
      const decoded = Buffer.from(ct, "base64url").toString("latin1");
      expect(decoded).not.toContain(title);
      expect(decoded).not.toContain('"type"');
    }
    // The key never leaves the browser.
    const key = joinUrl.split("#")[1]!;
    for (const w of wire) expect(w).not.toContain(key);
    await viewer.close();
  });

  test("with speech recognition, what the host says reaches the viewer", async ({ browser }) => {
    await hostPage.addInitScript(installFakeSpeech);
    const joinUrl = await start(hostPage, "", undefined, "speech");
    const viewer = await browser.newContext();
    const page = await viewer.newPage();
    await page.goto(joinUrl);
    await expect(page.getByTestId("connection")).toHaveAttribute("data-state", "connected");

    const speech = fakeSpeech(hostPage);
    await speech.say("hello every");
    await expect(transcript(page).first()).toHaveText("hello every");
    await speech.say("Hello everyone.", true);
    await expect(transcript(page).first()).toHaveText("Hello everyone.");
    await expect(transcript(page).first()).toHaveAttribute("data-final", "true");

    // A blocked microphone is shown to the host; the session stays live.
    await speech.fail("not-allowed");
    await expect(hostPage.getByTestId("provider-error")).toContainText("microphone");
    await expect(page.getByTestId("status")).toHaveText("Live");
    await hostPage.getByRole("button", { name: "Try again" }).click();
    await expect(hostPage.getByTestId("provider-error")).toHaveCount(0);
    expect(await speech.starts()).toBe(2);
    await speech.say("Still here.", true);
    await expect(transcript(page)).toHaveText(["Hello everyone.", "Still here."]);
    await viewer.close();
  });

  test("the QR code is exactly the join link", async () => {
    const joinUrl = await start(hostPage);
    const src = await hostPage.getByTestId("qr").getAttribute("src");
    expect(src).toMatch(/^data:image\/png;base64,/);
    const png = PNG.sync.read(Buffer.from(src!.split(",")[1]!, "base64"));
    const code = jsQR(new Uint8ClampedArray(png.data), png.width, png.height);
    expect(code?.data).toBe(joinUrl);
    expect(joinUrl.startsWith("https://localhost:")).toBe(true);
  });
});
