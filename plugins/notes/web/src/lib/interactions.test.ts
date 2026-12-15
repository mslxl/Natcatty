// @vitest-environment happy-dom

import { describe, expect, it, vi } from "vitest";
import { CompositionGate } from "./composition";
import {
  imageFiles,
  insertImageFiles,
  preparePastedHTML,
  uploadAndInsertImage,
} from "./transfer";

describe("editor input and clipboard boundaries", () => {
  it("does not publish IME intermediate input and emits the final composition once", () => {
    const gate = new CompositionGate();
    expect(gate.input()).toBe(true);
    gate.start();
    expect(gate.input()).toBe(false);
    expect(gate.input()).toBe(false);
    expect(gate.end()).toBe(true);
    expect(gate.end()).toBe(false);
    expect(gate.input()).toBe(true);
  });

  it("handles every pasted or dropped image in order and ignores non-images", async () => {
    const png = new File([new Uint8Array([1])], "a.png", { type: "image/png" });
    const unknown = new File([new Uint8Array([2])], "clip", { type: "" });
    const text = new File(["text"], "a.txt", { type: "text/plain" });
    expect(imageFiles([png, text, unknown])).toEqual([png, unknown]);

    const inserted: File[] = [];
    await expect(
      insertImageFiles([png, text, unknown], async (file) => {
        inserted.push(file);
      }),
    ).resolves.toBe(2);
    expect(inserted).toEqual([png, unknown]);
  });

  it("stores pasted data images as assets while keeping HTML safe", async () => {
    const ref = `natcatty-asset://${"a".repeat(32)}/${"b".repeat(32)}`;
    const uploaded: Blob[] = [];
    const html = await preparePastedHTML(
      `
        <p onclick="alert(1)">safe</p>
        <img alt="clipboard" src="data:image/png;base64,iVBORw0KGgo=">
        <img alt="remote" src="https://example.test/tracker.png">
        <script>alert(2)</script>
      `,
      async (blob) => {
        uploaded.push(blob);
        return ref;
      },
    );

    expect(html).toContain("<p>safe</p>");
    expect(html).toContain(`src="${ref}"`);
    expect(html).not.toContain("data:image");
    expect(html).not.toContain("https://example.test");
    expect(html).not.toMatch(/script|onclick/i);
    expect(uploaded).toHaveLength(1);
    expect(uploaded[0].type).toBe("image/png");
  });

  it("does not insert Markdown when an image upload fails", async () => {
    const png = new File([new Uint8Array([1])], "a.png", { type: "image/png" });
    const insert = vi.fn();
    await expect(
      uploadAndInsertImage(
        png,
        png.type,
        async () => {
          throw new Error("quota");
        },
        insert,
      ),
    ).rejects.toThrow("quota");
    expect(insert).not.toHaveBeenCalled();
  });
});
