// @vitest-environment happy-dom

import { describe, expect, it } from "vitest";
import { dataUrlBlob, parseAssetReference } from "./assets";
import { MERMAID_SECURITY_CONFIG, neutralizeMermaidMath } from "./mermaid";
import {
  sanitizeHTML,
  sanitizeKatexHTML,
  sanitizeMermaidSVG,
} from "./security";

describe("render and image boundaries", () => {
  it("keeps semantic HTML while removing active content and editor-breaking attributes", () => {
    const clean = sanitizeHTML(`
      <p class="x" id="y" onclick="alert(1)"><strong>safe</strong></p>
      <script>alert(1)</script>
      <iframe srcdoc="<script>alert(2)</script>"></iframe>
      <form action="/steal"><input value="secret"></form>
      <a href="javascript:alert(3)">bad</a>
      <img src="https://example.test/tracker.png" onerror="alert(4)">
      <span style="position:fixed">text</span>
    `);
    expect(clean).toContain("<strong>safe</strong>");
    expect(clean).toContain("<span>text</span>");
    expect(clean).not.toMatch(/script|iframe|form|input|onclick|onerror|class=|id=|style=/i);
    expect(clean).not.toContain("javascript:");
  });

  it("sanitizes Mermaid SVG before insertion", () => {
    const clean = sanitizeMermaidSVG(`
      <svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)">
        <text>diagram</text>
        <foreignObject><div xmlns="http://www.w3.org/1999/xhtml">html</div></foreignObject>
        <script>alert(2)</script>
      </svg>
    `);
    expect(clean).toContain("<svg");
    expect(clean).toContain("diagram");
    expect(clean).not.toMatch(/onload|foreignObject|script/i);
  });

  it("removes Mermaid links, styles, filters, and foreign namespaces before insertion", () => {
    const clean = sanitizeMermaidSVG(`
      <svg xmlns="http://www.w3.org/2000/svg">
        <a xlink:href="javascript:alert(1)"><text>bad link</text></a>
        <rect style="fill:url(https://evil.example/pixel)" width="10"></rect>
        <foreignObject><iframe xmlns="http://www.w3.org/1999/xhtml"></iframe></foreignObject>
        <g onmouseover="alert(2)"><text>safe</text></g>
      </svg>
    `);
    expect(clean).toContain("safe");
    expect(clean).not.toMatch(
      /javascript|evil\.example|foreignObject|iframe|onmouseover|url\(/i,
    );
  });

  it("disables Mermaid's internal math syntax before Mermaid parses it", () => {
    expect(MERMAID_SECURITY_CONFIG).toMatchObject({
      securityLevel: "strict",
      maxTextSize: 50000,
      maxEdges: 500,
      flowchart: { htmlLabels: false },
    });
    const hostile = String.raw`flowchart LR
      A["$$\\href{javascript:alert(1)}{bad}$$"] --> B`;
    const neutralized = neutralizeMermaidMath(hostile);
    expect(neutralized).not.toContain("$$");
    expect(neutralized).toContain(String.raw`\$\$`);
  });

  it("applies the KaTeX output allowlist even when a renderer emits trusted commands", () => {
    const clean = sanitizeKatexHTML(`
      <span class="katex">
        <a href="javascript:alert(1)">link</a>
        <span style="background:url(https://evil.example/pixel)">text</span>
        <iframe></iframe>
        <annotation-xml encoding="text/html"><script>alert(2)</script></annotation-xml>
      </span>
    `);
    expect(clean).toContain("katex");
    expect(clean).toContain("text");
    expect(clean).not.toMatch(
      /javascript|evil\.example|iframe|script|annotation-xml|url\(/i,
    );
  });

  it("removes DOM-clobbering identifiers and names from raw HTML", () => {
    const clean = sanitizeHTML(`
      <a id="document" name="cookie">safe</a>
      <img name="body" src="https://evil.example/pixel" alt="tracker">
      <form id="forms"><input name="action"></form>
    `);
    expect(clean).toContain("safe");
    expect(clean).not.toMatch(/\s(?:id|name)=|<form|<input|evil\.example/i);
  });

  it("accepts only the fixed Note asset reference shape", () => {
    expect(
      parseAssetReference(
        `natcatty-asset://${"a".repeat(32)}/${"b".repeat(32)}`,
      ),
    ).toEqual({ owner: "a".repeat(32), assetId: "b".repeat(32) });
    expect(parseAssetReference("natcatty-asset://owner/id?x=1")).toBeNull();
    expect(parseAssetReference(`natcatty-asset://${"A".repeat(32)}/${"b".repeat(32)}`)).toBeNull();
  });

  it("rejects SVG data images and converts safe raster data URLs to blobs", () => {
    expect(() => dataUrlBlob("data:image/svg+xml;base64,PHN2Zz48L3N2Zz4=")).toThrow(
      /safe raster/,
    );
    const blob = dataUrlBlob("data:image/png;base64,iVBORw0KGgo=");
    expect(blob.type).toBe("image/png");
    expect(blob.size).toBe(8);
  });

  it("enforces the 4 MiB raster data-image boundary", () => {
    const exact = "A".repeat(5592406) + "==";
    const over = "A".repeat(5592407) + "=";
    const accepted = sanitizeHTML(`<img src="data:image/png;base64,${exact}" alt="ok">`);
    expect(accepted).toContain("<img");
    const blocked = sanitizeHTML(`<img src="data:image/png;base64,${over}" alt="big">`);
    expect(blocked).not.toContain("<img");
    expect(blocked).toContain("big — remote image not loaded");
  });
});
