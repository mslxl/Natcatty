<script lang="ts">
  import { onDestroy, onMount } from "svelte";
  import Vditor from "vditor";
  import "vditor/dist/index.css";
  import {
    NoteAssets,
    resolveAssetImageSources,
    restoreReferencesIn,
  } from "../lib/assets";
  import { BridgeError } from "../lib/bridge";
  import { CompositionGate } from "../lib/composition";
  import {
    installSecurityHooks,
    sanitizeHTML,
    sanitizePreviewHTML,
    sanitizeRendered,
  } from "../lib/security";
  import { recordSecurityPolicyViolation } from "../lib/report";
  import {
    imageFiles,
    insertImageFiles,
    preparePastedHTML,
    uploadAndInsertImage,
  } from "../lib/transfer";
  import {
    configureLuteForNotes,
    installMarkdownHooks,
    serializeIrMarkdown,
  } from "./markdown";
  import { NOTE_MARKDOWN_OPTIONS } from "./markdown-options";

  export let body: string;
  export let mode: "ir" | "sv";
  export let noteId: string;
  export let lang: string;
  export let onInput: () => void;
  export let onBlur: () => void;
  export let onError: (message: string) => void = () => {};
  export let onRetry: () => void = () => {};

  let container: HTMLDivElement;
  let editor: Vditor | undefined;
  let assets: NoteAssets | undefined;
  let observer: MutationObserver | undefined;
  let lifetime = new AbortController();
  let refreshFrame = 0;
  let destroyed = false;
  let ready = false;
  let failed = false;
  let failureMessage = "";
  let cdn = "";
  const composition = new CompositionGate();

  function loadingLabel(): string {
    return lang.toLowerCase().startsWith("zh") ? "正在加载编辑器…" : "Loading editor…";
  }

  function failedLabel(): string {
    return lang.toLowerCase().startsWith("zh") ? "编辑器加载失败" : "Editor failed to load";
  }

  function retryLabel(): string {
    return lang.toLowerCase().startsWith("zh") ? "重试" : "Retry";
  }

  function fail(reason: string): void {
    if (failed || ready) {
      return;
    }
    failed = true;
    failureMessage = reason;
    onError(reason);
  }

  function scheduleRefresh(): void {
    if (destroyed || refreshFrame) {
      return;
    }
    refreshFrame = requestAnimationFrame(() => {
      refreshFrame = 0;
      if (destroyed || !container || !editor) {
        return;
      }
      sanitizeRendered(container);
      resolveAssetImageSources(container);
      assets?.hydrate();
    });
  }

  function securityOptions(): ConstructorParameters<typeof Vditor>[1] {
    return {
      cdn,
      emojiPath: "",
      value: body,
      mode,
      height: "100%",
      width: "100%",
      toolbar: [],
      icon: "ant",
      lang,
      cache: { enable: false },
      counter: { enable: false },
      resize: { enable: false },
      outline: { enable: false },
      image: { isPreview: false },
      link: { isOpen: false },
      render: { media: { enable: false } },
      preview: {
        delay: 120,
        mode: "editor",
        math: { engine: "KaTeX" },
        markdown: { ...NOTE_MARKDOWN_OPTIONS },
        hljs: { enable: true },
        transform: sanitizePreviewHTML,
        render: { media: { enable: false } },
      },
      hint: { emojiPath: "" },
      input: () => {
        scheduleRefresh();
        if (composition.input()) {
          onInput();
        }
      },
      blur: () => {
        onBlur();
      },
      after: () => {
        if (!editor || destroyed) {
          return;
        }
        ready = true;
        failed = false;
        const wrap = (globalThis as typeof globalThis & {
          __natcattyWrapLute?: (value: unknown) => void;
        }).__natcattyWrapLute;
        wrap?.(editor.vditor.lute);
        configureLuteForNotes(editor.vditor.lute, mode);
        assets = new NoteAssets(noteId, container);
        setTheme(document.documentElement.dataset.theme === "dark" ? "dark" : "light");
        scheduleRefresh();
        observer = new MutationObserver(scheduleRefresh);
        observer.observe(container, {
          subtree: true,
          childList: true,
          characterData: true,
          attributes: true,
          attributeFilter: ["src"],
        });
      },
      upload: {
        accept: "image/png,image/jpeg,image/gif,image/webp,image/avif",
        handler: async (files: File[]) => {
          try {
            for (const file of files) {
              await insertImageFile(file);
            }
          } catch (error) {
            editor?.tip(error instanceof Error ? error.message : "image upload failed");
          }
        },
      },
    } as unknown as ConstructorParameters<typeof Vditor>[1];
  }

  async function insertImageFile(file: Blob, mimeHint?: string): Promise<void> {
    if (!assets || !editor) {
      throw new BridgeError("unavailable", "the editor is not ready");
    }
    await uploadAndInsertImage(
      file,
      mimeHint || file.type,
      (blob, hint) => assets!.upload(blob, hint),
      (ref) => {
        editor!.insertMD(`![image](${ref})`);
        onInput();
      },
    );
  }

  async function handlePaste(event: ClipboardEvent): Promise<void> {
    const transfer = event.clipboardData;
    if (!transfer || !editor) {
      return;
    }
    const images = imageFiles(transfer.files);
    if (images.length > 0) {
      event.preventDefault();
      event.stopImmediatePropagation();
      try {
        await insertImageFiles(images, insertImageFile);
      } catch (error) {
        editor.tip(error instanceof Error ? error.message : "image paste failed");
      }
      return;
    }

    const html = transfer.getData("text/html");
    if (!html) {
      return;
    }
    event.preventDefault();
    event.stopImmediatePropagation();
    try {
      const pasted = await preparePastedHTML(html, async (blob) => {
        if (!assets) {
          throw new BridgeError("unavailable", "the editor is not ready");
        }
        return assets.upload(blob);
      });
      editor.insertMD(editor.html2md(pasted));
      onInput();
    } catch (error) {
      editor.tip(error instanceof Error ? error.message : "HTML paste failed");
    }
  }

  async function handleDrop(event: DragEvent): Promise<void> {
    const files = imageFiles(event.dataTransfer?.files ?? []);
    if (files.length === 0) {
      return;
    }
    event.preventDefault();
    event.stopImmediatePropagation();
    try {
      await insertImageFiles(files, insertImageFile);
    } catch (error) {
      editor?.tip(error instanceof Error ? error.message : "image drop failed");
    }
  }

  function handleCopy(event: ClipboardEvent): void {
    const selection = window.getSelection();
    if (!selection || selection.rangeCount === 0) {
      return;
    }
    const range = selection.getRangeAt(0);
    if (!container.contains(range.commonAncestorContainer)) {
      return;
    }
    const clone = document.createElement("template");
    clone.content.append(range.cloneContents());
    restoreReferencesIn(clone.content);
    event.clipboardData?.setData("text/html", sanitizeHTML(clone.innerHTML));
    event.clipboardData?.setData("text/plain", clone.content.textContent ?? "");
    event.preventDefault();
  }

  function handleClick(event: MouseEvent): void {
    const target = event.target as Element | null;
    if (target?.closest("a")) {
      event.preventDefault();
    }
  }

  function serialize(): string {
    if (!editor) {
      return body;
    }
    const sv = editor.vditor.sv;
    if (editor.getCurrentMode() === "sv" && sv) {
      return sv.element.value;
    }

    if (!editor.vditor.ir) {
      return editor.getValue().replace(/\r\n?/g, "\n");
    }
    return serializeIrMarkdown(editor.vditor.lute, editor.vditor.ir.element);
  }

  export function getMarkdown(): string {
    return serialize();
  }

  export function setTheme(theme: "light" | "dark"): void {
    if (!editor?.vditor?.element) {
      return;
    }
    const contentTheme = theme === "dark" ? "dark" : "light";
    const codeTheme = theme === "dark" ? "github-dark" : "github";
    editor.setTheme(
      theme === "dark" ? "dark" : "classic",
      contentTheme,
      codeTheme,
      `${cdn}/dist/css/content-theme`,
    );
  }

  export function focus(): void {
    editor?.focus();
  }

  onMount(() => {
    installSecurityHooks();
    installMarkdownHooks();
    const base = new URL(document.baseURI);
    const cdnUrl = new URL("vditor", base);
    if (
      !cdnUrl.href ||
      cdnUrl.protocol !== base.protocol ||
      cdnUrl.host !== base.host
    ) {
      throw new Error("Notes editor assets must be served from the page origin");
    }
    cdn = cdnUrl.href.replace(/\/$/, "");
    (globalThis as typeof globalThis & { __natcattyVditorCDN?: string }).__natcattyVditorCDN =
      cdn;
    window.addEventListener(
      "error",
      (event) => {
        const target = event.target as HTMLElement | null;
        if (
          !ready &&
          target?.tagName === "SCRIPT" &&
          (target as HTMLScriptElement).src.startsWith(cdn)
        ) {
          fail("Notes editor assets failed to load");
        }
      },
      { capture: true, signal: lifetime.signal },
    );
    window.addEventListener(
      "unhandledrejection",
      () => {
        if (!ready) {
          fail("Notes editor failed to load");
        }
      },
      { signal: lifetime.signal },
    );
    try {
      editor = new Vditor(container, securityOptions());
    } catch {
      fail("Notes editor failed to load");
    }

    container.addEventListener("paste", handlePaste, {
      capture: true,
      signal: lifetime.signal,
    });
    container.addEventListener("drop", handleDrop, {
      capture: true,
      signal: lifetime.signal,
    });
    container.addEventListener("copy", handleCopy, {
      capture: true,
      signal: lifetime.signal,
    });
    container.addEventListener(
      "compositionstart",
      () => composition.start(),
      { capture: true, signal: lifetime.signal },
    );
    container.addEventListener(
      "compositionend",
      () => {
        if (composition.end()) {
          onInput();
        }
      },
      { capture: true, signal: lifetime.signal },
    );
    container.addEventListener("click", handleClick, {
      capture: true,
      signal: lifetime.signal,
    });
    document.addEventListener(
      "securitypolicyviolation",
      () => recordSecurityPolicyViolation(),
      { signal: lifetime.signal },
    );
    window.addEventListener(
      "pagehide",
      () => {
        assets?.destroy();
      },
      { signal: lifetime.signal },
    );
    setTheme(document.documentElement.dataset.theme === "dark" ? "dark" : "light");
  });

  onDestroy(() => {
    destroyed = true;
    lifetime.abort();
    if (refreshFrame) {
      cancelAnimationFrame(refreshFrame);
    }
    observer?.disconnect();
    assets?.destroy();
    editor?.destroy();
  });
</script>

<div class="editor-shell">
  <div class="note-editor" bind:this={container} aria-label="Note editor"></div>
  {#if !ready && !failed}
    <div class="editor-status" role="status">{loadingLabel()}</div>
  {:else if failed}
    <div class="editor-status editor-status--error" role="alert">
      <p>{failureMessage || failedLabel()}</p>
      <button type="button" on:click={onRetry}>{retryLabel()}</button>
    </div>
  {/if}
</div>

<style>
  .editor-shell {
    position: relative;
    height: 100%;
    min-height: 0;
  }

  .note-editor {
    height: 100%;
    min-height: 0;
  }

  .editor-status {
    position: absolute;
    inset: 0;
    display: grid;
    place-content: center;
    background: var(--natcatty-background, #fff);
    color: var(--natcatty-muted, #68727f);
  }

  .editor-status--error {
    gap: 12px;
  }

  .editor-status--error p {
    margin: 0;
  }

  .note-editor :global(.vditor) {
    border: 0;
    background: var(--natcatty-background, #fff);
    color: var(--natcatty-foreground, #20242a);
    font-family: var(--natcatty-font-family, ui-sans-serif, system-ui, sans-serif);
    --panel-background-color: var(--natcatty-background, #fff);
    --textarea-background-color: var(--natcatty-background, #fff);
    --textarea-text-color: var(--natcatty-foreground, #20242a);
    --border-color: var(--natcatty-border, #d7dce2);
    --second-color: var(--natcatty-muted, #68727f);
  }

  .note-editor :global(.vditor-toolbar) {
    display: none;
  }

  .note-editor :global(.vditor-ir),
  .note-editor :global(.vditor-sv),
  .note-editor :global(.vditor-content) {
    background: var(--natcatty-background, #fff);
  }

  .note-editor :global(.vditor-ir pre.vditor-reset) {
    padding: 18px 28px 64px !important;
    line-height: 1.72;
    font-size: 14.5px;
    color: var(--natcatty-foreground, #20242a);
  }

  @media (max-width: 720px) {
    .note-editor :global(.vditor-ir pre.vditor-reset) {
      padding: 12px 14px 48px !important;
      font-size: 13.5px;
    }
  }

  .note-editor :global(.vditor-reset) {
    color: var(--natcatty-foreground, #20242a);
  }

  .note-editor :global(.vditor-reset h1),
  .note-editor :global(.vditor-reset h2),
  .note-editor :global(.vditor-reset h3) {
    border-bottom-color: color-mix(in srgb, var(--natcatty-border, #d7dce2) 70%, transparent);
    letter-spacing: -0.01em;
  }

  .note-editor :global(.vditor-reset blockquote) {
    border-left: 3px solid var(--natcatty-accent, #2563eb);
    color: var(--natcatty-muted, #68727f);
    background: color-mix(in srgb, var(--natcatty-accent, #2563eb) 5%, transparent);
    border-radius: 0 6px 6px 0;
    padding: 6px 12px;
  }

  .note-editor :global(.vditor-reset code:not(.hljs):not(.highlight-chroma)) {
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 8%, transparent);
    border-radius: 5px;
    padding: 0.14em 0.42em;
    font-size: 0.88em;
  }

  .note-editor :global(.vditor-reset pre > code) {
    border-radius: 8px;
    border: 1px solid color-mix(in srgb, var(--natcatty-border, #d7dce2) 75%, transparent);
  }

  .note-editor :global(.vditor-reset a) {
    color: var(--natcatty-accent, #2563eb);
  }

  .note-editor :global(.vditor-tooltipped) {
    display: inline-flex;
  }
</style>
