<script lang="ts">
  import type { Segment } from "../protocol";

  let { segments }: { segments: Segment[] } = $props();

  let end: HTMLDivElement | undefined = $state();
  let stick = true;

  // Follow new text, unless the reader has scrolled up to read back.
  $effect.pre(() => {
    void segments.length;
    void segments.at(-1)?.text;
    stick = window.innerHeight + window.scrollY >= document.body.scrollHeight - 120;
  });
  $effect(() => {
    void segments.length;
    void segments.at(-1)?.text;
    if (stick) end?.scrollIntoView({ block: "end" });
  });
</script>

<!-- Text from the host is untrusted: rendered as text only, never as HTML. -->
<section class="flex flex-col gap-3 text-lg leading-relaxed" data-testid="transcript">
  {#each segments as s (s.id)}
    <p class={s.final ? "" : "opacity-60"} data-final={s.final}>{s.text}</p>
  {/each}
  <div bind:this={end}></div>
</section>
