import { afterEach, describe, expect, it, vi } from "vitest";
import {
  MAX_BODY_CHUNK_BYTES,
  MAX_WIRE_BYTES,
  saveNoteBody,
  utf8Chunks,
} from "./bridge";

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("bounded body transport", () => {
  it("cuts UTF-8 on code-point boundaries and round-trips exactly", () => {
    const body = `${"a".repeat(8190)}你🙂tail`;
    const chunks = utf8Chunks(body);
    const decoder = new TextDecoder();
    let offset = 0;
    let restored = "";
    for (const chunk of chunks) {
      const bytes = new TextEncoder().encode(chunk.data);
      expect(bytes.byteLength).toBeLessThanOrEqual(8 * 1024);
      expect(chunk.offset).toBe(offset);
      expect(chunk.bytes).toBe(bytes.byteLength);
      expect(decoder.decode(bytes)).toBe(chunk.data);
      offset += chunk.bytes;
      restored += chunk.data;
    }
    expect(restored).toBe(body);
  });

  it("round-trips 256 KiB, 512 KiB, and 1 MiB bodies through the 8 KiB bridge", async () => {
    for (const size of [256 * 1024, 512 * 1024, 1024 * 1024]) {
      const prefix = "你🙂";
      const body = `${prefix}${"a".repeat(size - new TextEncoder().encode(prefix).byteLength)}`;
      const methodCalls: string[] = [];
      let maxWire = 0;
      let written = "";
      vi.stubGlobal(
        "fetch",
        vi.fn(async (_input: string, init?: RequestInit) => {
          const raw = String(init?.body ?? "{}");
          maxWire = Math.max(maxWire, new TextEncoder().encode(raw).byteLength);
          const method = new Headers(init?.headers).get("X-Natcatty-Method") ?? "";
          methodCalls.push(method);
          const args = JSON.parse(raw) as Record<string, unknown>;
          let payload: unknown;
          if (method === "note_body_begin") {
            payload = {
              ok: true,
              data: { draftId: "draft", revision: 7, chunkBytes: 32 * 1024 },
            };
          } else if (method === "note_body_write") {
            written += String(args.data);
            payload = {
              ok: true,
              data: {
                received: new TextEncoder().encode(String(args.data)).byteLength,
              },
            };
          } else if (method === "note_update") {
            payload = {
              ok: true,
              data: {
                note: {
                  id: "note-1",
                  title: "Large",
                  groupId: "",
                  groupPath: "",
                  orderKey: 1,
                  revision: 8,
                  createdAt: "2026-01-01T00:00:00Z",
                  updatedAt: "2026-01-01T00:00:00Z",
                  bodyBytes: new TextEncoder().encode(body).byteLength,
                },
              },
            };
          } else {
            payload = { ok: true, data: {} };
          }
          return new Response(JSON.stringify(payload), { status: 200 });
        }),
      );

      await saveNoteBody({
        id: "note-1",
        expectedRevision: 7,
        body,
        title: "Large",
        groupId: "",
      });
      expect(written).toBe(body);
      expect(methodCalls[0]).toBe("note_body_begin");
      expect(methodCalls.at(-1)).toBe("note_update");
      expect(maxWire).toBeLessThan(MAX_WIRE_BYTES - 1024);
      const writes = methodCalls.slice(1, -1);
      expect(writes.length).toBe(
        Math.ceil(new TextEncoder().encode(body).byteLength / MAX_BODY_CHUNK_BYTES),
      );
      expect(writes.every((method) => method === "note_body_write")).toBe(true);
    }
  });

  it("keeps worst-case JSON-escaped body chunks below the 64 KiB frame limit", async () => {
    const body = "\u0000".repeat(MAX_BODY_CHUNK_BYTES * 2);
    let maxWire = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_input: string, init?: RequestInit) => {
        maxWire = Math.max(
          maxWire,
          new TextEncoder().encode(String(init?.body ?? "")).byteLength,
        );
        const method = new Headers(init?.headers).get("X-Natcatty-Method") ?? "";
        const args = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
        const payload =
          method === "note_body_begin"
            ? {
                ok: true,
                data: { draftId: "draft", revision: 1, chunkBytes: 8192 },
              }
            : method === "note_body_write"
              ? {
                  ok: true,
                  data: {
                    received: new TextEncoder().encode(String(args.data)).byteLength,
                  },
                }
              : {
                  ok: true,
                  data: {
                    note: {
                      id: "note-1",
                      title: "Escaped",
                      groupId: "",
                      groupPath: "",
                      orderKey: 1,
                      revision: 2,
                      createdAt: "2026-01-01T00:00:00Z",
                      updatedAt: "2026-01-01T00:00:00Z",
                      bodyBytes: 16384,
                    },
                  },
                };
        return new Response(JSON.stringify(payload), { status: 200 });
      }),
    );
    await saveNoteBody({
      id: "note-1",
      expectedRevision: 1,
      body,
      title: "Escaped",
      groupId: "",
    });
    expect(maxWire).toBeLessThan(MAX_WIRE_BYTES - 1024);
  });

  it("aborts the draft when the metadata commit conflicts", async () => {
    const methods: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: string, init?: RequestInit) => {
        const method = new Headers(init?.headers).get("X-Natcatty-Method") ?? "";
        methods.push(method);
        const args = JSON.parse(String(init?.body ?? "{}"));
        let payload: unknown;
        if (method === "note_body_begin") {
          payload = { ok: true, data: { draftId: "draft-1", revision: 3, chunkBytes: 8192 } };
        } else if (method === "note_body_write") {
          payload = { ok: true, data: { received: new TextEncoder().encode(args.data).byteLength } };
        } else if (method === "note_update") {
          payload = {
            ok: false,
            error: { code: "conflict", message: "revision changed" },
          };
        } else if (method === "note_body_abort") {
          payload = { ok: true, data: {} };
        } else {
          throw new Error(`unexpected bridge method ${method}`);
        }
        return new Response(JSON.stringify(payload), { status: 200 });
      }),
    );

    await expect(
      saveNoteBody({
        id: "note-1",
        expectedRevision: 3,
        body: "changed",
        title: "Title",
        groupId: "",
      }),
    ).rejects.toMatchObject({ code: "conflict" });
    expect(methods).toEqual([
      "note_body_begin",
      "note_body_write",
      "note_update",
      "note_body_abort",
    ]);
  });
});
