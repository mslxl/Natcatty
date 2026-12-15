// @vitest-environment happy-dom

import { afterEach, describe, expect, it, vi } from "vitest";
import {
  NoteAssets,
  parseAssetReference,
  restoreReferencesIn,
} from "./assets";
import { MAX_ASSET_CHUNK_BYTES } from "./bridge";

const owner = "a".repeat(32);
const assetId = "b".repeat(32);
const ref = `natcatty-asset://${owner}/${assetId}`;

function encodeBase64(bytes: Uint8Array): string {
  let binary = "";
  for (let index = 0; index < bytes.length; index += 0x8000) {
    binary += String.fromCharCode(...bytes.subarray(index, index + 0x8000));
  }
  return btoa(binary);
}

function decodeBase64(value: string): Uint8Array {
  const binary = atob(value);
  const bytes = new Uint8Array(binary.length);
  for (let index = 0; index < binary.length; index += 1) {
    bytes[index] = binary.charCodeAt(index);
  }
  return bytes;
}

function bridgeResponse(method: string, args: Record<string, unknown>): unknown {
  const received = decodeBase64(String(args.data ?? "")).byteLength;
  if (method === "asset_read") {
    const offset = Number(args.offset ?? 0);
    const bytes = new Uint8Array([1, 2, 3, 4]);
    return {
      ok: true,
      data: {
        data: encodeBase64(bytes.subarray(offset, Math.min(offset + 2, bytes.length))),
        eof: offset + 2 >= bytes.length,
        mime: "image/png",
        size: bytes.length,
      },
    };
  }
  return { ok: true, data: { received } };
}

afterEach(() => {
  document.body.replaceChildren();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("Note asset bridge", () => {
  it("splits a 4 MiB upload at 44 KiB and only returns the ref after commit", async () => {
    const raw = new Uint8Array(4 * 1024 * 1024);
    raw[0] = 0x89;
    raw[raw.length - 1] = 0x42;
    const file = new File([raw], "image.png", { type: "image/png" });
    const offsets: number[] = [];
    const chunks: Uint8Array[] = [];
    let committed = false;

    vi.stubGlobal(
      "fetch",
      vi.fn(async (_input: string, init?: RequestInit) => {
        const method = new Headers(init?.headers).get("X-Natcatty-Method") ?? "";
        const args = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
        let payload: unknown;
        if (method === "asset_begin") {
          payload = {
            ok: true,
            data: {
              owner,
              assetId,
              ref,
              chunkBytes: MAX_ASSET_CHUNK_BYTES,
            },
          };
        } else if (method === "asset_write") {
          const bytes = decodeBase64(String(args.data));
          expect(bytes.byteLength).toBeLessThanOrEqual(MAX_ASSET_CHUNK_BYTES);
          offsets.push(Number(args.offset));
          chunks.push(bytes);
          payload = bridgeResponse(method, args);
        } else if (method === "asset_commit") {
          committed = chunks.reduce((sum, chunk) => sum + chunk.byteLength, 0) === file.size;
          payload = {
            ok: true,
            data: {
              ref,
              mime: "image/png",
              size: file.size,
              width: 10,
              height: 20,
              sha256: "unused",
            },
          };
        } else {
          throw new Error(`unexpected bridge method ${method}`);
        }
        return new Response(JSON.stringify(payload), { status: 200 });
      }),
    );
    vi.stubGlobal(
      "createImageBitmap",
      vi.fn(async () => ({ width: 10, height: 20, close: () => undefined })),
    );

    const root = document.createElement("div");
    const assets = new NoteAssets("note-1", root);
    await expect(assets.upload(file)).resolves.toBe(ref);

    expect(committed).toBe(true);
    expect(chunks.length).toBe(Math.ceil(file.size / MAX_ASSET_CHUNK_BYTES));
    expect(offsets[0]).toBe(0);
    expect(offsets.at(-1)).toBe((chunks.length - 1) * MAX_ASSET_CHUNK_BYTES);
    expect(chunks[0][0]).toBe(0x89);
    expect(chunks.at(-1)?.at(-1)).toBe(0x42);
  });

  it("aborts a failed commit and does not insert an asset reference", async () => {
    const file = new File([new Uint8Array([1, 2, 3])], "image.png", {
      type: "image/png",
    });
    const methods: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_input: string, init?: RequestInit) => {
        const method = new Headers(init?.headers).get("X-Natcatty-Method") ?? "";
        methods.push(method);
        const payload =
          method === "asset_begin"
            ? {
                ok: true,
                data: { owner, assetId, ref, chunkBytes: MAX_ASSET_CHUNK_BYTES },
              }
            : method === "asset_write"
              ? { ok: true, data: { received: 3 } }
              : method === "asset_commit"
                ? { ok: false, error: { code: "quota", message: "full" } }
                : { ok: true, data: {} };
        return new Response(JSON.stringify(payload), { status: 200 });
      }),
    );
    vi.stubGlobal(
      "createImageBitmap",
      vi.fn(async () => ({ width: 1, height: 1, close: () => undefined })),
    );

    const assets = new NoteAssets("note-1", document.createElement("div"));
    await expect(assets.upload(file)).rejects.toMatchObject({ code: "quota" });
    expect(methods).toEqual([
      "asset_begin",
      "asset_write",
      "asset_commit",
      "asset_abort",
    ]);
  });

  it("shares one blob URL, restores refs around copy/save, and revokes on close", async () => {
    let observed: IntersectionObserverCallback | undefined;
    class FakeObserver implements IntersectionObserver {
      readonly root = null;
      readonly rootMargin = "";
      readonly thresholds = [];
      constructor(callback: IntersectionObserverCallback) {
        observed = callback;
      }
      observe(): void {}
      unobserve(): void {}
      disconnect(): void {}
      takeRecords(): IntersectionObserverEntry[] {
        return [];
      }
    }
    vi.stubGlobal("IntersectionObserver", FakeObserver);
    const create = vi.fn(() => `blob:${create.mock.calls.length}`);
    const revoke = vi.fn();
    vi.stubGlobal("URL", {
      ...URL,
      createObjectURL: create,
      revokeObjectURL: revoke,
    });
    let reads = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_input: string, init?: RequestInit) => {
        const method = new Headers(init?.headers).get("X-Natcatty-Method") ?? "";
        expect(method).toBe("asset_read");
        reads += 1;
        const args = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
        return new Response(
          JSON.stringify(bridgeResponse(method, args)),
          { status: 200 },
        );
      }),
    );

    const root = document.createElement("div");
    root.innerHTML = `
      <img alt="one" src="${ref}">
      <img alt="two" src="${ref}">
      <img alt="remote" src="https://example.test/image.png">
    `;
    document.body.append(root);
    const images = [...root.querySelectorAll("img")];
    const assets = new NoteAssets("note-1", root);
    assets.hydrate();

    expect(images[2].getAttribute("src")).not.toContain("example.test");
    expect(images[2].dataset.natcattyBlocked).toBe("true");
    observed?.(
      images.slice(0, 2).map(
        (target) =>
          ({ isIntersecting: true, target }) as unknown as IntersectionObserverEntry,
      ),
      {} as IntersectionObserver,
    );
    await vi.waitFor(() => {
      expect(images[0].dataset.natcattyLoaded).toBe("true");
      expect(images[1].dataset.natcattyLoaded).toBe("true");
    });

    expect(images[0].src).toBe(images[1].src);
    expect(create).toHaveBeenCalledTimes(1);
    expect(reads).toBe(2);

    const copied = assets.restoreReferences(() => images.map((image) => image.src));
    expect(copied).toEqual([ref, ref, images[2].src]);
    expect(images[0].src).toBe(images[1].src);

    const clone = document.createElement("template");
    clone.content.append(root.cloneNode(true));
    restoreReferencesIn(clone.content);
    expect(
      [...clone.content.querySelectorAll("img")].slice(0, 2).map((image) => image.src),
    ).toEqual([ref, ref]);

    assets.destroy();
    expect(revoke).toHaveBeenCalledTimes(1);
    expect(parseAssetReference(ref)).toEqual({ owner, assetId });
  });
});
