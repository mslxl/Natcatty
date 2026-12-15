import { BridgeError, MAX_ASSET_CHUNK_BYTES, notesApi } from "./bridge";
import { recordBlockedImage } from "./report";
import type { AssetReference } from "./types";
import placeholderUrl from "../assets/image-placeholder.svg";

const ASSET_REF = /^natcatty-asset:\/\/([0-9a-f]{32})\/([0-9a-f]{32})$/;
const SAFE_DATA_IMAGE = /^data:image\/(png|jpeg|gif|webp|avif);base64,/i;
const MAX_IMAGE_BYTES = 4 * 1024 * 1024;
const MAX_CACHE_BYTES = 24 * 1024 * 1024;

interface CacheEntry {
  url: string;
  bytes: number;
  lastUsed: number;
}

export function parseAssetReference(value: string): AssetReference | null {
  const match = ASSET_REF.exec(value);
  return match ? { owner: match[1], assetId: match[2] } : null;
}

export function restoreReferencesIn(root: ParentNode): void {
  for (const element of root.querySelectorAll("img[data-natcatty-original-src]")) {
    const image = element as HTMLImageElement;
    const original = image.dataset.natcattyOriginalSrc;
    if (original && parseAssetReference(original)) {
      image.src = original;
    }
  }
}

export function resolveAssetImageSources(root: ParentNode): boolean {
  let changed = false;
  for (const element of root.querySelectorAll("img[src]")) {
    const image = element as HTMLImageElement;
    if (image.dataset.natcattyManaged === "true") {
      continue;
    }
    const source = image.getAttribute("src") ?? "";
    const ref = parseAssetReference(source);
    if (!ref) {
      continue;
    }
    image.dataset.natcattyOriginalSrc = source;
    image.dataset.natcattyAsset = `${ref.owner}/${ref.assetId}`;
    image.src = placeholderUrl;
    changed = true;
  }
  return changed;
}

function bytesToBase64(bytes: Uint8Array<ArrayBuffer>): string {
  let binary = "";
  const step = 0x8000;
  for (let index = 0; index < bytes.length; index += step) {
    binary += String.fromCharCode(...bytes.subarray(index, index + step));
  }
  return btoa(binary);
}

function base64ToBytes(value: string): Uint8Array<ArrayBuffer> {
  const binary = atob(value);
  const bytes = new Uint8Array(binary.length);
  for (let index = 0; index < binary.length; index += 1) {
    bytes[index] = binary.charCodeAt(index);
  }
  return bytes;
}

function isSafeDataImage(value: string): boolean {
  if (!SAFE_DATA_IMAGE.test(value)) {
    return false;
  }
  const comma = value.indexOf(",");
  if (comma < 0) {
    return false;
  }
  const encoded = value.length - comma - 1;
  const padding = value.endsWith("==") ? 2 : value.endsWith("=") ? 1 : 0;
  return Math.max(0, Math.floor((encoded * 3) / 4) - padding) <= MAX_IMAGE_BYTES;
}

function isSameOriginRelative(value: string): boolean {
  if (value === "" || value.startsWith("#") || value.startsWith("//")) {
    return false;
  }
  if (value.startsWith("/")) {
    return value.startsWith("/ui/");
  }
  return !/^[a-z][a-z0-9+.-]*:/i.test(value);
}

function imageElement(image: HTMLImageElement): boolean {
  return image instanceof HTMLImageElement;
}

function loadImageSize(blob: Blob): Promise<{ width: number; height: number }> {
  if (typeof createImageBitmap !== "function") {
    return Promise.reject(new BridgeError("unsupported_type", "image decoding is unavailable"));
  }
  return createImageBitmap(blob).then(
    (bitmap) => {
      const size = { width: bitmap.width, height: bitmap.height };
      bitmap.close();
      return size;
    },
    () => {
      throw new BridgeError("unsupported_type", "the image could not be decoded");
    },
  );
}

export class NoteAssets {
  private readonly cache = new Map<string, CacheEntry>();
  private readonly pending = new Map<string, Promise<string>>();
  private readonly observer: IntersectionObserver;
  private readChain: Promise<unknown> = Promise.resolve();
  private uploadChain: Promise<unknown> = Promise.resolve();
  private cacheBytes = 0;
  private sequence = 0;
  private destroyed = false;

  constructor(
    private readonly noteId: string,
    private readonly root: HTMLElement,
  ) {
    this.observer =
      typeof IntersectionObserver === "function"
        ? new IntersectionObserver(
            (entries) => {
              for (const entry of entries) {
                if (entry.isIntersecting) {
                  void this.loadImage(entry.target as HTMLImageElement);
                }
              }
            },
            { root: root, rootMargin: "200px" },
          )
        : {
            observe: (target: Element) => void this.loadImage(target as HTMLImageElement),
            disconnect: () => undefined,
          } as IntersectionObserver;
  }

  hydrate(): void {
    for (const image of this.root.querySelectorAll("img")) {
      if (!imageElement(image)) {
        continue;
      }
      if (image.dataset.natcattyManaged === "true") {
        continue;
      }
      const source = image.getAttribute("src") ?? "";
      const original = image.dataset.natcattyOriginalSrc ?? source;
      const ref = parseAssetReference(original);
      if (ref) {
        image.dataset.natcattyOriginalSrc = original;
        image.dataset.natcattyAsset = `${ref.owner}/${ref.assetId}`;
        image.dataset.natcattyManaged = "true";
        image.src = placeholderUrl;
        image.alt = image.alt || "Note image";
        this.observer.observe(image);
        continue;
      }
      if (source.startsWith("blob:") || isSafeDataImage(source)) {
        continue;
      }
      if (isSameOriginRelative(source)) {
        continue;
      }
      image.dataset.natcattyOriginalSrc = source;
      image.dataset.natcattyBlocked = "true";
      image.dataset.natcattyManaged = "true";
      image.src = placeholderUrl;
      image.title = "Remote image not loaded";
      image.alt = `${image.alt || "Image"} — remote image not loaded`;
      recordBlockedImage();
    }
  }

  restoreReferences<T>(operation: () => T): T {
    const changed: Array<{ image: HTMLImageElement; current: string }> = [];
    for (const element of this.root.querySelectorAll("img[data-natcatty-original-src]")) {
      const image = element as HTMLImageElement;
      const original = image.dataset.natcattyOriginalSrc;
      if (original && parseAssetReference(original)) {
        changed.push({ image, current: image.src });
        image.src = original;
      }
    }
    try {
      return operation();
    } finally {
      for (const { image, current } of changed) {
        image.src = current;
      }
    }
  }

  async upload(file: Blob, mimeHint = file.type): Promise<string> {
    if (file.size <= 0 || file.size > MAX_IMAGE_BYTES) {
      throw new BridgeError("too_large", "an image must be no larger than 4 MiB");
    }
    if (mimeHint && !/^image\/(png|jpeg|gif|webp|avif)$/i.test(mimeHint)) {
      throw new BridgeError("unsupported_type", "only raster images can be inserted");
    }

    const run = async (): Promise<string> => {
      const dimensions = await loadImageSize(file);
      const reservation = await notesApi.beginAsset({
        noteId: this.noteId,
        mimeHint,
        size: file.size,
        ...dimensions,
      });
      const bytes = new Uint8Array(await file.arrayBuffer());
      try {
        let offset = 0;
        while (offset < bytes.byteLength) {
          const chunk = bytes.subarray(offset, offset + MAX_ASSET_CHUNK_BYTES);
          const received = await notesApi.writeAsset(
            reservation.owner,
            reservation.assetId,
            offset,
            bytesToBase64(chunk),
          );
          if (received.received !== chunk.byteLength) {
            throw new BridgeError("internal", "image chunk was not fully received");
          }
          offset += chunk.byteLength;
        }
        await notesApi.commitAsset(
          reservation.owner,
          reservation.assetId,
          file.size,
          dimensions.width,
          dimensions.height,
        );
        return reservation.ref;
      } catch (error) {
        try {
          await notesApi.abortAsset(reservation.owner, reservation.assetId);
        } catch {
          // The activation sweep owns chunks left by a failed abort.
        }
        throw error;
      }
    };

    const result = this.uploadChain.then(run, run);
    this.uploadChain = result.catch(() => undefined);
    return result;
  }

  private loadImage(image: HTMLImageElement): Promise<string> {
    const key = image.dataset.natcattyAsset;
    if (!key) {
      return Promise.resolve(placeholderUrl);
    }
    const cached = this.cache.get(key);
    if (cached) {
      cached.lastUsed = ++this.sequence;
      image.src = cached.url;
      return Promise.resolve(cached.url);
    }
    const active = this.pending.get(key);
    if (active) {
      return active
        .then((url) => {
          image.src = url;
          image.dataset.natcattyLoaded = "true";
          return url;
        })
        .catch(() => {
          image.src = placeholderUrl;
          image.dataset.natcattyBlocked = "true";
          image.title = "Note image unavailable";
          return placeholderUrl;
        })
        .finally(() => {
          this.observer.unobserve(image);
        });
    }

    const [owner, assetId] = key.split("/");
    const request = this.readChain.then(async () => {
      const chunks: Uint8Array<ArrayBuffer>[] = [];
      let offset = 0;
      let mime = "application/octet-stream";
      for (;;) {
        const page = await notesApi.readAsset(owner, assetId, offset);
        const bytes = base64ToBytes(page.data);
        chunks.push(bytes);
        offset += bytes.byteLength;
        mime = page.mime || mime;
        if (page.eof) {
          break;
        }
        if (bytes.byteLength === 0) {
          throw new BridgeError("corrupt", "image stream made no progress");
        }
      }
      const blob = new Blob(chunks, { type: mime });
      const url = URL.createObjectURL(blob);
      if (this.destroyed) {
        URL.revokeObjectURL(url);
        return placeholderUrl;
      }
      this.cache.set(key, {
        url,
        bytes: blob.size,
        lastUsed: ++this.sequence,
      });
      this.cacheBytes += blob.size;
      this.evict();
      return url;
    });

    this.pending.set(key, request);
    this.readChain = request.catch(() => undefined);
    return request
      .then((url) => {
        image.src = url;
        image.dataset.natcattyLoaded = "true";
        return url;
      })
      .catch(() => {
        image.src = placeholderUrl;
        image.dataset.natcattyBlocked = "true";
        image.title = "Note image unavailable";
        return placeholderUrl;
      })
      .finally(() => {
        this.pending.delete(key);
        this.observer.unobserve(image);
      });
  }

  private evict(): void {
    if (this.cacheBytes <= MAX_CACHE_BYTES) {
      return;
    }
    const candidates = [...this.cache.entries()].sort(
      ([, left], [, right]) => left.lastUsed - right.lastUsed,
    );
    for (const [key, entry] of candidates) {
      if (this.cacheBytes <= MAX_CACHE_BYTES) {
        break;
      }
      if ([...document.images].some((image) => image.src === entry.url)) {
        continue;
      }
      URL.revokeObjectURL(entry.url);
      this.cache.delete(key);
      this.cacheBytes -= entry.bytes;
    }
  }

  destroy(): void {
    this.destroyed = true;
    this.observer.disconnect();
    for (const entry of this.cache.values()) {
      URL.revokeObjectURL(entry.url);
    }
    this.cache.clear();
    this.pending.clear();
    this.cacheBytes = 0;
  }
}

export function dataUrlBlob(value: string): Blob {
  const comma = value.indexOf(",");
  if (!SAFE_DATA_IMAGE.test(value) || comma < 0) {
    throw new BridgeError("unsupported_type", "only safe raster data images are supported");
  }
  const mime = value.slice(5, value.indexOf(";"));
  const bytes = base64ToBytes(value.slice(comma + 1));
  if (bytes.byteLength > MAX_IMAGE_BYTES) {
    throw new BridgeError("too_large", "an image must be no larger than 4 MiB");
  }
  return new Blob([bytes], { type: mime });
}
