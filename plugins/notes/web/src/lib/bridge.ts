import type {
  AssetBegin,
  AssetMetadata,
  AssetRead,
  AssetStat,
  BodyDraft,
  BodyPage,
  ChangePage,
  Group,
  HostLink,
  HostSummary,
  NoteDetail,
  NoteSearchItem,
  NoteSummary,
  Page,
  SessionInfo,
} from "./types";

const encoder = new TextEncoder();
const decoder = new TextDecoder("utf-8", { fatal: true });
export const MAX_WIRE_BYTES = 64 * 1024;
export const MAX_BODY_CHUNK_BYTES = 8 * 1024;
export const MAX_ASSET_CHUNK_BYTES = 44 * 1024;

export class BridgeError extends Error {
  readonly code: string;

  constructor(code: string, message: string) {
    super(message);
    this.name = "BridgeError";
    this.code = code;
  }
}

async function invoke<T>(method: string, args: unknown = {}): Promise<T> {
  const body = JSON.stringify(args);
  if (encoder.encode(body).byteLength >= MAX_WIRE_BYTES - 1024) {
    throw new BridgeError("too_large", "bridge request exceeds the safe wire limit");
  }

  let response: Response;
  try {
    response = await fetch("/__bridge", {
      method: "POST",
      headers: { "X-Natcatty-Method": method },
      body,
      cache: "no-store",
      credentials: "omit",
      keepalive: true,
    });
  } catch {
    throw new BridgeError("unavailable", "the Notes backend is unavailable");
  }

  const raw = await response.arrayBuffer();
  if (raw.byteLength >= MAX_WIRE_BYTES) {
    throw new BridgeError("too_large", "bridge response exceeds the safe wire limit");
  }

  let envelope: unknown;
  try {
    envelope = JSON.parse(new TextDecoder().decode(raw));
  } catch {
    throw new BridgeError(
      "internal",
      response.ok ? "invalid bridge response" : "bridge rejected the request",
    );
  }

  if (
    envelope &&
    typeof envelope === "object" &&
    "ok" in envelope &&
    (envelope as { ok: unknown }).ok === true &&
    "data" in envelope
  ) {
    return (envelope as { data: T }).data;
  }

  if (
    envelope &&
    typeof envelope === "object" &&
    "ok" in envelope &&
    (envelope as { ok: unknown }).ok === false &&
    "error" in envelope
  ) {
    const error = (envelope as { error: { code?: unknown; message?: unknown } }).error;
    throw new BridgeError(
      typeof error.code === "string" ? error.code : "internal",
      typeof error.message === "string" ? error.message : "bridge request failed",
    );
  }

  throw new BridgeError("internal", "unrecognized bridge envelope");
}

export const notesApi = {
  list: (args: { cursor?: string; limit?: number; groupId?: string } = {}) =>
    invoke<Page<NoteSummary>>("notes_list", args),
  search: (args: {
    query: string;
    groupId?: string;
    cursor?: string;
    limit?: number;
  }) =>
    invoke<Page<NoteSearchItem>>("notes_search", args),
  get: (id: string) => invoke<NoteDetail>("note_get", { id }),
  create: (title: string, groupId = "", hostLinks?: HostLink[]) =>
    invoke<{ note: NoteSummary }>(
      "note_create",
      hostLinks && hostLinks.length > 0 ? { title, groupId, hostLinks } : { title, groupId },
    ),
  update: (args: {
    id: string;
    expectedRevision: number;
    draftId?: string;
    title?: string;
    groupId?: string;
    hostLinks?: HostLink[];
  }) => invoke<{ note: NoteSummary }>("note_update", args),
  remove: (id: string, expectedRevision: number) =>
    invoke<Record<string, never>>("note_delete", { id, expectedRevision }),
  readBody: (id: string, offset: number, length = MAX_BODY_CHUNK_BYTES) =>
    invoke<BodyPage>("note_body_read", { id, offset, length }),
  beginBody: (id: string, expectedRevision: number, bodyBytes: number) =>
    invoke<BodyDraft>("note_body_begin", { id, expectedRevision, bodyBytes }),
  writeBody: (draftId: string, offset: number, data: string) =>
    invoke<{ received: number }>("note_body_write", { draftId, offset, data }),
  abortBody: (draftId: string) =>
    invoke<Record<string, never>>("note_body_abort", { draftId }),
  changes: (after: number) => invoke<ChangePage>("notes_changes", { after }),
  groups: (args: { cursor?: string; limit?: number } = {}) =>
    invoke<Page<Group>>("groups_list", args),
  createGroup: (path: string) =>
    invoke<{ group: Group }>("groups_create", { path }),
  renameGroup: (id: string, expectedRevision: number, path: string) =>
    invoke<{ group: Group }>("groups_rename", { id, expectedRevision, path }),
  removeGroup: (id: string, expectedRevision: number) =>
    invoke<Record<string, never>>("groups_delete", { id, expectedRevision }),
  setGroupHostLinks: (id: string, expectedRevision: number, hostLinks: HostLink[]) =>
    invoke<{ group: Group }>("groups_host_links", { id, expectedRevision, hostLinks }),
  hosts: () => invoke<{ hosts: HostSummary[] }>("hosts_list", {}),
  pickHost: () => invoke<{ host: HostSummary }>("host_pick", {}),
  connectHost: (hostId: string) =>
    invoke<{ session: SessionInfo }>("host_connect", { hostId }),
  beginAsset: (args: {
    noteId: string;
    mimeHint: string;
    size: number;
    width: number;
    height: number;
  }) => invoke<AssetBegin>("asset_begin", args),
  writeAsset: (owner: string, assetId: string, offset: number, data: string) =>
    invoke<{ received: number }>("asset_write", { owner, assetId, offset, data }),
  commitAsset: (owner: string, assetId: string, size: number, width: number, height: number) =>
    invoke<AssetMetadata>("asset_commit", { owner, assetId, size, width, height }),
  abortAsset: (owner: string, assetId: string) =>
    invoke<Record<string, never>>("asset_abort", { owner, assetId }),
  statAsset: (owner: string, assetId: string) =>
    invoke<AssetStat>("asset_stat", { owner, assetId }),
  readAsset: (owner: string, assetId: string, offset: number) =>
    invoke<AssetRead>("asset_read", {
      owner,
      assetId,
      offset,
      length: MAX_ASSET_CHUNK_BYTES,
    }),
};

export interface Utf8Chunk {
  data: string;
  offset: number;
  bytes: number;
}

export function utf8Chunks(text: string, limit = MAX_BODY_CHUNK_BYTES): Utf8Chunk[] {
  const bytes = encoder.encode(text);
  if (bytes.byteLength === 0) {
    return [];
  }

  const chunks: Utf8Chunk[] = [];
  let start = 0;
  while (start < bytes.byteLength) {
    let end = Math.min(start + limit, bytes.byteLength);
    while (end > start && end < bytes.byteLength && (bytes[end] & 0xc0) === 0x80) {
      end -= 1;
    }
    if (end === start) {
      throw new BridgeError("bad_request", "body contains an invalid UTF-8 sequence");
    }
    chunks.push({
      data: decoder.decode(bytes.subarray(start, end)),
      offset: start,
      bytes: end - start,
    });
    start = end;
  }
  return chunks;
}

export async function readNoteBody(id: string, expectedRevision: number): Promise<string> {
  let offset = 0;
  let body = "";
  for (;;) {
    const page = await notesApi.readBody(id, offset);
    if (page.revision !== expectedRevision) {
      throw new BridgeError("conflict", "the Note changed while its body was loading");
    }
    body += page.data;
    offset += encoder.encode(page.data).byteLength;
    if (page.eof) {
      return body;
    }
  }
}

export async function saveNoteBody(args: {
  id: string;
  expectedRevision: number;
  body: string;
  title: string;
  groupId: string;
  hostLinks?: HostLink[];
}): Promise<NoteSummary> {
  const size = encoder.encode(args.body).byteLength;
  if (size > 1024 * 1024) {
    throw new BridgeError("too_large", "a Note body cannot exceed 1 MiB");
  }

  const draft = await notesApi.beginBody(args.id, args.expectedRevision, size);
  try {
    if (!Number.isInteger(draft.chunkBytes) || draft.chunkBytes <= 0) {
      throw new BridgeError("internal", "body draft returned an invalid chunk size");
    }
    const chunkBytes = Math.min(draft.chunkBytes, MAX_BODY_CHUNK_BYTES);
    for (const chunk of utf8Chunks(args.body, chunkBytes)) {
      if (encoder.encode(chunk.data).byteLength > MAX_BODY_CHUNK_BYTES) {
        throw new BridgeError("too_large", "body chunk exceeds 8 KiB");
      }
      const result = await notesApi.writeBody(draft.draftId, chunk.offset, chunk.data);
      if (result.received !== chunk.bytes) {
        throw new BridgeError("internal", "body chunk was not fully received");
      }
    }
    const updatePayload: {
      id: string;
      expectedRevision: number;
      draftId: string;
      title: string;
      groupId: string;
      hostLinks?: HostLink[];
    } = {
      id: args.id,
      expectedRevision: draft.revision,
      draftId: draft.draftId,
      title: args.title,
      groupId: args.groupId,
    };
    if (args.hostLinks !== undefined) {
      updatePayload.hostLinks = args.hostLinks;
    }
    const result = await notesApi.update(updatePayload);
    return result.note;
  } catch (error) {
    try {
      await notesApi.abortBody(draft.draftId);
    } catch {
      // The draft remains unreachable; activation recovery owns its cleanup.
    }
    throw error;
  }
}
