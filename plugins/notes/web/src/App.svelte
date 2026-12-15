<script lang="ts">
  import { onMount } from "svelte";
  import {
    BridgeError,
    MAX_BODY_CHUNK_BYTES,
    notesApi,
    readNoteBody,
    saveNoteBody,
  } from "./lib/bridge";
  import {
    resetSecurityReport,
    subscribeSecurityReport,
    type SecurityReport,
  } from "./lib/report";
  import { modeForBody } from "./editor/mode";
  import type { Group, NoteSearchItem, NoteSummary } from "./lib/types";

  type EditorHandle = {
    getMarkdown(): string;
    setTheme(theme: "light" | "dark"): void;
    focus(): void;
  };

  let EditorComponent: typeof import("./editor/Editor.svelte").default | undefined;
  let editorRef: EditorHandle | undefined;
  let notes: Array<NoteSummary | NoteSearchItem> = [];
  let noteCursor: string | undefined;
  let noteLoading = false;
  let loadQueued = false;
  let groups: Group[] = [];
  let query = "";
  let groupFilter = "";
  let selectedId = "";
  let currentNote: NoteSummary | null = null;
  let currentBody = "";
  let currentMode: "ir" | "sv" = "ir";
  let titleDraft = "";
  let editorGeneration = 0;
  let dirty = false;
  let saving = false;
  let savePromise: Promise<boolean> | null = null;
  let saveTimer: ReturnType<typeof setTimeout> | undefined;
  let searchTimer: ReturnType<typeof setTimeout> | undefined;
  let saveError = "";
  let editorLoadError = "";
  let conflict = false;
  let externallyChanged = false;
  let editorVersion = 0;
  let failedAttempts = 0;
  let changeSequence = 0;
  let pollTimer: ReturnType<typeof setTimeout> | undefined;
  let destroyed = false;
  let bootError = "";
  let locale = document.documentElement.lang || "en";
  let theme: "light" | "dark" =
    document.documentElement.dataset.theme === "dark" ? "dark" : "light";
  let dialogKind: "" | "new-note" | "new-group" | "rename-group" = "";
  let dialogValue = "";
  let dialogGroup: Group | null = null;
  let dialogError = "";
  let licenseOpen = false;
  let licenseText = "";
  let licenseError = "";
  let securityReport: SecurityReport = {
    elements: 0,
    attributes: 0,
    blockedImages: 0,
    blockedRequests: 0,
  };

  function languageCode(): string {
    const language = locale.toLowerCase();
    if (language.startsWith("zh-tw") || language.startsWith("zh-hk")) return "zh_TW";
    if (language.startsWith("zh")) return "zh_CN";
    if (language.startsWith("ja")) return "ja_JP";
    if (language.startsWith("ko")) return "ko_KR";
    if (language.startsWith("de")) return "de_DE";
    if (language.startsWith("es")) return "es_ES";
    if (language.startsWith("fr")) return "fr_FR";
    if (language.startsWith("pt")) return "pt_BR";
    if (language.startsWith("ru")) return "ru_RU";
    if (language.startsWith("sv")) return "sv_SE";
    if (language.startsWith("vi")) return "vi_VN";
    return "en_US";
  }

  function text(currentLocale: string) {
    if (currentLocale.toLowerCase().startsWith("zh")) {
      return {
        notes: "笔记",
        search: "搜索笔记",
        newNote: "新建笔记",
        newGroup: "新建分组",
        allGroups: "全部分组",
        loadMore: "加载更多",
        noNotes: "没有找到笔记",
        title: "标题",
        rename: "重命名",
        delete: "删除",
        retry: "重试",
        reload: "重新载入",
        overwrite: "覆盖外部更改",
        saving: "正在保存…",
        saved: "已保存",
        saveFailed: "保存失败",
        loadingEditor: "正在加载编辑器…",
        external: "此笔记已在别处更改。",
        large: "大型文档：源码模式",
        noteTitle: "笔记标题",
        groupPath: "分组路径",
        create: "创建",
        cancel: "取消",
        groupChanged: "请检查分组路径。",
        licenses: "许可证",
        unsafeRemoved: "项不安全内容已移除",
        unsafeDetails: "已移除元素",
        unsafeAttributes: "已移除属性",
        unsafeImages: "已阻止图片",
        unsafeRequests: "已阻止请求",
      };
    }
    return {
      notes: "Notes",
      search: "Search notes",
      newNote: "New Note",
      newGroup: "New Group",
      allGroups: "All groups",
      loadMore: "Load more",
      noNotes: "No notes found",
      title: "Title",
      rename: "Rename",
      delete: "Delete",
      retry: "Retry",
      reload: "Reload",
      overwrite: "Overwrite external change",
      saving: "Saving…",
      saved: "Saved",
      saveFailed: "Save failed",
      loadingEditor: "Loading editor…",
      external: "This Note changed elsewhere.",
      large: "Large document: source mode",
      noteTitle: "Note title",
      groupPath: "Group path",
      create: "Create",
      cancel: "Cancel",
      groupChanged: "Check the Group path.",
      licenses: "Licenses",
      unsafeRemoved: "unsafe items removed",
      unsafeDetails: "Removed elements",
      unsafeAttributes: "Removed attributes",
      unsafeImages: "Blocked images",
      unsafeRequests: "Blocked requests",
    };
  }

  function message(error: unknown): string {
    if (error instanceof BridgeError) {
      return `${error.code}: ${error.message}`;
    }
    return error instanceof Error ? error.message : "unexpected error";
  }

  function sortNotes(items: Array<NoteSummary | NoteSearchItem>) {
    return [...items].sort(
      (left, right) =>
        left.orderKey - right.orderKey ||
        left.title.localeCompare(right.title) ||
        left.id.localeCompare(right.id),
    );
  }

  async function loadGroups(): Promise<void> {
    const loaded: Group[] = [];
    let cursor: string | undefined;
    do {
      const page = await notesApi.groups({ cursor, limit: 200 });
      loaded.push(...page.items);
      cursor = page.nextCursor;
    } while (cursor);
    groups = loaded.sort(
      (left, right) =>
        left.path.localeCompare(right.path) ||
        left.id.localeCompare(right.id),
    );
  }

  async function loadNotes(reset = true, append = false): Promise<void> {
    if (noteLoading) {
      if (reset) loadQueued = true;
      return;
    }
    noteLoading = true;
    try {
      const cursor = append ? noteCursor : undefined;
      const page = query.trim()
        ? await notesApi.search({
            query: query.trim(),
            groupId: groupFilter || undefined,
            cursor,
            limit: 100,
          })
        : await notesApi.list({
            cursor,
            limit: 100,
            groupId: groupFilter || undefined,
          });
      notes = reset ? page.items : sortNotes([...notes, ...page.items]);
      noteCursor = page.nextCursor;
    } catch (error) {
      bootError = message(error);
    } finally {
      noteLoading = false;
      if (loadQueued) {
        loadQueued = false;
        void loadNotes();
      }
    }
  }

  function replaceNoteSummary(summary: NoteSummary): void {
    notes = notes.map((item) => (item.id === summary.id ? { ...item, ...summary } : item));
  }

  async function loadCurrent(id: string): Promise<void> {
    const detail = await notesApi.get(id);
    const body = await readNoteBody(id, detail.note.revision);
    currentNote = detail.note;
    titleDraft = detail.note.title;
    currentBody = body;
    currentMode = modeForBody(body);
    selectedId = id;
    editorGeneration += 1;
    dirty = false;
    saving = false;
    saveError = "";
    editorLoadError = "";
    conflict = false;
    externallyChanged = false;
    failedAttempts = 0;
    resetSecurityReport();
    if (EditorComponent) {
      return;
    }
    try {
      await ensureEditor();
    } catch (error) {
      editorLoadError = message(error);
      bootError = editorLoadError;
    }
  }

  async function openNote(id: string): Promise<void> {
    if (id === selectedId && !externallyChanged) {
      editorRef?.focus();
      return;
    }
    if (!(await flushSave())) {
      return;
    }
    try {
      bootError = "";
      await loadCurrent(id);
    } catch (error) {
      bootError = message(error);
    }
  }

  async function reloadCurrent(): Promise<void> {
    if (!currentNote) {
      return;
    }
    try {
      await loadCurrent(currentNote.id);
    } catch (error) {
      if (error instanceof BridgeError && error.code === "not_found") {
        selectedId = "";
        currentNote = null;
        currentBody = "";
        dirty = false;
        editorLoadError = "";
        editorGeneration += 1;
        void loadNotes();
        return;
      }
      bootError = message(error);
    }
  }

  function clearSaveTimer(): void {
    if (saveTimer) {
      clearTimeout(saveTimer);
      saveTimer = undefined;
    }
  }

  function scheduleSave(delay = 750): void {
    clearSaveTimer();
    saveTimer = setTimeout(() => {
      saveTimer = undefined;
      void flushSave();
    }, delay);
  }

  function onEditorInput(): void {
    if (!currentNote) {
      return;
    }
    editorVersion += 1;
    dirty = true;
    externallyChanged = false;
    saveError = "";
    scheduleSave();
  }

  async function flushSave(explicit = false): Promise<boolean> {
    clearSaveTimer();
    if (!currentNote || !dirty) {
      return true;
    }
    if (conflict && !explicit) {
      return false;
    }
    if (savePromise) {
      const completed = await savePromise;
      if (!completed || !dirty) {
        return completed;
      }
      return flushSave(explicit);
    }
    const version = editorVersion;
    const noteId = currentNote.id;
    saving = true;
    saveError = "";
    savePromise = (async () => {
      try {
        const updated = await saveNoteBody({
          id: noteId,
          expectedRevision: currentNote!.revision,
          body: editorRef ? editorRef.getMarkdown() : currentBody,
          title: titleDraft.trim() || "Untitled",
          groupId: currentNote!.groupId,
        });
        if (currentNote?.id !== noteId) {
          return true;
        }
        currentNote = updated;
        replaceNoteSummary(updated);
        if (editorVersion === version) {
          dirty = false;
        }
        failedAttempts = 0;
        externallyChanged = false;
        if (dirty) {
          scheduleSave();
        }
        return true;
      } catch (error) {
        saveError = message(error);
        if (error instanceof BridgeError && error.code === "conflict") {
          conflict = true;
          dirty = true;
          return false;
        }
        dirty = true;
        failedAttempts += 1;
        if (failedAttempts < 3) {
          const delays = [500, 2000, 5000];
          scheduleSave(delays[Math.min(failedAttempts - 1, delays.length - 1)]);
        }
        return false;
      } finally {
        saving = false;
        savePromise = null;
      }
    })();
    return savePromise;
  }

  async function overwriteConflict(): Promise<void> {
    if (!currentNote) return;
    try {
      const detail = await notesApi.get(currentNote.id);
      currentNote = detail.note;
      conflict = true;
      dirty = true;
      await flushSave(true);
    } catch (error) {
      saveError = message(error);
    }
  }

  function onTitleInput(event: Event): void {
    titleDraft = (event.currentTarget as HTMLInputElement).value;
    onEditorInput();
  }

  function onGroupChange(event: Event): void {
    if (!currentNote) return;
    currentNote = {
      ...currentNote,
      groupId: (event.currentTarget as HTMLSelectElement).value,
    };
    onEditorInput();
  }

  function groupName(id: string): string {
    return groups.find((group) => group.id === id)?.path ?? "";
  }

  async function submitDialog(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    dialogError = "";
    const value = dialogValue.trim();
    if (!value) {
      dialogError = text(locale).groupChanged;
      return;
    }
    try {
      if (dialogKind === "new-note") {
        const created = await notesApi.create(value, groupFilter);
        dialogKind = "";
        await loadNotes();
        await openNote(created.note.id);
      } else if (dialogKind === "new-group") {
        await notesApi.createGroup(value);
        dialogKind = "";
        await loadGroups();
      } else if (dialogKind === "rename-group" && dialogGroup) {
        await notesApi.renameGroup(dialogGroup.id, dialogGroup.revision, value);
        dialogKind = "";
        await Promise.all([loadGroups(), loadNotes()]);
      }
    } catch (error) {
      dialogError = error instanceof BridgeError ? `${error.code}: ${error.message}` : message(error);
    }
  }

  function openDialog(kind: typeof dialogKind, group: Group | null = null): void {
    dialogKind = kind;
    dialogGroup = group;
    dialogValue = group?.path ?? "";
    dialogError = "";
  }

  async function deleteNote(item: NoteSummary): Promise<void> {
    if (!window.confirm(`Delete “${item.title}”?`)) {
      return;
    }
    if (selectedId === item.id) {
      clearSaveTimer();
      if (!(await flushSave())) {
        return;
      }
    }
    try {
      await notesApi.remove(item.id, item.revision);
      notes = notes.filter((note) => note.id !== item.id);
      if (selectedId === item.id) {
        dirty = false;
        selectedId = "";
        currentNote = null;
        currentBody = "";
        editorLoadError = "";
        editorGeneration += 1;
      }
    } catch (error) {
      bootError = message(error);
    }
  }

  async function deleteGroup(group: Group): Promise<void> {
    if (!window.confirm(`Delete Group “${group.path}”? Its Notes move to the Vault root.`)) {
      return;
    }
    try {
      await notesApi.removeGroup(group.id, group.revision);
      if (groupFilter === group.id) {
        groupFilter = "";
      }
      await Promise.all([loadGroups(), loadNotes()]);
      if (currentNote?.groupId === group.id) {
        externallyChanged = dirty;
        if (!dirty) {
          await reloadCurrent();
        }
      }
    } catch (error) {
      bootError = message(error);
    }
  }

  async function handleChangeBatch(): Promise<void> {
    if (destroyed || document.hidden || !currentNote) {
      return;
    }
    try {
      const page = await notesApi.changes(changeSequence);
      changeSequence = page.sequence;
      if (page.reset) {
        await Promise.all([loadNotes(), loadGroups()]);
        if (currentNote) {
          if (dirty) {
            externallyChanged = true;
          } else {
            await reloadCurrent();
          }
        }
        return;
      }
      const currentChanges = page.changes.filter(
        (change) => change.kind === "note" && change.id === currentNote?.id,
      );
      if (currentChanges.length > 0) {
        const latest = currentChanges.at(-1)!;
        if (latest.deleted && latest.revision > currentNote.revision) {
          selectedId = "";
          currentNote = null;
          currentBody = "";
          editorLoadError = "";
          dirty = false;
          editorGeneration += 1;
        } else if (latest.revision > currentNote.revision) {
          if (dirty) {
            externallyChanged = true;
          } else {
            await reloadCurrent();
          }
        }
      }
      if (page.changes.some((change) => change.kind === "note")) {
        void loadNotes();
      }
      if (page.changes.some((change) => change.kind === "group")) {
        void loadGroups();
      }
    } catch {
      // Polling retries after the next visibility tick without interrupting edits.
    }
  }

  function schedulePoll(delay = 2000): void {
    if (pollTimer) clearTimeout(pollTimer);
    pollTimer = setTimeout(async () => {
      await handleChangeBatch();
      if (!destroyed) {
        schedulePoll();
      }
    }, delay);
  }

  function updateTheme(): void {
    theme = document.documentElement.dataset.theme === "dark" ? "dark" : "light";
    editorRef?.setTheme(theme);
  }

  function updateLocale(): void {
    locale = document.documentElement.lang || "en";
  }

  async function ensureEditor(): Promise<void> {
    if (EditorComponent) {
      return;
    }
    const component = await import("./editor/Editor.svelte");
    EditorComponent = component.default;
  }

  function onVisibility(): void {
    if (document.hidden) {
      void flushSave();
      if (pollTimer) clearTimeout(pollTimer);
      pollTimer = undefined;
    } else {
      void handleChangeBatch();
      schedulePoll();
    }
  }

  function onPageHide(): void {
    void flushSave();
  }

  async function showLicenses(): Promise<void> {
    licenseOpen = true;
    licenseError = "";
    if (licenseText) return;
    try {
      const response = await fetch(
        new URL("licenses/THIRD-PARTY-NOTICES.txt", document.baseURI),
      );
      if (!response.ok) {
        throw new Error(`license notice returned ${response.status}`);
      }
      licenseText = await response.text();
    } catch (error) {
      licenseError = message(error);
    }
  }

  onMount(() => {
    document.documentElement.dataset.reduceMotion ??= "false";
    const unsubscribeReport = subscribeSecurityReport((value) => {
      securityReport = value;
    });
    const rootObserver = new MutationObserver(() => {
      updateTheme();
      updateLocale();
    });
    rootObserver.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ["data-theme", "lang", "dir"],
    });
    document.addEventListener("visibilitychange", onVisibility);
    window.addEventListener("pagehide", onPageHide);
    window.addEventListener("beforeunload", onPageHide);
    const lifecycle = globalThis as typeof globalThis & {
      natcattyLifecycle?: { beforeClose?: () => Promise<boolean | void> | boolean | void };
    };
    const previousLifecycle = lifecycle.natcattyLifecycle;
    const beforeClose = async (): Promise<boolean> => {
      const saved = await flushSave();
      return saved && !dirty;
    };
    lifecycle.natcattyLifecycle = {
      ...(previousLifecycle ?? {}),
      beforeClose,
    };

    void (async () => {
      try {
        await Promise.all([loadGroups(), loadNotes()]);
        const initial = await notesApi.changes(0);
        changeSequence = initial.sequence;
        schedulePoll();
      } catch (error) {
        bootError = message(error);
      }
    })();

    return () => {
      destroyed = true;
      clearSaveTimer();
      if (searchTimer) clearTimeout(searchTimer);
      if (pollTimer) clearTimeout(pollTimer);
      rootObserver.disconnect();
      unsubscribeReport();
      document.removeEventListener("visibilitychange", onVisibility);
      window.removeEventListener("pagehide", onPageHide);
      window.removeEventListener("beforeunload", onPageHide);
      if (previousLifecycle) {
        lifecycle.natcattyLifecycle = previousLifecycle;
      } else {
        delete lifecycle.natcattyLifecycle;
      }
    };
  });

  $: labels = text(locale);
  $: securityTotal =
    securityReport.elements +
    securityReport.attributes +
    securityReport.blockedImages +
    securityReport.blockedRequests;
  $: securityDetails = securityTotal
    ? `${labels.unsafeDetails}: ${securityReport.elements}; ${labels.unsafeAttributes}: ${securityReport.attributes}; ${labels.unsafeImages}: ${securityReport.blockedImages}; ${labels.unsafeRequests}: ${securityReport.blockedRequests}`
    : "";
</script>

<svelte:head>
  <title>{labels.notes}</title>
</svelte:head>

<div class="workspace" data-theme={theme}>
  <aside class="sidebar">
    <div class="sidebar-head">
      <h1>{labels.notes}</h1>
      <div class="actions">
        <button type="button" on:click={() => openDialog("new-note")}>+ {labels.newNote}</button>
        <button type="button" on:click={() => openDialog("new-group")}>+ {labels.newGroup}</button>
      </div>
    </div>

    <input
      class="search"
      type="search"
      bind:value={query}
      placeholder={labels.search}
      aria-label={labels.search}
      on:input={() => {
        if (searchTimer) clearTimeout(searchTimer);
        searchTimer = setTimeout(() => void loadNotes(), 250);
      }}
    />

    <label class="filter">
      <span>{labels.allGroups}</span>
      <select bind:value={groupFilter} on:change={() => void loadNotes()}>
        <option value="">{labels.allGroups}</option>
        {#each groups as group (group.id)}
          <option value={group.id}>{group.path}</option>
        {/each}
      </select>
    </label>

    {#if groups.length > 0}
      <details class="groups">
        <summary>{groups.length} groups</summary>
        <ul>
          {#each groups as group (group.id)}
            <li>
              <button
                class:active={groupFilter === group.id}
                type="button"
                on:click={() => {
                  groupFilter = groupFilter === group.id ? "" : group.id;
                  void loadNotes();
                }}
              >{group.path}</button>
              <span class="group-actions">
                <button type="button" title={labels.rename} on:click={() => openDialog("rename-group", group)}>✎</button>
                <button type="button" title={labels.delete} on:click={() => deleteGroup(group)}>×</button>
              </span>
            </li>
          {/each}
        </ul>
      </details>
    {/if}

    <div class="note-list" aria-busy={noteLoading}>
      {#each notes as item (item.id)}
        <div class="note-row" class:selected={item.id === selectedId}>
          <button class="note-open" type="button" on:click={() => openNote(item.id)}>
            <strong>{item.title || "Untitled"}</strong>
            <small>{groupName(item.groupId) || "Vault"}</small>
          </button>
          <button
            class="delete"
            type="button"
            title={labels.delete}
            on:click={() => deleteNote(item)}
          >×</button>
        </div>
      {:else}
        <p class="empty">{labels.noNotes}</p>
      {/each}
      {#if noteCursor}
        <button
          type="button"
          class="load-more"
          disabled={noteLoading}
          on:click={() => loadNotes(false, true)}
        >{labels.loadMore}</button>
      {/if}
    </div>
    <button class="licenses-button" type="button" on:click={showLicenses}>
      {labels.licenses}
    </button>
  </aside>

  <main class="main-panel">
    {#if bootError}
      <div class="error-banner" role="alert">
        <span>{bootError}</span>
        <button type="button" on:click={() => (bootError = "")}>{labels.cancel}</button>
      </div>
    {/if}

    {#if currentNote}
      <header class="note-head">
        <input
          class="title"
          value={titleDraft}
          aria-label={labels.noteTitle}
          placeholder={labels.noteTitle}
          on:input={onTitleInput}
        />
        <div class="note-meta">
          <select
            aria-label={labels.groupPath}
            value={currentNote.groupId}
            on:change={onGroupChange}
          >
            <option value="">Vault</option>
            {#each groups as group (group.id)}
              <option value={group.id}>{group.path}</option>
            {/each}
          </select>
          {#if currentMode === "sv"}
            <span class="mode-chip">{labels.large}</span>
          {/if}
          {#if securityTotal > 0}
            <details class="shield-chip" title={securityDetails}>
              <summary>🛡 {securityTotal} {labels.unsafeRemoved}</summary>
              <p>{securityDetails}</p>
            </details>
          {/if}
          <span class="save-state" aria-live="polite">
            {#if saving}
              {labels.saving}
            {:else if dirty && saveError}
              {labels.saveFailed}
            {:else if dirty}
              •
            {:else}
              {labels.saved}
            {/if}
          </span>
        </div>
      </header>

      {#if conflict || saveError || externallyChanged}
        <div class="save-banner" role="status">
          {#if conflict}
            <span>{saveError || labels.external}</span>
            <button type="button" on:click={reloadCurrent}>{labels.reload}</button>
            <button type="button" on:click={overwriteConflict}>{labels.overwrite}</button>
          {:else if externallyChanged}
            <span>{labels.external}</span>
            <button type="button" on:click={reloadCurrent}>{labels.reload}</button>
          {:else}
            <span>{saveError || labels.saveFailed}</span>
            <button type="button" on:click={() => flushSave(true)}>{labels.retry}</button>
          {/if}
        </div>
      {/if}

      <section class="editor-frame">
        {#if EditorComponent}
          {#key editorGeneration}
            <svelte:component
              this={EditorComponent}
              body={currentBody}
              mode={currentMode}
              noteId={currentNote.id}
              lang={languageCode()}
              onInput={onEditorInput}
              onBlur={() => void flushSave()}
              onError={(message: string) => (editorLoadError = message)}
              onRetry={() => {
                editorLoadError = "";
                editorGeneration += 1;
              }}
              bind:this={editorRef}
            />
          {/key}
        {:else if editorLoadError}
          <div class="editor-status" role="alert">
            <p>{editorLoadError}</p>
            <button type="button" on:click={reloadCurrent}>{labels.retry}</button>
          </div>
        {:else}
          <p class="loading" role="status">{labels.loadingEditor}</p>
        {/if}
      </section>
    {:else}
      <div class="welcome">
        <h2>{labels.notes}</h2>
        <button type="button" on:click={() => openDialog("new-note")}>+ {labels.newNote}</button>
      </div>
    {/if}
  </main>
</div>

{#if dialogKind}
  <div class="dialog-backdrop" role="presentation" on:mousedown={(event) => {
    if (event.target === event.currentTarget) dialogKind = "";
  }}>
    <form class="dialog" on:submit={submitDialog}>
      <h2>
        {dialogKind === "new-note"
          ? labels.newNote
          : dialogKind === "new-group"
            ? labels.newGroup
            : labels.rename}
      </h2>
      <label>
        <span>{dialogKind === "new-note" ? labels.title : labels.groupPath}</span>
        <input bind:value={dialogValue} autocomplete="off" />
      </label>
      {#if dialogError}
        <p class="dialog-error" role="alert">{dialogError}</p>
      {/if}
      <div class="dialog-actions">
        <button type="button" on:click={() => (dialogKind = "")}>{labels.cancel}</button>
        <button class="primary" type="submit">{labels.create}</button>
      </div>
    </form>
  </div>
{/if}

{#if licenseOpen}
  <div class="dialog-backdrop" role="presentation" on:mousedown={(event) => {
    if (event.target === event.currentTarget) licenseOpen = false;
  }}>
    <section class="dialog license-dialog" aria-label={labels.licenses}>
      <div class="license-head">
        <h2>{labels.licenses}</h2>
        <button type="button" on:click={() => (licenseOpen = false)}>{labels.cancel}</button>
      </div>
      {#if licenseError}
        <p class="dialog-error" role="alert">{licenseError}</p>
      {:else if licenseText}
        <pre>{licenseText}</pre>
      {:else}
        <p class="loading">Loading…</p>
      {/if}
    </section>
  </div>
{/if}

<style>
  :global(*) {
    box-sizing: border-box;
  }

  :global(html),
  :global(body),
  :global(#app) {
    width: 100%;
    height: 100%;
    margin: 0;
    overflow: hidden;
  }

  :global(body) {
    background: var(--natcatty-background, #ffffff);
    color: var(--natcatty-foreground, #20242a);
    font-family: var(--natcatty-font-family, ui-sans-serif, system-ui, sans-serif);
    color-scheme: light dark;
  }

  button,
  input,
  select {
    font: inherit;
  }

  button {
    color: inherit;
    border: 1px solid var(--natcatty-border, #d7dce2);
    background: transparent;
    border-radius: 7px;
    padding: 6px 10px;
    cursor: pointer;
  }

  button:hover {
    border-color: var(--natcatty-accent, #2563eb);
    color: var(--natcatty-accent, #2563eb);
  }

  button:disabled {
    opacity: 0.55;
    cursor: default;
  }

  input,
  select {
    color: inherit;
    border: 1px solid var(--natcatty-border, #d7dce2);
    background: transparent;
    border-radius: 7px;
    padding: 7px 9px;
  }

  input:focus,
  select:focus,
  button:focus-visible {
    outline: 2px solid var(--natcatty-accent, #2563eb);
    outline-offset: 1px;
  }

  .workspace {
    display: grid;
    grid-template-columns: minmax(210px, 280px) minmax(0, 1fr);
    width: 100%;
    height: 100%;
    background: var(--natcatty-background, #fff);
  }

  .sidebar {
    display: flex;
    flex-direction: column;
    min-width: 0;
    min-height: 0;
    padding: 14px;
    border-right: 1px solid var(--natcatty-border, #d7dce2);
  }

  .sidebar-head h1 {
    margin: 0 0 10px;
    font-size: 20px;
  }

  .actions {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 7px;
    margin-bottom: 10px;
  }

  .search {
    width: 100%;
    margin-bottom: 9px;
  }

  .filter {
    display: grid;
    gap: 4px;
    margin-bottom: 8px;
    color: var(--natcatty-muted, #68727f);
    font-size: 12px;
  }

  .filter select {
    width: 100%;
  }

  .groups {
    max-height: 170px;
    margin-bottom: 8px;
    overflow: auto;
    color: var(--natcatty-muted, #68727f);
    font-size: 12px;
  }

  .groups summary {
    cursor: pointer;
    padding: 5px 0;
  }

  .groups ul {
    margin: 0;
    padding: 0;
    list-style: none;
  }

  .groups li {
    display: flex;
    align-items: center;
    gap: 4px;
  }

  .groups li > button:first-child {
    flex: 1;
    overflow: hidden;
    border: 0;
    padding: 4px;
    text-align: left;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .groups li > button.active {
    color: var(--natcatty-accent, #2563eb);
    background: color-mix(in srgb, var(--natcatty-accent, #2563eb) 10%, transparent);
  }

  .group-actions {
    display: inline-flex;
  }

  .group-actions button {
    border: 0;
    padding: 3px 5px;
  }

  .note-list {
    min-height: 0;
    overflow: auto;
    flex: 1;
  }

  .licenses-button {
    margin-top: 8px;
    border: 0;
    color: var(--natcatty-muted, #68727f);
    text-align: left;
  }

  .note-row {
    display: flex;
    align-items: stretch;
    border: 1px solid transparent;
    border-radius: 8px;
    margin-bottom: 3px;
  }

  .note-row:hover {
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 5%, transparent);
  }

  .note-row.selected {
    border-color: color-mix(in srgb, var(--natcatty-accent, #2563eb) 35%, transparent);
    background: color-mix(in srgb, var(--natcatty-accent, #2563eb) 10%, transparent);
  }

  .note-open {
    display: grid;
    flex: 1;
    min-width: 0;
    border: 0;
    padding: 8px;
    text-align: left;
  }

  .note-open strong,
  .note-open small {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .note-open small {
    margin-top: 2px;
    color: var(--natcatty-muted, #68727f);
  }

  .delete {
    border: 0;
    color: var(--natcatty-muted, #68727f);
    opacity: 0;
  }

  .note-row:hover .delete,
  .delete:focus-visible {
    opacity: 1;
  }

  .load-more {
    width: 100%;
    margin-top: 7px;
  }

  .empty,
  .loading {
    color: var(--natcatty-muted, #68727f);
  }

  .main-panel {
    display: flex;
    min-width: 0;
    min-height: 0;
    flex-direction: column;
  }

  .note-head {
    padding: 12px 20px 8px;
    border-bottom: 1px solid var(--natcatty-border, #d7dce2);
  }

  .title {
    width: 100%;
    border: 0;
    padding: 2px 0 8px;
    font-size: 24px;
    font-weight: 650;
  }

  .title:focus {
    outline: 0;
  }

  .note-meta {
    display: flex;
    align-items: center;
    gap: 9px;
    color: var(--natcatty-muted, #68727f);
    font-size: 12px;
  }

  .mode-chip {
    border: 1px solid var(--natcatty-border, #d7dce2);
    border-radius: 999px;
    padding: 2px 8px;
  }

  .shield-chip {
    position: relative;
    border: 1px solid var(--natcatty-border, #d7dce2);
    border-radius: 999px;
    padding: 2px 8px;
  }

  .shield-chip summary {
    cursor: pointer;
    list-style: none;
  }

  .shield-chip p {
    position: absolute;
    z-index: 4;
    top: calc(100% + 6px);
    right: 0;
    width: max-content;
    max-width: 320px;
    margin: 0;
    padding: 8px 10px;
    border: 1px solid var(--natcatty-border, #d7dce2);
    border-radius: 8px;
    background: var(--natcatty-background, #fff);
    color: var(--natcatty-foreground, #20242a);
    box-shadow: 0 8px 24px rgb(0 0 0 / 12%);
  }

  .save-state {
    margin-left: auto;
  }

  .editor-frame {
    min-height: 0;
    flex: 1;
  }

  .editor-status {
    display: grid;
    height: 100%;
    place-content: center;
    justify-items: center;
    gap: 10px;
    color: var(--natcatty-muted, #68727f);
  }

  .editor-status p {
    margin: 0;
  }

  .editor-frame > .loading {
    display: grid;
    height: 100%;
    margin: 0;
    place-content: center;
  }

  .save-banner,
  .error-banner {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 8px 20px;
    background: color-mix(in srgb, var(--natcatty-accent, #2563eb) 12%, transparent);
    border-bottom: 1px solid var(--natcatty-border, #d7dce2);
  }

  .save-banner span,
  .error-banner span {
    flex: 1;
  }

  .welcome {
    display: grid;
    height: 100%;
    place-content: center;
    justify-items: center;
    color: var(--natcatty-muted, #68727f);
  }

  .dialog-backdrop {
    position: fixed;
    z-index: 100;
    inset: 0;
    display: grid;
    place-items: center;
    background: rgb(0 0 0 / 28%);
  }

  .dialog {
    width: min(420px, calc(100vw - 32px));
    padding: 18px;
    border: 1px solid var(--natcatty-border, #d7dce2);
    border-radius: 12px;
    background: var(--natcatty-background, #fff);
    color: var(--natcatty-foreground, #20242a);
    box-shadow: 0 18px 60px rgb(0 0 0 / 25%);
  }

  .dialog h2 {
    margin: 0 0 14px;
    font-size: 18px;
  }

  .dialog label {
    display: grid;
    gap: 6px;
  }

  .dialog-actions {
    display: flex;
    justify-content: flex-end;
    gap: 8px;
    margin-top: 16px;
  }

  .dialog .primary {
    border-color: var(--natcatty-accent, #2563eb);
    background: var(--natcatty-accent, #2563eb);
    color: white;
  }

  .dialog-error {
    margin: 9px 0 0;
    color: #b42318;
  }

  .license-dialog {
    display: flex;
    width: min(860px, calc(100vw - 32px));
    height: min(760px, calc(100vh - 32px));
    flex-direction: column;
  }

  .license-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
  }

  .license-head h2 {
    margin: 0;
  }

  .license-dialog pre {
    min-height: 0;
    overflow: auto;
    flex: 1;
    margin: 14px 0 0;
    white-space: pre-wrap;
    font-size: 12px;
    line-height: 1.5;
  }

  @media (prefers-reduced-motion: reduce) {
    * {
      scroll-behavior: auto !important;
    }
  }

  @media (max-width: 720px) {
    .workspace {
      grid-template-columns: minmax(0, 1fr);
      grid-template-rows: minmax(160px, 40%) minmax(0, 1fr);
    }

    .sidebar {
      padding: 10px;
      border-right: 0;
      border-bottom: 1px solid var(--natcatty-border, #d7dce2);
    }

    .sidebar-head h1 {
      margin-bottom: 6px;
      font-size: 17px;
    }

    .note-head {
      padding: 8px 10px 6px;
    }

    .title {
      font-size: 18px;
    }

    .save-banner,
    .error-banner {
      padding: 6px 10px;
    }
  }

  [data-theme="dark"] {
    color-scheme: dark;
  }
</style>
