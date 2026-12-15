import type { Group, HostLink, HostSummary, NoteSummary } from "./types";

export interface GroupTreeNode {
  group: Group;
  depth: number;
  children: GroupTreeNode[];
  noteCount: number;
}

export interface InheritedHostLink extends HostLink {
  sourceGroupPath: string;
}

export interface ResolvedHostEntry {
  hostId: string;
  label: string;
  detail: string;
  protocol: string;
  noteCount: number;
}

export function buildGroupTree(
  groups: Group[],
  notes: NoteSummary[],
): GroupTreeNode[] {
  const directCounts = new Map<string, number>();
  for (const note of notes) {
    if (note.groupId) {
      directCounts.set(note.groupId, (directCounts.get(note.groupId) ?? 0) + 1);
    }
  }

  const byId = new Map<string, Group>();
  const childrenMap = new Map<string, Group[]>();
  for (const group of groups) {
    byId.set(group.id, group);
  }
  for (const group of groups) {
    const parent = group.parentId && byId.has(group.parentId) ? group.parentId : "";
    const list = childrenMap.get(parent) ?? [];
    list.push(group);
    childrenMap.set(parent, list);
  }

  function sortGroups(list: Group[]): Group[] {
    return [...list].sort(
      (a, b) =>
        a.orderKey - b.orderKey ||
        a.name.localeCompare(b.name) ||
        a.id.localeCompare(b.id),
    );
  }

  function build(parentId: string, depth: number): GroupTreeNode[] {
    const list = sortGroups(childrenMap.get(parentId) ?? []);
    return list.map((group) => {
      const children = build(group.id, depth + 1);
      const childSum = children.reduce((acc, child) => acc + child.noteCount, 0);
      return {
        group,
        depth,
        children,
        noteCount: (directCounts.get(group.id) ?? 0) + childSum,
      };
    });
  }

  return build("", 0);
}

/**
 * Returns all Host links inherited from a note's group and its ancestor groups,
 * excluding any hostId already directly linked on the note.
 */
export function inheritedHostLinksForNote(
  note: NoteSummary,
  groupsById: Map<string, Group>,
): InheritedHostLink[] {
  if (!note.groupId) return [];
  const directIds = new Set((note.hostLinks ?? []).map((link) => link.hostId));
  const seen = new Set<string>(directIds);
  const out: InheritedHostLink[] = [];
  let cursor = note.groupId;
  const visitedGroups = new Set<string>();

  while (cursor && !visitedGroups.has(cursor)) {
    visitedGroups.add(cursor);
    const group = groupsById.get(cursor);
    if (!group) break;
    for (const link of group.hostLinks ?? []) {
      if (seen.has(link.hostId)) continue;
      seen.add(link.hostId);
      out.push({ ...link, sourceGroupPath: group.path });
    }
    cursor = group.parentId;
  }
  return out;
}

/**
 * Returns true if the note is linked to hostId directly OR via any ancestor group.
 */
export function noteMatchesHost(
  note: NoteSummary,
  hostId: string,
  groupsById: Map<string, Group>,
): boolean {
  if (!hostId) return false;
  if ((note.hostLinks ?? []).some((link) => link.hostId === hostId)) {
    return true;
  }
  return inheritedHostLinksForNote(note, groupsById).some(
    (link) => link.hostId === hostId,
  );
}

/**
 * Returns true if the group itself or any of its ancestors is linked to hostId.
 */
export function groupMatchesHost(
  group: Group,
  hostId: string,
  groupsById: Map<string, Group>,
): boolean {
  if (!hostId) return false;
  let cursor: Group | undefined = group;
  const visited = new Set<string>();
  while (cursor && !visited.has(cursor.id)) {
    visited.add(cursor.id);
    if ((cursor.hostLinks ?? []).some((link) => link.hostId === hostId)) {
      return true;
    }
    cursor = cursor.parentId ? groupsById.get(cursor.parentId) : undefined;
  }
  return false;
}

/**
 * Collects all distinct Hosts linked across notes and groups for quick filtering
 * and navigation, enriched with live Vault metadata when available.
 */
export function collectLinkedHosts(
  notes: NoteSummary[],
  groups: Group[],
  groupsById: Map<string, Group>,
  hostsById: Map<string, HostSummary>,
): ResolvedHostEntry[] {
  const labelMap = new Map<string, string>();
  for (const group of groups) {
    for (const link of group.hostLinks ?? []) {
      if (!labelMap.has(link.hostId)) {
        labelMap.set(link.hostId, link.label);
      }
    }
  }
  for (const note of notes) {
    for (const link of note.hostLinks ?? []) {
      if (!labelMap.has(link.hostId)) {
        labelMap.set(link.hostId, link.label);
      }
    }
  }

  const out: ResolvedHostEntry[] = [];
  for (const [hostId, storedLabel] of labelMap) {
    const live = hostsById.get(hostId);
    const label = live?.label || storedLabel || hostId;
    const detail = formatHostAddress(live);
    let noteCount = 0;
    for (const note of notes) {
      if (noteMatchesHost(note, hostId, groupsById)) {
        noteCount += 1;
      }
    }
    out.push({
      hostId,
      label,
      detail,
      protocol: live?.protocol ?? "",
      noteCount,
    });
  }
  return out.sort((a, b) => a.label.localeCompare(b.label) || a.hostId.localeCompare(b.hostId));
}

export function formatHostAddress(host: HostSummary | undefined): string {
  if (!host?.hostname) return "";
  const userHost = host.username ? `${host.username}@${host.hostname}` : host.hostname;
  return host.port && host.port !== 22 ? `${userHost}:${host.port}` : userHost;
}

export function displayHostLabel(
  link: HostLink,
  hostsById: Map<string, HostSummary>,
): string {
  const live = hostsById.get(link.hostId);
  return live?.label || link.label || link.hostId;
}

export function isGroupOrDescendant(
  groupId: string,
  targetGroupId: string,
  groupsById: Map<string, Group>,
): boolean {
  let cursor = groupId;
  const visited = new Set<string>();
  while (cursor && !visited.has(cursor)) {
    if (cursor === targetGroupId) return true;
    visited.add(cursor);
    cursor = groupsById.get(cursor)?.parentId ?? "";
  }
  return false;
}
