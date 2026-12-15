import { createHash } from "node:crypto";
import { mkdir, readFile, readdir, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join, relative, sep } from "node:path";
import { fileURLToPath } from "node:url";
import { crc32, gunzipSync, gzipSync, inflateRawSync } from "node:zlib";

const webRoot = join(dirname(fileURLToPath(import.meta.url)), "..");
const repoRoot = join(webRoot, "..", "..", "..");

function parseArgs(argv) {
  const options = { build: false, verify: "", out: "", version: "", cache: "" };
  for (let index = 0; index < argv.length; index += 1) {
    const arg = argv[index];
    if (arg === "--build") {
      options.build = true;
    } else if (arg === "--verify") {
      options.verify = argv[++index] ?? "";
    } else if (arg === "--out") {
      options.out = argv[++index] ?? "";
    } else if (arg === "--version") {
      options.version = argv[++index] ?? "";
    } else if (arg === "--cache") {
      options.cache = argv[++index] ?? "";
    } else {
      throw new Error(`unknown argument: ${arg}`);
    }
  }
  if (options.build === Boolean(options.verify)) {
    throw new Error("use exactly one of --build or --verify <archive>");
  }
  if (options.verify && options.verify === "--out") {
    throw new Error("--verify requires an archive path");
  }
  return options;
}

function sha256(data) {
  return createHash("sha256").update(data).digest("hex");
}

function verifyIntegrity(data, integrity) {
  const separator = integrity.indexOf("-");
  if (separator < 0) {
    throw new Error(`invalid integrity value: ${integrity}`);
  }
  const algorithm = integrity.slice(0, separator);
  const expected = Buffer.from(integrity.slice(separator + 1), "base64");
  const actual = createHash(algorithm).update(data).digest();
  if (actual.length !== expected.length || !actual.equals(expected)) {
    throw new Error(`integrity mismatch (${algorithm})`);
  }
}

function verifySourceBytes(source, data) {
  if (source.sha256) {
    const actual = sha256(data);
    if (actual !== source.sha256) {
      throw new Error(`sha256 mismatch: got ${actual}, want ${source.sha256}`);
    }
  }
  if (source.integrity) {
    verifyIntegrity(data, source.integrity);
  }
  if (!source.sha256 && !source.integrity) {
    throw new Error(`${source.id} has no pinned digest`);
  }
}

function normalizeVersion(version) {
  return version.trim().replace(/^v/, "");
}

function safeBundlePath(path) {
  if (
    path.startsWith("/") ||
    path.includes("\\") ||
    path.split("/").some((part) => part === "" || part === "." || part === "..")
  ) {
    throw new Error(`unsafe bundle path: ${path}`);
  }
  return path;
}

function isIgnoredDirectory(name) {
  return new Set([
    ".git",
    ".vite",
    ".cache",
    "coverage",
    "dist",
    "node_modules",
  ]).has(name);
}

function isIgnoredFile(name) {
  return name === ".DS_Store" || name.endsWith(".tsbuildinfo");
}

async function addRepositoryEntry(files, entry) {
  const sourceRoot = join(repoRoot, entry.source);
  const info = await readdir(sourceRoot, { withFileTypes: true }).catch(() => null);
  if (!info) {
    const data = await readFile(sourceRoot);
    files.set(safeBundlePath(entry.bundlePath), data);
    return;
  }
  const walk = async (current, relativePath) => {
    const entries = await readdir(current, { withFileTypes: true });
    entries.sort((left, right) => left.name.localeCompare(right.name));
    for (const item of entries) {
      const full = join(current, item.name);
      const rel = relativePath ? `${relativePath}/${item.name}` : item.name;
      if (item.isSymbolicLink()) {
        throw new Error(`source bundle does not follow symlinks: ${full}`);
      }
      if (item.isDirectory()) {
        if (isIgnoredDirectory(item.name)) continue;
        if (entry.source === "plugins/notes/web" && rel === "public/vditor") continue;
        await walk(full, rel);
        continue;
      }
      if (!item.isFile()) {
        throw new Error(`source bundle only accepts regular files: ${full}`);
      }
      if (isIgnoredFile(item.name)) continue;
      const bundlePath = safeBundlePath(`${entry.bundlePath}/${rel}`);
      files.set(bundlePath, await readFile(full));
    }
  };
  await walk(sourceRoot, "");
}

function readZip(buffer) {
  let eocd = -1;
  for (let index = buffer.length - 22; index >= Math.max(0, buffer.length - 22 - 65535); index -= 1) {
    if (buffer.readUInt32LE(index) === 0x06054b50) {
      eocd = index;
      break;
    }
  }
  if (eocd < 0) {
    throw new Error("zip: end of central directory not found");
  }
  const count = buffer.readUInt16LE(eocd + 10);
  let offset = buffer.readUInt32LE(eocd + 16);
  const entries = new Map();
  for (let index = 0; index < count; index += 1) {
    if (buffer.readUInt32LE(offset) !== 0x02014b50) {
      throw new Error("zip: invalid central directory entry");
    }
    const crc = buffer.readUInt32LE(offset + 16);
    const method = buffer.readUInt16LE(offset + 10);
    const compressedSize = buffer.readUInt32LE(offset + 20);
    const uncompressedSize = buffer.readUInt32LE(offset + 24);
    const nameLength = buffer.readUInt16LE(offset + 28);
    const extraLength = buffer.readUInt16LE(offset + 30);
    const commentLength = buffer.readUInt16LE(offset + 32);
    const localOffset = buffer.readUInt32LE(offset + 42);
    const name = buffer
      .subarray(offset + 46, offset + 46 + nameLength)
      .toString("utf8");
    offset += 46 + nameLength + extraLength + commentLength;
    if (name.endsWith("/")) continue;
    if (buffer.readUInt32LE(localOffset) !== 0x04034b50) {
      throw new Error(`zip: invalid local header for ${name}`);
    }
    const localNameLength = buffer.readUInt16LE(localOffset + 26);
    const localExtraLength = buffer.readUInt16LE(localOffset + 28);
    const dataStart = localOffset + 30 + localNameLength + localExtraLength;
    const compressed = buffer.subarray(dataStart, dataStart + compressedSize);
    let data;
    if (method === 0) {
      data = Buffer.from(compressed);
    } else if (method === 8) {
      data = inflateRawSync(compressed);
    } else {
      throw new Error(`zip: unsupported compression method ${method} for ${name}`);
    }
    if (data.length !== uncompressedSize) {
      throw new Error(`zip: size mismatch for ${name}`);
    }
    if (typeof crc32 === "function" && (crc32(data) >>> 0) !== crc) {
      throw new Error(`zip: crc mismatch for ${name}`);
    }
    entries.set(name, data);
  }
  return entries;
}

function writeOctal(buffer, offset, length, value) {
  const text = Math.max(0, value).toString(8).padStart(length - 1, "0");
  if (text.length > length - 1) {
    throw new Error(`tar: value ${value} does not fit in ${length} octal bytes`);
  }
  buffer.write(text, offset, length - 1, "ascii");
  buffer[offset + length - 1] = 0;
}

function tarHeader(path, size) {
  const header = Buffer.alloc(512, 0);
  const encoded = Buffer.from(path, "utf8");
  let name = encoded;
  let prefix = Buffer.alloc(0);
  if (encoded.length > 100) {
    let split = -1;
    for (let index = encoded.length - 1; index > 0; index -= 1) {
      if (encoded[index] !== 0x2f) continue;
      const left = encoded.subarray(0, index);
      const right = encoded.subarray(index + 1);
      if (left.length <= 155 && right.length <= 100) {
        split = index;
        break;
      }
    }
    if (split < 0) {
      throw new Error(`tar: path cannot be represented in ustar: ${path}`);
    }
    prefix = encoded.subarray(0, split);
    name = encoded.subarray(split + 1);
  }
  name.copy(header, 0);
  writeOctal(header, 100, 8, 0o644);
  writeOctal(header, 108, 8, 0);
  writeOctal(header, 116, 8, 0);
  writeOctal(header, 124, 12, size);
  writeOctal(header, 136, 12, 0);
  header.fill(0x20, 148, 156);
  header[156] = 0x30;
  header.write("ustar\0", 257, 6, "ascii");
  header.write("00", 263, 2, "ascii");
  prefix.copy(header, 345);
  let sum = 0;
  for (const byte of header) sum += byte;
  header.write(`${sum.toString(8).padStart(6, "0")}\0 `, 148, 8, "ascii");
  return header;
}

function buildTar(files) {
  const chunks = [];
  for (const path of [...files.keys()].sort()) {
    const data = files.get(path);
    chunks.push(tarHeader(path, data.length));
    chunks.push(data);
    const padding = (512 - (data.length % 512)) % 512;
    if (padding > 0) chunks.push(Buffer.alloc(padding, 0));
  }
  chunks.push(Buffer.alloc(1024, 0));
  return Buffer.concat(chunks);
}

function gzipDeterministic(data) {
  const gzip = gzipSync(data, { level: 9 });
  gzip.writeUInt32LE(0, 4);
  gzip[8] = 2;
  gzip[9] = 255;
  return gzip;
}

function cString(buffer) {
  const end = buffer.indexOf(0);
  return buffer.subarray(0, end < 0 ? buffer.length : end).toString("utf8");
}

function readTarGz(buffer) {
  const tar = gunzipSync(buffer);
  const files = new Map();
  let offset = 0;
  let longName = "";
  while (offset + 512 <= tar.length) {
    const header = tar.subarray(offset, offset + 512);
    if (header.every((byte) => byte === 0)) break;
    const storedChecksum = Number.parseInt(
      cString(header.subarray(148, 156)).trim() || "0",
      8,
    );
    let sum = 0;
    for (let index = 0; index < 512; index += 1) {
      sum += index >= 148 && index < 156 ? 0x20 : header[index];
    }
    if (sum !== storedChecksum) {
      throw new Error("tar: header checksum mismatch");
    }
    const name = cString(header.subarray(0, 100));
    const prefix = cString(header.subarray(345, 500));
    const size = Number.parseInt(cString(header.subarray(124, 136)).trim() || "0", 8);
    const type = String.fromCharCode(header[156] || 0x30);
    const fullName = prefix ? `${prefix}/${name}` : name;
    offset += 512;
    const data = tar.subarray(offset, offset + size);
    offset += Math.ceil(size / 512) * 512;
    if (type === "L") {
      longName = data.toString("utf8").replace(/\0+$/, "");
      continue;
    }
    if (type === "0" || type === "\0") {
      files.set(longName || fullName, Buffer.from(data));
      longName = "";
    }
  }
  return files;
}

function buildRecipeMarkdown(manifest, version) {
  const lines = [];
  lines.push("# Natcatty Note WebView third-party source bundle", "");
  lines.push(
    `This archive accompanies Natcatty release \`${version}\`. It contains the`,
    "exact upstream sources and checked-in build recipes needed to rebuild the",
    "committed Note WebView assets, plus the full third-party notice file.",
    "",
  );
  lines.push("## Components", "", "| Component | Version | License | Sources |", "| --- | --- | --- | --- |");
  for (const component of manifest.components) {
    lines.push(
      `| ${component.id} | ${component.version} | ${component.license} | ${component.coveredBy.join(", ")} |`,
    );
  }
  lines.push("", "## Build recipes", "");
  for (const [name, recipe] of Object.entries(manifest.recipes)) {
    lines.push(`### ${name}`, "");
    if (recipe.node) {
      lines.push(`- Node: ${recipe.node}`);
    }
    if (recipe.go) {
      lines.push(`- Go: ${recipe.go}`);
    }
    if (recipe.gopherjs) {
      lines.push(`- GopherJS: ${recipe.gopherjs}`);
    }
    if (recipe.module) {
      lines.push(`- Module: ${recipe.module}`);
    }
    if (recipe.tag) {
      lines.push(`- Tag: ${recipe.tag}`);
    }
    if (recipe.commit) {
      lines.push(`- Commit: ${recipe.commit}`);
    }
    if (recipe.patch) {
      lines.push(`- Patch: ${recipe.patch}`);
    }
    if (recipe.vendorScript) {
      lines.push(`- Vendoring script: ${recipe.vendorScript}`);
    }
    if (recipe.buildScript) {
      lines.push(`- Build script: ${recipe.buildScript}`);
    }
    if (recipe.commands) {
      lines.push("", "```sh", ...recipe.commands, "```");
    }
    if (recipe.note) {
      lines.push("", recipe.note);
    }
    lines.push("");
  }
  lines.push(
    "## Integrity",
    "",
    "`MANIFEST.json` records every component, upstream source, pinned digest, and",
    "bundle path. `SHA256SUMS` covers every file in the archive except itself.",
    "No content in this bundle was fetched at application runtime.",
    "",
  );
  return `${lines.join("\n")}\n`;
}

async function fetchWithRetry(url, attempts = 3) {
  let lastError;
  for (let attempt = 1; attempt <= attempts; attempt += 1) {
    try {
      const response = await fetch(url, { redirect: "follow" });
      if (!response.ok) {
        throw new Error(`HTTP ${response.status}`);
      }
      return Buffer.from(await response.arrayBuffer());
    } catch (error) {
      lastError = error;
      if (attempt < attempts) {
        await new Promise((resolve) => setTimeout(resolve, 500 * attempt));
      }
    }
  }
  throw new Error(`download ${url} failed: ${lastError?.message ?? lastError}`);
}

async function loadCached(url, cacheDir) {
  const marker = join(
    cacheDir,
    `${createHash("sha256").update(url).digest("hex")}.bin`,
  );
  try {
    return await readFile(marker);
  } catch {
    const data = await fetchWithRetry(url);
    await writeFile(marker, data);
    return data;
  }
}

async function downloadSources(manifest, cacheDir) {
  await mkdir(cacheDir, { recursive: true });
  const downloaded = new Map();
  const concurrency = 8;
  let next = 0;
  async function worker() {
    for (;;) {
      const index = next;
      next += 1;
      if (index >= manifest.sources.length) return;
      const source = manifest.sources[index];
      const data = await loadCached(source.url, cacheDir);
      try {
        verifySourceBytes(source, data);
      } catch (error) {
        throw new Error(`${source.id}: ${error.message}`);
      }
      downloaded.set(source.id, data);
    }
  }
  await Promise.all(Array.from({ length: concurrency }, () => worker()));
  return downloaded;
}

async function verifyArchiveFiles(files, manifest, version) {
  const manifestFile = files.get("MANIFEST.json");
  if (!manifestFile) {
    throw new Error("bundle is missing MANIFEST.json");
  }
  let bundleManifest;
  try {
    bundleManifest = JSON.parse(manifestFile.toString("utf8"));
  } catch (error) {
    throw new Error(`bundle MANIFEST.json is invalid: ${error.message}`);
  }
  if (bundleManifest.schemaVersion !== 1) {
    throw new Error("bundle MANIFEST.json has an unsupported schema version");
  }
  if (normalizeVersion(bundleManifest.bundleVersion) !== normalizeVersion(version)) {
    throw new Error(
      `bundle version ${bundleManifest.bundleVersion} does not match ${version}`,
    );
  }
  if (JSON.stringify(bundleManifest.manifest) !== JSON.stringify(manifest)) {
    throw new Error("bundle MANIFEST.json does not match source-manifest.json");
  }

  const allowedUpstream = new Set();
  for (const source of manifest.sources) {
    allowedUpstream.add(source.bundlePath);
    const data = files.get(source.bundlePath);
    if (!data) {
      throw new Error(`bundle is missing source ${source.id} at ${source.bundlePath}`);
    }
    try {
      verifySourceBytes(source, data);
    } catch (error) {
      throw new Error(`${source.id}: ${error.message}`);
    }
  }

  for (const extracted of manifest.extractedSources) {
    const source = manifest.sources.find((item) => item.id === extracted.source);
    if (!source) {
      throw new Error(`extracted source refers to unknown source ${extracted.source}`);
    }
    const archive = files.get(source.bundlePath);
    if (!archive) {
      throw new Error(`missing archive for extracted source ${extracted.source}`);
    }
    const entries = readZip(archive);
    for (const item of extracted.files) {
      const data = entries.get(item.archivePath);
      if (!data) {
        throw new Error(`${source.id}: archive is missing ${item.archivePath}`);
      }
      const bundled = files.get(item.bundlePath);
      if (!bundled || !bundled.equals(data)) {
        throw new Error(`bundle is missing extracted ${item.bundlePath}`);
      }
      allowedUpstream.add(item.bundlePath);
    }
  }

  for (const path of files.keys()) {
    if (path.startsWith("upstream/") && !allowedUpstream.has(path)) {
      throw new Error(`unexpected upstream file in bundle: ${path}`);
    }
  }

  for (const entry of manifest.repository.entries) {
    const found = [...files.keys()].some(
      (path) =>
        path === entry.bundlePath || path.startsWith(`${entry.bundlePath}/`),
    );
    if (!found) {
      throw new Error(`bundle is missing repository source ${entry.source}`);
    }
  }
  for (const required of manifest.repository.mustInclude) {
    if (!files.has(required)) {
      throw new Error(`bundle is missing required file ${required}`);
    }
  }

  for (const [repoPath, bundlePath] of [
    ["resources/THIRD-PARTY-NOTICES.md", "THIRD-PARTY-NOTICES.md"],
    ["NOTICE", "NOTICE"],
    ["LICENSE", "LICENSE"],
  ]) {
    const expected = await readFile(join(repoRoot, repoPath));
    const actual = files.get(bundlePath);
    if (!actual || !actual.equals(expected)) {
      throw new Error(`bundle ${bundlePath} does not match repository ${repoPath}`);
    }
  }

  const luteGoMod = files.get("upstream/lute/go.mod")?.toString("utf8") ?? "";
  if (
    !luteGoMod.includes("module github.com/88250/lute") ||
    !luteGoMod.includes("github.com/gopherjs/gopherjs v1.17.2")
  ) {
    throw new Error("bundle Lute go.mod does not identify the pinned module and GopherJS");
  }
  const luteGoSum = files.get("upstream/lute/go.sum")?.toString("utf8") ?? "";
  for (const required of [
    "github.com/alecthomas/chroma v0.10.0",
    "github.com/gopherjs/gopherjs v1.17.2",
    "golang.org/x/text v0.7.0",
    "github.com/dlclark/regexp2 v1.8.1",
  ]) {
    if (!luteGoSum.includes(required)) {
      throw new Error(`bundle Lute go.sum is missing ${required}`);
    }
  }
  const luteBuild = files.get("upstream/lute/javascript/build.sh")?.toString("utf8") ?? "";
  const luteCommand =
    "gopherjs build --tags javascript -o lute.min.js -m";
  if (!luteBuild.includes(luteCommand)) {
    throw new Error("bundle Lute build script is missing the exact lute.min.js command");
  }
  const recipe = files.get("BUILD-RECIPE.md")?.toString("utf8") ?? "";
  for (const required of [
    "Natcatty Note WebView third-party source bundle",
    "GOOS=js GOARCH=ecmascript gopherjs build --tags javascript -o lute.min.js -m",
    "Go: 1.21.13",
    "GopherJS: 1.17.2",
    "Node: 24.22.2",
    "npm ci",
    "npm run build",
  ]) {
    if (!recipe.includes(required)) {
      throw new Error(`bundle BUILD-RECIPE.md is missing ${required}`);
    }
  }

  const sums = files.get("SHA256SUMS");
  if (!sums) {
    throw new Error("bundle is missing SHA256SUMS");
  }
  const recorded = new Map();
  for (const line of sums.toString("utf8").split("\n")) {
    if (!line) continue;
    const match = /^([0-9a-f]{64}) {2}(.+)$/.exec(line);
    if (!match) {
      throw new Error(`bundle SHA256SUMS has an invalid line: ${line}`);
    }
    recorded.set(match[2], match[1]);
  }
  for (const [path, data] of files) {
    if (path === "SHA256SUMS") continue;
    const expected = recorded.get(path);
    if (!expected) {
      throw new Error(`bundle SHA256SUMS is missing ${path}`);
    }
    if (sha256(data) !== expected) {
      throw new Error(`bundle SHA256SUMS mismatch for ${path}`);
    }
  }
  for (const path of recorded.keys()) {
    if (!files.has(path)) {
      throw new Error(`bundle SHA256SUMS names a missing file: ${path}`);
    }
  }
  return files.size;
}

async function verifyArchive(archivePath, expectedVersion) {
  const buffer = await readFile(archivePath);
  const files = readTarGz(buffer);
  const count = await verifyArchiveFiles(files, manifest, expectedVersion);
  console.log(
    `verified ${archivePath}: ${count} files, ${manifest.sources.length} upstream sources, ` +
      `${manifest.components.length} components`,
  );
}

async function buildArchive(options) {
  const files = new Map();
  for (const entry of manifest.repository.entries) {
    await addRepositoryEntry(files, entry);
  }
  for (const required of manifest.repository.mustInclude) {
    if (!files.has(required)) {
      throw new Error(`repository source is missing required file ${required}`);
    }
  }

  const cacheDir = options.cache || join(tmpdir(), "natcatty-note-source-cache");
  const downloaded = await downloadSources(manifest, cacheDir);
  for (const source of manifest.sources) {
    files.set(safeBundlePath(source.bundlePath), downloaded.get(source.id));
  }
  for (const extracted of manifest.extractedSources) {
    const data = downloaded.get(extracted.source);
    if (!data) {
      throw new Error(`missing downloaded archive for ${extracted.source}`);
    }
    const entries = readZip(data);
    for (const item of extracted.files) {
      const entry = entries.get(item.archivePath);
      if (!entry) {
        throw new Error(`${extracted.source}: missing ${item.archivePath}`);
      }
      files.set(safeBundlePath(item.bundlePath), entry);
    }
  }

  const version = normalizeVersion(options.version);
  files.set("BUILD-RECIPE.md", Buffer.from(buildRecipeMarkdown(manifest, version)));
  files.set(
    "MANIFEST.json",
    Buffer.from(
      `${JSON.stringify(
        { schemaVersion: 1, bundleVersion: version, manifest },
        null,
        2,
      )}\n`,
    ),
  );
  const sums = [...files.keys()]
    .sort()
    .map((path) => `${sha256(files.get(path))}  ${path}`)
    .join("\n");
  files.set("SHA256SUMS", Buffer.from(`${sums}\n`));

  const tar = buildTar(files);
  const gzip = gzipDeterministic(tar);
  const out = options.out;
  await mkdir(dirname(out), { recursive: true });
  await writeFile(out, gzip);
  await verifyArchive(out, version);
}

const options = parseArgs(process.argv.slice(2));
const manifest = JSON.parse(
  await readFile(join(webRoot, "source-manifest.json"), "utf8"),
);
const mygo = JSON.parse(
  await readFile(join(repoRoot, "mygo.json"), "utf8"),
);
const version = normalizeVersion(options.version || mygo.version);
const out =
  options.out || join(tmpdir(), `natcatty-${version}-sources.tar.gz`);

try {
  if (options.build) {
    await buildArchive({ ...options, version, out });
  } else {
    await verifyArchive(options.verify, version);
  }
} finally {
  // Nothing is retained in the repository by this script.
}
