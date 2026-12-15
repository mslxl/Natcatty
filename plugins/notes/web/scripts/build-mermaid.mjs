import { build } from "esbuild";
import { mkdir } from "node:fs/promises";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const webRoot = join(dirname(fileURLToPath(import.meta.url)), "..");
const outfile = join(
  webRoot,
  "public",
  "vditor",
  "dist",
  "js",
  "mermaid",
  "mermaid.min.js",
);
await mkdir(dirname(outfile), { recursive: true });

const wrapper = `
import DOMPurify from "dompurify";
import mermaid from "mermaid";
import { MERMAID_SECURITY_CONFIG, neutralizeMermaidMath } from "./src/lib/mermaid.ts";

const sanitizeSvg = (svg) => DOMPurify.sanitize(svg, {
  USE_PROFILES: { svg: true, svgFilters: true },
  ADD_TAGS: ["style"],
  ADD_ATTR: ["style"],
  FORBID_TAGS: ["foreignObject", "script", "iframe", "object", "embed"],
  FORBID_ATTR: ["onload", "onclick", "onerror", "onmouseover"],
});
const initialize = mermaid.initialize.bind(mermaid);
const parse = mermaid.parse.bind(mermaid);
const render = mermaid.render.bind(mermaid);

mermaid.initialize = (config = {}) => initialize({
  ...config,
  ...MERMAID_SECURITY_CONFIG,
  flowchart: { ...(config.flowchart || {}), ...MERMAID_SECURITY_CONFIG.flowchart },
  sequence: { ...(config.sequence || {}), ...MERMAID_SECURITY_CONFIG.sequence },
});
mermaid.parse = (text, ...args) => parse(neutralizeMermaidMath(String(text)), ...args);
mermaid.render = async (id, text, container, ...args) => {
  const result = await render(id, neutralizeMermaidMath(String(text)), container, ...args);
  return { ...result, svg: sanitizeSvg(result.svg) };
};

globalThis.mermaid = mermaid;
export default mermaid;
`;

await build({
  stdin: {
    contents: wrapper,
    loader: "js",
    resolveDir: webRoot,
  },
  bundle: true,
  format: "iife",
  globalName: "__natcattyMermaidBundle",
  minify: true,
  platform: "browser",
  target: "es2020",
  outfile,
  logLevel: "warning",
});
