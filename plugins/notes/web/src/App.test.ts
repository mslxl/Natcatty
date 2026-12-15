// @vitest-environment happy-dom

import { flushSync, mount, tick, unmount } from "svelte";
import { afterEach, describe, expect, it, vi } from "vitest";
import App from "./App.svelte";

vi.mock("./editor/Editor.svelte", async () => {
  const component = await import("./test/FakeEditor.svelte");
  return { default: component.default };
});

const encoder = new TextEncoder();

interface BridgeCall {
  method: string;
  args: Record<string, unknown>;
}

interface BridgeState {
  revision: number;
  body: string;
  calls: BridgeCall[];
  drafts: Map<string, string>;
  changes: Array<{
    kind: "note" | "group";
    id: string;
    revision: number;
    deleted: boolean;
  }>;
  sequence: number;
  resetNext?: boolean;
  conflictNext?: boolean;
  quotaFailures?: number;
  updateDeferred?: Promise<void>;
}

function note(summary: BridgeState) {
  return {
    id: "note-1",
    title: "Runbook",
    groupId: "",
    groupPath: "",
    orderKey: 1,
    revision: summary.revision,
    createdAt: "2026-01-01T00:00:00Z",
    updatedAt: "2026-01-01T00:00:00Z",
    bodyBytes: encoder.encode(summary.body).byteLength,
  };
}

function installBridge(state: BridgeState): void {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (input: string, init?: RequestInit) => {
      if (!String(input).endsWith("/__bridge")) {
        throw new Error(`unexpected fetch ${String(input)}`);
      }
      const method = new Headers(init?.headers).get("X-Natcatty-Method") ?? "";
      const args = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
      state.calls.push({ method, args });
      let payload: unknown;
      switch (method) {
        case "groups_list":
          payload = { ok: true, data: { items: [] } };
          break;
        case "notes_list":
          payload = { ok: true, data: { items: [note(state)] } };
          break;
        case "notes_changes": {
          const reset = state.resetNext === true;
          state.resetNext = false;
          payload = {
            ok: true,
            data: {
              sequence: state.sequence,
              reset,
              changes:
                !reset && Number(args.after ?? 0) < state.sequence
                  ? [...state.changes]
                  : [],
            },
          };
          break;
        }
        case "note_get":
          payload = {
            ok: true,
            data: {
              note: note(state),
              bodyBytes: encoder.encode(state.body).byteLength,
              bodySha256: "unused",
            },
          };
          break;
        case "note_body_read":
          {
            const body = encoder.encode(state.body);
            const offset = Number(args.offset ?? 0);
            const length = Number(args.length ?? 8192);
            const end = Math.min(offset + length, body.byteLength);
            payload = {
              ok: true,
              data: {
                data: new TextDecoder().decode(body.subarray(offset, end)),
                eof: end >= body.byteLength,
                revision: state.revision,
              },
            };
          }
          break;
        case "note_body_begin":
          state.drafts.set(`draft-${state.calls.length}`, "");
          payload = {
            ok: true,
            data: {
              draftId: `draft-${state.calls.length}`,
              revision: state.revision,
              chunkBytes: 8192,
            },
          };
          break;
        case "note_body_write": {
          const data = String(args.data ?? "");
          const draftId = String(args.draftId ?? "");
          state.drafts.set(draftId, `${state.drafts.get(draftId) ?? ""}${data}`);
          payload = {
            ok: true,
            data: { received: encoder.encode(data).byteLength },
          };
          break;
        }
        case "note_body_abort":
          state.drafts.delete(String(args.draftId ?? ""));
          payload = { ok: true, data: {} };
          break;
        case "note_update":
          await state.updateDeferred;
          if ((state.quotaFailures ?? 0) > 0) {
            state.quotaFailures = (state.quotaFailures ?? 1) - 1;
            payload = {
              ok: false,
              error: { code: "quota", message: "storage is full" },
            };
            break;
          }
          if (state.conflictNext) {
            state.conflictNext = false;
            payload = {
              ok: false,
              error: { code: "conflict", message: "revision changed" },
            };
            break;
          }
          if (args.expectedRevision !== state.revision) {
            payload = {
              ok: false,
              error: { code: "conflict", message: "revision changed" },
            };
            break;
          }
          state.revision += 1;
          state.body = state.drafts.get(String(args.draftId ?? "")) ?? state.body;
          payload = { ok: true, data: { note: note(state) } };
          break;
        default:
          throw new Error(`unexpected bridge method ${method}`);
      }
      return new Response(JSON.stringify(payload), { status: 200 });
    }),
  );
}

async function settle(): Promise<void> {
  for (let index = 0; index < 8; index += 1) {
    await Promise.resolve();
    await tick();
  }
}

async function mountApp(state: BridgeState): Promise<{
  target: HTMLElement;
  instance: ReturnType<typeof mount>;
}> {
  installBridge(state);
  const target = document.createElement("div");
  document.body.append(target);
  const instance = mount(App, { target });
  await vi.waitFor(() => {
    expect(target.querySelector(".note-open")).not.toBeNull();
  });
  (target.querySelector(".note-open") as HTMLButtonElement).click();
  await vi.waitFor(() => {
    expect(target.querySelector("textarea[data-testid='editor']")).not.toBeNull();
  });
  return { target, instance };
}

function edit(target: HTMLElement, value: string): void {
  const editor = target.querySelector("textarea[data-testid='editor']") as HTMLTextAreaElement;
  editor.value = value;
  editor.dispatchEvent(new Event("input", { bubbles: true }));
  flushSync();
}

afterEach(() => {
  document.body.replaceChildren();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("Note workspace save lifecycle", () => {
  it("coalesces rapid edits such as undo/redo before debounce and saves the final text once", async () => {
    const state: BridgeState = {
      revision: 1,
      body: "initial",
      calls: [],
      drafts: new Map(),
      changes: [],
      sequence: 0,
    };
    const { target, instance } = await mountApp(state);
    expect(
      state.calls.some((call) =>
        ["note_body_begin", "note_body_write", "note_update"].includes(call.method),
      ),
    ).toBe(false);
    const lifecycle = (
      globalThis as typeof globalThis & {
        natcattyLifecycle?: { beforeClose?: () => Promise<boolean> };
      }
    ).natcattyLifecycle;
    expect(await lifecycle?.beforeClose?.()).toBe(true);
    vi.useFakeTimers();

    edit(target, "edited");
    edit(target, "edited twice");
    edit(target, "edited");
    await vi.advanceTimersByTimeAsync(749);
    expect(state.calls.filter((call) => call.method === "note_update")).toHaveLength(0);
    await vi.advanceTimersByTimeAsync(1);
    await settle();

    expect(state.calls.filter((call) => call.method === "note_update")).toHaveLength(1);
    expect(state.body).toBe("edited");
    unmount(instance);
  });

  it("keeps a 1 MiB SV body byte-identical through the editor save path", async () => {
    const original = "a".repeat(1024 * 1024);
    const state: BridgeState = {
      revision: 1,
      body: original,
      calls: [],
      drafts: new Map(),
      changes: [],
      sequence: 0,
    };
    const { target, instance } = await mountApp(state);
    expect(
      (target.querySelector("textarea") as HTMLTextAreaElement).dataset.mode,
    ).toBe("sv");
    vi.useFakeTimers();

    const edited = `${original.slice(0, -1)}b`;
    edit(target, edited);
    await vi.advanceTimersByTimeAsync(750);
    await settle();

    expect(state.body).toBe(edited);
    expect(encoder.encode(state.body).byteLength).toBe(1024 * 1024);
    unmount(instance);
  });

  it("debounces edits, coalesces changes made while a save is in flight, and persists the latest body", async () => {
    const state: BridgeState = {
      revision: 1,
      body: "initial",
      calls: [],
      drafts: new Map(),
      changes: [],
      sequence: 0,
    };
    const { target, instance } = await mountApp(state);
    vi.useFakeTimers();

    edit(target, "first");
    await vi.advanceTimersByTimeAsync(750);
    await settle();
    expect(state.calls.filter((call) => call.method === "note_update")).toHaveLength(1);

    let releaseUpdate: () => void = () => {};
    state.updateDeferred = new Promise<void>((resolve) => {
      releaseUpdate = resolve;
    });
    edit(target, "second");
    await vi.advanceTimersByTimeAsync(750);
    edit(target, "latest");
    await vi.advanceTimersByTimeAsync(750);
    releaseUpdate();
    state.updateDeferred = undefined;
    await settle();
    await vi.advanceTimersByTimeAsync(750);
    await settle();

    expect(state.calls.filter((call) => call.method === "note_update")).toHaveLength(3);
    expect(state.body).toBe("latest");
    expect((target.querySelector("textarea") as HTMLTextAreaElement).value).toBe("latest");
    unmount(instance);
  });

  it("retains a dirty body across bounded quota retries and saves it after capacity returns", async () => {
    const state: BridgeState = {
      revision: 1,
      body: "initial",
      calls: [],
      drafts: new Map(),
      changes: [],
      sequence: 0,
      quotaFailures: 2,
    };
    const { target, instance } = await mountApp(state);
    vi.useFakeTimers();

    edit(target, "kept locally");
    await vi.advanceTimersByTimeAsync(750);
    await settle();
    expect(state.body).toBe("initial");
    expect((target.querySelector("textarea") as HTMLTextAreaElement).value).toBe(
      "kept locally",
    );

    await vi.advanceTimersByTimeAsync(500);
    await settle();
    await vi.advanceTimersByTimeAsync(2000);
    await settle();
    expect(state.body).toBe("kept locally");
    expect(state.calls.filter((call) => call.method === "note_update")).toHaveLength(3);
    unmount(instance);
  });

  it("keeps local edits on conflict and overwrites only through the explicit action", async () => {
    const state: BridgeState = {
      revision: 1,
      body: "initial",
      calls: [],
      drafts: new Map(),
      changes: [],
      sequence: 0,
      conflictNext: true,
    };
    const { target, instance } = await mountApp(state);
    vi.useFakeTimers();

    edit(target, "local edit");
    await vi.advanceTimersByTimeAsync(750);
    await settle();
    expect((target.querySelector("textarea") as HTMLTextAreaElement).value).toBe("local edit");
    const overwrite = [...target.querySelectorAll("button")].find(
      (button) => button.textContent?.trim() === "Overwrite external change",
    ) as HTMLButtonElement;
    expect(overwrite).toBeDefined();

    state.revision = 4;
    overwrite.click();
    await settle();
    await vi.advanceTimersByTimeAsync(0);
    await settle();

    const updates = state.calls.filter((call) => call.method === "note_update");
    expect(updates.at(-1)?.args.expectedRevision).toBe(4);
    expect(state.body).toBe("local edit");
    unmount(instance);
  });

  it("reloads an externally changed clean Note and refuses to close over an unsaved conflict", async () => {
    const state: BridgeState = {
      revision: 1,
      body: "initial",
      calls: [],
      drafts: new Map(),
      changes: [],
      sequence: 0,
    };
    const { target, instance } = await mountApp(state);
    vi.useFakeTimers();

    state.revision = 2;
    state.body = "external";
    state.sequence = 1;
    state.changes = [{ kind: "note", id: "note-1", revision: 2, deleted: false }];
    document.dispatchEvent(new Event("visibilitychange"));
    await settle();
    await settle();
    expect((target.querySelector("textarea") as HTMLTextAreaElement).value).toBe("external");

    state.revision = 3;
    state.body = "after reset";
    state.sequence = 2;
    state.changes = [];
    state.resetNext = true;
    document.dispatchEvent(new Event("visibilitychange"));
    await settle();
    await settle();
    expect((target.querySelector("textarea") as HTMLTextAreaElement).value).toBe(
      "after reset",
    );

    state.conflictNext = true;
    edit(target, "mine");
    await vi.advanceTimersByTimeAsync(750);
    await settle();
    const lifecycle = (
      globalThis as typeof globalThis & {
        natcattyLifecycle?: { beforeClose?: () => Promise<boolean> };
      }
    ).natcattyLifecycle;
    expect(await lifecycle?.beforeClose?.()).toBe(false);
    expect((target.querySelector("textarea") as HTMLTextAreaElement).value).toBe("mine");
    unmount(instance);
  });
});
