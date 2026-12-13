<script lang="ts">
  import QRCode from "qrcode";
  import { onMount } from "svelte";
  import { HostSession } from "../host/host-session.svelte";
  import { LoremProvider } from "../provider/lorem/lorem";
  import { WebSpeechProvider, webSpeechAvailable } from "../provider/webspeech/webspeech";
  import { CentrifugoHostTransport } from "../transport/centrifugo";
  import ConnectionBadge from "./ConnectionBadge.svelte";
  import Transcript from "./Transcript.svelte";

  interface Me {
    userId: string;
    name: string;
  }

  /** undefined while loading, null when signed out. */
  let me = $state<Me | null | undefined>(undefined);
  let unreachable = $state(false);
  let title = $state("");
  let host = $state<HostSession | null>(null);
  let qr = $state<string | null>(null);
  let copied = $state(false);
  const speechAvailable = webSpeechAvailable();
  /** Where the transcript comes from: the browser's speech recognition, or demo text. */
  let source = $state<"speech" | "demo">(speechAvailable ? "speech" : "demo");

  onMount(async () => {
    try {
      const res = await fetch("/api/me", { credentials: "same-origin", cache: "no-store" });
      me = res.ok ? ((await res.json()) as Me) : null;
    } catch {
      unreachable = true;
      me = null;
    }
  });

  async function start(e: SubmitEvent) {
    e.preventDefault();
    const h = new HostSession({
      transport: new CentrifugoHostTransport(),
      provider: source === "speech" ? new WebSpeechProvider() : new LoremProvider(),
      origin: location.origin,
      language: navigator.language || "en-US",
    });
    host = h;
    await h.start(title);
    if (h.joinUrl) {
      qr = await QRCode.toDataURL(h.joinUrl, { margin: 1, width: 320, errorCorrectionLevel: "M" });
    }
  }

  function reset() {
    host = null;
    qr = null;
    title = "";
    copied = false;
  }

  async function copy() {
    if (!host?.joinUrl) return;
    await navigator.clipboard.writeText(host.joinUrl);
    copied = true;
    setTimeout(() => (copied = false), 2_000);
  }

  // Leaving the page ends the session (there's no resuming in v1): ask first.
  function beforeUnload(e: BeforeUnloadEvent) {
    if (host?.status === "live") e.preventDefault();
  }
</script>

<svelte:window onbeforeunload={beforeUnload} />

<main class="mx-auto flex min-h-screen max-w-2xl flex-col gap-4 p-4">
  <header class="flex items-center gap-2">
    <h1 class="mr-auto text-2xl font-bold">Holler</h1>
    {#if me && (!host || host.status === "ended" || host.status === "failed")}
      <form method="POST" action="/auth/logout">
        <button class="btn btn-ghost btn-sm" type="submit">Sign out</button>
      </form>
    {/if}
  </header>

  {#if me === undefined}
    <span class="loading loading-spinner" aria-label="Loading"></span>
  {:else if me === null}
    <div class="card bg-base-200">
      <div class="card-body">
        <p>Start a live transcript that anyone in the room can read on their phone.</p>
        {#if unreachable}
          <div role="alert" class="alert alert-warning">Can't reach Holler. Check your connection.</div>
        {/if}
        <div class="card-actions">
          <a class="btn btn-primary" href="/auth/login">Sign in</a>
        </div>
      </div>
    </div>
  {:else if !host}
    <form class="card bg-base-200" onsubmit={start}>
      <div class="card-body">
        {#if me.name}<p>Signed in as {me.name}</p>{/if}
        <label class="floating-label">
          <span>Title (optional)</span>
          <input
            class="input w-full"
            name="title"
            maxlength="200"
            placeholder="Title (optional)"
            bind:value={title}
          />
        </label>
        <label class="floating-label">
          <span>Transcription</span>
          <select class="select w-full" name="source" aria-label="Transcription" bind:value={source}>
            <option value="speech" disabled={!speechAvailable}>
              Browser speech recognition{speechAvailable ? "" : " (not in this browser)"}
            </option>
            <option value="demo">Demo text</option>
          </select>
        </label>
        {#if source === "speech"}
          <p class="text-sm opacity-70">
            Your browser's speech service hears the audio: Google's in Chrome, Apple's in Safari.
            Holler's servers only see encrypted text.
          </p>
        {/if}
        <div class="card-actions">
          <button class="btn btn-primary" type="submit">Start</button>
        </div>
      </div>
    </form>
  {:else if host.status === "idle" || host.status === "starting"}
    <span class="loading loading-spinner" aria-label="Starting"></span>
  {:else if host.status === "failed"}
    <div role="alert" class="alert alert-error" data-testid="failed">
      <span>{host.error}</span>
      <button class="btn btn-sm" onclick={reset}>Start again</button>
    </div>
  {:else}
    {#if host.status === "ended"}
      <div role="status" class="alert alert-info" data-testid="ended">
        <span>Session ended.</span>
        <button class="btn btn-sm" onclick={reset}>Start another</button>
      </div>
    {:else}
      {#if host.providerError}
        <div role="alert" class="alert alert-warning" data-testid="provider-error">
          <span>{host.providerError}</span>
          <button class="btn btn-sm" onclick={() => host?.retryProvider()}>Try again</button>
        </div>
      {/if}
      <div class="card bg-base-200">
        <div class="card-body items-center gap-4">
          {#if qr}
            <img src={qr} alt="QR code for the join link" class="w-64 max-w-full rounded bg-white" data-testid="qr" />
          {/if}
          <div class="join w-full">
            <input
              class="input join-item w-full"
              readonly
              aria-label="Join link"
              value={host.joinUrl}
              data-testid="join-link"
            />
            <button class="btn join-item" onclick={copy}>{copied ? "Copied" : "Copy"}</button>
          </div>
          <div class="flex w-full flex-wrap items-center gap-2">
            <ConnectionBadge state={host.connection} />
            <span class="badge badge-ghost" data-testid="viewer-count">
              {host.viewers}
              {host.viewers === 1 ? "viewer" : "viewers"}
            </span>
            <button
              class="btn btn-error btn-sm ml-auto"
              disabled={host.status !== "live"}
              onclick={() => host?.end()}
            >
              End
            </button>
          </div>
        </div>
      </div>
    {/if}
    <Transcript segments={host.segments} />
  {/if}
</main>
