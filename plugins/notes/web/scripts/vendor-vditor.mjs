import { cp, mkdir, readdir, readFile, rm, stat, writeFile } from "node:fs/promises";
import { dirname, join, relative } from "node:path";
import { fileURLToPath } from "node:url";

const webRoot = join(dirname(fileURLToPath(import.meta.url)), "..");
const source = join(webRoot, "node_modules", "vditor", "dist");
const target = join(webRoot, "public", "vditor", "dist");
const maxAssetBytes = 8 * 1024 * 1024;

async function copyTree(path) {
  const from = join(source, path);
  const to = join(target, path);
  await mkdir(dirname(to), { recursive: true });
  await cp(from, to, { recursive: true, force: true });
}

async function assertAllowlist(root) {
  for (const entry of await readdir(root, { withFileTypes: true })) {
    const path = join(root, entry.name);
    if (entry.isDirectory()) {
      await assertAllowlist(path);
      continue;
    }
    const info = await stat(path);
    if (info.size > maxAssetBytes) {
      throw new Error(`vendored asset exceeds 8 MiB: ${relative(webRoot, path)}`);
    }
  }
}

await rm(join(webRoot, "public", "vditor"), { recursive: true, force: true });

for (const path of [
  "index.css",
  "css/content-theme/light.css",
  "css/content-theme/dark.css",
  "js/lute/lute.min.js",
  "js/katex/katex.min.js",
  "js/katex/katex.min.css",
  "js/katex/mhchem.min.js",
  "js/katex/fonts",
  "js/highlight.js/highlight.min.js",
  "js/highlight.js/third-languages.js",
  "js/highlight.js/styles/github.min.css",
  "js/highlight.js/styles/github-dark.min.css",
  "js/icons/ant.js",
  "js/i18n",
]) {
  await copyTree(path);
}

const thirdLanguages = join(target, "js", "highlight.js", "third-languages.js");
const thirdLanguagesSource = await readFile(thirdLanguages, "utf8");
await writeFile(
  thirdLanguages,
  thirdLanguagesSource
    .split("\n")
    .filter((line) => !line.trimStart().startsWith("//"))
    .join("\n"),
);

const lute = join(target, "js", "lute", "lute.min.js");
const luteSource = await readFile(lute, "utf8");
const remoteEmoji = "https://cdn.jsdelivr.net/npm/vditor/dist/images/emoji";
if (!luteSource.includes(remoteEmoji)) {
  throw new Error("Lute emoji CDN anchor changed");
}
await writeFile(lute, luteSource.replaceAll(remoteEmoji, ""));

await assertAllowlist(join(webRoot, "public", "vditor"));
console.log("vendored Vditor 4.0.1 offline asset subset");
