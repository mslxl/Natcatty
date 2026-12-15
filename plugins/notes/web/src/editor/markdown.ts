import { sanitizeHTML } from "../lib/security";
import { resolveAssetImageSources } from "../lib/assets";
import { NOTE_MARKDOWN_OPTIONS } from "./markdown-options";

export const HARD_BREAK_SENTINEL = "\ue000NATCATTY_HARD_BREAK\ue001";
const SPIN_BREAK_SENTINEL = "\ue000NATCATTY_SPIN_BREAK\ue001";

export interface IrMarkdownConverter {
  VditorIRDOM2Md(html: string): string;
}

export interface IrDomSpinner {
  SpinVditorIRDOM(html: string): string;
}

export interface NoteLute {
  SetVditorIR?(value: boolean): void;
  SetSoftBreak2HardBreak?(value: boolean): void;
  SetEmoji?(value: boolean): void;
  SetToC?(value: boolean): void;
  SetFootnotes?(value: boolean): void;
  SetMark?(value: boolean): void;
  SetSup?(value: boolean): void;
  SetSub?(value: boolean): void;
  SetGFMAutoLink?(value: boolean): void;
}

export function configureLuteForNotes(lute: NoteLute, mode: "ir" | "sv"): void {
  lute.SetVditorIR?.(mode === "ir");
  lute.SetSoftBreak2HardBreak?.(false);
  lute.SetEmoji?.(false);
  lute.SetToC?.(NOTE_MARKDOWN_OPTIONS.toc);
  lute.SetFootnotes?.(NOTE_MARKDOWN_OPTIONS.footnotes);
  lute.SetMark?.(NOTE_MARKDOWN_OPTIONS.mark);
  lute.SetSup?.(NOTE_MARKDOWN_OPTIONS.sup);
  lute.SetSub?.(NOTE_MARKDOWN_OPTIONS.sub);
  lute.SetGFMAutoLink?.(NOTE_MARKDOWN_OPTIONS.gfmAutoLink);
}

function protectHardBreaks(html: string): string {
  const template = document.createElement("template");
  template.innerHTML = html;
  for (const br of [...template.content.querySelectorAll("br")]) {
    if (br.closest('[data-type="html-inline"], .vditor-ir__preview')) {
      continue;
    }
    br.replaceWith(document.createTextNode(SPIN_BREAK_SENTINEL));
  }
  return template.innerHTML;
}

export function spinVditorIRDOM(lute: IrDomSpinner, html: string): string {
  return lute
    .SpinVditorIRDOM(protectHardBreaks(html))
    .replaceAll(SPIN_BREAK_SENTINEL, "<br>");
}

export function sanitizeVditorIRDOMString(html: string): string {
  if (
    !html.includes('data-type="html-block"') &&
    !html.includes("natcatty-asset://")
  ) {
    return html;
  }
  const template = document.createElement("template");
  template.innerHTML = html;
  let changed = false;
  for (const preview of template.content.querySelectorAll<HTMLElement>(
    '.vditor-ir__node[data-type="html-block"] > .vditor-ir__preview',
  )) {
    const clean = sanitizeHTML(preview.innerHTML);
    if (clean !== preview.innerHTML) {
      preview.innerHTML = clean;
      changed = true;
    }
  }
  if (resolveAssetImageSources(template.content)) {
    changed = true;
  }
  return changed ? template.innerHTML : html;
}

type LuteWithWrapping = Record<string, unknown> & {
  __natcattyWrapped?: boolean;
};

export function wrapLuteForSanitization(lute: LuteWithWrapping): void {
  if (lute.__natcattyWrapped) {
    return;
  }
  for (const method of ["Md2VditorIRDOM", "SpinVditorIRDOM", "HTML2VditorIRDOM"]) {
    const original = lute[method];
    if (typeof original !== "function") {
      continue;
    }
    lute[method] = (...args: unknown[]) =>
      sanitizeVditorIRDOMString(
        (original as (...values: unknown[]) => string).apply(lute, args),
      );
  }
  lute.__natcattyWrapped = true;
}

export function installMarkdownHooks(): void {
  const hooks = globalThis as typeof globalThis & {
    __natcattySpinVditorIrDOM?: typeof spinVditorIRDOM;
    __natcattySanitizeVditorIRDOM?: typeof sanitizeVditorIRDOMString;
    __natcattyWrapLute?: typeof wrapLuteForSanitization;
  };
  hooks.__natcattySpinVditorIrDOM = spinVditorIRDOM;
  hooks.__natcattySanitizeVditorIRDOM = sanitizeVditorIRDOMString;
  hooks.__natcattyWrapLute = wrapLuteForSanitization;
}

export function prepareIrMarkdownDOM(source: HTMLElement): string {
  const document = source.ownerDocument;
  const template = document.createElement("template");
  template.innerHTML = source.innerHTML;
  for (const element of template.content.querySelectorAll("img[data-natcatty-original-src]")) {
    const image = element as HTMLImageElement;
    const original = image.dataset.natcattyOriginalSrc;
    if (original) {
      image.setAttribute("src", original);
    }
  }
  for (const br of [...template.content.querySelectorAll("br")]) {
    if (br.closest('[data-type="html-inline"], .vditor-ir__preview')) {
      continue;
    }
    br.replaceWith(document.createTextNode(HARD_BREAK_SENTINEL));
  }
  for (const block of template.content.querySelectorAll<HTMLElement>('[data-type="code-block"]')) {
    if (block.querySelector('[data-type="code-block-open-marker"]')) {
      continue;
    }
    const open = document.createElement("span");
    open.setAttribute("data-type", "code-block-open-marker");
    open.textContent = "```";
    const close = document.createElement("span");
    close.setAttribute("data-type", "code-block-close-marker");
    close.textContent = "```";
    block.prepend(open);
    block.append(close);
  }
  return template.innerHTML;
}

export function finalizeIrMarkdown(markdown: string): string {
  return markdown
    .replaceAll(HARD_BREAK_SENTINEL, "  \n")
    .replace(/\r\n?/g, "\n");
}

export function serializeIrMarkdown(
  converter: IrMarkdownConverter,
  element: HTMLElement,
): string {
  return finalizeIrMarkdown(converter.VditorIRDOM2Md(prepareIrMarkdownDOM(element)));
}
