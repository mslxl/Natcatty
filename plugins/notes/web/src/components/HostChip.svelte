<script lang="ts">
  import Icon from "./Icon.svelte";

  export let hostId: string;
  export let label: string;
  export let detail = "";
  export let inheritedFrom = "";
  export let active = false;
  export let connecting = false;
  export let compact = false;
  export let removable = false;
  export let openTitle = "Open host terminal";
  export let unlinkTitle = "Unlink host";
  export let onConnect: (hostId: string, label: string) => void;
  export let onUnlink: ((hostId: string) => void) | undefined = undefined;

  $: tooltip = [
    openTitle,
    detail ? detail : "",
    inheritedFrom ? inheritedFrom : "",
  ]
    .filter(Boolean)
    .join(" · ");
</script>

<span
  class="host-chip"
  class:compact
  class:inherited={Boolean(inheritedFrom)}
  class:active
  class:connecting
>
  <button
    type="button"
    class="host-chip-open"
    title={tooltip}
    disabled={connecting}
    on:click|stopPropagation={() => onConnect(hostId, label)}
  >
    {#if connecting}
      <span class="spinner" aria-hidden="true"></span>
    {:else}
      <Icon name="server" size={compact ? 11 : 12} />
    {/if}
    <span class="host-chip-label">{label}</span>
    {#if !compact}
      <span class="host-chip-go" aria-hidden="true">
        <Icon name="terminal" size={11} />
      </span>
    {/if}
  </button>
  {#if removable && onUnlink}
    <button
      type="button"
      class="host-chip-unlink"
      title={unlinkTitle}
      aria-label={unlinkTitle}
      on:click|stopPropagation={() => onUnlink?.(hostId)}
    >
      <Icon name="x" size={11} />
    </button>
  {/if}
</span>

<style>
  .host-chip {
    display: inline-flex;
    align-items: center;
    max-width: 100%;
    border-radius: 999px;
    border: 1px solid color-mix(in srgb, var(--natcatty-accent, #2563eb) 28%, var(--natcatty-border, #d7dce2));
    background: color-mix(in srgb, var(--natcatty-accent, #2563eb) 9%, transparent);
    color: var(--natcatty-foreground, #20242a);
    font-size: 12px;
    line-height: 1;
    transition: background 120ms ease, border-color 120ms ease;
  }

  .host-chip:hover {
    border-color: color-mix(in srgb, var(--natcatty-accent, #2563eb) 58%, transparent);
    background: color-mix(in srgb, var(--natcatty-accent, #2563eb) 15%, transparent);
  }

  .host-chip.active {
    border-color: color-mix(in srgb, var(--natcatty-accent, #2563eb) 65%, transparent);
    background: color-mix(in srgb, var(--natcatty-accent, #2563eb) 18%, transparent);
  }

  .host-chip.inherited {
    border-style: dashed;
    border-color: color-mix(in srgb, var(--natcatty-muted, #68727f) 45%, transparent);
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 4%, transparent);
    color: var(--natcatty-muted, #68727f);
  }

  .host-chip.inherited:hover {
    border-color: color-mix(in srgb, var(--natcatty-accent, #2563eb) 50%, transparent);
    color: var(--natcatty-foreground, #20242a);
  }

  .host-chip.compact {
    font-size: 11px;
  }

  .host-chip-open {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    min-width: 0;
    border: 0;
    background: transparent;
    color: inherit;
    padding: 4px 8px;
    border-radius: 999px;
    cursor: pointer;
    font: inherit;
  }

  .compact .host-chip-open {
    padding: 2px 6px;
    gap: 4px;
  }

  .host-chip-label {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    max-width: 150px;
    font-weight: 500;
  }

  .compact .host-chip-label {
    max-width: 115px;
  }

  .host-chip-go {
    display: inline-flex;
    opacity: 0.6;
    color: var(--natcatty-accent, #2563eb);
    transition: opacity 120ms ease, transform 120ms ease;
  }

  .host-chip:hover .host-chip-go {
    opacity: 1;
    transform: translateX(1px);
  }

  .host-chip-unlink {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    border: 0;
    background: transparent;
    color: var(--natcatty-muted, #68727f);
    padding: 3px 6px 3px 2px;
    margin-left: -2px;
    border-radius: 0 999px 999px 0;
    cursor: pointer;
  }

  .host-chip-unlink:hover {
    color: #dc2626;
  }

  .spinner {
    width: 11px;
    height: 11px;
    border: 1.5px solid color-mix(in srgb, var(--natcatty-accent, #2563eb) 28%, transparent);
    border-top-color: var(--natcatty-accent, #2563eb);
    border-radius: 50%;
    animation: nc-spin 0.7s linear infinite;
  }

  @keyframes nc-spin {
    to {
      transform: rotate(360deg);
    }
  }
</style>
