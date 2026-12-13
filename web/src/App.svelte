<script lang="ts">
  import Host from "./lib/ui/Host.svelte";
  import Viewer from "./lib/ui/Viewer.svelte";

  // holler serves this page for "/" and "/j/<id>" only.
  const isViewer = location.pathname.startsWith("/j/");
</script>

{#if isViewer}
  <Viewer />
{:else}
  <Host />
{/if}
