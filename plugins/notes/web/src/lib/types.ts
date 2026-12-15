export type ApiErrorCode =
  | "bad_request"
  | "not_found"
  | "conflict"
  | "too_large"
  | "unsupported_type"
  | "quota"
  | "corrupt"
  | "busy"
  | "denied"
  | "cancelled"
  | "unavailable"
  | "internal";

export interface HostLink {
  hostId: string;
  label: string;
}

export interface HostSummary {
  id: string;
  label: string;
  hostname: string;
  port: number;
  protocol: string;
  username: string;
  tags?: string[];
}

export interface SessionInfo {
  id: string;
  hostId: string;
  title?: string;
  kind?: string;
}

export interface Envelope<T> {
  ok: true;
  data: T;
}

export interface ErrorEnvelope {
  ok: false;
  error: {
    code: ApiErrorCode;
    message: string;
  };
}

export interface NoteSummary {
  id: string;
  title: string;
  groupId: string;
  groupPath: string;
  orderKey: number;
  revision: number;
  createdAt: string;
  updatedAt: string;
  bodyBytes: number;
  hostLinks?: HostLink[];
}

export interface NoteSearchItem extends NoteSummary {
  snippet?: string;
}

export interface Group {
  id: string;
  parentId: string;
  name: string;
  path: string;
  orderKey: number;
  revision: number;
  createdAt: string;
  updatedAt: string;
  hostLinks?: HostLink[];
}

export interface Page<T> {
  items: T[];
  nextCursor?: string;
}

export interface NoteDetail {
  note: NoteSummary;
  bodyBytes: number;
  bodySha256: string;
}

export interface BodyPage {
  data: string;
  eof: boolean;
  revision: number;
}

export interface BodyDraft {
  draftId: string;
  revision: number;
  chunkBytes: number;
}

export interface Change {
  kind: "note" | "group";
  id: string;
  revision: number;
  deleted: boolean;
}

export interface ChangePage {
  sequence: number;
  changes: Change[];
  reset?: boolean;
}

export interface AssetBegin {
  owner: string;
  assetId: string;
  ref: string;
  chunkBytes: number;
}

export interface AssetMetadata {
  ref: string;
  mime: string;
  size: number;
  width: number;
  height: number;
  sha256: string;
}

export interface AssetStat {
  mime: string;
  size: number;
  width: number;
  height: number;
  sha256?: string;
}

export interface AssetRead {
  data: string;
  eof: boolean;
  mime: string;
  size: number;
}

export interface AssetReference {
  owner: string;
  assetId: string;
}
