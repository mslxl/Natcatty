import { readFile } from "node:fs/promises";
import { resolve } from "node:path";
import { describe, expect, it } from "vitest";
import { vditorPatch } from "../../build/vditor-patch";

describe("Vditor build-time security patch", () => {
  it("pins strict Mermaid and non-trusting, bounded KaTeX options in the shipped shell", async () => {
    const source = await readFile(
      resolve("node_modules/vditor/dist/index.js"),
      "utf8",
    );
    const plugin = vditorPatch();
    const transform = plugin.transform as (
      this: unknown,
      code: string,
      id: string,
    ) => { code: string } | null;
    const result = transform.call({}, source, "/node_modules/vditor/dist/index.js");
    expect(result).not.toBeNull();
    const patched = result!.code;

    expect(patched).toContain('securityLevel: "strict"');
    expect(patched).toContain("maxTextSize: 50000");
    expect(patched).toContain("htmlLabels: false");
    expect(patched).toContain("trust: false");
    expect(patched).toContain("maxExpand: 1000");
    expect(patched).toContain("maxSize: 50");
    expect(patched).toContain("__natcattySanitizeMermaidSVG");
    expect(patched).toContain("__natcattySanitizeKatexHTML");
    expect(patched).not.toContain('securityLevel: "loose"');
  });
});
