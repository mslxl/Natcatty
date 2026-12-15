// @vitest-environment happy-dom

import { createRequire } from "node:module";
import { beforeAll, describe, expect, it } from "vitest";
import { sanitizeHTML } from "../lib/security";
import goldenCorpus from "./golden-corpus.json";
import {
  configureLuteForNotes,
  serializeIrMarkdown,
  spinVditorIRDOM,
  type IrMarkdownConverter,
  type NoteLute,
} from "./markdown";
import { modeForBody } from "./mode";

interface Lute extends IrMarkdownConverter, NoteLute {
  SpinVditorIRDOM(html: string): string;
  Md2VditorIRDOM(markdown: string): string;
  SetSanitize?(enabled: boolean): void;
}

let lute: Lute;

beforeAll(() => {
  const require = createRequire(import.meta.url);
  require("../../node_modules/vditor/dist/js/lute/lute.min.js");
  const library = (globalThis as typeof globalThis & {
    Lute: { New(): Lute };
  }).Lute;
  lute = library.New();
  configureLuteForNotes(lute, "ir");
  lute.SetSanitize?.(true);
});

function roundTrip(markdown: string): string {
  const wrapper = document.createElement("div");
  wrapper.innerHTML = lute.Md2VditorIRDOM(markdown);
  return serializeIrMarkdown(lute, wrapper);
}

describe("Vditor IR round-trip", () => {
  it("matches every golden fixture and stays stable on a second save", () => {
    for (const sample of goldenCorpus) {
      const first = roundTrip(sample.input);
      expect(first, sample.id).toBe(sample.output);
      expect(roundTrip(first), sample.id).toBe(first);
    }
  });

  it("preserves raw HTML line breaks instead of converting them to Markdown hard breaks", () => {
    expect(roundTrip("<span>line<br>break</span>\n")).toContain("line<br>break");
  });

  it("keeps the source-invisible Note image reference and canonical hard break", () => {
    const ref = `natcatty-asset://${"c".repeat(32)}/${"d".repeat(32)}`;
    expect(roundTrip(`before  \nafter\n\n![img](${ref})\n`)).toContain(`(${ref})`);
    expect(roundTrip("before  \nafter\n")).toContain("before  \nafter");
  });

  it("keeps hard breaks while Vditor spins an edited IR block", () => {
    const rendered = lute.Md2VditorIRDOM("before  \nafter\n");
    const spun = spinVditorIRDOM(lute, rendered);
    expect(spun).toContain("<br>");
    const wrapper = document.createElement("div");
    wrapper.innerHTML = spun;
    expect(serializeIrMarkdown(lute, wrapper)).toContain("before  \nafter");
  });

  it("keeps sanitizer fixtures intact in the stored source while stripping active content at render", () => {
    const sample = goldenCorpus.find((item) => item.id === "raw-html-malicious");
    expect(sample).toBeDefined();
    expect(roundTrip(sample!.input)).toBe(sample!.output);
    const clean = sanitizeHTML(sample!.input);
    expect(clean).not.toMatch(/<script|onerror|onclick/i);
    expect(clean).toContain("safe text");
    expect(clean).not.toContain("https://evil.example/track.png");
  });

  it("selects IR at the 128 KiB boundary and source mode above it", () => {
    expect(modeForBody("a".repeat(128 * 1024 - 1))).toBe("ir");
    expect(modeForBody("a".repeat(128 * 1024))).toBe("ir");
    expect(modeForBody("a".repeat(128 * 1024 + 1))).toBe("sv");
    for (const bytes of [256 * 1024, 512 * 1024, 1024 * 1024]) {
      expect(modeForBody("a".repeat(bytes))).toBe("sv");
    }
  });
});
