import { readdir, readFile, stat } from "node:fs/promises";
import { dirname, extname, join, relative } from "node:path";
import { fileURLToPath } from "node:url";

const webRoot = join(dirname(fileURLToPath(import.meta.url)), "..");
const uiRoot = join(webRoot, "..", "ui");
const forbidden = new Set([
  ".map",
  ".ts",
  ".tsx",
  ".jsx",
  ".mts",
  ".cts",
  ".mjs",
  ".svelte",
  ".scss",
  ".sass",
  ".less",
  ".wasm",
  ".go",
  ".rs",
  ".c",
  ".h",
  ".cc",
  ".cpp",
  ".hpp",
]);
const maxInitialBytes = 300 * 1024;
const maxEditorChunkBytes = 1024 * 1024;
const maxFileBytes = 8 * 1024 * 1024;
const maxTreeBytes = 24 * 1024 * 1024;
let total = 0;
let files = 0;
const sizes = new Map();

async function visit(root) {
  for (const entry of await readdir(root, { withFileTypes: true })) {
    const path = join(root, entry.name);
    if (entry.isDirectory()) {
      if (entry.name === "node_modules") {
        throw new Error(`forbidden directory in UI output: ${relative(uiRoot, path)}`);
      }
      await visit(path);
      continue;
    }
    files += 1;
    const info = await stat(path);
    total += info.size;
    sizes.set(relative(uiRoot, path).split("\\").join("/"), info.size);
    if (info.size > maxFileBytes) {
      throw new Error(`UI asset exceeds 8 MiB: ${relative(uiRoot, path)}`);
    }
    if (forbidden.has(extname(path))) {
      throw new Error(`forbidden source file in UI output: ${relative(uiRoot, path)}`);
    }
    if (path.endsWith(".html")) {
      const html = await readFile(path, "utf8");
      if (/<script(?![^>]*\bsrc=)[^>]*>/i.test(html)) {
        throw new Error(`inline script in ${relative(uiRoot, path)}`);
      }
      if (/http-equiv=["']Content-Security-Policy/i.test(html)) {
        throw new Error(`meta CSP in ${relative(uiRoot, path)}`);
      }
      if (
        /<\s*(?:script|link|img|iframe)\b[^>]*(?:src|href)\s*=\s*["']https?:/i.test(
          html,
        )
      ) {
        throw new Error(`remote asset in ${relative(uiRoot, path)}`);
      }
    }
    if (path.endsWith(".js") || path.endsWith(".css") || path.endsWith(".html")) {
      const text = await readFile(path, "utf8");
      if (/https?:\/\/(?:unpkg\.com|cdn\.jsdelivr\.net|cdnjs\.cloudflare\.com)/i.test(text)) {
        throw new Error(`remote CDN reference in ${relative(uiRoot, path)}`);
      }
    }
  }
}

await visit(uiRoot);
if (total > maxTreeBytes) {
  throw new Error(`UI output exceeds 24 MiB (${total} bytes)`);
}

const indexHtml = join(uiRoot, "index.html");
let initialBytes = 0;
try {
  const html = await readFile(indexHtml, "utf8");
  for (const match of html.matchAll(/(?:src|href)=["'](\.\/[^"']+)["']/g)) {
    const entry = match[1].replace(/^\.\//, "");
    const size = sizes.get(entry);
    if (size === undefined) {
      throw new Error(`index.html references a missing local asset: ${entry}`);
    }
    initialBytes += size;
  }
} catch (error) {
  if (error instanceof Error && error.message.startsWith("index.html")) {
    throw error;
  }
  throw new Error(`read UI entry index.html: ${error}`);
}
if (initialBytes > maxInitialBytes) {
  throw new Error(
    `initial UI payload exceeds 300 KiB (${initialBytes} bytes) before the editor chunk`,
  );
}

let editorChunkBytes = 0;
let editorChunkFiles = 0;
for (const [name, size] of sizes) {
  const base = name.slice(name.lastIndexOf("/") + 1);
  if (base.startsWith("Editor-") && (base.endsWith(".js") || base.endsWith(".css"))) {
    editorChunkBytes += size;
    editorChunkFiles += 1;
  }
}
if (editorChunkFiles === 0) {
  throw new Error("UI output has no lazy-loaded Editor chunk");
}
if (editorChunkBytes > maxEditorChunkBytes) {
  throw new Error(
    `editor chunk exceeds 1 MiB (${editorChunkBytes} bytes)`,
  );
}

console.log(
  `checked ${files} UI files, ${total} bytes ` +
    `(initial ${initialBytes} bytes, editor chunk ${editorChunkBytes} bytes)`,
);
