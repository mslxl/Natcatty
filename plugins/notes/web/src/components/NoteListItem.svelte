<script lang="ts">
  import { formatRelativeTime, type Labels } from "../lib/i18n";
  import {
    displayHostLabel,
    formatHostAddress,
    inheritedHostLinksForNote,
  } from "../lib/tree";
  import type { Group, HostSummary, NoteSearchItem, NoteSummary } from "../lib/types";
  import HostChip from "./HostChip.svelte";
  import Icon from "./Icon.svelte";

  export let item: NoteSummary | NoteSearchItem;
  export let selected = false;
  export let compact = false;
  export let showGroup = true;
  export let locale = "en";
  export let labels: Labels;
  export let groupsById: Map<string, Group>;
  export let hostsById: Map<string, HostSummary>;
  export let connectingHostId = "";
  export let activeHostId = "";
  export let onOpen: (id: string) => void;
  export let onDelete: (item: NoteSummary) => void;
  export let onConnectHost: (hostId: string, label: string) => void;

  $: groupPath = item.groupId ? groupsById.get(item.groupId)?.path ?? item.groupPath : "";
  $: snippet = "snippet" in item && item.snippet ? item.snippet : "";
  $: directHosts = item.hostLinks ?? [];
  $: inheritedHosts = inheritedHostLinksForNote(item, groupsById);
  $: updatedLabel = formatRelativeTime(item.updatedAt, locale);
  $: hasBadges = (showGroup && Boolean(groupPath)) || directHosts.length > 0 || inheritedHosts.length > 0;
</script>

<div class="note-card" class:selected class:compact>
  <div class="note-card-inner">
    <button
      class="note-open"
      type="button"
      on:click={() => onOpen(item.id)}
    >
      <div class="note-card-top">
        <strong class="note-title">{item.title || labels.untitled}</strong>
        {#if updatedLabel}
          <time class="note-time" datetime={item.updatedAt}>{updatedLabel}</time>
        {/if}
      </div>

      {#if snippet}
        <p class="note-snippet">{snippet}</p>
      {/if}
    </button>

    {#if hasBadges}
      <div class="note-badges">
        {#if showGroup && groupPath}
          <span class="group-pill">
            <Icon name="folder" size={10} />
            <span>{groupPath}</span>
          </span>
        {/if}
        {#each directHosts as link (link.hostId)}
          <HostChip
            hostId={link.hostId}
            label={displayHostLabel(link, hostsById)}
            detail={formatHostAddress(hostsById.get(link.hostId))}
            active={activeHostId === link.hostId}
            connecting={connectingHostId === link.hostId}
            compact
            openTitle={labels.openHost}
            onConnect={onConnectHost}
          />
        {/each}
        {#each inheritedHosts as link (link.hostId)}
          <HostChip
            hostId={link.hostId}
            label={displayHostLabel(link, hostsById)}
            detail={formatHostAddress(hostsById.get(link.hostId))}
            inheritedFrom={labels.viaGroup(link.sourceGroupPath)}
            active={activeHostId === link.hostId}
            connecting={connectingHostId === link.hostId}
            compact
            openTitle={labels.openHost}
            onConnect={onConnectHost}
          />
        {/each}
      </div>
    {/if}
  </div>

  <button
    class="note-delete"
    type="button"
    title={labels.delete}
    aria-label={labels.delete}
    on:click|stopPropagation={() => onDelete(item)}
  >
    <Icon name="trash" size={13} />
  </button>
</div>

<style>
  .note-card {
    position: relative;
    display: flex;
    align-items: stretch;
    border-radius: 9px;
    border: 1px solid transparent;
    margin-bottom: 3px;
    transition: background 110ms ease, border-color 110ms ease;
  }

  .note-card:hover {
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 5%, transparent);
  }

  .note-card.selected {
    border-color: color-mix(in srgb, var(--natcatty-accent, #2563eb) 36%, transparent);
    background: color-mix(in srgb, var(--natcatty-accent, #2563eb) 10%, transparent);
  }

  .note-card-inner {
    display: flex;
    flex-direction: column;
    flex: 1;
    min-width: 0;
  }

  .note-open {
    display: flex;
    flex-direction: column;
    gap: 4px;
    width: 100%;
    min-width: 0;
    border: 0;
    background: transparent;
    color: inherit;
    padding: 9px 10px;
    text-align: left;
    cursor: pointer;
    font: inherit;
    border-radius: 9px;
  }

  .compact .note-open {
    padding: 8px 9px;
    gap: 3px;
  }

  .note-card-top {
    display: flex;
    align-items: baseline;
    gap: 8px;
    min-width: 0;
  }

  .note-title {
    flex: 1;
    min-width: 0;
    font-size: 13.5px;
    font-weight: 600;
    line-height: 1.3;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .selected .note-title {
    color: var(--natcatty-accent, #2563eb);
  }

  .note-time {
    flex-shrink: 0;
    font-size: 11px;
    color: var(--natcatty-muted, #68727f);
    transition: opacity 110ms ease;
  }

  .note-card:hover .note-time {
    opacity: 0;
  }

  .note-snippet {
    margin: 0;
    font-size: 12px;
    line-height: 1.4;
    color: var(--natcatty-muted, #68727f);
    display: -webkit-box;
    -webkit-line-clamp: 2;
    line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .note-badges {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 4px;
    min-width: 0;
    padding: 0 10px 8px;
    margin-top: -3px;
  }

  .compact .note-badges {
    padding: 0 9px 7px;
  }

  .group-pill {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    max-width: 100%;
    padding: 2px 6px;
    border-radius: 6px;
    font-size: 11px;
    line-height: 1.2;
    color: var(--natcatty-muted, #68727f);
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 6%, transparent);
  }

  .group-pill span {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    max-width: 140px;
  }

  .note-delete {
    position: absolute;
    top: 6px;
    right: 6px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 24px;
    height: 24px;
    padding: 0;
    border: 0;
    border-radius: 6px;
    background: color-mix(in srgb, var(--natcatty-background, #fff) 85%, transparent);
    color: var(--natcatty-muted, #68727f);
    opacity: 0;
    cursor: pointer;
    transition: opacity 110ms ease, color 110ms ease, background 110ms ease;
  }

  .note-card:hover .note-delete,
  .note-delete:focus-visible {
    opacity: 1;
  }

  .note-delete:hover {
    color: #dc2626;
    background: color-mix(in srgb, #dc2626 12%, transparent);
  }
</style>
