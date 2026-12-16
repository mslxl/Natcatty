import { createHash } from "node:crypto";
import { mkdir, readdir, readFile, rm, writeFile } from "node:fs/promises";
import { dirname, join, relative, sep } from "node:path";
import { fileURLToPath } from "node:url";

import { buildMermaid, bundledPackageKeys } from "./mermaid-bundle.mjs";

const webRoot = join(dirname(fileURLToPath(import.meta.url)), "..");
const repoRoot = join(webRoot, "..", "..", "..");
const vendorRoot = join(webRoot, "public", "vditor", "dist");
const uiRoot = join(webRoot, "..", "ui");
const noticesRoot = join(uiRoot, "licenses");
const resourceNotices = join(repoRoot, "resources", "THIRD-PARTY-NOTICES.md");
const manifest = JSON.parse(await readFile(join(webRoot, "vendor-manifest.json"), "utf8"));
const lock = JSON.parse(await readFile(join(webRoot, "package-lock.json"), "utf8"));
const check = process.argv.includes("--check");

function packageVersion(name) {
  const entry = lock.packages[`node_modules/${name}`];
  if (!entry?.version) {
    throw new Error(`package-lock is missing ${name}`);
  }
  return entry.version;
}

for (const component of manifest.components) {
  for (const field of ["id", "version", "license", "copyright", "source"]) {
    if (!component[field]) {
      throw new Error(`vendor component is missing ${field}: ${JSON.stringify(component)}`);
    }
  }
  if (!component.package || component.version === "bundled-by-vditor") {
    continue;
  }
  const actual = packageVersion(component.package);
  if (actual !== component.version) {
    throw new Error(
      `${component.id}: manifest ${component.version} does not match lockfile ${actual}`,
    );
  }
}

async function listFiles(root, current = root, output = []) {
  let entries;
  try {
    entries = await readdir(current, { withFileTypes: true });
  } catch {
    return output;
  }
  for (const entry of entries) {
    const path = join(current, entry.name);
    if (entry.isDirectory()) {
      await listFiles(root, path, output);
    } else {
      output.push(relative(root, path).split(sep).join("/"));
    }
  }
  return output;
}

const vendorFiles = await listFiles(vendorRoot);
const fileOwners = manifest.components.flatMap((component) =>
  (component.files ?? []).map((prefix) => ({ component, prefix })),
);
for (const file of vendorFiles) {
  const owner = fileOwners.find(({ prefix }) =>
    prefix.endsWith("/") ? file.startsWith(prefix) : file === prefix,
  );
  if (!owner) {
    throw new Error(`vendored file has no manifest component: ${file}`);
  }
  if (owner.component.id === "mermaid" && !file.endsWith(".min.js")) {
    throw new Error(`unexpected prebuilt Mermaid asset: ${file}`);
  }
}
for (const component of manifest.components) {
  for (const prefix of component.files ?? []) {
    const found = vendorFiles.some((file) =>
      prefix.endsWith("/") ? file.startsWith(prefix) : file === prefix,
    );
    if (!found) {
      throw new Error(`${component.id}: vendored file is missing: ${prefix}`);
    }
  }
}

function resolveLockPackage(fromKey, name) {
  let base = fromKey;
  for (;;) {
    const candidate = base ? `${base}/node_modules/${name}` : `node_modules/${name}`;
    if (lock.packages[candidate]) {
      return candidate;
    }
    const marker = base.lastIndexOf("/node_modules/");
    if (marker < 0) {
      const rootCandidate = `node_modules/${name}`;
      return lock.packages[rootCandidate] ? rootCandidate : null;
    }
    base = base.slice(0, marker);
  }
}

function dependencyGraph(rootPackages) {
  const found = new Map();
  const queue = rootPackages.map((name) => `node_modules/${name}`);
  for (let index = 0; index < queue.length; index += 1) {
    const key = queue[index];
    if (!key || found.has(key)) continue;
    const entry = lock.packages[key];
    if (!entry) {
      throw new Error(`lockfile dependency is missing: ${key}`);
    }
    found.set(key, entry);
    for (const dependency of Object.keys(entry.dependencies ?? {})) {
      const resolved = resolveLockPackage(key, dependency);
      if (!resolved) {
        throw new Error(`${key} dependency ${dependency} is missing from package-lock`);
      }
      queue.push(resolved);
    }
  }
  return [...found.entries()].sort(([left], [right]) => left.localeCompare(right));
}

// Only packages whose files esbuild actually places in mermaid.min.js are
// distributed; type-only and CLI-only lockfile dependencies stay out of the
// notice and its license copies.
const { metafile: mermaidMetafile } = await buildMermaid({ write: false, metafile: true });
const bundledMermaid = bundledPackageKeys(mermaidMetafile, lock);
const mermaidGraph = dependencyGraph(["mermaid"]).filter(([key]) => bundledMermaid.has(key));

function simpleLicense(value) {
  return value.replace(/[()]/g, "").trim();
}

function licenseIdentifiers(value) {
  return String(value ?? "")
    .split(/\s+OR\s+|\s+AND\s+/)
    .map(simpleLicense)
    .filter((identifier) => identifier && identifier !== "UNLICENSED");
}

const licenseFiles = new Map([
  ["MIT", join(webRoot, "node_modules", "vditor", "LICENSE")],
  ["Apache-2.0", join(webRoot, "node_modules", "dompurify", "LICENSE")],
  ["MPL-2.0", join(webRoot, "node_modules", "dompurify", "LICENSE-MPL")],
  ["BSD-2-Clause", join(webRoot, "licenses", "BSD-2-Clause.txt")],
  ["MulanPSL-2.0", join(webRoot, "licenses", "MulanPSL-2.0.txt")],
]);

async function findPackageLicense(packageKey) {
  // packageKey is the package's installation path in package-lock.json, so
  // nested duplicate versions resolve to their own directory. License file
  // names vary in case (LICENSE, license.txt); match them case-insensitively
  // so Linux and macOS generate the same notices.
  const packageDir = join(webRoot, packageKey);
  let entries;
  try {
    entries = await readdir(packageDir);
  } catch {
    return null;
  }
  const byLower = new Map(entries.map((name) => [name.toLowerCase(), name]));
  for (const candidate of ["license", "license.md", "license.txt", "license.markdown"]) {
    const name = byLower.get(candidate);
    if (name) {
      const path = join(packageDir, name);
      try {
        await readFile(path);
        return path;
      } catch {
        // Try the next conventional license filename.
      }
    }
  }
  return null;
}

async function findReadmeLicense(packageKey) {
  const packageDir = join(webRoot, packageKey);
  let entries;
  try {
    entries = await readdir(packageDir);
  } catch {
    return null;
  }
  const readme = entries.find((name) => /^readme(\.(md|markdown|txt))?$/i.test(name));
  if (!readme) {
    return null;
  }
  const lines = (await readFile(join(packageDir, readme), "utf8")).split(/\r?\n/);
  let start = -1;
  for (let index = 0; index < lines.length; index += 1) {
    if (/^#{1,6}\s+licen[cs]e\b/i.test(lines[index])) {
      start = index + 1;
      break;
    }
  }
  if (start < 0) {
    return null;
  }
  let end = lines.length;
  for (let index = start; index < lines.length; index += 1) {
    if (/^#{1,6}\s/.test(lines[index])) {
      end = index;
      break;
    }
  }
  const text = lines.slice(start, end).join("\n").trim();
  return text ? Buffer.from(`${text}\n`) : null;
}

async function findPackageNotice(packageKey) {
  const packageDir = join(webRoot, packageKey);
  let entries;
  try {
    entries = await readdir(packageDir);
  } catch {
    return null;
  }
  const notice = entries.find((name) => /^notice(\.(md|txt))?$/i.test(name));
  if (!notice) {
    return null;
  }
  return readFile(join(packageDir, notice));
}

for (const [key, entry] of mermaidGraph) {
  const licensePath = await findPackageLicense(key);
  for (const identifier of licenseIdentifiers(entry.license)) {
    if (!licenseFiles.has(identifier) && licensePath) {
      licenseFiles.set(identifier, licensePath);
    }
  }
}

for (const component of manifest.components) {
  for (const identifier of licenseIdentifiers(component.license)) {
    if (!licenseFiles.has(identifier)) {
      throw new Error(`${component.id}: missing license text for ${identifier}`);
    }
  }
}
for (const [key, entry] of mermaidGraph) {
  for (const identifier of licenseIdentifiers(entry.license)) {
    if (!licenseFiles.has(identifier)) {
      throw new Error(`${key}: missing license text for ${identifier}`);
    }
  }
}

const expected = new Map();
for (const [identifier, path] of licenseFiles) {
  expected.set(`${identifier}.txt`, await readFile(path));
}

for (const [key, entry] of mermaidGraph) {
  const packageName = key.slice(key.lastIndexOf("node_modules/") + "node_modules/".length);
  const safe = `${packageName}-${entry.version}`
    .replaceAll("/", "-")
    .replace(/[^a-zA-Z0-9._@-]/g, "_");
  let content = null;
  const licensePath = await findPackageLicense(key);
  if (licensePath) {
    content = await readFile(licensePath);
  } else {
    // Some packages omit a license file and carry the text in their README
    // (fastdom does). Never fall back to another package's license: that
    // would attribute the wrong copyright holder.
    content = await findReadmeLicense(key);
  }
  if (!content) {
    throw new Error(`${key}: missing package license copy`);
  }
  const packageNotice = await findPackageNotice(key);
  if (packageNotice) {
    content = Buffer.concat([content, Buffer.from("\n\n"), packageNotice]);
  }
  expected.set(`packages/${safe}.txt`, content);
}

const rows = manifest.components
  .map(
    (component) =>
      `| ${component.id} | ${component.version} | ${component.license} | ${component.copyright} | ${component.source} |`,
  )
  .join("\n");
const dependencyRows = mermaidGraph
  .map(([key, entry]) => {
    const name = key.slice(key.lastIndexOf("node_modules/") + "node_modules/".length);
    return `| \`${name}\` | ${entry.version} | ${entry.license ?? "see package license"} |`;
  })
  .join("\n");
const mulanText = (await readFile(join(webRoot, "licenses", "MulanPSL-2.0.txt"), "utf8")).trim();

const notice = `<!-- BEGIN NOTE PLUGIN WEB UI -->
## Note plugin web UI

The Notes WebView bundle is built offline from the exact lockfile in
\`plugins/notes/web/package-lock.json\`. It ships no Node runtime, no CDN
fallback, and no Vditor emoji image set. Vditor is patched at build time in
\`plugins/notes/web/build/vditor-patch.ts\`. The vendoring step removes Lute's
default emoji-image CDN literal and the editor disables Lute emoji rendering;
Lute's Markdown logic is otherwise unchanged.
The first-party Note engine module \`github.com/mslxl/natcatty/plugins/notes\`
is part of Natcatty itself and is licensed under GPL-3.0-or-later.
The self-contained copy of this notice and its license texts is under
\`plugins/notes/ui/licenses/\`.

| Component | Version | License | Copyright | Source |
| --- | --- | --- | --- | --- |
${rows}

### Mermaid runtime dependencies

The browser bundle is rebuilt from Mermaid 11.17.2 with esbuild. Its internal
math renderer is disabled by the generated wrapper. This table lists every npm
package whose files are included in the shipped bundle; each has a matching
license copy under \`plugins/notes/ui/licenses/packages/\`.

| Package | Version | License |
| --- | --- | --- |
${dependencyRows}

### Mulan PSL v2

Lute 1.7.6 is Copyright (c) 2019-present, b3log.org and is licensed under the
Mulan PSL v2. The full bilingual license text follows.

\`\`\`text
${mulanText}
\`\`\`

### Corresponding source

The repository tag supplies the Notes Svelte/Vite source, lockfile, Vditor
patch, vendoring script, and Mermaid wrapper. A release must also publish the
versioned \`natcatty-<version>-sources.tar.gz\` beside the application binary.
That bundle contains \`source-manifest.json\`, \`source-recipes.json\`,
\`BUILD-RECIPE.md\`, the Vditor patch, the vendoring and Mermaid build scripts,
the exact upstream archives for Vditor 4.0.1, Lute 1.7.6, Go 1.21.13,
GopherJS 1.17.2, KaTeX 0.16.9, Mermaid 11.17.2, highlight.js 11.7.0,
DOMPurify 3.5.1, Svelte 5.61.1, Vite 7.3.8, and the Mermaid lockfile
dependency graph, and the full third-party notices. The package copy of this
notice and its license texts is under \`plugins/notes/ui/licenses/\`.
<!-- END NOTE PLUGIN WEB UI -->`;

expected.set("THIRD-PARTY-NOTICES.txt", `${notice}\n`);

let canonical = await readFile(resourceNotices, "utf8");
const begin = "<!-- BEGIN NOTE PLUGIN WEB UI -->";
const end = "<!-- END NOTE PLUGIN WEB UI -->";
if (canonical.includes(begin) && canonical.includes(end)) {
  const start = canonical.indexOf(begin);
  const finish = canonical.indexOf(end, start) + end.length;
  canonical = `${canonical.slice(0, start)}${notice}${canonical.slice(finish)}`;
} else {
  const marker = "## License texts";
  const at = canonical.indexOf(marker);
  if (at < 0) {
    throw new Error("resources/THIRD-PARTY-NOTICES.md has no License texts section");
  }
  canonical = `${canonical.slice(0, at)}${notice}\n\n${canonical.slice(at)}`;
}

if (check) {
  const problems = [];
  const existing = await listFiles(noticesRoot);
  for (const [path, content] of expected) {
    let actual;
    try {
      actual = await readFile(join(noticesRoot, path));
    } catch {
      problems.push(`missing generated notice file: ${path}`);
      continue;
    }
    const wanted = Buffer.isBuffer(content) ? content : Buffer.from(content);
    if (!actual.equals(wanted)) {
      problems.push(`stale generated notice file: ${path}`);
    }
  }
  for (const path of existing) {
    if (!expected.has(path)) {
      problems.push(`unexpected generated notice file: ${path}`);
    }
  }
  const currentResource = await readFile(resourceNotices, "utf8");
  if (currentResource !== canonical) {
    problems.push("stale resources/THIRD-PARTY-NOTICES.md");
  }
  if (problems.length > 0) {
    throw new Error(problems.join("\n"));
  }
  console.log(`verified ${expected.size} notice files`);
} else {
  await rm(noticesRoot, { recursive: true, force: true });
  await mkdir(join(noticesRoot, "packages"), { recursive: true });
  for (const [path, content] of expected) {
    await writeFile(join(noticesRoot, path), content);
  }
  await writeFile(resourceNotices, canonical);
  const digest = createHash("sha256").update(notice).digest("hex").slice(0, 12);
  console.log(`generated Note UI notices (${digest}) and ${expected.size - 1} license files`);
}
