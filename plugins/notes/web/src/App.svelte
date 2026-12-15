<script lang="ts">
  import { onMount } from "svelte";
  import GroupTree from "./components/GroupTree.svelte";
  import HostChip from "./components/HostChip.svelte";
  import Icon from "./components/Icon.svelte";
  import NoteListItem from "./components/NoteListItem.svelte";
  import { modeForBody } from "./editor/mode";
  import {
    BridgeError,
    notesApi,
    readNoteBody,
    saveNoteBody,
  } from "./lib/bridge";
  import { getLabels, languageCodeFor } from "./lib/i18n";
  import {
    resetSecurityReport,
    subscribeSecurityReport,
    type SecurityReport,
  } from "./lib/report";
  import {
    buildGroupTree,
    collectLinkedHosts,
    displayHostLabel,
    formatHostAddress,
    groupMatchesHost,
    inheritedHostLinksForNote,
    isGroupOrDescendant,
    noteMatchesHost,
  } from "./lib/tree";
  import type {
    Group,
    HostLink,
    HostSummary,
    NoteSearchItem,
    NoteSummary,
  } from "./lib/types";

  type EditorHandle = {
    getMarkdown(): string;
    setTheme(theme: "light" | "dark"): void;
    focus(): void;
  };

  type FilterMode = "all" | "unfiled" | "group" | "host";

  type ConfirmState =
    | { kind: "delete-note"; note: NoteSummary }
    | { kind: "delete-group"; group: Group }
    | null;

  let EditorComponent: typeof import("./editor/Editor.svelte").default | undefined;
  let editorRef: EditorHandle | undefined;
  let searchInputRef: HTMLInputElement | undefined;

  let notes: Array<NoteSummary | NoteSearchItem> = [];
  let noteCursor: string | undefined;
  let noteLoading = false;
  let loadQueued = false;
  let groups: Group[] = [];
  let hosts: HostSummary[] = [];

  let query = "";
  let filterMode: FilterMode = "all";
  let selectedGroupId = "";
  let selectedHostId = "";
  let collapsedGroups = new Set<string>();
  let railCollapsed = false;
  let sidebarManageGroups = false;

  let selectedId = "";
  let currentNote: NoteSummary | null = null;
  let currentBody = "";
  let currentMode: "ir" | "sv" = "ir";
  let titleDraft = "";
  let hostLinksDraft: HostLink[] = [];
  let hostLinksDirty = false;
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

  let connectingHostId = "";
  let pickingHost = false;
  let toastMessage = "";
  let toastTone: "info" | "success" | "error" = "info";
  let toastTimer: ReturnType<typeof setTimeout> | undefined;

  let locale = document.documentElement.lang || "en";
  let theme: "light" | "dark" =
    document.documentElement.dataset.theme === "dark" ? "dark" : "light";
  let placement = document.documentElement.dataset.placement || "";
  let activeHostId = document.documentElement.dataset.hostId || "";
  let activeHostLabel = document.documentElement.dataset.hostLabel || "";
  let viewportWidth = typeof window !== "undefined" ? window.innerWidth : 1024;
  let sidebarView: "list" | "editor" = "list";

  let dialogKind: "" | "new-note" | "new-group" | "rename-group" = "";
  let dialogValue = "";
  let dialogGroupId = "";
  let dialogLinkHost: HostLink | null = null;
  let dialogIncludeHost = false;
  let dialogGroup: Group | null = null;
  let dialogError = "";
  let confirmState: ConfirmState = null;

  let licenseOpen = false;
  let licenseText = "";
  let licenseError = "";
  let securityReport: SecurityReport = {
    elements: 0,
    attributes: 0,
    blockedImages: 0,
    blockedRequests: 0,
  };

  function focusOnMount(node: HTMLElement): void {
    queueMicrotask(() => node.focus());
  }

  function showToast(
    msg: string,
    tone: "info" | "success" | "error" = "info",
    duration = 2800,
  ): void {
    toastMessage = msg;
    toastTone = tone;
    if (toastTimer) clearTimeout(toastTimer);
    if (duration > 0) {
      toastTimer = setTimeout(() => {
        toastMessage = "";
        toastTimer = undefined;
      }, duration);
    }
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

  async function loadHostsIfNeeded(force = false): Promise<void> {
    const hasAnyLinks =
      force ||
      Boolean(activeHostId) ||
      notes.some((item) => (item.hostLinks?.length ?? 0) > 0) ||
      groups.some((group) => (group.hostLinks?.length ?? 0) > 0);
    if (!hasAnyLinks) return;
    try {
      const response = await notesApi.hosts();
      hosts = response.hosts ?? [];
    } catch {
      // Host metadata enrichment is optional; stored labels remain available.
    }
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
      const serverGroupId =
        filterMode === "group" && query.trim() ? selectedGroupId || undefined : undefined;
      const page = query.trim()
        ? await notesApi.search({
            query: query.trim(),
            groupId: serverGroupId,
            cursor,
            limit: 100,
          })
        : await notesApi.list({
            cursor,
            limit: 100,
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
    const exists = notes.some((item) => item.id === summary.id);
    if (exists) {
      notes = notes.map((item) => (item.id === summary.id ? { ...item, ...summary } : item));
    } else {
      notes = sortNotes([...notes, summary]);
    }
  }

  function replaceGroupSummary(updated: Group): void {
    groups = groups
      .map((item) => (item.id === updated.id ? updated : item))
      .sort(
        (left, right) =>
          left.path.localeCompare(right.path) || left.id.localeCompare(right.id),
      );
  }

  async function loadCurrent(id: string): Promise<void> {
    const detail = await notesApi.get(id);
    const body = await readNoteBody(id, detail.note.revision);
    currentNote = detail.note;
    titleDraft = detail.note.title;
    hostLinksDraft = [...(detail.note.hostLinks ?? [])];
    hostLinksDirty = false;
    currentBody = body;
    currentMode = modeForBody(body);
    selectedId = id;
    sidebarView = "editor";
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
      sidebarView = "editor";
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

  async function backToSidebarList(): Promise<void> {
    if (!(await flushSave())) {
      return;
    }
    sidebarView = "list";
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
        hostLinksDraft = [];
        hostLinksDirty = false;
        dirty = false;
        sidebarView = "list";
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
    const includeHostLinks = hostLinksDirty;
    const linksSnapshot = [...hostLinksDraft];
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
          ...(includeHostLinks ? { hostLinks: linksSnapshot } : {}),
        });
        if (currentNote?.id !== noteId) {
          return true;
        }
        currentNote = updated;
        hostLinksDraft = [...(updated.hostLinks ?? [])];
        replaceNoteSummary(updated);
        if (editorVersion === version) {
          dirty = false;
          hostLinksDirty = false;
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

  async function applyNoteHostLinks(nextLinks: HostLink[], successLabel?: string): Promise<void> {
    if (!currentNote) return;
    if (dirty) {
      hostLinksDraft = nextLinks;
      hostLinksDirty = true;
      editorVersion += 1;
      const saved = await flushSave();
      if (saved && successLabel) {
        showToast(labels.linkedHost(successLabel), "success");
      }
      return;
    }
    try {
      const result = await notesApi.update({
        id: currentNote.id,
        expectedRevision: currentNote.revision,
        hostLinks: nextLinks,
      });
      currentNote = result.note;
      hostLinksDraft = [...(result.note.hostLinks ?? [])];
      hostLinksDirty = false;
      replaceNoteSummary(result.note);
      if (successLabel) {
        showToast(labels.linkedHost(successLabel), "success");
      }
    } catch (error) {
      if (error instanceof BridgeError && error.code === "conflict") {
        conflict = true;
      }
      showToast(message(error), "error", 3600);
    }
  }

  async function linkHostToCurrentNote(): Promise<void> {
    if (!currentNote || pickingHost) return;
    pickingHost = true;
    try {
      const { host } = await notesApi.pickHost();
      const label = host.label || host.hostname || host.id;
      void loadHostsIfNeeded(true);
      if (hostLinksDraft.some((link) => link.hostId === host.id)) {
        showToast(labels.linkedHost(label), "info");
        return;
      }
      const nextLinks = [...hostLinksDraft, { hostId: host.id, label }];
      await applyNoteHostLinks(nextLinks, label);
    } catch (error) {
      if (error instanceof BridgeError && (error.code === "cancelled" || error.code === "denied")) {
        showToast(labels.hostPermissionDenied, "info");
        return;
      }
      showToast(message(error), "error", 3600);
    } finally {
      pickingHost = false;
    }
  }

  async function quickLinkActiveHostToNote(): Promise<void> {
    if (!currentNote || !activeHostId) return;
    const label =
      hostsById.get(activeHostId)?.label || activeHostLabel || activeHostId;
    if (hostLinksDraft.some((link) => link.hostId === activeHostId)) {
      return;
    }
    const nextLinks = [...hostLinksDraft, { hostId: activeHostId, label }];
    await applyNoteHostLinks(nextLinks, label);
  }

  async function unlinkHostFromCurrentNote(hostId: string): Promise<void> {
    if (!currentNote) return;
    const nextLinks = hostLinksDraft.filter((link) => link.hostId !== hostId);
    await applyNoteHostLinks(nextLinks);
  }

  async function linkHostToGroup(group: Group): Promise<void> {
    if (pickingHost) return;
    pickingHost = true;
    try {
      const { host } = await notesApi.pickHost();
      const label = host.label || host.hostname || host.id;
      void loadHostsIfNeeded(true);
      const existing = group.hostLinks ?? [];
      if (existing.some((link) => link.hostId === host.id)) {
        showToast(labels.linkedHost(label), "info");
        return;
      }
      const nextLinks = [...existing, { hostId: host.id, label }];
      const { group: updated } = await notesApi.setGroupHostLinks(
        group.id,
        group.revision,
        nextLinks,
      );
      replaceGroupSummary(updated);
      showToast(labels.linkedHost(label), "success");
    } catch (error) {
      if (error instanceof BridgeError && (error.code === "cancelled" || error.code === "denied")) {
        showToast(labels.hostPermissionDenied, "info");
        return;
      }
      showToast(message(error), "error", 3600);
    } finally {
      pickingHost = false;
    }
  }

  async function unlinkHostFromGroup(group: Group, hostId: string): Promise<void> {
    try {
      const nextLinks = (group.hostLinks ?? []).filter((link) => link.hostId !== hostId);
      const { group: updated } = await notesApi.setGroupHostLinks(
        group.id,
        group.revision,
        nextLinks,
      );
      replaceGroupSummary(updated);
    } catch (error) {
      showToast(message(error), "error", 3600);
    }
  }

  async function connectHost(hostId: string, label: string): Promise<void> {
    if (!hostId || connectingHostId) return;
    connectingHostId = hostId;
    showToast(labels.connectingHost(label), "info", 0);
    try {
      await notesApi.connectHost(hostId);
      showToast(labels.openedHost(label), "success");
    } catch (error) {
      if (error instanceof BridgeError && error.code === "denied") {
        showToast(labels.hostPermissionDenied, "error", 3600);
      } else if (error instanceof BridgeError && error.code === "not_found") {
        showToast(labels.hostNotFound, "error", 3600);
      } else {
        showToast(message(error), "error", 3600);
      }
    } finally {
      connectingHostId = "";
    }
  }

  function openNewNoteDialog(options?: {
    groupId?: string;
    hostLink?: HostLink | null;
  }): void {
    dialogKind = "new-note";
    dialogGroup = null;
    dialogValue = "";
    dialogGroupId =
      options?.groupId !== undefined
        ? options.groupId
        : filterMode === "group"
          ? selectedGroupId
          : "";
    if (options?.hostLink !== undefined) {
      dialogLinkHost = options.hostLink;
      dialogIncludeHost = Boolean(options.hostLink);
    } else if (filterMode === "host" && selectedHostId) {
      const hostEntry = linkedHosts.find((h) => h.hostId === selectedHostId);
      dialogLinkHost = {
        hostId: selectedHostId,
        label: hostEntry?.label || selectedHostId,
      };
      dialogIncludeHost = true;
    } else if (activeHostId) {
      dialogLinkHost = {
        hostId: activeHostId,
        label: hostsById.get(activeHostId)?.label || activeHostLabel || activeHostId,
      };
      dialogIncludeHost = isSidebarMode;
    } else {
      dialogLinkHost = null;
      dialogIncludeHost = false;
    }
    dialogError = "";
  }

  function openGroupDialog(kind: "new-group" | "rename-group", group: Group | null = null): void {
    dialogKind = kind;
    dialogGroup = group;
    dialogValue = group?.path ?? "";
    dialogError = "";
  }

  async function submitDialog(event: SubmitEvent): Promise<void> {
    event.preventDefault();
    dialogError = "";
    const value = dialogValue.trim();
    if (!value) {
      dialogError = labels.groupChanged;
      return;
    }
    try {
      if (dialogKind === "new-note") {
        const hostLinks =
          dialogIncludeHost && dialogLinkHost ? [dialogLinkHost] : undefined;
        const created = await notesApi.create(value, dialogGroupId, hostLinks);
        dialogKind = "";
        replaceNoteSummary(created.note);
        if (filterMode === "group" && dialogGroupId && dialogGroupId !== selectedGroupId) {
          selectedGroupId = dialogGroupId;
        }
        await openNote(created.note.id);
      } else if (dialogKind === "new-group") {
        const created = await notesApi.createGroup(value);
        dialogKind = "";
        await loadGroups();
        if (created.group?.id) {
          selectGroup(created.group.id);
        }
      } else if (dialogKind === "rename-group" && dialogGroup) {
        await notesApi.renameGroup(dialogGroup.id, dialogGroup.revision, value);
        dialogKind = "";
        await Promise.all([loadGroups(), loadNotes()]);
      }
    } catch (error) {
      dialogError =
        error instanceof BridgeError
          ? `${error.code}: ${error.message}`
          : message(error);
    }
  }

  function requestDeleteNote(item: NoteSummary): void {
    confirmState = { kind: "delete-note", note: item };
  }

  function requestDeleteGroup(group: Group): void {
    confirmState = { kind: "delete-group", group };
  }

  async function executeConfirm(): Promise<void> {
    const pending = confirmState;
    if (!pending) return;
    confirmState = null;

    if (pending.kind === "delete-note") {
      const item = pending.note;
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
          hostLinksDraft = [];
          hostLinksDirty = false;
          sidebarView = "list";
          editorLoadError = "";
          editorGeneration += 1;
        }
      } catch (error) {
        bootError = message(error);
      }
      return;
    }

    const group = pending.group;
    try {
      await notesApi.removeGroup(group.id, group.revision);
      if (filterMode === "group" && selectedGroupId === group.id) {
        filterMode = "all";
        selectedGroupId = "";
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

  function selectAll(): void {
    filterMode = "all";
    selectedGroupId = "";
    selectedHostId = "";
    if (query.trim()) void loadNotes();
  }

  function selectUnfiled(): void {
    filterMode = "unfiled";
    selectedGroupId = "";
    selectedHostId = "";
    if (query.trim()) void loadNotes();
  }

  function selectGroup(groupId: string): void {
    if (filterMode === "group" && selectedGroupId === groupId) {
      selectAll();
      return;
    }
    filterMode = "group";
    selectedGroupId = groupId;
    selectedHostId = "";
    if (query.trim()) void loadNotes();
  }

  function selectHostFilter(hostId: string): void {
    if (filterMode === "host" && selectedHostId === hostId) {
      selectAll();
      return;
    }
    filterMode = "host";
    selectedHostId = hostId;
    selectedGroupId = "";
    if (query.trim()) void loadNotes();
  }

  function toggleGroupCollapse(groupId: string): void {
    const next = new Set(collapsedGroups);
    if (next.has(groupId)) {
      next.delete(groupId);
    } else {
      next.add(groupId);
    }
    collapsedGroups = next;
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
          hostLinksDraft = [];
          hostLinksDirty = false;
          sidebarView = "list";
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
      // Polling retries on the next tick without interrupting edits.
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

  function syncDocumentContext(): void {
    const nextTheme = document.documentElement.dataset.theme === "dark" ? "dark" : "light";
    if (nextTheme !== theme) {
      theme = nextTheme;
      editorRef?.setTheme(theme);
    }
    locale = document.documentElement.lang || "en";
    placement = document.documentElement.dataset.placement || "";
    const nextHostId = document.documentElement.dataset.hostId || "";
    const nextHostLabel = document.documentElement.dataset.hostLabel || "";
    const hostChanged = nextHostId !== activeHostId;
    activeHostId = nextHostId;
    activeHostLabel = nextHostLabel;
    if (hostChanged && activeHostId) {
      void loadHostsIfNeeded();
    }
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

  function onResize(): void {
    viewportWidth = window.innerWidth;
  }

  function onKeyDown(event: KeyboardEvent): void {
    const mod = event.metaKey || event.ctrlKey;
    if (mod && event.key.toLowerCase() === "k") {
      event.preventDefault();
      if (isSidebarMode && sidebarView === "editor") {
        void backToSidebarList().then(() => searchInputRef?.focus());
      } else {
        searchInputRef?.focus();
      }
      return;
    }
    if (mod && event.key.toLowerCase() === "n") {
      event.preventDefault();
      openNewNoteDialog();
      return;
    }
    if (event.key === "Escape") {
      if (confirmState) {
        confirmState = null;
      } else if (dialogKind) {
        dialogKind = "";
      } else if (licenseOpen) {
        licenseOpen = false;
      }
    }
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
    syncDocumentContext();

    const unsubscribeReport = subscribeSecurityReport((value) => {
      securityReport = value;
    });
    const rootObserver = new MutationObserver(() => {
      syncDocumentContext();
    });
    rootObserver.observe(document.documentElement, {
      attributes: true,
      attributeFilter: [
        "data-theme",
        "lang",
        "dir",
        "data-placement",
        "data-host-id",
        "data-host-label",
      ],
    });
    document.addEventListener("visibilitychange", onVisibility);
    window.addEventListener("pagehide", onPageHide);
    window.addEventListener("beforeunload", onPageHide);
    window.addEventListener("resize", onResize);
    window.addEventListener("keydown", onKeyDown);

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
        void loadHostsIfNeeded();
      } catch (error) {
        bootError = message(error);
      }
    })();

    return () => {
      destroyed = true;
      clearSaveTimer();
      if (searchTimer) clearTimeout(searchTimer);
      if (pollTimer) clearTimeout(pollTimer);
      if (toastTimer) clearTimeout(toastTimer);
      rootObserver.disconnect();
      unsubscribeReport();
      document.removeEventListener("visibilitychange", onVisibility);
      window.removeEventListener("pagehide", onPageHide);
      window.removeEventListener("beforeunload", onPageHide);
      window.removeEventListener("resize", onResize);
      window.removeEventListener("keydown", onKeyDown);
      if (previousLifecycle) {
        lifecycle.natcattyLifecycle = previousLifecycle;
      } else {
        delete lifecycle.natcattyLifecycle;
      }
    };
  });

  $: labels = getLabels(locale);
  $: isSidebarMode = placement === "aside" || viewportWidth < 720;
  $: isThreePane = !isSidebarMode && viewportWidth >= 1000 && !railCollapsed;

  $: groupsById = new Map(groups.map((group) => [group.id, group]));
  $: hostsById = new Map(hosts.map((host) => [host.id, host]));
  $: groupTree = buildGroupTree(groups, notes);
  $: unfiledCount = notes.filter((item) => !item.groupId).length;
  $: linkedHosts = collectLinkedHosts(notes, groups, groupsById, hostsById);

  $: selectedGroup = selectedGroupId ? groupsById.get(selectedGroupId) ?? null : null;
  $: selectedHostEntry = selectedHostId
    ? linkedHosts.find((entry) => entry.hostId === selectedHostId) ?? null
    : null;

  $: visibleNotes = notes.filter((item) => {
    if (filterMode === "unfiled") {
      return !item.groupId;
    }
    if (filterMode === "group" && selectedGroupId) {
      return Boolean(item.groupId && isGroupOrDescendant(item.groupId, selectedGroupId, groupsById));
    }
    if (filterMode === "host" && selectedHostId) {
      return noteMatchesHost(item, selectedHostId, groupsById);
    }
    return true;
  });

  $: activeHostDisplayName = activeHostId
    ? hostsById.get(activeHostId)?.label || activeHostLabel || activeHostId
    : "";

  $: activeHostNotes = activeHostId
    ? notes.filter((item) => noteMatchesHost(item, activeHostId, groupsById))
    : [];

  $: activeHostGroups = activeHostId
    ? groups.filter((group) => groupMatchesHost(group, activeHostId, groupsById))
    : [];

  $: currentNoteInheritedHosts = currentNote
    ? inheritedHostLinksForNote(
        { ...currentNote, hostLinks: hostLinksDraft },
        groupsById,
      )
    : [];

  $: currentNoteHasActiveHost =
    Boolean(activeHostId) &&
    (hostLinksDraft.some((link) => link.hostId === activeHostId) ||
      currentNoteInheritedHosts.some((link) => link.hostId === activeHostId));

  $: listHeading =
    filterMode === "unfiled"
      ? labels.unfiled
      : filterMode === "group" && selectedGroup
        ? selectedGroup.name
        : filterMode === "host" && selectedHostEntry
          ? selectedHostEntry.label
          : labels.allNotes;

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

<div
  class="workspace"
  class:sidebar-mode={isSidebarMode}
  class:three-pane={isThreePane}
  class:two-pane={!isSidebarMode && !isThreePane}
  data-theme={theme}
>
  {#if isSidebarMode}
    <!-- ===================== TERMINAL SIDEBAR MODE ===================== -->
    {#if sidebarView === "list" || !currentNote}
      <section class="sidebar-stack">
        <header class="compact-top">
          <div class="search-wrap">
            <span class="search-icon"><Icon name="search" size={14} /></span>
            <input
              bind:this={searchInputRef}
              class="search-input"
              type="search"
              bind:value={query}
              placeholder={labels.search}
              aria-label={labels.search}
              on:input={() => {
                if (searchTimer) clearTimeout(searchTimer);
                searchTimer = setTimeout(() => void loadNotes(), 220);
              }}
            />
            {#if query}
              <button
                type="button"
                class="search-clear"
                title={labels.clearSearch}
                aria-label={labels.clearSearch}
                on:click={() => {
                  query = "";
                  void loadNotes();
                }}
              >
                <Icon name="x" size={13} />
              </button>
            {/if}
          </div>
          <button
            type="button"
            class="btn-accent icon-square"
            title={labels.newNote}
            aria-label={labels.newNote}
            on:click={() => openNewNoteDialog()}
          >
            <Icon name="plus" size={15} />
          </button>
          <button
            type="button"
            class="btn-ghost icon-square"
            title={labels.newGroup}
            aria-label={labels.newGroup}
            on:click={() => openGroupDialog("new-group")}
          >
            <Icon name="folder-plus" size={15} />
          </button>
        </header>

        {#if bootError}
          <div class="error-banner" role="alert">
            <Icon name="alert" size={14} />
            <span>{bootError}</span>
            <button type="button" class="banner-btn" on:click={() => (bootError = "")}>
              <Icon name="x" size={13} />
            </button>
          </div>
        {/if}

        <div class="sidebar-scroll">
          {#if activeHostId && !query.trim()}
            <section class="current-host-card" aria-label={labels.currentHostSection}>
              <div class="current-host-head">
                <div class="current-host-title">
                  <span class="host-dot" aria-hidden="true"></span>
                  <Icon name="server" size={13} />
                  <span class="current-host-name" title={activeHostDisplayName}>
                    {activeHostDisplayName}
                  </span>
                </div>
                <button
                  type="button"
                  class="mini-accent-btn"
                  title={labels.newNoteForHost}
                  on:click={() =>
                    openNewNoteDialog({
                      hostLink: { hostId: activeHostId, label: activeHostDisplayName },
                    })}
                >
                  <Icon name="plus" size={12} />
                  <span>{labels.newNoteShort}</span>
                </button>
              </div>

              {#if activeHostGroups.length > 0}
                <div class="host-groups-row">
                  {#each activeHostGroups as group (group.id)}
                    <button
                      type="button"
                      class="mini-group-chip"
                      class:active={filterMode === "group" && selectedGroupId === group.id}
                      on:click={() => selectGroup(group.id)}
                    >
                      <Icon name="folder" size={11} />
                      <span>{group.path}</span>
                    </button>
                  {/each}
                </div>
              {/if}

              {#if activeHostNotes.length > 0}
                <div class="current-host-notes">
                  {#each activeHostNotes as item (item.id)}
                    <NoteListItem
                      {item}
                      selected={item.id === selectedId}
                      compact
                      {locale}
                      {labels}
                      {groupsById}
                      {hostsById}
                      {connectingHostId}
                      {activeHostId}
                      onOpen={openNote}
                      onDelete={requestDeleteNote}
                      onConnectHost={connectHost}
                    />
                  {/each}
                </div>
              {:else}
                <div class="current-host-empty">
                  <span>{labels.noNotesForHost}</span>
                  <button
                    type="button"
                    class="text-link-btn"
                    on:click={() =>
                      openNewNoteDialog({
                        hostLink: { hostId: activeHostId, label: activeHostDisplayName },
                      })}
                  >
                    {labels.newNoteForHost}
                  </button>
                </div>
              {/if}
            </section>
          {/if}

          <div class="pill-strip">
            <button
              type="button"
              class="filter-pill"
              class:active={filterMode === "all"}
              on:click={selectAll}
            >
              {labels.allNotes}
              <span class="pill-count">{notes.length}</span>
            </button>
            {#if unfiledCount > 0 && groups.length > 0}
              <button
                type="button"
                class="filter-pill"
                class:active={filterMode === "unfiled"}
                on:click={selectUnfiled}
              >
                {labels.unfiled}
              </button>
            {/if}
            {#each groups as group (group.id)}
              <button
                type="button"
                class="filter-pill"
                class:active={filterMode === "group" && selectedGroupId === group.id}
                on:click={() => selectGroup(group.id)}
              >
                <Icon name="folder" size={11} />
                <span>{group.path}</span>
                {#if (group.hostLinks?.length ?? 0) > 0}
                  <span class="pill-host-dot" title={labels.linkedHosts}></span>
                {/if}
              </button>
            {/each}
            {#if groups.length > 0}
              <button
                type="button"
                class="filter-pill subtle"
                class:active={sidebarManageGroups}
                title={labels.manageGroups}
                on:click={() => (sidebarManageGroups = !sidebarManageGroups)}
              >
                <Icon name="edit" size={11} />
              </button>
            {/if}
          </div>

          {#if sidebarManageGroups && groups.length > 0}
            <div class="sidebar-group-drawer">
              <GroupTree
                nodes={groupTree}
                selectedGroupId={filterMode === "group" ? selectedGroupId : ""}
                collapsedIds={collapsedGroups}
                {hostsById}
                {connectingHostId}
                {activeHostId}
                {labels}
                onSelect={selectGroup}
                onToggleCollapse={toggleGroupCollapse}
                onNewNote={(gid) => openNewNoteDialog({ groupId: gid })}
                onLinkHost={linkHostToGroup}
                onUnlinkHost={unlinkHostFromGroup}
                onConnectHost={connectHost}
                onRename={(group) => openGroupDialog("rename-group", group)}
                onDelete={requestDeleteGroup}
              />
            </div>
          {/if}

          {#if filterMode === "group" && selectedGroup}
            <div class="group-host-bar compact">
              <div class="group-host-chips">
                {#each selectedGroup.hostLinks ?? [] as link (link.hostId)}
                  <HostChip
                    hostId={link.hostId}
                    label={displayHostLabel(link, hostsById)}
                    detail={formatHostAddress(hostsById.get(link.hostId))}
                    active={activeHostId === link.hostId}
                    connecting={connectingHostId === link.hostId}
                    compact
                    removable
                    openTitle={labels.openHost}
                    unlinkTitle={labels.unlinkHost}
                    onConnect={connectHost}
                    onUnlink={(hostId) => unlinkHostFromGroup(selectedGroup, hostId)}
                  />
                {/each}
                <button
                  type="button"
                  class="link-chip-btn"
                  disabled={pickingHost}
                  on:click={() => linkHostToGroup(selectedGroup)}
                >
                  <Icon name="link" size={11} />
                  <span>{labels.linkHost}</span>
                </button>
              </div>
            </div>
          {/if}

          <div class="note-list" aria-busy={noteLoading}>
            {#each visibleNotes as item (item.id)}
              <NoteListItem
                {item}
                selected={item.id === selectedId}
                compact
                showGroup={filterMode !== "group"}
                {locale}
                {labels}
                {groupsById}
                {hostsById}
                {connectingHostId}
                {activeHostId}
                onOpen={openNote}
                onDelete={requestDeleteNote}
                onConnectHost={connectHost}
              />
            {:else}
              <div class="empty-state compact">
                <Icon name="notes" size={24} />
                <p>{query.trim() ? labels.noMatchingNotes : labels.noNotes}</p>
                {#if !query.trim()}
                  <button
                    type="button"
                    class="btn-accent"
                    on:click={() => openNewNoteDialog()}
                  >
                    <Icon name="plus" size={14} />
                    <span>{labels.newNote}</span>
                  </button>
                {/if}
              </div>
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
        </div>

        <footer class="sidebar-foot">
          <button class="foot-link" type="button" on:click={showLicenses}>
            <Icon name="info" size={12} />
            <span>{labels.licenses}</span>
          </button>
        </footer>
      </section>
    {:else}
      <!-- Sidebar Drill-Down Full-Height Editor -->
      <main class="main-panel sidebar-editor">
        <div class="sidebar-editor-nav">
          <button
            type="button"
            class="back-btn"
            on:click={backToSidebarList}
          >
            <Icon name="arrow-left" size={14} />
            <span>{labels.backToNotes}</span>
          </button>
          <div class="nav-right">
            <span class="save-pill" class:dirty class:saving class:error={Boolean(saveError)} aria-live="polite">
              {#if saving}
                <span class="status-dot pulse"></span>
                <span>{labels.saving}</span>
              {:else if dirty && saveError}
                <Icon name="alert" size={12} />
                <span>{labels.saveFailed}</span>
              {:else if dirty}
                <span class="status-dot amber"></span>
                <span>{labels.unsaved}</span>
              {:else}
                <Icon name="check" size={12} />
                <span>{labels.saved}</span>
              {/if}
            </span>
            <button
              type="button"
              class="btn-ghost icon-square danger"
              title={labels.delete}
              aria-label={labels.delete}
              on:click={() => currentNote && requestDeleteNote(currentNote)}
            >
              <Icon name="trash" size={14} />
            </button>
          </div>
        </div>

        <header class="note-head compact">
          <input
            class="title"
            value={titleDraft}
            aria-label={labels.noteTitle}
            placeholder={labels.noteTitle}
            on:input={onTitleInput}
          />
          <div class="note-meta">
            <label class="group-select-pill">
              <Icon name="folder" size={12} />
              <select
                aria-label={labels.groupPath}
                value={currentNote.groupId}
                on:change={onGroupChange}
              >
                <option value="">{labels.rootVault}</option>
                {#each groups as group (group.id)}
                  <option value={group.id}>{group.path}</option>
                {/each}
              </select>
            </label>

            {#each hostLinksDraft as link (link.hostId)}
              <HostChip
                hostId={link.hostId}
                label={displayHostLabel(link, hostsById)}
                detail={formatHostAddress(hostsById.get(link.hostId))}
                active={activeHostId === link.hostId}
                connecting={connectingHostId === link.hostId}
                compact
                removable
                openTitle={labels.openHost}
                unlinkTitle={labels.unlinkHost}
                onConnect={connectHost}
                onUnlink={unlinkHostFromCurrentNote}
              />
            {/each}
            {#each currentNoteInheritedHosts as link (link.hostId)}
              <HostChip
                hostId={link.hostId}
                label={displayHostLabel(link, hostsById)}
                detail={formatHostAddress(hostsById.get(link.hostId))}
                inheritedFrom={labels.viaGroup(link.sourceGroupPath)}
                active={activeHostId === link.hostId}
                connecting={connectingHostId === link.hostId}
                compact
                openTitle={labels.openHost}
                onConnect={connectHost}
              />
            {/each}

            {#if activeHostId && !currentNoteHasActiveHost}
              <button
                type="button"
                class="link-chip-btn highlight"
                on:click={quickLinkActiveHostToNote}
              >
                <Icon name="link" size={11} />
                <span>{labels.linkCurrentHost(activeHostDisplayName)}</span>
              </button>
            {/if}

            <button
              type="button"
              class="link-chip-btn"
              disabled={pickingHost}
              on:click={linkHostToCurrentNote}
            >
              <Icon name="link" size={11} />
              <span>{labels.linkHost}</span>
            </button>

            {#if currentMode === "sv"}
              <span class="mode-chip">{labels.large}</span>
            {/if}
            {#if securityTotal > 0}
              <details class="shield-chip" title={securityDetails}>
                <summary>
                  <Icon name="shield" size={11} />
                  <span>{securityTotal}</span>
                </summary>
                <p>{securityDetails}</p>
              </details>
            {/if}
          </div>
        </header>

        {#if conflict || saveError || externallyChanged}
          <div class="save-banner" role="status">
            <Icon name="alert" size={14} />
            {#if conflict}
              <span>{saveError || labels.external}</span>
              <button type="button" class="banner-btn" on:click={reloadCurrent}>{labels.reload}</button>
              <button type="button" class="banner-btn primary" on:click={overwriteConflict}>{labels.overwrite}</button>
            {:else if externallyChanged}
              <span>{labels.external}</span>
              <button type="button" class="banner-btn" on:click={reloadCurrent}>{labels.reload}</button>
            {:else}
              <span>{saveError || labels.saveFailed}</span>
              <button type="button" class="banner-btn" on:click={() => flushSave(true)}>{labels.retry}</button>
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
                lang={languageCodeFor(locale)}
                onInput={onEditorInput}
                onBlur={() => void flushSave()}
                onError={(msg: string) => (editorLoadError = msg)}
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
              <button type="button" class="btn-ghost" on:click={reloadCurrent}>{labels.retry}</button>
            </div>
          {:else}
            <p class="loading" role="status">{labels.loadingEditor}</p>
          {/if}
        </section>
      </main>
    {/if}
  {:else}
    <!-- ===================== VAULT WORKSPACE MODE ===================== -->
    {#if isThreePane}
      <aside class="nav-rail">
        <div class="rail-head">
          <div class="brand">
            <span class="brand-icon"><Icon name="notes" size={16} /></span>
            <h1>{labels.notes}</h1>
          </div>
          <button
            type="button"
            class="btn-ghost icon-square"
            title={labels.toggleSidebar}
            aria-label={labels.toggleSidebar}
            on:click={() => (railCollapsed = true)}
          >
            <Icon name="panel-left" size={15} />
          </button>
        </div>

        <nav class="rail-scroll">
          <div class="rail-section">
            <button
              type="button"
              class="rail-item"
              class:active={filterMode === "all"}
              on:click={selectAll}
            >
              <Icon name="notes" size={14} />
              <span class="rail-item-label">{labels.allNotes}</span>
              <span class="rail-count">{notes.length}</span>
            </button>
            <button
              type="button"
              class="rail-item"
              class:active={filterMode === "unfiled"}
              on:click={selectUnfiled}
            >
              <Icon name="inbox" size={14} />
              <span class="rail-item-label">{labels.unfiled}</span>
              {#if unfiledCount > 0}
                <span class="rail-count">{unfiledCount}</span>
              {/if}
            </button>
          </div>

          <div class="rail-section">
            <div class="rail-section-head">
              <span>{labels.groups}</span>
              <button
                type="button"
                class="section-add-btn"
                title={labels.newGroup}
                aria-label={labels.newGroup}
                on:click={() => openGroupDialog("new-group")}
              >
                <Icon name="plus" size={13} />
              </button>
            </div>
            {#if groupTree.length > 0}
              <GroupTree
                nodes={groupTree}
                selectedGroupId={filterMode === "group" ? selectedGroupId : ""}
                collapsedIds={collapsedGroups}
                {hostsById}
                {connectingHostId}
                {activeHostId}
                {labels}
                onSelect={selectGroup}
                onToggleCollapse={toggleGroupCollapse}
                onNewNote={(gid) => openNewNoteDialog({ groupId: gid })}
                onLinkHost={linkHostToGroup}
                onUnlinkHost={unlinkHostFromGroup}
                onConnectHost={connectHost}
                onRename={(group) => openGroupDialog("rename-group", group)}
                onDelete={requestDeleteGroup}
              />
            {:else}
              <p class="rail-empty">{labels.noGroups}</p>
            {/if}
          </div>

          {#if linkedHosts.length > 0}
            <div class="rail-section">
              <div class="rail-section-head">
                <span>{labels.linkedHosts}</span>
              </div>
              {#each linkedHosts as host (host.hostId)}
                <div
                  class="rail-host-row"
                  class:active={filterMode === "host" && selectedHostId === host.hostId}
                >
                  <button
                    type="button"
                    class="rail-host-filter"
                    title={host.detail || host.label}
                    on:click={() => selectHostFilter(host.hostId)}
                  >
                    <Icon name="server" size={13} />
                    <span class="rail-item-label">{host.label}</span>
                    <span class="rail-count">{host.noteCount}</span>
                  </button>
                  <button
                    type="button"
                    class="rail-host-connect"
                    title={labels.openHost}
                    aria-label={labels.openHost}
                    disabled={connectingHostId === host.hostId}
                    on:click={() => connectHost(host.hostId, host.label)}
                  >
                    <Icon name="terminal" size={13} />
                  </button>
                </div>
              {/each}
            </div>
          {/if}
        </nav>

        <footer class="sidebar-foot">
          <button class="foot-link" type="button" on:click={showLicenses}>
            <Icon name="info" size={12} />
            <span>{labels.licenses}</span>
          </button>
        </footer>
      </aside>
    {/if}

    <aside class="list-pane">
      <div class="list-head">
        <div class="list-title-row">
          {#if !isThreePane && viewportWidth >= 1000}
            <button
              type="button"
              class="btn-ghost icon-square"
              title={labels.toggleSidebar}
              aria-label={labels.toggleSidebar}
              on:click={() => (railCollapsed = false)}
            >
              <Icon name="panel-left" size={15} />
            </button>
          {/if}
          <h2 class="list-title" title={listHeading}>{listHeading}</h2>
          <div class="list-head-actions">
            {#if !isThreePane}
              <button
                type="button"
                class="btn-ghost icon-square"
                title={labels.newGroup}
                aria-label={labels.newGroup}
                on:click={() => openGroupDialog("new-group")}
              >
                <Icon name="folder-plus" size={14} />
              </button>
            {/if}
            <button
              type="button"
              class="btn-accent compact-btn"
              on:click={() => openNewNoteDialog()}
            >
              <Icon name="plus" size={14} />
              <span>{labels.newNoteShort}</span>
            </button>
          </div>
        </div>

        <div class="search-wrap">
          <span class="search-icon"><Icon name="search" size={14} /></span>
          <input
            bind:this={searchInputRef}
            class="search-input"
            type="search"
            bind:value={query}
            placeholder={labels.search}
            aria-label={labels.search}
            on:input={() => {
              if (searchTimer) clearTimeout(searchTimer);
              searchTimer = setTimeout(() => void loadNotes(), 220);
            }}
          />
          {#if query}
            <button
              type="button"
              class="search-clear"
              title={labels.clearSearch}
              aria-label={labels.clearSearch}
              on:click={() => {
                query = "";
                void loadNotes();
              }}
            >
              <Icon name="x" size={13} />
            </button>
          {/if}
        </div>

        {#if !isThreePane}
          <!-- Compact Group / Host selector when 3rd rail is collapsed or medium width -->
          <div class="pill-strip">
            <button
              type="button"
              class="filter-pill"
              class:active={filterMode === "all"}
              on:click={selectAll}
            >
              {labels.allNotes}
              <span class="pill-count">{notes.length}</span>
            </button>
            {#if unfiledCount > 0 && groups.length > 0}
              <button
                type="button"
                class="filter-pill"
                class:active={filterMode === "unfiled"}
                on:click={selectUnfiled}
              >
                {labels.unfiled}
              </button>
            {/if}
            {#each groups as group (group.id)}
              <button
                type="button"
                class="filter-pill"
                class:active={filterMode === "group" && selectedGroupId === group.id}
                on:click={() => selectGroup(group.id)}
              >
                <Icon name="folder" size={11} />
                <span>{group.path}</span>
              </button>
            {/each}
            {#each linkedHosts as host (host.hostId)}
              <button
                type="button"
                class="filter-pill"
                class:active={filterMode === "host" && selectedHostId === host.hostId}
                on:click={() => selectHostFilter(host.hostId)}
              >
                <Icon name="server" size={11} />
                <span>{host.label}</span>
              </button>
            {/each}
          </div>
        {/if}

        {#if filterMode === "group" && selectedGroup}
          <div class="group-host-bar">
            <div class="group-host-bar-top">
              <span class="group-path-crumb">{selectedGroup.path}</span>
              <div class="group-bar-btns">
                <button
                  type="button"
                  class="icon-tiny"
                  title={labels.rename}
                  aria-label={labels.rename}
                  on:click={() => openGroupDialog("rename-group", selectedGroup)}
                >
                  <Icon name="edit" size={12} />
                </button>
                <button
                  type="button"
                  class="icon-tiny danger"
                  title={labels.delete}
                  aria-label={labels.delete}
                  on:click={() => requestDeleteGroup(selectedGroup)}
                >
                  <Icon name="trash" size={12} />
                </button>
              </div>
            </div>
            <div class="group-host-chips">
              {#each selectedGroup.hostLinks ?? [] as link (link.hostId)}
                <HostChip
                  hostId={link.hostId}
                  label={displayHostLabel(link, hostsById)}
                  detail={formatHostAddress(hostsById.get(link.hostId))}
                  active={activeHostId === link.hostId}
                  connecting={connectingHostId === link.hostId}
                  compact
                  removable
                  openTitle={labels.openHost}
                  unlinkTitle={labels.unlinkHost}
                  onConnect={connectHost}
                  onUnlink={(hostId) => unlinkHostFromGroup(selectedGroup, hostId)}
                />
              {/each}
              <button
                type="button"
                class="link-chip-btn"
                disabled={pickingHost}
                on:click={() => linkHostToGroup(selectedGroup)}
              >
                <Icon name="link" size={11} />
                <span>{labels.linkHost}</span>
              </button>
            </div>
          </div>
        {:else if filterMode === "host" && selectedHostEntry}
          <div class="host-filter-bar">
            <div class="host-filter-info">
              <Icon name="server" size={13} />
              <div class="host-filter-text">
                <strong>{selectedHostEntry.label}</strong>
                {#if selectedHostEntry.detail}
                  <small>{selectedHostEntry.detail}</small>
                {/if}
              </div>
            </div>
            <button
              type="button"
              class="btn-accent compact-btn"
              disabled={connectingHostId === selectedHostEntry.hostId}
              on:click={() => connectHost(selectedHostEntry.hostId, selectedHostEntry.label)}
            >
              <Icon name="terminal" size={13} />
              <span>{labels.openHost}</span>
            </button>
          </div>
        {/if}
      </div>

      <div class="note-list" aria-busy={noteLoading}>
        {#each visibleNotes as item (item.id)}
          <NoteListItem
            {item}
            selected={item.id === selectedId}
            showGroup={filterMode !== "group"}
            {locale}
            {labels}
            {groupsById}
            {hostsById}
            {connectingHostId}
            {activeHostId}
            onOpen={openNote}
            onDelete={requestDeleteNote}
            onConnectHost={connectHost}
          />
        {:else}
          <div class="empty-state">
            <Icon name="notes" size={26} />
            <p>{query.trim() ? labels.noMatchingNotes : labels.noNotes}</p>
            {#if !query.trim()}
              <button
                type="button"
                class="btn-accent"
                on:click={() => openNewNoteDialog()}
              >
                <Icon name="plus" size={14} />
                <span>{labels.newNote}</span>
              </button>
            {/if}
          </div>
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

      {#if !isThreePane}
        <footer class="sidebar-foot">
          <button class="foot-link" type="button" on:click={showLicenses}>
            <Icon name="info" size={12} />
            <span>{labels.licenses}</span>
          </button>
        </footer>
      {/if}
    </aside>

    <main class="main-panel">
      {#if bootError}
        <div class="error-banner" role="alert">
          <Icon name="alert" size={14} />
          <span>{bootError}</span>
          <button type="button" class="banner-btn" on:click={() => (bootError = "")}>{labels.cancel}</button>
        </div>
      {/if}

      {#if currentNote}
        <header class="note-head">
          <div class="note-head-top">
            <input
              class="title"
              value={titleDraft}
              aria-label={labels.noteTitle}
              placeholder={labels.noteTitle}
              on:input={onTitleInput}
            />
            <div class="note-head-status">
              {#if currentMode === "sv"}
                <span class="mode-chip">{labels.large}</span>
              {/if}
              {#if securityTotal > 0}
                <details class="shield-chip" title={securityDetails}>
                  <summary>
                    <Icon name="shield" size={12} />
                    <span>{securityTotal} {labels.unsafeRemoved}</span>
                  </summary>
                  <p>{securityDetails}</p>
                </details>
              {/if}
              <span class="save-pill" class:dirty class:saving class:error={Boolean(saveError)} aria-live="polite">
                {#if saving}
                  <span class="status-dot pulse"></span>
                  <span>{labels.saving}</span>
                {:else if dirty && saveError}
                  <Icon name="alert" size={12} />
                  <span>{labels.saveFailed}</span>
                {:else if dirty}
                  <span class="status-dot amber"></span>
                  <span>{labels.unsaved}</span>
                {:else}
                  <Icon name="check" size={12} />
                  <span>{labels.saved}</span>
                {/if}
              </span>
              <button
                type="button"
                class="btn-ghost icon-square danger"
                title={labels.delete}
                aria-label={labels.delete}
                on:click={() => currentNote && requestDeleteNote(currentNote)}
              >
                <Icon name="trash" size={14} />
              </button>
            </div>
          </div>

          <div class="note-meta">
            <label class="group-select-pill">
              <Icon name="folder" size={12} />
              <select
                aria-label={labels.groupPath}
                value={currentNote.groupId}
                on:change={onGroupChange}
              >
                <option value="">{labels.rootVault}</option>
                {#each groups as group (group.id)}
                  <option value={group.id}>{group.path}</option>
                {/each}
              </select>
            </label>

            <span class="meta-divider" aria-hidden="true"></span>

            <div class="hosts-strip">
              {#each hostLinksDraft as link (link.hostId)}
                <HostChip
                  hostId={link.hostId}
                  label={displayHostLabel(link, hostsById)}
                  detail={formatHostAddress(hostsById.get(link.hostId))}
                  active={activeHostId === link.hostId}
                  connecting={connectingHostId === link.hostId}
                  removable
                  openTitle={labels.openHost}
                  unlinkTitle={labels.unlinkHost}
                  onConnect={connectHost}
                  onUnlink={unlinkHostFromCurrentNote}
                />
              {/each}
              {#each currentNoteInheritedHosts as link (link.hostId)}
                <HostChip
                  hostId={link.hostId}
                  label={displayHostLabel(link, hostsById)}
                  detail={formatHostAddress(hostsById.get(link.hostId))}
                  inheritedFrom={labels.viaGroup(link.sourceGroupPath)}
                  active={activeHostId === link.hostId}
                  connecting={connectingHostId === link.hostId}
                  openTitle={labels.openHost}
                  onConnect={connectHost}
                />
              {/each}
              <button
                type="button"
                class="link-chip-btn"
                disabled={pickingHost}
                on:click={linkHostToCurrentNote}
              >
                <Icon name="link" size={12} />
                <span>{labels.linkHost}</span>
              </button>
            </div>
          </div>
        </header>

        {#if conflict || saveError || externallyChanged}
          <div class="save-banner" role="status">
            <Icon name="alert" size={14} />
            {#if conflict}
              <span>{saveError || labels.external}</span>
              <button type="button" class="banner-btn" on:click={reloadCurrent}>{labels.reload}</button>
              <button type="button" class="banner-btn primary" on:click={overwriteConflict}>{labels.overwrite}</button>
            {:else if externallyChanged}
              <span>{labels.external}</span>
              <button type="button" class="banner-btn" on:click={reloadCurrent}>{labels.reload}</button>
            {:else}
              <span>{saveError || labels.saveFailed}</span>
              <button type="button" class="banner-btn" on:click={() => flushSave(true)}>{labels.retry}</button>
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
                lang={languageCodeFor(locale)}
                onInput={onEditorInput}
                onBlur={() => void flushSave()}
                onError={(msg: string) => (editorLoadError = msg)}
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
              <button type="button" class="btn-ghost" on:click={reloadCurrent}>{labels.retry}</button>
            </div>
          {:else}
            <p class="loading" role="status">{labels.loadingEditor}</p>
          {/if}
        </section>
      {:else}
        <div class="welcome">
          <div class="welcome-card">
            <div class="welcome-icon"><Icon name="notes" size={30} /></div>
            <h2>{labels.notes}</h2>
            <p>{labels.welcomeSubtitle}</p>
            <div class="welcome-actions">
              <button
                type="button"
                class="btn-accent"
                on:click={() => openNewNoteDialog()}
              >
                <Icon name="plus" size={15} />
                <span>{labels.newNote}</span>
              </button>
              <button
                type="button"
                class="btn-ghost"
                on:click={() => openGroupDialog("new-group")}
              >
                <Icon name="folder-plus" size={15} />
                <span>{labels.newGroup}</span>
              </button>
            </div>
          </div>
        </div>
      {/if}
    </main>
  {/if}
</div>

{#if toastMessage}
  <div class="toast" class:success={toastTone === "success"} class:error={toastTone === "error"} role="status" aria-live="polite">
    {#if toastTone === "success"}
      <Icon name="check" size={14} />
    {:else if toastTone === "error"}
      <Icon name="alert" size={14} />
    {:else}
      <Icon name="server" size={14} />
    {/if}
    <span>{toastMessage}</span>
  </div>
{/if}

{#if dialogKind}
  <div
    class="dialog-backdrop"
    role="presentation"
    on:mousedown={(event) => {
      if (event.target === event.currentTarget) dialogKind = "";
    }}
  >
    <form class="dialog" on:submit={submitDialog}>
      <h2>
        {dialogKind === "new-note"
          ? labels.newNote
          : dialogKind === "new-group"
            ? labels.newGroup
            : labels.rename}
      </h2>

      <label class="field">
        <span>{dialogKind === "new-note" ? labels.title : labels.groupPath}</span>
        <input
          use:focusOnMount
          bind:value={dialogValue}
          placeholder={dialogKind === "new-note" ? labels.noteTitle : labels.groupPathPlaceholder}
          autocomplete="off"
        />
      </label>

      {#if dialogKind === "new-note"}
        <label class="field">
          <span>{labels.groupSelectLabel}</span>
          <select bind:value={dialogGroupId}>
            <option value="">{labels.rootVault}</option>
            {#each groups as group (group.id)}
              <option value={group.id}>{group.path}</option>
            {/each}
          </select>
        </label>

        {#if dialogLinkHost}
          <label class="checkbox-field">
            <input type="checkbox" bind:checked={dialogIncludeHost} />
            <Icon name="server" size={13} />
            <span>{labels.includeCurrentHost(dialogLinkHost.label)}</span>
          </label>
        {/if}
      {/if}

      {#if dialogError}
        <p class="dialog-error" role="alert">{dialogError}</p>
      {/if}

      <div class="dialog-actions">
        <button type="button" class="btn-ghost" on:click={() => (dialogKind = "")}>
          {labels.cancel}
        </button>
        <button class="btn-accent" type="submit">
          {dialogKind === "rename-group" ? labels.save : labels.create}
        </button>
      </div>
    </form>
  </div>
{/if}

{#if confirmState}
  <div
    class="dialog-backdrop"
    role="presentation"
    on:mousedown={(event) => {
      if (event.target === event.currentTarget) confirmState = null;
    }}
  >
    <section class="dialog confirm-dialog" role="alertdialog" aria-modal="true">
      <h2>{labels.confirmDelete}</h2>
      <p class="confirm-body">
        {confirmState.kind === "delete-note"
          ? labels.deleteNotePrompt(confirmState.note.title || labels.untitled)
          : labels.deleteGroupPrompt(confirmState.group.path)}
      </p>
      <div class="dialog-actions">
        <button type="button" class="btn-ghost" on:click={() => (confirmState = null)}>
          {labels.cancel}
        </button>
        <button type="button" class="btn-danger" on:click={executeConfirm}>
          {labels.delete}
        </button>
      </div>
    </section>
  </div>
{/if}

{#if licenseOpen}
  <div
    class="dialog-backdrop"
    role="presentation"
    on:mousedown={(event) => {
      if (event.target === event.currentTarget) licenseOpen = false;
    }}
  >
    <section class="dialog license-dialog" aria-label={labels.licenses}>
      <div class="license-head">
        <h2>{labels.licenses}</h2>
        <button type="button" class="btn-ghost" on:click={() => (licenseOpen = false)}>
          {labels.close}
        </button>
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
    font-family: var(--natcatty-font-family, ui-sans-serif, system-ui, -apple-system, sans-serif);
    font-size: 13.5px;
    color-scheme: light dark;
    -webkit-font-smoothing: antialiased;
  }

  :global(*::-webkit-scrollbar) {
    width: 6px;
    height: 6px;
  }

  :global(*::-webkit-scrollbar-track) {
    background: transparent;
  }

  :global(*::-webkit-scrollbar-thumb) {
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 16%, transparent);
    border-radius: 999px;
  }

  :global(*::-webkit-scrollbar-thumb:hover) {
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 28%, transparent);
  }

  button,
  input,
  select {
    font: inherit;
  }

  input:focus-visible,
  select:focus-visible,
  button:focus-visible {
    outline: 2px solid var(--natcatty-accent, #2563eb);
    outline-offset: 1px;
  }

  /* ---- Core Surface Variables & Workspace Grid ---- */
  .workspace {
    --surface-rail: color-mix(in srgb, var(--natcatty-foreground, #20242a) 3%, var(--natcatty-background, #fff));
    --surface-list: color-mix(in srgb, var(--natcatty-foreground, #20242a) 1.5%, var(--natcatty-background, #fff));
    --surface-input: color-mix(in srgb, var(--natcatty-foreground, #20242a) 5%, var(--natcatty-background, #fff));
    --border-subtle: color-mix(in srgb, var(--natcatty-border, #d7dce2) 72%, transparent);
    --accent: var(--natcatty-accent, #2563eb);
    --muted: var(--natcatty-muted, #68727f);

    display: grid;
    width: 100%;
    height: 100%;
    background: var(--natcatty-background, #fff);
  }

  .workspace.three-pane {
    grid-template-columns: 232px 272px minmax(0, 1fr);
  }

  .workspace.two-pane {
    grid-template-columns: 278px minmax(0, 1fr);
  }

  .workspace.sidebar-mode {
    grid-template-columns: minmax(0, 1fr);
  }

  /* ---- Shared Buttons ---- */
  .btn-accent {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 5px;
    border: 1px solid var(--accent);
    background: var(--accent);
    color: #fff;
    border-radius: 8px;
    padding: 6px 11px;
    font-size: 12.5px;
    font-weight: 550;
    cursor: pointer;
    transition: filter 120ms ease, opacity 120ms ease;
  }

  .btn-accent:hover:not(:disabled) {
    filter: brightness(1.08);
  }

  .btn-accent:disabled {
    opacity: 0.55;
    cursor: default;
  }

  .btn-ghost {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 5px;
    border: 1px solid var(--border-subtle);
    background: transparent;
    color: var(--natcatty-foreground, #20242a);
    border-radius: 8px;
    padding: 6px 11px;
    font-size: 12.5px;
    font-weight: 500;
    cursor: pointer;
    transition: background 120ms ease, border-color 120ms ease, color 120ms ease;
  }

  .btn-ghost:hover:not(:disabled) {
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 7%, transparent);
  }

  .btn-ghost.danger:hover:not(:disabled) {
    color: #dc2626;
    border-color: color-mix(in srgb, #dc2626 35%, transparent);
    background: color-mix(in srgb, #dc2626 10%, transparent);
  }

  .btn-danger {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 5px;
    border: 1px solid #dc2626;
    background: #dc2626;
    color: #fff;
    border-radius: 8px;
    padding: 6px 12px;
    font-size: 12.5px;
    font-weight: 550;
    cursor: pointer;
  }

  .btn-danger:hover {
    filter: brightness(1.08);
  }

  .icon-square {
    width: 30px;
    height: 30px;
    padding: 0;
    flex-shrink: 0;
  }

  .compact-btn {
    padding: 5px 9px;
    font-size: 12px;
  }

  /* ---- Search Box ---- */
  .search-wrap {
    position: relative;
    display: flex;
    align-items: center;
    flex: 1;
    min-width: 0;
  }

  .search-icon {
    position: absolute;
    left: 9px;
    display: inline-flex;
    color: var(--muted);
    pointer-events: none;
  }

  .search-input {
    width: 100%;
    height: 30px;
    padding: 0 28px 0 30px;
    border: 1px solid var(--border-subtle);
    border-radius: 8px;
    background: var(--surface-input);
    color: var(--natcatty-foreground, #20242a);
    font-size: 12.5px;
    transition: border-color 120ms ease, background 120ms ease;
  }

  .search-input::placeholder {
    color: var(--muted);
  }

  .search-input:focus {
    outline: none;
    border-color: var(--accent);
    background: var(--natcatty-background, #fff);
  }

  .search-input::-webkit-search-cancel-button {
    display: none;
  }

  .search-clear {
    position: absolute;
    right: 6px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 18px;
    height: 18px;
    padding: 0;
    border: 0;
    border-radius: 999px;
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 10%, transparent);
    color: var(--muted);
    cursor: pointer;
  }

  .search-clear:hover {
    color: var(--natcatty-foreground, #20242a);
  }

  /* ---- Left Navigation Rail (3-pane) ---- */
  .nav-rail {
    display: flex;
    flex-direction: column;
    min-width: 0;
    min-height: 0;
    background: var(--surface-rail);
    border-right: 1px solid var(--border-subtle);
  }

  .rail-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 12px 12px 8px;
    gap: 8px;
  }

  .brand {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
  }

  .brand-icon {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 26px;
    height: 26px;
    border-radius: 7px;
    background: color-mix(in srgb, var(--accent) 14%, transparent);
    color: var(--accent);
  }

  .brand h1 {
    margin: 0;
    font-size: 15px;
    font-weight: 650;
    letter-spacing: -0.01em;
  }

  .rail-scroll {
    flex: 1;
    min-height: 0;
    overflow: auto;
    padding: 4px 8px 12px;
  }

  .rail-section {
    margin-bottom: 14px;
  }

  .rail-section-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 4px 8px;
    font-size: 11px;
    font-weight: 600;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    color: var(--muted);
  }

  .section-add-btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 20px;
    height: 20px;
    padding: 0;
    border: 0;
    border-radius: 5px;
    background: transparent;
    color: var(--muted);
    cursor: pointer;
  }

  .section-add-btn:hover {
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 8%, transparent);
    color: var(--natcatty-foreground, #20242a);
  }

  .rail-item {
    display: flex;
    align-items: center;
    gap: 8px;
    width: 100%;
    padding: 6px 9px;
    border: 0;
    border-radius: 7px;
    background: transparent;
    color: var(--natcatty-foreground, #20242a);
    font-size: 13px;
    font-weight: 500;
    text-align: left;
    cursor: pointer;
    transition: background 110ms ease;
  }

  .rail-item:hover {
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 6%, transparent);
  }

  .rail-item.active {
    background: color-mix(in srgb, var(--accent) 13%, transparent);
    color: var(--accent);
  }

  .rail-item-label {
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .rail-count {
    font-size: 11px;
    color: var(--muted);
    padding: 1px 6px;
    border-radius: 999px;
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 6%, transparent);
  }

  .rail-empty {
    margin: 4px 8px;
    font-size: 12px;
    color: var(--muted);
  }

  .rail-host-row {
    display: flex;
    align-items: center;
    gap: 2px;
    border-radius: 7px;
    padding-right: 4px;
    transition: background 110ms ease;
  }

  .rail-host-row:hover {
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 6%, transparent);
  }

  .rail-host-row.active {
    background: color-mix(in srgb, var(--accent) 13%, transparent);
    color: var(--accent);
  }

  .rail-host-filter {
    display: flex;
    align-items: center;
    gap: 7px;
    flex: 1;
    min-width: 0;
    border: 0;
    background: transparent;
    color: inherit;
    padding: 6px 8px;
    font-size: 12.5px;
    font-weight: 500;
    text-align: left;
    cursor: pointer;
  }

  .rail-host-connect {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 24px;
    height: 24px;
    border: 0;
    border-radius: 6px;
    background: transparent;
    color: var(--muted);
    cursor: pointer;
    flex-shrink: 0;
  }

  .rail-host-connect:hover {
    color: var(--accent);
    background: color-mix(in srgb, var(--accent) 14%, transparent);
  }

  /* ---- Notes List Column (Vault) ---- */
  .list-pane {
    display: flex;
    flex-direction: column;
    min-width: 0;
    min-height: 0;
    background: var(--surface-list);
    border-right: 1px solid var(--border-subtle);
  }

  .list-head {
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 12px 12px 10px;
    border-bottom: 1px solid var(--border-subtle);
  }

  .list-title-row {
    display: flex;
    align-items: center;
    gap: 8px;
    min-width: 0;
  }

  .list-title {
    margin: 0;
    flex: 1;
    min-width: 0;
    font-size: 14.5px;
    font-weight: 650;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .list-head-actions {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    flex-shrink: 0;
  }

  .group-host-bar {
    display: flex;
    flex-direction: column;
    gap: 6px;
    padding: 8px 9px;
    border-radius: 8px;
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 4%, transparent);
    border: 1px solid var(--border-subtle);
  }

  .group-host-bar.compact {
    margin: 0 10px 8px;
  }

  .group-host-bar-top {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px;
  }

  .group-path-crumb {
    font-size: 11.5px;
    color: var(--muted);
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .group-bar-btns {
    display: inline-flex;
    gap: 2px;
  }

  .icon-tiny {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 22px;
    height: 22px;
    padding: 0;
    border: 0;
    border-radius: 5px;
    background: transparent;
    color: var(--muted);
    cursor: pointer;
  }

  .icon-tiny:hover {
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 9%, transparent);
    color: var(--natcatty-foreground, #20242a);
  }

  .icon-tiny.danger:hover {
    color: #dc2626;
  }

  .group-host-chips {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 5px;
  }

  .host-filter-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 8px 10px;
    border-radius: 8px;
    border: 1px solid color-mix(in srgb, var(--accent) 30%, var(--border-subtle));
    background: color-mix(in srgb, var(--accent) 7%, transparent);
  }

  .host-filter-info {
    display: flex;
    align-items: center;
    gap: 7px;
    min-width: 0;
  }

  .host-filter-text {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }

  .host-filter-text strong,
  .host-filter-text small {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .host-filter-text strong {
    font-size: 12.5px;
  }

  .host-filter-text small {
    font-size: 11px;
    color: var(--muted);
  }

  .note-list {
    flex: 1;
    min-height: 0;
    overflow: auto;
    padding: 8px;
  }

  .load-more {
    width: 100%;
    margin-top: 6px;
    padding: 7px 10px;
    border: 1px solid var(--border-subtle);
    border-radius: 8px;
    background: transparent;
    color: var(--muted);
    cursor: pointer;
  }

  .load-more:hover:not(:disabled) {
    border-color: var(--accent);
    color: var(--accent);
  }

  /* ---- Terminal Sidebar Mode ---- */
  .sidebar-stack {
    display: flex;
    flex-direction: column;
    min-width: 0;
    min-height: 0;
    height: 100%;
    background: var(--surface-list);
  }

  .compact-top {
    display: flex;
    align-items: center;
    gap: 6px;
    padding: 10px 10px 8px;
    border-bottom: 1px solid var(--border-subtle);
  }

  .sidebar-scroll {
    flex: 1;
    min-height: 0;
    overflow: auto;
    display: flex;
    flex-direction: column;
  }

  .current-host-card {
    margin: 10px 10px 6px;
    padding: 9px;
    border-radius: 10px;
    border: 1px solid color-mix(in srgb, var(--accent) 32%, var(--border-subtle));
    background: color-mix(in srgb, var(--accent) 7%, var(--natcatty-background, #fff));
  }

  .current-host-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 6px;
    margin-bottom: 7px;
  }

  .current-host-title {
    display: flex;
    align-items: center;
    gap: 6px;
    min-width: 0;
    color: var(--accent);
    font-size: 12.5px;
    font-weight: 650;
  }

  .host-dot {
    width: 7px;
    height: 7px;
    border-radius: 50%;
    background: #16a34a;
    flex-shrink: 0;
  }

  .current-host-name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .mini-accent-btn {
    display: inline-flex;
    align-items: center;
    gap: 3px;
    border: 0;
    border-radius: 6px;
    padding: 4px 8px;
    background: var(--accent);
    color: #fff;
    font-size: 11.5px;
    font-weight: 550;
    cursor: pointer;
    flex-shrink: 0;
  }

  .mini-accent-btn:hover {
    filter: brightness(1.08);
  }

  .host-groups-row {
    display: flex;
    flex-wrap: wrap;
    gap: 4px;
    margin-bottom: 6px;
  }

  .mini-group-chip {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    padding: 2px 7px;
    border: 1px solid var(--border-subtle);
    border-radius: 6px;
    background: var(--natcatty-background, #fff);
    color: var(--natcatty-foreground, #20242a);
    font-size: 11px;
    cursor: pointer;
  }

  .mini-group-chip.active {
    border-color: var(--accent);
    color: var(--accent);
  }

  .current-host-notes {
    margin: 0 -4px;
  }

  .current-host-empty {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    font-size: 12px;
    color: var(--muted);
    padding: 2px 0;
  }

  .text-link-btn {
    border: 0;
    background: transparent;
    color: var(--accent);
    font-size: 12px;
    font-weight: 550;
    padding: 2px 4px;
    cursor: pointer;
    white-space: nowrap;
  }

  .text-link-btn:hover {
    text-decoration: underline;
  }

  .pill-strip {
    display: flex;
    align-items: center;
    gap: 5px;
    padding: 8px 10px 4px;
    overflow-x: auto;
    flex-shrink: 0;
  }

  .filter-pill {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    flex-shrink: 0;
    padding: 4px 9px;
    border-radius: 999px;
    border: 1px solid var(--border-subtle);
    background: transparent;
    color: var(--muted);
    font-size: 12px;
    font-weight: 500;
    cursor: pointer;
    transition: background 110ms ease, color 110ms ease, border-color 110ms ease;
  }

  .filter-pill:hover {
    color: var(--natcatty-foreground, #20242a);
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 5%, transparent);
  }

  .filter-pill.active {
    border-color: color-mix(in srgb, var(--accent) 45%, transparent);
    background: color-mix(in srgb, var(--accent) 13%, transparent);
    color: var(--accent);
  }

  .pill-count {
    font-size: 10.5px;
    opacity: 0.78;
  }

  .pill-host-dot {
    width: 5px;
    height: 5px;
    border-radius: 50%;
    background: var(--accent);
  }

  .sidebar-group-drawer {
    margin: 4px 10px 6px;
    padding: 6px;
    border-radius: 9px;
    border: 1px solid var(--border-subtle);
    background: var(--natcatty-background, #fff);
    max-height: 200px;
    overflow: auto;
  }

  .sidebar-editor-nav {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 7px 10px;
    border-bottom: 1px solid var(--border-subtle);
    background: var(--surface-rail);
  }

  .back-btn {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    border: 0;
    border-radius: 7px;
    padding: 5px 8px;
    background: transparent;
    color: var(--natcatty-foreground, #20242a);
    font-size: 12.5px;
    font-weight: 550;
    cursor: pointer;
  }

  .back-btn:hover {
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 7%, transparent);
  }

  .nav-right {
    display: inline-flex;
    align-items: center;
    gap: 6px;
  }

  .sidebar-foot {
    padding: 6px 10px;
    border-top: 1px solid var(--border-subtle);
  }

  .foot-link {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    border: 0;
    background: transparent;
    color: var(--muted);
    font-size: 11.5px;
    padding: 4px 6px;
    border-radius: 6px;
    cursor: pointer;
  }

  .foot-link:hover {
    color: var(--natcatty-foreground, #20242a);
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 5%, transparent);
  }

  /* ---- Main Editor Panel ---- */
  .main-panel {
    display: flex;
    flex-direction: column;
    min-width: 0;
    min-height: 0;
    background: var(--natcatty-background, #fff);
  }

  .note-head {
    padding: 16px 26px 12px;
    border-bottom: 1px solid var(--border-subtle);
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .note-head.compact {
    padding: 10px 14px 9px;
    gap: 7px;
  }

  .note-head-top {
    display: flex;
    align-items: center;
    gap: 12px;
    min-width: 0;
  }

  .title {
    flex: 1;
    min-width: 0;
    width: 100%;
    border: 0;
    background: transparent;
    color: var(--natcatty-foreground, #20242a);
    padding: 2px 0;
    font-size: 22px;
    font-weight: 700;
    letter-spacing: -0.02em;
  }

  .compact .title {
    font-size: 18px;
  }

  .title::placeholder {
    color: color-mix(in srgb, var(--muted) 65%, transparent);
  }

  .title:focus {
    outline: none;
  }

  .note-head-status {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    flex-shrink: 0;
  }

  .note-meta {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 7px;
    color: var(--muted);
    font-size: 12px;
  }

  .group-select-pill {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 3px 8px;
    border-radius: 7px;
    border: 1px solid var(--border-subtle);
    background: var(--surface-input);
    color: var(--natcatty-foreground, #20242a);
    font-size: 12px;
  }

  .group-select-pill select {
    border: 0;
    background: transparent;
    color: inherit;
    padding: 0 2px;
    cursor: pointer;
    max-width: 160px;
  }

  .group-select-pill select:focus {
    outline: none;
  }

  .meta-divider {
    width: 1px;
    height: 16px;
    background: var(--border-subtle);
  }

  .hosts-strip {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 6px;
    flex: 1;
    min-width: 0;
  }

  .link-chip-btn {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    padding: 4px 8px;
    border-radius: 999px;
    border: 1px dashed var(--border-subtle);
    background: transparent;
    color: var(--muted);
    font-size: 11.5px;
    font-weight: 500;
    cursor: pointer;
    transition: border-color 110ms ease, color 110ms ease, background 110ms ease;
  }

  .link-chip-btn:hover:not(:disabled) {
    border-color: var(--accent);
    color: var(--accent);
    background: color-mix(in srgb, var(--accent) 8%, transparent);
  }

  .link-chip-btn.highlight {
    border-style: solid;
    border-color: color-mix(in srgb, var(--accent) 45%, transparent);
    background: color-mix(in srgb, var(--accent) 10%, transparent);
    color: var(--accent);
  }

  .save-pill {
    display: inline-flex;
    align-items: center;
    gap: 5px;
    padding: 3px 8px;
    border-radius: 999px;
    font-size: 11.5px;
    color: var(--muted);
    background: color-mix(in srgb, var(--natcatty-foreground, #20242a) 5%, transparent);
  }

  .save-pill.error {
    color: #dc2626;
    background: color-mix(in srgb, #dc2626 11%, transparent);
  }

  .status-dot {
    width: 6px;
    height: 6px;
    border-radius: 50%;
    background: var(--accent);
  }

  .status-dot.amber {
    background: #d97706;
  }

  .status-dot.pulse {
    animation: nc-pulse 1s ease-in-out infinite;
  }

  @keyframes nc-pulse {
    0%, 100% { opacity: 0.35; }
    50% { opacity: 1; }
  }

  .mode-chip {
    border: 1px solid var(--border-subtle);
    border-radius: 999px;
    padding: 2px 8px;
    font-size: 11px;
    color: var(--muted);
  }

  .shield-chip {
    position: relative;
    border: 1px solid var(--border-subtle);
    border-radius: 999px;
    padding: 2px 8px;
    font-size: 11px;
  }

  .shield-chip summary {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    cursor: pointer;
    list-style: none;
  }

  .shield-chip p {
    position: absolute;
    z-index: 10;
    top: calc(100% + 6px);
    right: 0;
    width: max-content;
    max-width: 300px;
    margin: 0;
    padding: 8px 10px;
    border: 1px solid var(--border-subtle);
    border-radius: 8px;
    background: var(--natcatty-background, #fff);
    color: var(--natcatty-foreground, #20242a);
    box-shadow: 0 10px 28px rgb(0 0 0 / 16%);
  }

  /* ---- Banners ---- */
  .save-banner,
  .error-banner {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 8px 16px;
    font-size: 12.5px;
    background: color-mix(in srgb, var(--accent) 10%, var(--natcatty-background, #fff));
    border-bottom: 1px solid var(--border-subtle);
  }

  .error-banner {
    background: color-mix(in srgb, #dc2626 10%, var(--natcatty-background, #fff));
    color: #dc2626;
  }

  .save-banner span,
  .error-banner span {
    flex: 1;
    min-width: 0;
  }

  .banner-btn {
    border: 1px solid var(--border-subtle);
    background: var(--natcatty-background, #fff);
    color: var(--natcatty-foreground, #20242a);
    border-radius: 6px;
    padding: 4px 9px;
    font-size: 12px;
    cursor: pointer;
  }

  .banner-btn.primary {
    border-color: var(--accent);
    background: var(--accent);
    color: #fff;
  }

  /* ---- Editor & Empty / Welcome ---- */
  .editor-frame {
    min-height: 0;
    flex: 1;
  }

  .editor-status,
  .editor-frame > .loading {
    display: grid;
    height: 100%;
    margin: 0;
    place-content: center;
    justify-items: center;
    gap: 10px;
    color: var(--muted);
  }

  .empty-state {
    display: flex;
    flex-direction: column;
    align-items: center;
    justify-content: center;
    text-align: center;
    gap: 10px;
    padding: 36px 16px;
    color: var(--muted);
  }

  .empty-state.compact {
    padding: 24px 12px;
  }

  .empty-state p {
    margin: 0;
    font-size: 12.5px;
  }

  .welcome {
    display: grid;
    height: 100%;
    place-items: center;
    padding: 24px;
  }

  .welcome-card {
    display: flex;
    flex-direction: column;
    align-items: center;
    text-align: center;
    max-width: 340px;
    gap: 10px;
  }

  .welcome-icon {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 56px;
    height: 56px;
    border-radius: 16px;
    background: color-mix(in srgb, var(--accent) 12%, transparent);
    color: var(--accent);
    margin-bottom: 4px;
  }

  .welcome-card h2 {
    margin: 0;
    font-size: 20px;
    font-weight: 650;
  }

  .welcome-card p {
    margin: 0;
    font-size: 13px;
    line-height: 1.55;
    color: var(--muted);
  }

  .welcome-actions {
    display: flex;
    gap: 8px;
    margin-top: 8px;
  }

  /* ---- Toast ---- */
  .toast {
    position: fixed;
    right: 16px;
    bottom: 16px;
    z-index: 120;
    display: inline-flex;
    align-items: center;
    gap: 7px;
    max-width: min(360px, calc(100vw - 32px));
    padding: 9px 13px;
    border-radius: 10px;
    border: 1px solid var(--natcatty-border, #d7dce2);
    background: var(--natcatty-background, #fff);
    color: var(--natcatty-foreground, #20242a);
    font-size: 12.5px;
    font-weight: 500;
    box-shadow: 0 12px 32px rgb(0 0 0 / 18%);
  }

  .toast.success {
    border-color: color-mix(in srgb, #16a34a 45%, transparent);
    color: #15803d;
  }

  .toast.error {
    border-color: color-mix(in srgb, #dc2626 45%, transparent);
    color: #dc2626;
  }

  /* ---- Modals ---- */
  .dialog-backdrop {
    position: fixed;
    z-index: 100;
    inset: 0;
    display: grid;
    place-items: center;
    background: rgb(0 0 0 / 34%);
    backdrop-filter: blur(2px);
  }

  .dialog {
    width: min(420px, calc(100vw - 28px));
    padding: 20px;
    border: 1px solid var(--natcatty-border, #d7dce2);
    border-radius: 14px;
    background: var(--natcatty-background, #fff);
    color: var(--natcatty-foreground, #20242a);
    box-shadow: 0 20px 60px rgb(0 0 0 / 28%);
    display: flex;
    flex-direction: column;
    gap: 12px;
  }

  .dialog h2 {
    margin: 0;
    font-size: 17px;
    font-weight: 650;
  }

  .field {
    display: grid;
    gap: 5px;
    font-size: 12.5px;
  }

  .field span {
    color: var(--natcatty-muted, #68727f);
    font-weight: 500;
  }

  .field input,
  .field select {
    width: 100%;
    padding: 8px 10px;
    border: 1px solid var(--natcatty-border, #d7dce2);
    border-radius: 8px;
    background: transparent;
    color: inherit;
  }

  .field input:focus,
  .field select:focus {
    outline: none;
    border-color: var(--natcatty-accent, #2563eb);
  }

  .checkbox-field {
    display: flex;
    align-items: center;
    gap: 7px;
    padding: 8px 10px;
    border-radius: 8px;
    border: 1px solid color-mix(in srgb, var(--natcatty-accent, #2563eb) 28%, var(--natcatty-border, #d7dce2));
    background: color-mix(in srgb, var(--natcatty-accent, #2563eb) 7%, transparent);
    font-size: 12.5px;
    cursor: pointer;
  }

  .confirm-body {
    margin: 0;
    font-size: 13px;
    line-height: 1.5;
    color: var(--natcatty-muted, #68727f);
  }

  .dialog-actions {
    display: flex;
    justify-content: flex-end;
    gap: 8px;
    margin-top: 4px;
  }

  .dialog-error {
    margin: 0;
    font-size: 12px;
    color: #dc2626;
  }

  .license-dialog {
    width: min(860px, calc(100vw - 32px));
    height: min(760px, calc(100vh - 32px));
  }

  .license-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
  }

  .license-dialog pre {
    min-height: 0;
    overflow: auto;
    flex: 1;
    margin: 0;
    white-space: pre-wrap;
    font-size: 12px;
    line-height: 1.5;
  }

  @media (prefers-reduced-motion: reduce) {
    * {
      scroll-behavior: auto !important;
      animation-duration: 0.01ms !important;
      transition-duration: 0.01ms !important;
    }
  }

  [data-theme="dark"] {
    color-scheme: dark;
  }
</style>
