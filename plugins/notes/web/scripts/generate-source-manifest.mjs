import { readFile, writeFile } from "node:fs/promises";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const webRoot = join(dirname(fileURLToPath(import.meta.url)), "..");
const manifestPath = join(webRoot, "source-manifest.json");
const check = process.argv.includes("--check");

const vendor = JSON.parse(await readFile(join(webRoot, "vendor-manifest.json"), "utf8"));
const lock = JSON.parse(await readFile(join(webRoot, "package-lock.json"), "utf8"));
const recipes = JSON.parse(await readFile(join(webRoot, "source-recipes.json"), "utf8"));

function need(value, label) {
  if (typeof value !== "string" || value.trim() === "") {
    throw new Error(`missing ${label}`);
  }
  return value;
}

function sortObject(value) {
  if (Array.isArray(value)) {
    return value.map(sortObject);
  }
  if (value && typeof value === "object") {
    const out = {};
    for (const key of Object.keys(value).sort()) {
      out[key] = sortObject(value[key]);
    }
    return out;
  }
  return value;
}

function archiveName(name, version) {
  return `${name}-${version}`
    .replaceAll("/", "-")
    .replace(/[^a-zA-Z0-9._@-]/g, "_");
}

function packageNameFromKey(key) {
  return key.slice(key.lastIndexOf("node_modules/") + "node_modules/".length);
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

const sources = new Map();
const sourcePaths = new Map();
const componentSources = new Map();

function addSource(source, componentId) {
  const existing = sources.get(source.id);
  if (existing) {
    if (
      existing.url !== source.url ||
      (existing.integrity ?? existing.sha256) !== (source.integrity ?? source.sha256)
    ) {
      throw new Error(`${source.id}: conflicting upstream identity`);
    }
    for (const role of source.roles ?? []) {
      if (!existing.roles.includes(role)) {
        existing.roles.push(role);
      }
    }
    existing.roles.sort();
    if (componentId && !existing.components.includes(componentId)) {
      existing.components.push(componentId);
      existing.components.sort();
    }
    return existing;
  }
  const previous = sourcePaths.get(source.bundlePath);
  if (previous && previous !== source.id) {
    throw new Error(`${source.bundlePath}: bundle path collision between ${previous} and ${source.id}`);
  }
  sourcePaths.set(source.bundlePath, source.id);
  const normalized = {
    id: source.id,
    kind: source.kind,
    version: source.version,
    url: source.url,
    bundlePath: source.bundlePath,
    roles: [...(source.roles ?? [])].sort(),
    components: componentId ? [componentId] : [],
  };
  if (source.name) normalized.name = source.name;
  if (source.module) normalized.module = source.module;
  if (source.archive) normalized.archive = source.archive;
  if (source.tag) normalized.tag = source.tag;
  if (source.commit) normalized.commit = source.commit;
  if (source.integrity) normalized.integrity = source.integrity;
  if (source.sha256) normalized.sha256 = source.sha256;
  sources.set(normalized.id, normalized);
  return normalized;
}

function addNpmSource({ name, version, url, integrity, role, componentId }) {
  need(url, `resolved URL for npm package ${name}@${version}`);
  need(integrity, `integrity for npm package ${name}@${version}`);
  if (!/^sha(?:256|512)-/.test(integrity)) {
    throw new Error(`${name}@${version}: unsupported npm integrity ${integrity}`);
  }
  return addSource(
    {
      id: `npm:${name}@${version}`,
      kind: "npm",
      name,
      version,
      url,
      integrity,
      bundlePath: `upstream/npm/${archiveName(name, version)}.tgz`,
      roles: [role],
    },
    componentId,
  );
}

for (const component of vendor.components) {
  for (const field of ["id", "version", "license", "copyright", "source"]) {
    need(component[field], `vendor component ${component.id ?? "?"} field ${field}`);
  }
  if (!recipes.components[component.id]) {
    continue;
  }
  const recipe = recipes.components[component.id];
  if (recipe.version && recipe.version !== component.version) {
    throw new Error(
      `${component.id}: source recipe version ${recipe.version} does not match vendor manifest ${component.version}`,
    );
  }
}

const deferredBundled = [];

for (const component of vendor.components) {
  const covered = [];
  if (component.package) {
    const key = `node_modules/${component.package}`;
    const entry = lock.packages[key];
    if (!entry) {
      throw new Error(`${component.id}: package-lock is missing ${component.package}`);
    }
    if (entry.version !== component.version) {
      throw new Error(
        `${component.id}: vendor manifest ${component.version} does not match lockfile ${entry.version}`,
      );
    }
    const source = addNpmSource({
      name: component.package,
      version: entry.version,
      url: entry.resolved,
      integrity: entry.integrity,
      role: `vendor-component:${component.id}`,
      componentId: component.id,
    });
    covered.push(source.id);
  } else {
    const recipe = recipes.components[component.id];
    if (!recipe) {
      throw new Error(`${component.id}: no package in vendor-manifest and no source recipe`);
    }
    if (recipe.kind === "bundled") {
      deferredBundled.push({ component, recipe });
    } else if (recipe.kind === "npm-archive") {
      const source = addNpmSource({
        name: component.id,
        version: recipe.version,
        url: recipe.url,
        integrity: recipe.integrity,
        role: recipe.role,
        componentId: component.id,
      });
      covered.push(source.id);
    } else if (recipe.kind === "go-module") {
      need(recipe.module, `${component.id} module`);
      need(recipe.version, `${component.id} version`);
      need(recipe.url, `${component.id} url`);
      need(recipe.sha256, `${component.id} sha256`);
      if (!/^[0-9a-f]{64}$/.test(recipe.sha256)) {
        throw new Error(`${component.id}: invalid sha256 ${recipe.sha256}`);
      }
      const source = addSource(
        {
          id: `go:${recipe.module}@${recipe.version}`,
          kind: "go-module",
          module: recipe.module,
          version: recipe.version,
          url: recipe.url,
          sha256: recipe.sha256,
          tag: recipe.tag,
          commit: recipe.commit,
          bundlePath: `upstream/go/${recipe.module}/@v/${recipe.version}.zip`,
          roles: [recipe.role],
        },
        component.id,
      );
      covered.push(source.id);
    } else if (recipe.kind === "archive") {
      need(recipe.version, `${component.id} version`);
      need(recipe.url, `${component.id} url`);
      need(recipe.sha256, `${component.id} sha256`);
      if (!/^[0-9a-f]{64}$/.test(recipe.sha256)) {
        throw new Error(`${component.id}: invalid sha256 ${recipe.sha256}`);
      }
      const source = addSource(
        {
          id: `archive:${component.id}@${recipe.version}`,
          kind: "archive",
          archive: component.id,
          version: recipe.version,
          url: recipe.url,
          sha256: recipe.sha256,
          bundlePath: `upstream/archives/${archiveName(component.id, recipe.version)}.tar.gz`,
          roles: [recipe.role],
        },
        component.id,
      );
      covered.push(source.id);
    } else {
      throw new Error(`${component.id}: unknown source recipe kind ${recipe.kind}`);
    }
  }
  componentSources.set(component.id, covered);
}

for (const { component, recipe } of deferredBundled) {
  const parent = vendor.components.find((item) => item.id === recipe.bundledInto);
  if (!parent) {
    throw new Error(`${component.id}: bundledInto names unknown component ${recipe.bundledInto}`);
  }
  const parentSources = componentSources.get(parent.id) ?? [];
  if (parentSources.length === 0) {
    throw new Error(`${component.id}: bundled parent ${parent.id} has no source`);
  }
  componentSources.set(component.id, [...parentSources]);
}

const mermaidGraph = dependencyGraph(["mermaid"]);
const mermaidDependencies = [];
for (const [key, entry] of mermaidGraph) {
  const name = packageNameFromKey(key);
  const source = addNpmSource({
    name,
    version: entry.version,
    url: entry.resolved,
    integrity: entry.integrity,
    role: "mermaid-runtime-dependency",
    componentId: undefined,
  });
  if (name !== "mermaid") {
    mermaidDependencies.push(source.id);
  }
}
mermaidDependencies.sort();

const components = vendor.components
  .map((component) => {
    const recipe = recipes.components[component.id];
    const coveredBy = componentSources.get(component.id) ?? [];
    if (coveredBy.length === 0) {
      throw new Error(`${component.id}: no source covers this vendor component`);
    }
    const item = {
      id: component.id,
      version: component.version,
      license: component.license,
      copyright: component.copyright,
      source: component.source,
      kind: component.package ? "npm" : recipe?.kind ?? "unknown",
      coveredBy,
    };
    if (recipe?.bundledInto) {
      item.bundledInto = recipe.bundledInto;
    }
    return item;
  })
  .sort((left, right) => left.id.localeCompare(right.id));

const luteComponent = vendor.components.find((component) => component.id === "lute");
const luteRecipe = recipes.components.lute;
if (!luteComponent || !luteRecipe) {
  throw new Error("lute component and source recipe are required");
}
const lutePrefix = `${luteRecipe.module}@${luteRecipe.tag ?? `v${luteRecipe.version}`}/`;
const extractedSources = [
  {
    source: `go:${luteRecipe.module}@${luteRecipe.version}`,
    files: [
      { archivePath: `${lutePrefix}go.mod`, bundlePath: "upstream/lute/go.mod" },
      { archivePath: `${lutePrefix}go.sum`, bundlePath: "upstream/lute/go.sum" },
      { archivePath: `${lutePrefix}LICENSE`, bundlePath: "upstream/lute/LICENSE" },
      {
        archivePath: `${lutePrefix}javascript/build.sh`,
        bundlePath: "upstream/lute/javascript/build.sh",
      },
    ],
  },
];

const repository = {
  entries: [
    { source: "LICENSE", bundlePath: "LICENSE" },
    { source: "NOTICE", bundlePath: "NOTICE" },
    {
      source: "resources/THIRD-PARTY-NOTICES.md",
      bundlePath: "THIRD-PARTY-NOTICES.md",
    },
    { source: "plugins/notes/web", bundlePath: "natcatty/plugins/notes/web" },
    { source: "plugins/notes/cmd", bundlePath: "natcatty/plugins/notes/cmd" },
    { source: "plugins/notes/engine", bundlePath: "natcatty/plugins/notes/engine" },
    { source: "plugins/notes/protocol", bundlePath: "natcatty/plugins/notes/protocol" },
    { source: "plugins/notes/i18n", bundlePath: "natcatty/plugins/notes/i18n" },
    { source: "plugins/notes/go.mod", bundlePath: "natcatty/plugins/notes/go.mod" },
    { source: "plugins/notes/build.sh", bundlePath: "natcatty/plugins/notes/build.sh" },
    { source: "plugins/notes/target.json", bundlePath: "natcatty/plugins/notes/target.json" },
    { source: "plugins/notes/plugin.toml", bundlePath: "natcatty/plugins/notes/plugin.toml" },
    {
      source: "plugins/notes/ui/licenses",
      bundlePath: "natcatty/plugins/notes/ui/licenses",
    },
  ],
  mustInclude: [
    "natcatty/plugins/notes/web/package-lock.json",
    "natcatty/plugins/notes/web/package.json",
    "natcatty/plugins/notes/web/.nvmrc",
    "natcatty/plugins/notes/web/vite.config.ts",
    "natcatty/plugins/notes/web/build/vditor-patch.ts",
    "natcatty/plugins/notes/web/scripts/vendor-vditor.mjs",
    "natcatty/plugins/notes/web/scripts/build-mermaid.mjs",
    "natcatty/plugins/notes/web/vendor-manifest.json",
    "natcatty/plugins/notes/web/source-recipes.json",
    "natcatty/plugins/notes/web/source-manifest.json",
    "natcatty/plugins/notes/web/src/main.ts",
    "natcatty/plugins/notes/web/src/App.svelte",
    "natcatty/plugins/notes/web/src/editor/Editor.svelte",
    "natcatty/plugins/notes/web/src/editor/markdown.ts",
    "natcatty/plugins/notes/ui/licenses/THIRD-PARTY-NOTICES.txt",
    "THIRD-PARTY-NOTICES.md",
    "NOTICE",
    "LICENSE",
  ],
};

const document = {
  schemaVersion: 1,
  vendorManifest: "vendor-manifest.json",
  packageLock: "package-lock.json",
  sourceRecipes: "source-recipes.json",
  components,
  sources: [...sources.values()].sort((left, right) => left.id.localeCompare(right.id)),
  mermaidDependencies,
  extractedSources,
  recipes: sortObject(recipes.recipes ?? {}),
  repository,
};

const rendered = `${JSON.stringify(document, null, 2)}\n`;

if (check) {
  let existing;
  try {
    existing = await readFile(manifestPath, "utf8");
  } catch {
    throw new Error(
      "source-manifest.json is missing; run `npm run sources:manifest` to regenerate it",
    );
  }
  if (existing !== rendered) {
    throw new Error(
      "source-manifest.json is stale; run `npm run sources:manifest` to regenerate it",
    );
  }
  console.log(
    `verified source manifest: ${components.length} components, ` +
      `${document.sources.length} upstream sources, ` +
      `${mermaidDependencies.length} Mermaid dependencies`,
  );
} else {
  await writeFile(manifestPath, rendered);
  console.log(
    `wrote source-manifest.json: ${components.length} components, ` +
      `${document.sources.length} upstream sources, ` +
      `${mermaidDependencies.length} Mermaid dependencies`,
  );
}
