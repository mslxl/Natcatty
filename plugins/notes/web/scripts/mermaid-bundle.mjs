import { build } from "esbuild";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const webRoot = join(dirname(fileURLToPath(import.meta.url)), "..");
export const mermaidOutfile = join(
  webRoot,
  "public",
  "vditor",
  "dist",
  "js",
  "mermaid",
  "mermaid.min.js",
);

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

export async function buildMermaid({ write = true, metafile = false } = {}) {
  return build({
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
    outfile: mermaidOutfile,
    write,
    metafile,
    logLevel: "warning",
  });
}

// bundledPackageKeys maps esbuild's metafile inputs to the package-lock
// installation paths (for example "node_modules/d3-sankey/node_modules/d3-array")
// whose files actually entered the bundle. Type-only and CLI-only dependencies
// in the lockfile graph do not appear here.
export function bundledPackageKeys(metafile, lock) {
  const keys = Object.keys(lock.packages).filter((key) => key.startsWith("node_modules/"));
  const emitted = new Set();
  for (const output of Object.values(metafile.outputs ?? {})) {
    for (const [input, details] of Object.entries(output.inputs ?? {})) {
      if ((details.bytesInOutput ?? 0) > 0) {
        emitted.add(input);
      }
    }
  }
  const used = new Set();
  for (const input of emitted) {
    let best = null;
    for (const key of keys) {
      if (input === key || input.startsWith(`${key}/`)) {
        if (!best || key.length > best.length) {
          best = key;
        }
      }
    }
    if (best) {
      used.add(best);
    }
  }
  return used;
}
