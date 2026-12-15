<script lang="ts">
  export let body: string;
  export let mode: "ir" | "sv";
  export let noteId: string;
  export let lang: string;
  export let onInput: () => void;
  export let onBlur: () => void;
  export let onError: (message: string) => void = () => {};
  export let onRetry: () => void = () => {};

  let value = body;

  $: value = body;
  $: void onError;
  $: void onRetry;

  export function getMarkdown(): string {
    return value;
  }

  export function setTheme(): void {}

  export function focus(): void {}
</script>

<textarea
  data-testid="editor"
  data-mode={mode}
  data-note={noteId}
  data-lang={lang}
  bind:value
  on:input={onInput}
  on:blur={onBlur}
></textarea>
