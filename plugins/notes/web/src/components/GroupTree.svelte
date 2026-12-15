<script lang="ts">
  import type { Labels } from "../lib/i18n";
  import { displayHostLabel, formatHostAddress, type GroupTreeNode } from "../lib/tree";
  import type { Group, HostSummary } from "../lib/types";
  import HostChip from "./HostChip.svelte";
  import Icon from "./Icon.svelte";

  export let nodes: GroupTreeNode[];
  export let selectedGroupId = "";
  export let collapsedIds: Set<string>;
  export let hostsById: Map<string, HostSummary>;
  export let connectingHostId = "";
  export let activeHostId = "";
  export let labels: Labels;
  export let onSelect: (groupId: string) => void;
  export let onToggleCollapse: (groupId: string) => void;
  export let onNewNote: (groupId: string) => void;
  export let onLinkHost: (group: Group) => void;
  export let onUnlinkHost: (group: Group, hostId: string) => void;
  export let onConnectHost: (hostId: string, label: string) => void;
  export let onRename: (group: Group) => void;
  export let onDelete: (group: Group) => void;
</script>

<ul class="group-tree">
  {#each nodes as node (node.group.id)}
    {@const isSelected = selectedGroupId === node.group.id}
    {@const hasChildren = node.children.length > 0}
    {@const isCollapsed = collapsedIds.has(node.group.id)}
    {@const hostLinks = node.group.hostLinks ?? []}
    <li class="tree-node">
      <div
        class="tree-row"
        class:selected={isSelected}
        style={`padding-left: ${8 + node.depth * 14}px`}
      >
        <button
          type="button"
          class="tree-chevron"
          class:hidden={!hasChildren}
          tabindex={hasChildren ? 0 : -1}
          aria-label={isCollapsed ? "Expand" : "Collapse"}
          on:click|stopPropagation={() => onToggleCollapse(node.group.id)}
        >
          <Icon name={isCollapsed ? "chevron-right" : "chevron-down"} size={13} />
        </button>

        <button
          type="button"
          class="tree-select"
          title={node.group.path}
          on:click={() => onSelect(node.group.id)}
        >
          <span class="tree-folder-icon">
            <Icon name={isSelected || (hasChildren && !isCollapsed) ? "folder-open" : "folder"} size={14} />
          </span>
          <span class="tree-name">{node.group.name}</span>
          {#if node.noteCount > 0}
            <span class="tree-count">{node.noteCount}</span>
          {/if}
        </button>

        <div class="tree-actions">
          <button
            type="button"
            class="icon-btn"
            title={labels.newNoteInGroup}
            aria-label={labels.newNoteInGroup}
            on:click|stopPropagation={() => onNewNote(node.group.id)}
          >
            <Icon name="plus" size={12} />
          </button>
          <button
            type="button"
            class="icon-btn"
            title={labels.linkHostToGroup}
            aria-label={labels.linkHostToGroup}
            on:click|stopPropagation={() => onLinkHost(node.group)}
          >
            <Icon name="link" size={12} />
          </button>
          <button
            type="button"
            class="icon-btn"
            title={labels.rename}
            aria-label={labels.rename}
            on:click|stopPropagation={() => onRename(node.group)}
          >
            <Icon name="edit" size={12} />
          </button>
          <button
            type="button"
            class="icon-btn danger"
            title={labels.delete}
            aria-label={labels.delete}
            on:click|stopPropagation={() => onDelete(node.group)}
          >
            <Icon name="trash" size={12} />
          </button>
        </div>
      </div>

      {#if hostLinks.length > 0}
        <div class="tree-hosts" style={`padding-left: ${28 + node.depth * 14}px`}>
          {#each hostLinks as link (link.hostId)}
            <HostChip
              hostId={link.hostId}
              label={displayHostLabel(link, hostsById)}
              detail={formatHostAddress(hostsById.get(link.hostId))}
              active={activeHostId === link.hostId}
              connecting={connectingHostId === link.hostId}
              compact
              removable
              openTitle={labels.openHost}
              unlinkTitle={labels.unlinkHost}
              onConnect={onConnectHost}
              onUnlink={(hostId) => onUnlinkHost(node.group, hostId)}
            />
          {/each}
        </div>
      {/if}

      {#if hasChildren && !isCollapsed}
        <svelte:self
          nodes={node.children}
          {selectedGroupId}
          {collapsedIds}
          {hostsById}
          {connectingHostId}
          {activeHostId}
          {labels}
          {onSelect}
          {onToggleCollapse}
          {onNewNote}
          {onLinkHost}
          {onUnlinkHost}
          {onConnectHost}
          {onRename}
          {onDelete}
        />
      {/if}
    </li>
  {/each}
</ul>

<style>
  .group-tree {
    margin: 0;
    padding: 0;
    list-style: none;
  }

  .tree-node {
    margin: 1px 0;
  }

  .tree-row {
    display: flex;
    align-items: center;
    gap: 2px;
    padding-right: 4px;
    border-radius: 7px;
    min-height: 30px;
    transition: background 110ms ease;
  }

  .tree-row:hover {
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 6%, transparent);
  }

  .tree-row.selected {
    background: color-mix(in srgb, var(--natcatty-accent, #2563eb) 13%, transparent);
    color: var(--natcatty-accent, #2563eb);
  }

  .tree-chevron {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 18px;
    height: 18px;
    padding: 0;
    border: 0;
    background: transparent;
    color: var(--natcatty-muted, #68727f);
    border-radius: 4px;
    cursor: pointer;
    flex-shrink: 0;
  }

  .tree-chevron:hover {
    color: var(--natcatty-foreground, #20242a);
  }

  .tree-chevron.hidden {
    visibility: hidden;
    pointer-events: none;
  }

  .tree-select {
    display: flex;
    align-items: center;
    gap: 6px;
    flex: 1;
    min-width: 0;
    border: 0;
    background: transparent;
    color: inherit;
    padding: 5px 4px;
    text-align: left;
    cursor: pointer;
    font: inherit;
    font-size: 13px;
  }

  .tree-folder-icon {
    display: inline-flex;
    color: var(--natcatty-muted, #68727f);
    flex-shrink: 0;
  }

  .selected .tree-folder-icon {
    color: var(--natcatty-accent, #2563eb);
  }

  .tree-name {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    font-weight: 500;
  }

  .tree-count {
    font-size: 11px;
    color: var(--natcatty-muted, #68727f);
    padding: 1px 5px;
    border-radius: 999px;
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 6%, transparent);
    flex-shrink: 0;
  }

  .tree-actions {
    display: none;
    align-items: center;
    gap: 1px;
    flex-shrink: 0;
  }

  .tree-row:hover .tree-actions,
  .tree-row:focus-within .tree-actions {
    display: inline-flex;
  }

  .tree-row:hover .tree-count {
    display: none;
  }

  .icon-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 22px;
    height: 22px;
    padding: 0;
    border: 0;
    border-radius: 5px;
    background: transparent;
    color: var(--natcatty-muted, #68727f);
    cursor: pointer;
  }

  .icon-btn:hover {
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 10%, transparent);
    color: var(--natcatty-foreground, #20242a);
  }

  .icon-btn.danger:hover {
    color: #dc2626;
    background: color-mix(in srgb, #dc2626 12%, transparent);
  }

  .tree-hosts {
    display: flex;
    flex-wrap: wrap;
    gap: 4px;
    padding-top: 2px;
    padding-bottom: 4px;
    padding-right: 6px;
  }
</style>
