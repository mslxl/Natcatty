export interface Labels {
  notes: string;
  allNotes: string;
  unfiled: string;
  search: string;
  clearSearch: string;
  newNote: string;
  newNoteShort: string;
  newGroup: string;
  groups: string;
  noGroups: string;
  linkedHosts: string;
  allGroups: string;
  loadMore: string;
  noNotes: string;
  noNotesHint: string;
  noMatchingNotes: string;
  title: string;
  untitled: string;
  rename: string;
  delete: string;
  retry: string;
  reload: string;
  overwrite: string;
  saving: string;
  saved: string;
  unsaved: string;
  saveFailed: string;
  loadingEditor: string;
  external: string;
  large: string;
  noteTitle: string;
  groupPath: string;
  groupPathPlaceholder: string;
  create: string;
  save: string;
  cancel: string;
  confirmDelete: string;
  deleteNotePrompt: (title: string) => string;
  deleteGroupPrompt: (path: string) => string;
  groupChanged: string;
  licenses: string;
  unsafeRemoved: string;
  unsafeDetails: string;
  unsafeAttributes: string;
  unsafeImages: string;
  unsafeRequests: string;
  linkHost: string;
  unlinkHost: string;
  openHost: string;
  connectingHost: (label: string) => string;
  openedHost: (label: string) => string;
  linkedHost: (label: string) => string;
  linkCurrentHost: (label: string) => string;
  currentHostSection: string;
  noNotesForHost: string;
  newNoteForHost: string;
  viaGroup: (path: string) => string;
  backToNotes: string;
  toggleSidebar: string;
  welcomeSubtitle: string;
  linkHostToGroup: string;
  newNoteInGroup: string;
  includeCurrentHost: (label: string) => string;
  groupSelectLabel: string;
  rootVault: string;
  hostPermissionDenied: string;
  hostNotFound: string;
  manageGroups: string;
  close: string;
}

export function getLabels(currentLocale: string): Labels {
  if (currentLocale.toLowerCase().startsWith("zh")) {
    return {
      notes: "笔记",
      allNotes: "全部笔记",
      unfiled: "未分组",
      search: "搜索笔记…",
      clearSearch: "清除搜索",
      newNote: "新建笔记",
      newNoteShort: "新建",
      newGroup: "新建分组",
      groups: "分组",
      noGroups: "暂无分组",
      linkedHosts: "关联主机",
      allGroups: "全部分组",
      loadMore: "加载更多",
      noNotes: "还没有笔记",
      noNotesHint: "记录运维手册、排障步骤或常用命令，并可与主机关联以便一键打开。",
      noMatchingNotes: "没有匹配的笔记",
      title: "标题",
      untitled: "无标题笔记",
      rename: "重命名",
      delete: "删除",
      retry: "重试",
      reload: "重新载入",
      overwrite: "覆盖外部更改",
      saving: "正在保存…",
      saved: "已保存",
      unsaved: "未保存",
      saveFailed: "保存失败",
      loadingEditor: "正在加载编辑器…",
      external: "此笔记已在别处更改。",
      large: "源码模式",
      noteTitle: "输入笔记标题…",
      groupPath: "分组路径",
      groupPathPlaceholder: "例如：ops/production",
      create: "创建",
      save: "保存",
      cancel: "取消",
      confirmDelete: "确认删除",
      deleteNotePrompt: (title) => `确定要删除笔记「${title}」吗？此操作无法撤销。`,
      deleteGroupPrompt: (path) => `确定要删除分组「${path}」吗？组内笔记将移回根目录。`,
      groupChanged: "请输入有效的名称或路径。",
      licenses: "第三方许可证",
      unsafeRemoved: "项不安全内容已移除",
      unsafeDetails: "已移除元素",
      unsafeAttributes: "已移除属性",
      unsafeImages: "已阻止图片",
      unsafeRequests: "已阻止请求",
      linkHost: "关联主机",
      unlinkHost: "取消关联",
      openHost: "打开主机终端",
      connectingHost: (label) => `正在连接 ${label}…`,
      openedHost: (label) => `已打开主机「${label}」`,
      linkedHost: (label) => `已关联主机「${label}」`,
      linkCurrentHost: (label) => `关联当前主机 (${label})`,
      currentHostSection: "当前主机关联",
      noNotesForHost: "尚未关联此主机的笔记",
      newNoteForHost: "为此主机新建笔记",
      viaGroup: (path) => `继承自分组 ${path}`,
      backToNotes: "笔记",
      toggleSidebar: "切换导航栏",
      welcomeSubtitle: "选择左侧笔记开始阅读或编辑，或新建一篇并与主机关联。",
      linkHostToGroup: "为此分组关联主机",
      newNoteInGroup: "在此分组新建笔记",
      includeCurrentHost: (label) => `同时关联当前主机（${label}）`,
      groupSelectLabel: "所属分组",
      rootVault: "根目录",
      hostPermissionDenied: "已取消或未授权主机访问",
      hostNotFound: "该主机在 Vault 中已不存在",
      manageGroups: "管理分组",
      close: "关闭",
    };
  }
  return {
    notes: "Notes",
    allNotes: "All Notes",
    unfiled: "Unfiled",
    search: "Search notes…",
    clearSearch: "Clear search",
    newNote: "New Note",
    newNoteShort: "New",
    newGroup: "New Group",
    groups: "Groups",
    noGroups: "No groups yet",
    linkedHosts: "Linked Hosts",
    allGroups: "All groups",
    loadMore: "Load more",
    noNotes: "No notes yet",
    noNotesHint: "Capture runbooks, troubleshooting steps, or commands and link them to Hosts for one-click access.",
    noMatchingNotes: "No matching notes",
    title: "Title",
    untitled: "Untitled",
    rename: "Rename",
    delete: "Delete",
    retry: "Retry",
    reload: "Reload",
    overwrite: "Overwrite external change",
    saving: "Saving…",
    saved: "Saved",
    unsaved: "Unsaved",
    saveFailed: "Save failed",
    loadingEditor: "Loading editor…",
    external: "This Note changed elsewhere.",
    large: "Source mode",
    noteTitle: "Note title…",
    groupPath: "Group path",
    groupPathPlaceholder: "e.g. ops/production",
    create: "Create",
    save: "Save",
    cancel: "Cancel",
    confirmDelete: "Delete",
    deleteNotePrompt: (title) => `Delete “${title}”? This action cannot be undone.`,
    deleteGroupPrompt: (path) => `Delete group “${path}”? Its notes will move to the root.`,
    groupChanged: "Please enter a valid name or path.",
    licenses: "Third-Party Licenses",
    unsafeRemoved: "unsafe items removed",
    unsafeDetails: "Removed elements",
    unsafeAttributes: "Removed attributes",
    unsafeImages: "Blocked images",
    unsafeRequests: "Blocked requests",
    linkHost: "Link Host",
    unlinkHost: "Unlink host",
    openHost: "Open host terminal",
    connectingHost: (label) => `Connecting to ${label}…`,
    openedHost: (label) => `Opened “${label}”`,
    linkedHost: (label) => `Linked “${label}”`,
    linkCurrentHost: (label) => `Link ${label}`,
    currentHostSection: "Current Host",
    noNotesForHost: "No notes linked to this Host yet",
    newNoteForHost: "New note for this Host",
    viaGroup: (path) => `Inherited from ${path}`,
    backToNotes: "Notes",
    toggleSidebar: "Toggle navigation",
    welcomeSubtitle: "Select a note to start reading or editing, or create a new one linked to a Host.",
    linkHostToGroup: "Link Host to group",
    newNoteInGroup: "New note in group",
    includeCurrentHost: (label) => `Link to current Host (${label})`,
    groupSelectLabel: "Group",
    rootVault: "Root",
    hostPermissionDenied: "Host access was cancelled or denied",
    hostNotFound: "Host no longer exists in Vault",
    manageGroups: "Manage groups",
    close: "Close",
  };
}

export function formatRelativeTime(iso: string, locale: string): string {
  if (!iso) return "";
  const time = Date.parse(iso);
  if (Number.isNaN(time)) return "";
  const diffSec = Math.round((Date.now() - time) / 1000);
  const isZh = locale.toLowerCase().startsWith("zh");
  if (diffSec < 45) return isZh ? "刚刚" : "Just now";
  const diffMin = Math.round(diffSec / 60);
  if (diffMin < 60) return isZh ? `${diffMin} 分钟前` : `${diffMin}m ago`;
  const diffHr = Math.round(diffMin / 60);
  if (diffHr < 24) return isZh ? `${diffHr} 小时前` : `${diffHr}h ago`;
  const diffDay = Math.round(diffHr / 24);
  if (diffDay < 7) return isZh ? `${diffDay} 天前` : `${diffDay}d ago`;
  const date = new Date(time);
  return date.toLocaleDateString(isZh ? "zh-CN" : "en-US", {
    month: "short",
    day: "numeric",
  });
}

export function languageCodeFor(locale: string): string {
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
