import DOMPurify from "dompurify";
import { addSecurityReport } from "./report";

const SVG_NS = "http://www.w3.org/2000/svg";

const semanticTags = [
  "a",
  "abbr",
  "b",
  "bdi",
  "bdo",
  "blockquote",
  "br",
  "caption",
  "cite",
  "code",
  "col",
  "colgroup",
  "dd",
  "del",
  "details",
  "dfn",
  "div",
  "dl",
  "dt",
  "em",
  "figcaption",
  "figure",
  "h1",
  "h2",
  "h3",
  "h4",
  "h5",
  "h6",
  "hr",
  "i",
  "img",
  "ins",
  "kbd",
  "li",
  "mark",
  "ol",
  "p",
  "pre",
  "q",
  "rp",
  "rt",
  "ruby",
  "s",
  "samp",
  "small",
  "span",
  "strike",
  "strong",
  "sub",
  "summary",
  "sup",
  "table",
  "tbody",
  "td",
  "tfoot",
  "th",
  "thead",
  "tr",
  "u",
  "ul",
  "var",
  "wbr",
];

const semanticAttrs = [
  "alt",
  "abbr",
  "align",
  "cite",
  "colspan",
  "datetime",
  "dir",
  "headers",
  "height",
  "href",
  "lang",
  "open",
  "reversed",
  "role",
  "rowspan",
  "scope",
  "src",
  "start",
  "title",
  "type",
  "valign",
  "width",
];

const rawSvgTags = [
  "svg",
  "g",
  "path",
  "rect",
  "circle",
  "ellipse",
  "line",
  "polyline",
  "polygon",
  "text",
  "tspan",
  "defs",
  "marker",
  "pattern",
  "linearGradient",
  "radialGradient",
  "stop",
];

const rawSvgAttrs = [
  "viewBox",
  "xmlns",
  "width",
  "height",
  "x",
  "y",
  "x1",
  "y1",
  "x2",
  "y2",
  "cx",
  "cy",
  "r",
  "rx",
  "ry",
  "d",
  "points",
  "transform",
  "fill",
  "fill-opacity",
  "fill-rule",
  "stroke",
  "stroke-width",
  "stroke-linecap",
  "stroke-linejoin",
  "stroke-dasharray",
  "stroke-dashoffset",
  "stroke-opacity",
  "opacity",
  "font-family",
  "font-size",
  "font-weight",
  "text-anchor",
  "dominant-baseline",
  "dy",
  "dx",
  "marker-start",
  "marker-mid",
  "marker-end",
  "refX",
  "refY",
  "markerWidth",
  "markerHeight",
  "orient",
  "offset",
  "stop-color",
  "stop-opacity",
  "gradientUnits",
  "gradientTransform",
  "patternUnits",
  "patternContentUnits",
  "preserveAspectRatio",
];

const mermaidSvgTags = [
  "svg",
  "g",
  "defs",
  "title",
  "desc",
  "style",
  "path",
  "rect",
  "circle",
  "ellipse",
  "line",
  "polyline",
  "polygon",
  "text",
  "tspan",
  "marker",
  "symbol",
  "use",
  "linearGradient",
  "radialGradient",
  "stop",
  "clipPath",
  "pattern",
  "mask",
  "filter",
  "feGaussianBlur",
  "feDropShadow",
  "feColorMatrix",
  "feComponentTransfer",
  "feFuncA",
  "feFuncB",
  "feFuncG",
  "feFuncR",
  "feOffset",
  "feMerge",
  "feMergeNode",
  "feBlend",
];

const mermaidSvgAttrs = [
  ...rawSvgAttrs,
  "id",
  "class",
  "style",
  "href",
  "xlink:href",
  "xmlns:xlink",
  "clip-path",
  "filter",
  "clipPathUnits",
];

const mathTags = [
  "math",
  "semantics",
  "annotation",
  "mrow",
  "mi",
  "mn",
  "mo",
  "mtext",
  "mspace",
  "mstyle",
  "mfrac",
  "msqrt",
  "mroot",
  "msup",
  "msub",
  "msubsup",
  "mtable",
  "mtr",
  "mtd",
  "munder",
  "mover",
  "munderover",
];

const katexAttrs = [
  ...semanticAttrs,
  "class",
  "style",
  "aria-hidden",
  "encoding",
  "xmlns",
  "display",
  "mathvariant",
  "stretchy",
  "symmetric",
  "depth",
  "voffset",
  "accent",
  "separator",
  "lspace",
  "rspace",
  "minsize",
  "maxsize",
  "movablelimits",
  "fence",
  "frame",
  "columnspacing",
  "rowspacing",
  "columnspan",
  "columnalign",
  "rowalign",
  "notation",
];

const unsafeContainers = new Set([
  "script",
  "style",
  "iframe",
  "object",
  "embed",
  "form",
  "input",
  "button",
  "textarea",
  "select",
  "option",
  "video",
  "audio",
  "source",
  "track",
  "canvas",
  "meta",
  "link",
  "base",
  "title",
  "head",
  "html",
  "body",
  "frame",
  "frameset",
  "applet",
  "param",
  "noscript",
  "template",
  "slot",
  "foreignobject",
]);

interface SanitizeProfile {
  name: "raw" | "preview" | "katex";
  tags: string[];
  attrs: string[];
  svgTags: string[];
  svgAttrs: string[];
  tagSet: Set<string>;
  attrSet: Set<string>;
  svgTagSet: Set<string>;
  svgAttrSet: Set<string>;
  allowClass: boolean;
  allowStyle: boolean;
  allowData: boolean;
  allowAria: boolean;
  allowHeadingId: boolean;
  audit: boolean;
}

function lowerSet(values: string[]): Set<string> {
  return new Set(values.map((value) => value.toLowerCase()));
}

function makeProfile(
  base: Omit<
    SanitizeProfile,
    "tagSet" | "attrSet" | "svgTagSet" | "svgAttrSet"
  >,
): SanitizeProfile {
  return {
    ...base,
    tagSet: lowerSet(base.tags),
    attrSet: lowerSet(base.attrs),
    svgTagSet: lowerSet(base.svgTags),
    svgAttrSet: lowerSet(base.svgAttrs),
  };
}

const rawProfile = makeProfile({
  name: "raw",
  tags: semanticTags,
  attrs: semanticAttrs,
  svgTags: rawSvgTags,
  svgAttrs: rawSvgAttrs,
  allowClass: false,
  allowStyle: false,
  allowData: false,
  allowAria: true,
  allowHeadingId: false,
  audit: true,
});

const previewProfile = makeProfile({
  name: "preview",
  tags: semanticTags,
  attrs: semanticAttrs,
  svgTags: rawSvgTags,
  svgAttrs: rawSvgAttrs,
  allowClass: true,
  allowStyle: false,
  allowData: true,
  allowAria: true,
  allowHeadingId: true,
  audit: false,
});

const katexProfile = makeProfile({
  name: "katex",
  tags: [...semanticTags, ...mathTags],
  attrs: katexAttrs,
  svgTags: [],
  svgAttrs: [],
  allowClass: true,
  allowStyle: true,
  allowData: false,
  allowAria: true,
  allowHeadingId: false,
  audit: false,
});

const SAFE_DATA_IMAGE = /^data:image\/(png|jpeg|gif|webp|avif);base64,/i;
const MAX_DATA_IMAGE_BYTES = 4 * 1024 * 1024;
const ALLOWED_URI_REGEXP =
  /^(?:(?:(?:f|ht)tps?|mailto|tel|natcatty-asset|blob|data):|[^a-z]|[a-z+.\-]+(?:[^a-z+.\-:]|$))/i;

function normalizeURL(value: string): string {
  return value.trim().replace(/[\u0000-\u001f\u007f]/g, "").toLowerCase();
}

function safeDataImage(value: string): boolean {
  if (!SAFE_DATA_IMAGE.test(value)) {
    return false;
  }
  const comma = value.indexOf(",");
  if (comma < 0) {
    return false;
  }
  const encoded = value.length - comma - 1;
  const padding = value.endsWith("==") ? 2 : value.endsWith("=") ? 1 : 0;
  return Math.max(0, Math.floor((encoded * 3) / 4) - padding) <= MAX_DATA_IMAGE_BYTES;
}

function safeLinkURL(value: string): boolean {
  const normalized = normalizeURL(value);
  if (normalized === "") {
    return true;
  }
  if (/^(javascript|vbscript|data|file):/.test(normalized)) {
    return false;
  }
  if (
    normalized.startsWith("#") ||
    normalized.startsWith("./") ||
    normalized.startsWith("../") ||
    normalized.startsWith("?")
  ) {
    return true;
  }
  if (normalized.startsWith("/")) {
    return !normalized.startsWith("//");
  }
  if (/^[a-z][a-z0-9+.-]*:/.test(normalized)) {
    return /^(https?:|mailto:|tel:)/.test(normalized);
  }
  return true;
}

function safeImageURL(value: string): boolean {
  const normalized = normalizeURL(value);
  if (normalized === "") {
    return false;
  }
  if (normalized.startsWith("data:")) {
    return safeDataImage(value);
  }
  if (normalized.startsWith("blob:") || normalized.startsWith("natcatty-asset://")) {
    return true;
  }
  if (/^(javascript|vbscript|file):/.test(normalized)) {
    return false;
  }
  if (normalized.startsWith("//")) {
    return false;
  }
  if (/^[a-z][a-z0-9+.-]*:/.test(normalized)) {
    return false;
  }
  if (normalized.startsWith("/ui/")) {
    return true;
  }
  if (normalized.startsWith("/")) {
    return false;
  }
  return true;
}

function safeSvgReference(value: string): boolean {
  return value.trim().startsWith("#");
}

function cleanCSS(value: string): string {
  return value
    .replace(/@import[^;]*;?/gi, "")
    .replace(/url\s*\(\s*(?:['"]\s*)?(?!#)[^)]*\)/gi, "none")
    .replace(/expression\s*\(/gi, "blocked(");
}

function purifyProfile(profile: SanitizeProfile) {
  const tags = new Set([...profile.tags, ...profile.svgTags]);
  const attrs = new Set([...profile.attrs, ...profile.svgAttrs]);
  if (profile.allowClass) {
    attrs.add("class");
  }
  if (profile.allowStyle) {
    attrs.add("style");
  }
  if (profile.allowHeadingId) {
    attrs.add("id");
  }
  return {
    ALLOWED_TAGS: [...tags],
    ALLOWED_ATTR: [...attrs],
    ALLOW_DATA_ATTR: profile.allowData,
    ALLOW_ARIA_ATTR: profile.allowAria,
    ALLOW_UNKNOWN_PROTOCOLS: false,
    ALLOWED_URI_REGEXP,
  };
}

function attributeAllowed(
  profile: SanitizeProfile,
  tag: string,
  name: string,
  svg: boolean,
): boolean {
  if (name === "class") {
    return profile.allowClass;
  }
  if (name === "style") {
    return profile.allowStyle;
  }
  if (name === "id") {
    return profile.allowHeadingId && /^h[1-6]$/.test(tag);
  }
  if (name.startsWith("data-")) {
    return profile.allowData;
  }
  if (name.startsWith("aria-")) {
    return profile.allowAria;
  }
  return svg ? profile.svgAttrSet.has(name) : profile.attrSet.has(name);
}

function makePlaceholder(document: Document, alt: string): HTMLElement {
  const label = alt ? `${alt} — remote image not loaded` : "remote image not loaded";
  const placeholder = document.createElement("span");
  placeholder.setAttribute("role", "img");
  placeholder.setAttribute("aria-label", label);
  placeholder.setAttribute("title", "Remote image not loaded");
  placeholder.textContent = label;
  return placeholder;
}

function escapeHTML(value: string): string {
  return value
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;");
}

function auditHTML(html: string, profile: SanitizeProfile): void {
  const document = new DOMParser().parseFromString(html, "text/html");
  let elements = 0;
  let attributes = 0;
  let blockedImages = 0;
  for (const element of [...document.body.querySelectorAll("*")]) {
    const tag = element.tagName.toLowerCase();
    const svg = element.namespaceURI === SVG_NS;
    const allowedTags = svg ? profile.svgTagSet : profile.tagSet;
    if (!allowedTags.has(tag)) {
      elements += 1;
      continue;
    }
    for (const attribute of [...element.attributes]) {
      const name = attribute.name.toLowerCase();
      if (name.startsWith("on")) {
        attributes += 1;
        continue;
      }
      if (!attributeAllowed(profile, tag, name, svg)) {
        attributes += 1;
        continue;
      }
      if (name === "src" && tag === "img") {
        if (!safeImageURL(attribute.value)) {
          blockedImages += 1;
        }
      } else if (name === "href" || name === "xlink:href") {
        if (!safeLinkURL(attribute.value)) {
          attributes += 1;
        }
      }
    }
  }
  if (elements || attributes || blockedImages) {
    addSecurityReport({ elements, attributes, blockedImages });
  }
}

function enforceHTML(html: string, profile: SanitizeProfile): string {
  const document = new DOMParser().parseFromString(html, "text/html");
  for (const element of [...document.body.querySelectorAll("*")]) {
    if (!element.isConnected) {
      continue;
    }
    const tag = element.tagName.toLowerCase();
    const svg = element.namespaceURI === SVG_NS;
    const allowedTags = svg ? profile.svgTagSet : profile.tagSet;
    if (!allowedTags.has(tag)) {
      if (unsafeContainers.has(tag)) {
        element.remove();
      } else {
        element.replaceWith(...element.childNodes);
      }
      continue;
    }
    let replaced = false;
    for (const attribute of [...element.attributes]) {
      const name = attribute.name.toLowerCase();
      if (
        name.startsWith("on") ||
        !attributeAllowed(profile, tag, name, svg)
      ) {
        element.removeAttribute(attribute.name);
        continue;
      }
      if (name === "href" || name === "xlink:href") {
        if (svg) {
          if (!safeSvgReference(attribute.value)) {
            element.removeAttribute(attribute.name);
          }
          continue;
        }
        if (!safeLinkURL(attribute.value)) {
          const value = attribute.value.trim();
          element.removeAttribute(attribute.name);
          if (
            tag === "a" &&
            value !== "" &&
            !/^(javascript|vbscript):/i.test(normalizeURL(value))
          ) {
            element.append(` (${value})`);
          }
        }
        continue;
      }
      if (name === "src") {
        if (tag !== "img" || !safeImageURL(attribute.value)) {
          if (tag === "img") {
            const alt = element.getAttribute("alt")?.trim() ?? "";
            element.replaceWith(makePlaceholder(document, alt));
            replaced = true;
            break;
          }
          element.removeAttribute(attribute.name);
        }
        continue;
      }
      if (name === "style") {
        element.setAttribute(attribute.name, cleanCSS(attribute.value));
      }
    }
    if (!replaced && tag === "img") {
      const src = element.getAttribute("src") ?? "";
      if (!safeImageURL(src)) {
        const alt = element.getAttribute("alt")?.trim() ?? "";
        element.replaceWith(makePlaceholder(document, alt));
      }
    }
  }
  return document.body.innerHTML;
}

function sanitizeWithProfile(html: string, profile: SanitizeProfile): string {
  try {
    if (profile.audit) {
      auditHTML(html, profile);
    }
    const purified = DOMPurify.sanitize(html, purifyProfile(profile));
    return enforceHTML(purified, profile);
  } catch {
    return escapeHTML(html);
  }
}

export function sanitizeHTML(html: string): string {
  return sanitizeWithProfile(html, rawProfile);
}

export function sanitizePreviewHTML(html: string): string {
  return sanitizeWithProfile(html, previewProfile);
}

export function sanitizeKatexHTML(html: string): string {
  return sanitizeWithProfile(html, katexProfile);
}

export function sanitizeMermaidSVG(svg: string): string {
  try {
    return sanitizeMermaidSVGUnsafe(svg);
  } catch {
    return escapeHTML(svg);
  }
}

function sanitizeMermaidSVGUnsafe(svg: string): string {
  const purified = DOMPurify.sanitize(svg, {
    ALLOWED_TAGS: mermaidSvgTags,
    ALLOWED_ATTR: mermaidSvgAttrs,
    ALLOW_DATA_ATTR: false,
    ALLOW_ARIA_ATTR: true,
    ALLOW_UNKNOWN_PROTOCOLS: false,
    ALLOWED_URI_REGEXP,
  });
  const document = new DOMParser().parseFromString(purified, "image/svg+xml");
  if (document.querySelector("parsererror")) {
    return "";
  }
  const root = document.documentElement;
  if (!root || root.tagName.toLowerCase() !== "svg") {
    return "";
  }
  const allowedTags = new Set(mermaidSvgTags.map((tag) => tag.toLowerCase()));
  const allowedAttrs = new Set(mermaidSvgAttrs.map((attr) => attr.toLowerCase()));
  for (const element of [root, ...root.querySelectorAll("*")]) {
    const tag = element.tagName.toLowerCase();
    if (!allowedTags.has(tag)) {
      if (tag === "style" || tag === "foreignobject" || tag === "script") {
        element.remove();
      } else {
        element.replaceWith(...element.childNodes);
      }
      continue;
    }
    for (const attribute of [...element.attributes]) {
      const name = attribute.name.toLowerCase();
      if (name.startsWith("on") || !allowedAttrs.has(name)) {
        element.removeAttribute(attribute.name);
        continue;
      }
      if (name === "href" || name === "xlink:href") {
        if (!safeSvgReference(attribute.value)) {
          element.removeAttribute(attribute.name);
        }
        continue;
      }
      if (name === "style") {
        element.setAttribute(attribute.name, cleanCSS(attribute.value));
      }
    }
    if (tag === "style") {
      element.textContent = cleanCSS(element.textContent ?? "");
    }
  }
  return new XMLSerializer().serializeToString(root);
}

export function installSecurityHooks(): void {
  const hooks = globalThis as typeof globalThis & {
    __natcattySanitizeKatexHTML?: (html: string) => string;
    __natcattySanitizeMermaidSVG?: (svg: string) => string;
    __natcattySanitizeHTML?: (html: string) => string;
  };
  hooks.__natcattySanitizeKatexHTML = sanitizeKatexHTML;
  hooks.__natcattySanitizeMermaidSVG = sanitizeMermaidSVG;
  hooks.__natcattySanitizeHTML = sanitizeHTML;
}

export function sanitizeRendered(root: HTMLElement): void {
  for (const preview of root.querySelectorAll<HTMLElement>(
    '.vditor-ir__node[data-type="html-block"] > .vditor-ir__preview',
  )) {
    const sanitized = sanitizeHTML(preview.innerHTML);
    if (sanitized !== preview.innerHTML) {
      preview.innerHTML = sanitized;
    }
  }
}

export { makePlaceholder };
