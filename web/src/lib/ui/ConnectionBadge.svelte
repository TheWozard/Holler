<script lang="ts">
  import type { ConnectionState } from "../protocol";

  let { state }: { state: ConnectionState } = $props();

  const LOOK: Record<ConnectionState, { label: string; cls: string }> = {
    connecting: { label: "Connecting…", cls: "badge-ghost" },
    connected: { label: "Connected", cls: "badge-success badge-outline" },
    reconnecting: { label: "Reconnecting…", cls: "badge-warning" },
    disconnected: { label: "Disconnected", cls: "badge-error" },
  };
</script>

<span class="badge {LOOK[state].cls}" data-testid="connection" data-state={state}>
  {LOOK[state].label}
</span>
