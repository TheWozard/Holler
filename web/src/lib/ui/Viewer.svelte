<script lang="ts">
  import { onMount } from "svelte";
  import type { SessionStatus } from "../protocol";
  import { CentrifugoViewerTransport } from "../transport/centrifugo";
  import { ViewerSession } from "../viewer/viewer-session.svelte";
  import ConnectionBadge from "./ConnectionBadge.svelte";
  import Transcript from "./Transcript.svelte";

  const ws = location.protocol === "https:" ? "wss:" : "ws:";
  const viewer = new ViewerSession(
    new CentrifugoViewerTransport({ url: `${ws}//${location.host}/connection/websocket` }),
  );

  const STATUS: Record<SessionStatus, { label: string; cls: string }> = {
    live: { label: "Live", cls: "badge-success" },
    paused: { label: "Paused", cls: "badge-warning" },
    ended: { label: "Ended", cls: "badge-neutral" },
  };

  onMount(() => {
    // The key is read from the fragment here and goes nowhere else.
    void viewer.open(location.pathname, location.hash);
    return () => void viewer.close();
  });

  const ended = $derived(viewer.session?.status === "ended");
</script>

<main class="mx-auto flex min-h-screen max-w-2xl flex-col gap-4 p-4">
  <header class="flex flex-wrap items-center gap-2">
    <h1 class="mr-auto text-2xl font-bold break-words" data-testid="title">
      {viewer.session?.title || "Holler"}
    </h1>
    {#if viewer.session}
      <span class="badge {STATUS[viewer.session.status].cls}" data-testid="status">
        {STATUS[viewer.session.status].label}
      </span>
    {/if}
    {#if viewer.phase !== "incomplete" && viewer.phase !== "reload" && !ended}
      <ConnectionBadge state={viewer.connection} />
    {/if}
  </header>

  {#if viewer.phase === "incomplete"}
    <div role="alert" class="alert alert-error" data-testid="incomplete">
      This link is incomplete. Scan the QR code again.
    </div>
  {:else if viewer.phase === "reload"}
    <div role="alert" class="alert alert-warning" data-testid="reload">
      <span>This session uses a newer version of Holler.</span>
      <button class="btn btn-sm" onclick={() => location.reload()}>Reload</button>
    </div>
  {:else}
    {#if ended}
      <div role="status" class="alert alert-info" data-testid="ended">The session has ended.</div>
    {:else if viewer.phase === "joining"}
      <p class="opacity-70">Waiting for the host…</p>
    {/if}
    <Transcript segments={viewer.segments} />
  {/if}
</main>
