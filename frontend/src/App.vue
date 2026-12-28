<script setup lang="ts">
// LDAP 工作台外壳：布局 + 连接上下文（照 ssh-sftp App.vue 的宿主桥用法）。
// 连接生命周期由宿主驱动（connection/test|connect|disconnect），工作台只持有
// connectionId；所有 ldap/* 调用经 lib/api.ts 注入 connectionId。
// 领域会话拆分在 lib/ 组合式（搜索/条目详情/关联视图/最近条目/反馈），本文件
// 只做编排：宿主桥、弹窗开关、写操作事务。写操作后的详情缓存失效与结果表
// 重放统一由 lib/entryEvents 事件总线驱动（对标 ADS EventRegistry 的最小形态）。
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { X } from "@lucide/vue";
import { DBX_POPOVER, resolveAppearance, type DbxPluginAppearanceInput } from "./lib/appearance";
import { isDbxPluginTheme, onHostThemeChange, themeToAppearance } from "./lib/hostTheme";
import { setWorkbenchLocale, t, workbenchLocale } from "./lib/i18n";
import { getLdapConnectionId, ldapApi, openLogsPanel, setLdapConnectionId, type LdapEntry, type LdapSearchRequest } from "./lib/api";
import { appendOpenTab } from "./lib/openTabs";
import { inferBaseDnFromProfile, pickBaseDnFromRootDse } from "./lib/baseDn";
import { joinRdnAndParent, splitFirstDnRdn } from "./lib/dn";
import { escapeLdapFilterValue } from "./lib/ldapFilter";
import { friendlyLdapError } from "./lib/ldapErrors";
import { decideConnectionRetry } from "./lib/connectionRetry";
import { reopenHostConnection } from "./lib/hostReopen";
import { TRANSPORT_PROBE_TIMEOUT_MS, useTransportWatch } from "./lib/useTransportWatch";
import { writeClipboardText } from "./lib/clipboard";
import { saveTextFile, type SaveTextOutcome } from "./lib/fileSave";
import { serializeEntriesToCsv, serializeEntriesToJson, serializeEntriesToLdifText } from "./lib/ldapExporter";
import { randomUUID } from "./lib/uuid";
import { connectionIdentityText, protocolBadge, serverBadgeLabel, toolbarTint } from "./lib/connectionIdentity";
import { useWorkbenchFeedback } from "./lib/useWorkbenchFeedback";
import { useSearchSession, type SearchFormModel } from "./lib/useSearchSession";
import { useEntryDetail } from "./lib/useEntryDetail";
import { useReferenceTabs } from "./lib/useReferenceTabs";
import { useRecentEntries } from "./lib/useRecentEntries";
import { emitEntryChanged, emitEntryDeleted, emitEntryMoved, onEntryEvent } from "./lib/entryEvents";
import { addBookmark, loadBookmarks, removeBookmark } from "./lib/bookmarks";
import DnTree from "./components/DnTree.vue";
import WorkbenchToolbar from "./components/WorkbenchToolbar.vue";
import SearchForm from "./components/SearchForm.vue";
import ResultTable from "./components/ResultTable.vue";
import EntryEditorDialog from "./components/EntryEditorDialog.vue";
import ImportEntryDialog from "./components/ImportEntryDialog.vue";
import DeleteEntryDialog from "./components/DeleteEntryDialog.vue";
import ModifyDnDialog from "./components/ModifyDnDialog.vue";
import BatchMoveDialog from "./components/BatchMoveDialog.vue";
import BatchModifyDialog from "./components/BatchModifyDialog.vue";
import CompareDialog from "./components/CompareDialog.vue";
import NewEntryWizard from "./components/NewEntryWizard.vue";
import SchemaPanel from "./components/SchemaPanel.vue";
import ConnectionsPanel from "./components/ConnectionsPanel.vue";
import RootDseDialog from "./components/RootDseDialog.vue";
import AuditFeedPanel from "./components/AuditFeedPanel.vue";
import LogPanelView from "./components/LogPanelView.vue";
import { useLdapSchemaCache } from "./lib/schemaCache";
import { deriveDnValuedAttributes } from "./lib/dnAttributes";
import type { LdapSchema } from "./lib/newEntryTemplates";
import { parseAuditEvent, pushAuditItem, type AuditFeedItem } from "./lib/auditFeed";
import { setupTooltipLayer, teardownTooltipLayer } from "./lib/tooltip";
import { useUiIntent, type UiIntentOutcome, type UiIntentSummary } from "../../shared/frontend/uiIntent";
import { applyAppearanceColorVars, subscribeHostEnvironment } from "../../shared/frontend/hostThemeRuntime";

interface ConnectionSummary {
  name?: string;
  host?: string;
  port?: number;
  username?: string;
  color?: string;
  readOnly?: boolean;
  baseDn?: string;
  external_config?: Record<string, unknown>;
}

const hostContext = ref<Record<string, unknown>>({});
const appearance = ref(resolveAppearance());
const ready = ref(false);
// Boot 恢复自愈窗口的等待态（connectionRetry 决策驱动）：整页刷新/宿主重启后
// 首次 ldap/* 调用跑赢宿主 connection/connect 重放时短暂置位，窗口耗尽或
// 探测成功后复位——工作台照常落既有错误面，不吞错。
const bootWaiting = ref(false);
// 首次 whoami 就绪探测未落定前，不让树根瞬时失败启动自己的重试梯——
// 否则它会与 boot 的宿主重开/等待窗并发。ready 会先让树挂载，故需独立门闩。
const connectionProbePending = ref(false);
// 宿主 executeCommand 桥可用性（initialize 时特性检测）：决定工具栏是否显示
// "请求日志"按钮；旧宿主无该桥时隐藏，入口仍在 appToolbar/命令面板/dock「+」。
const logsCommandSupported = ref(false);

// 底部 dock 日志面板（manifest open-ldap-logs，presentation:"panel"）：宿主把
// 同一 ui 入口嵌进底部面板 iframe，注入 surface="panel" + plugin.mode="logs"。
// 面板 context 无 connectionId，不能走工作台初始化（connectionMissing 门必炸），
// 只渲染 LogPanelView。
const logPanelMode = computed(() => {
  const context = hostContext.value;
  const plugin = context.plugin;
  return context.surface === "panel" && plugin !== null && typeof plugin === "object" && (plugin as Record<string, unknown>).mode === "logs";
});

const treeRef = ref<InstanceType<typeof DnTree>>();
const treeReconnecting = ref(false);
const transportUnavailable = ref(false);
const treeRetryGuarded = computed(() => connectionProbePending.value || bootWaiting.value || transportUnavailable.value || treeReconnecting.value);
// ResultTable 引用：批量移动/修改确认执行后清空勾选（对话框取消保留选择）。
const resultTableRef = ref<InstanceType<typeof ResultTable>>();
const searchRef = ref<InstanceType<typeof SearchForm>>();

const baseDn = ref("");

// -- 即时反馈（横幅/通知/初始化错误） -------------------------------------------

const {
  notice,
  ldapError,
  ldapErrorDetail,
  initError,
  showNotice,
  showError,
  dismissError,
  clearBanner,
  dispose: disposeFeedback,
} = useWorkbenchFeedback();

// -- 连接上下文 ----------------------------------------------------------------

const connectionId = computed(() => String(hostContext.value.connectionId || ""));
const fallbackWorkbenchId = randomUUID();
const workbenchId = computed(() => String(hostContext.value.workbenchId || fallbackWorkbenchId));
const connection = computed<ConnectionSummary>(() => {
  const value = hostContext.value.connection;
  return value && typeof value === "object" ? (value as ConnectionSummary) : {};
});
// 写权限 = 宿主 context 未标记只读 且 后端策略层未开启只读门禁
// （ldap/connections/statuses 行的 readOnly：表单 read_only ∥ 宿主 read_only）。
const backendReadOnly = ref(false);
const canWrite = computed(() => !connection.value.readOnly && !backendReadOnly.value);

// 只读统一写守卫：所有工作台写入口（树新增/改名/删除、编辑器保存、导入提交、
// 批量删除/移动/修改）在调用前先过这里——UI 层各入口已禁用（DnTree 菜单、
// ResultTable 批量条、编辑器/向导/导入对话框），此处兜住快捷路径与状态翻转
// 竞态（弹窗开着时连接变只读）；后端 ensureLDAPWriteAllowed 是最终防线。
function guardWrite(): boolean {
  if (canWrite.value) return true;
  showNotice(t("editor.readonlyHint"));
  return false;
}

// 从连接状态表读取生效只读门禁；旧 sidecar 无 readOnly 字段时保持可写回退。
async function refreshBackendReadOnly() {
  try {
    const result = await ldapApi.connectionStatuses();
    const mine = (result.statuses || []).find((row) => row.connectionId === connectionId.value);
    backendReadOnly.value = mine?.readOnly === true;
  } catch {
    // 探测失败保持上次值（fail-sticky，审计 L-4）：瞬时抖动不应把已知的只读
    // 连接翻转为可写；首次探测失败维持初始 false，与旧 sidecar 无字段同语义。
  }
}
const contextBaseDn = computed(() => {
  const direct = connection.value.baseDn;
  if (typeof direct === "string" && direct.trim()) return direct.trim();
  const external = connection.value.external_config;
  if (external && typeof external === "object") {
    const value = (external as Record<string, unknown>)["base_dn"];
    if (typeof value === "string" && value.trim()) return value.trim();
  }
  return "";
});
// 初始化失败（最常见：无连接上下文）时 identity 降级为占位，不再展示
// 看似就绪的完整连接身份（UI 扫描 P2-2：与"未就绪"提示自相矛盾）。
const identityText = computed(() => (initError.value ? t("connectionPlaceholder") : connectionIdentityText(connection.value, connectionId.value)));
const toolbarStyle = computed(() => toolbarTint(connection.value.color, appearance.value.colorScheme));

// 颜色变量 → 宿主令牌名探测/回退循环收敛到 shared 单点（X-P4，kafka 策略为准）。
function applyAppearance(next?: DbxPluginAppearanceInput | null) {
  // 宿主可能缺字段（1.0 部分下发、1.1 theme 通道只带颜色令牌），按 DBX 规范色板补齐。
  const resolved = resolveAppearance(next);
  appearance.value = resolved;
  const root = document.documentElement;
  root.dataset.theme = resolved.colorScheme;
  root.style.colorScheme = resolved.colorScheme;
  applyAppearanceColorVars(root, resolved.colors);
  root.style.setProperty("--popover", DBX_POPOVER[resolved.colorScheme]);
  // 字体不在此内联回写：main.ts 安装的宿主令牌桥已把 --ui-font-family /
  // --mono-font-family 声明为宿主 --font-sans / --font-mono 的 var() 引用，
  // 内联样式会压过桥接样式，导致字体永远停留在插件默认栈。令牌缺失时
  // （Host API 1.0 / mock）桥自身的回退值与原默认一致，行为不变。
}

// -- 搜索会话（lib/useSearchSession） -------------------------------------------

// MCP intent 快照回报通道在 uiIntent 装配后才可用；领域组合式先建、
// 通过此可变绑定在装配后接通（回调只会在交互期触发）。
let reportSnapshot: (payload: Record<string, unknown>) => void = () => {};

const {
  searchModel,
  results,
  resultCount,
  resultTruncated,
  resultsComplete,
  searching,
  loadingMore,
  loadMoreError,
  loadMoreErrorDetail,
  searchError,
  searchErrorDetail,
  hasSearched,
  resultAtLimit,
  resultReferrals,
  lastSizeLimit,
  runSearch,
  retrySearch,
  requestNextSearchPage,
  refreshAfterWrite,
  summarize,
  reset: resetSearchSession,
  dispose: disposeSearchSession,
} = useSearchSession({
  getConnectionId: () => connectionId.value,
  clearBanner,
  onSnapshot: (payload) => reportSnapshot(payload),
  onHistory: (model) => searchRef.value?.recordSearch?.(model),
  // RFC 2891 排序降级一次性提示：服务器回非零 SortResult 时复用顶部通知条。
  onNotice: (message) => showNotice(message),
});

// -- 条目详情 / 关联视图 / 最近条目（lib 组合式） ---------------------------------

// 关联视图打开时递增共享 token，使编辑器侧遗留 openEntry 兜底打开失效。
const dialogToken = { value: 0 };

const recentEntriesRecord = useRecentEntries();
const { recentEntries } = recentEntriesRecord;

// 条目关联视图的 schema 依赖（DN 值属性名集合 + MUST/SUP 元数据）：
// schema 缓存走 useLdapSchemaCache 共享视图（J-8：per-connection TTL，
// 与 wizard/面板/搜索共用同一次 ldap/schema 拉取）。
const dnAttributes = ref<string[]>([]);
const editorSchema = ref<LdapSchema>();
let dnAttributesReady = false;
const dnSchemaCache = useLdapSchemaCache();
async function ensureDnAttributes() {
  if (dnAttributesReady) return;
  const requestedConnection = connectionId.value;
  try {
    const payload = await dnSchemaCache.ensureLoaded(requestedConnection);
    if (requestedConnection !== connectionId.value) return;
    // deriveDnValuedAttributes 消费 raw RFC 4512 定义串：共享缓存透出的
    // rawAttributeTypes 已按「sidecar 原始串优先，mock/旧形状即 attributeTypes
    // 原文」归一（J-8 前由本处 loader 覆写 attributeNames 实现）。
    dnAttributes.value = deriveDnValuedAttributes(payload?.rawAttributeTypes ?? []);
    editorSchema.value = payload ?? undefined;
    dnAttributesReady = true;
  } catch {
    // schema 拉取失败静默降级；不置位 ready，下次打开编辑器可重试
    // （ensureLoaded 内部有 inFlight 去重与 TTL，不会并发重复请求）。
  }
}

const {
  editorOpen,
  editorEntry,
  editorParentDn,
  editorRequestedDn,
  editorLoading,
  editorLoadingMore,
  editorDeferredLoading,
  editorDeferredAttributes,
  editorLoadError,
  editorLoadErrorDetail,
  editorAddPrefill,
  editorInitialTab,
  openEntry,
  openEntryFromDialog,
  openCopyEntry,
  loadDeferredEditorAttributes,
  closeEditor: closeEditorSession,
  invalidate: invalidateEntryCache,
  clear: clearEntryCache,
  dispose: disposeEntrySession,
} = useEntryDetail({
  getConnectionId: () => connectionId.value,
  dialogToken,
  clearBanner,
  onBannerError: (cause) => showError(cause),
  onSnapshot: (payload) => reportSnapshot(payload),
  onRecent: (dn) => recentEntriesRecord.record(dn),
  onNotice: (message) => showNotice(message),
  getEditorSchema: () => editorSchema.value,
  ensureDnAttributes: () => void ensureDnAttributes(),
});

const {
  referenceOpen,
  referenceTabs,
  activeReferenceTabId,
  referenceEntry,
  referenceRequestedDn,
  referenceAttribute,
  referenceLoading,
  referenceLoadError,
  referenceLoadErrorDetail,
  openReferencedEntry,
  closeReference,
  closeReferenceTab,
  selectReferenceTab,
  closeActiveReference,
  retryReference,
  dispose: disposeReferenceTabs,
} = useReferenceTabs({
  dialogToken,
  onSnapshot: (payload) => reportSnapshot(payload),
  onRecent: (dn) => recentEntriesRecord.record(dn),
  ensureDnAttributes: () => void ensureDnAttributes(),
});

// 编辑器会话关闭 = 主条目 + 右侧引用一并收口（原 App.vue closeEditor 语义）。
function closeEditor() {
  closeReference();
  closeEditorSession();
}

// -- F5 条目事件总线：写操作后的缓存失效 + 结果表重放统一收口 ---------------------

// deleted/moved → 失效（含子树）并按受影响子树重放最近搜索；changed（保存）→
// 只失效详情缓存（树刷新与 reopen 属于保存流程自身的 UI 语义，留在事件发射处）。
// 批量写会同步连发 N 条事件：重放按 150ms 尾沿防抖合并为一次 runSearch（每 DN
// 只需命中任一受影响前缀即重放），避免批量删除 N 条触发 N 次搜索、撞上后端
// 并发会话上限；详情缓存失效仍逐事件即时生效，不参与防抖。
const ENTRY_REPLAY_DEBOUNCE_MS = 150;
let entryReplayTimer = 0;
let entryReplayConnectionId = "";
let entryReplayAffectedKeys: string[] = [];

function flushEntryReplay() {
  entryReplayTimer = 0;
  const affectedKeys = entryReplayAffectedKeys;
  const replayedConnection = entryReplayConnectionId;
  entryReplayAffectedKeys = [];
  entryReplayConnectionId = "";
  if (affectedKeys.length === 0 || replayedConnection !== connectionId.value) return;
  void refreshAfterWrite((dn) => {
    const key = dn.toLowerCase();
    return affectedKeys.some((affected) => key === affected || key.endsWith(`,${affected}`));
  });
}

const disposeEntryEventWire = onEntryEvent((event) => {
  if (event.connectionId !== connectionId.value) return;
  invalidateEntryCache(event.dn, event.descendants === true);
  if (event.kind === "moved" && event.previousDn) invalidateEntryCache(event.previousDn, event.descendants === true);
  // 工作集维护：deleted 剔除目标（含子树命中），moved 原位改名。
  const affects = (tab: string) => {
    const key = tab.toLowerCase();
    const base = (event.kind === "moved" && event.previousDn ? event.previousDn : event.dn).toLowerCase();
    return key === base || (event.descendants === true && key.endsWith(`,${base}`));
  };
  // moved 命中多个已打开页签（如父子同时打开）会映射出同一个新 DN；移动
  // 目标本身也可能是已打开页签。统一按小写 DN 去重，避免 openTabs 出现
  // 重复项（EntryEditorDialog 的 v-for :key="dn" 会撞重复 key）。
  const seen = new Set<string>();
  const next: string[] = [];
  for (const tab of openTabs.value) {
    if (affects(tab) && event.kind !== "moved") continue;
    const dn = affects(tab) ? event.dn : tab;
    const key = dn.toLowerCase();
    if (seen.has(key)) continue;
    seen.add(key);
    next.push(dn);
  }
  openTabs.value = next;
  // 移动命中当前活动页签时同步请求 DN：否则 active-tab-dn 高亮落在旧 DN，
  // 要再点一次才恢复（审查修复）。
  if (
    event.kind === "moved" &&
    event.previousDn &&
    editorRequestedDn.value.toLowerCase() === event.previousDn.toLowerCase()
  ) {
    editorRequestedDn.value = event.dn;
  }
  if (event.kind === "changed") return;
  const affected = (event.kind === "moved" && event.previousDn ? event.previousDn : event.dn).toLowerCase();
  if (entryReplayConnectionId !== event.connectionId) {
    // 换连接的窗口（理论上已被上面的过滤拦截）丢弃残留批次，防跨连接串扰。
    entryReplayConnectionId = event.connectionId;
    entryReplayAffectedKeys = [];
  }
  if (!entryReplayAffectedKeys.includes(affected)) entryReplayAffectedKeys.push(affected);
  if (entryReplayTimer === 0) entryReplayTimer = window.setTimeout(flushEntryReplay, ENTRY_REPLAY_DEBOUNCE_MS);
});

// -- 审计事件流（ldap/audit → 最近操作面板）；横幅/通知仍保留作为即时反馈 -------

const auditItems = ref<AuditFeedItem[]>([]);
let auditSeq = 0;

// -- 弹窗与确认流（编排状态留在 App）---------------------------------------------

let dialogOpenToken = 0;
const deleteOpen = ref(false);
const deleteDn = ref("");
const deleteSubmitting = ref(false);
const modifyDnOpen = ref(false);
const modifyDnSource = ref("");
const modifyDnSubmitting = ref(false);
// 批量移动（结果表多选，ADS Batch Operations 单步版）：所选 DN 由 ResultTable
// 的 batchMove 事件带入；移动执行在 onBatchMoveConfirm，submitting 兼作防重入门闩。
const batchMoveOpen = ref(false);
const batchMoveDns = ref<string[]>([]);
const batchMoveSubmitting = ref(false);
// 批量删除防重入门闩（审查 M-F3：与 batchMove/batchModify 的 submitting
// 门闩同款；重入会并发两轮删除且汇总通知把已删条目误计为 failed）。
const batchDeleteSubmitting = ref(false);
// 批量修改（F6）：状态与批量移动同风格。
const batchModifyOpen = ref(false);
const batchModifyDns = ref<string[]>([]);
const batchModifySubmitting = ref(false);
// 批量进度与协作式中止（审查 D-M3）：三个批量写循环逐条推进 done/total，
// 结果表批量条显示 N/M 并提供中止按钮；中止只在条目间生效（在途请求完成
// 后循环退出），语义与连接切换守卫同款。
const batchProgress = ref<{ done: number; total: number } | null>(null);
const batchAbortRequested = ref(false);
// 书签（F7，pluginStore 持久化、按连接隔离）与比较弹窗（F3）。
const bookmarks = ref<string[]>([]);
function reloadBookmarks() {
  bookmarks.value = loadBookmarks(connectionId.value);
}
const compareOpen = ref(false);
const compareDn = ref("");
const schemaOpen = ref(false);
// 服务器信息弹窗（F12）：对标 ADS RootDSEPropertyPage，namingContexts 可一键设为浏览基。
const rootDseOpen = ref(false);
// 条目多开工作集（F9，对标 ADS MultiTabEntryEditor 的最小形态）：页签 = 已打开
// 条目快速切换入口（内存态），脏态守卫在编辑器组件内（脏时 switchTab 不发出）。
// 顺序按打开次序稳定排列：激活已有页签不重排（点击跳动的根因即每次激活都把
// DN 插到最前），新开追加尾部，超限淘汰最早的——见 lib/openTabs。
const openTabs = ref<string[]>([]);
const tabDirty = ref(false);
const OPEN_TABS_MAX = 6;
watch([editorOpen, editorRequestedDn], ([open, dn]) => {
  tabDirty.value = false;
  if (open && dn) {
    openTabs.value = appendOpenTab(openTabs.value, dn, OPEN_TABS_MAX);
  }
});
function onSwitchTab(dn: string) {
  void openEntry(dn);
}
function onCloseTab(dn: string) {
  openTabs.value = openTabs.value.filter((item) => item !== dn);
  if (dn.toLowerCase() === editorRequestedDn.value.toLowerCase()) closeEditor();
}
// 条目导入弹窗（阶段4）：LDIF / PowerShell Format-List 粘贴或文件导入。
const importOpen = ref(false);
const connectionsOpen = ref(false);

// M6 N4：新建条目走模板向导（树「新增子条目」入口），schema 复用共享缓存
// 视图（J-8：与 SearchForm/SchemaPanel 同源，per-connection TTL 30min）。
const wizardOpen = ref(false);
const wizardParentDn = ref("");
const wizardSchemaCache = useLdapSchemaCache();
const wizardSchema = computed(() => ({ objectClassAttributes: wizardSchemaCache.objectClassAttributes.value }));

// -- MCP UI intent 通道（M1，shared/frontend/uiIntent 公共层） -----------------

const uiIntentHandlers = {
  focus: async (params: Record<string, unknown>): Promise<UiIntentOutcome> => {
    const panel = String(params.panel ?? "");
    if (panel === "schema") {
      schemaOpen.value = true;
      uiIntent.reportSnapshot({ panel: "schema" });
      return { status: "applied", summary: { panel } };
    }
    if (panel === "tree" || panel === "search") {
      // 审查 D-M5：删除/批量操作在途时本 intent 回 rejected——无条件关弹窗
      // 会让 v-if 卸载掉在途操作的确认界面，操作在后台继续而用户失去
      // 「结果不明」防护（host intent 不得绕过 allowClose 家族守卫）。
      if (
        deleteSubmitting.value ||
        modifyDnSubmitting.value ||
        batchMoveSubmitting.value ||
        batchDeleteSubmitting.value ||
        batchModifySubmitting.value ||
        wizardSubmitting.value
      ) {
        return { status: "rejected", reason: t("intent.busy") };
      }
      // 主区常驻（树/搜索面板无独立开关）；关闭全部弹窗让目标面板可见
      //（清单与 syncConnectionContext 同口径，审查修复：漏关的弹窗会挡住
      // 宿主点名要聚焦的面板）。
      deleteOpen.value = false;
      modifyDnOpen.value = false;
      batchMoveOpen.value = false;
      wizardOpen.value = false;
      batchModifyOpen.value = false;
      compareOpen.value = false;
      importOpen.value = false;
      connectionsOpen.value = false;
      rootDseOpen.value = false;
      // 审查 B-M5：Schema 对话框也在遮挡清单内——漏关时遮罩仍挡住目标
      // 面板，intent 却回报 applied。
      schemaOpen.value = false;
      // 搜索面板默认折叠为快捷条：宿主点名聚焦时展开，字段必须可见可交互。
      if (panel === "search") searchRef.value?.expandSearch();
      return { status: "applied", summary: { panel } };
    }
    return { status: "rejected", reason: t("intent.unknownPanel") };
  },
  search: async (params: Record<string, unknown>): Promise<UiIntentOutcome> => {
    if (!searchRef.value || searching.value) {
      return { status: "rejected", reason: t("intent.searchNotReady") };
    }
    const model = searchRef.value.applyIntentSearch(params);
    await runSearch(model);
    if (searchError.value) {
      return { status: "rejected", reason: searchError.value };
    }
    showNotice(t("intent.applied"));
    return { status: "applied", summary: summarize.value };
  },
  select: async (params: Record<string, unknown>): Promise<UiIntentOutcome> => {
    const dn = String(params.dn ?? "").trim();
    const row = results.value.find((entry) => entry.dn.toLowerCase() === dn.toLowerCase());
    if (!row) {
      return { status: "rejected", reason: t("intent.selectMissing") };
    }
    void openEntry(row.dn);
    return { status: "applied", summary: { count: 1, anchor: row.dn, rows: [{ dn: row.dn }] } };
  },
};

// intent 处理器引用 uiIntent.reportSnapshot（快照型 report），声明后装配。
const uiIntent = useUiIntent("ldap", uiIntentHandlers);
reportSnapshot = (payload) => uiIntent.reportSnapshot(payload);

// X-P2/P3/P4 收敛：宿主环境订阅聚合句柄（shared/frontend/hostThemeRuntime）。
const unsubscribeEnvironment: Array<() => void> = [];
const unsubscribeEvent: Array<() => void> = [];

// -- 树/搜索联动与结果表批量操作 -------------------------------------------------

function searchHere(dn: string) {
  // 右键「搜索此子树」直达：立即以该节点为 Base 执行子树搜索并在右侧结果表
  // 展示（此前只把搜索面板 base 指过去、不执行）。树根（baseDn）仍固定为
  // 连接 Base DN，树不重根（tiny-rdm 语义：树常驻、搜索联动）。
  searchRef.value?.runSubtreeAt(dn);
}

function selectEntry(dn: string) {
  // 点选节点只联动搜索面板 base（tiny-rdm 搜索框跟随选中节点语义），
  // 不取数、不动树根；打开编辑器由显式动作触发。
  searchRef.value?.applyBaseDn(dn);
}

// 树右键「成员」：立即以 (memberOf=<DN>) 在连接 Base 下子树搜索，
// 右侧结果表承接浏览（分页/排序/导出）；OpenLDAP 无 memberof overlay
// 时结果为空，组内成员仍可在条目编辑器「关联」页签直读 member 属性。
function searchMembersAt(dn: string) {
  searchRef.value?.runFilterAt(baseDn.value, `(memberOf=${escapeLdapFilterValue(dn)})`);
}

// 结果表批量删除（结果多选，ADS Batch Operations 单步版）：逐条非递归删除，
// 与确认文案一致——仍有子条目的条目会失败并计入 failed，不做半递归的意外删除。
// 成功条目经事件总线失效缓存并（防抖合并后）重放受影响的结果行。
async function onBatchDelete(dns: string[]) {
  if (dns.length === 0 || batchDeleteSubmitting.value || !guardWrite()) return;
  batchDeleteSubmitting.value = true;
  clearBanner();
  // 连接守卫（审计 L-1）：循环中途切换连接就中止，剩余 DN 不再发往新连接；
  // 汇总通知按实际成功/失败数展示，用户可感知中途停止。
  const conn = connectionId.value;
  const failed = new Set<string>();
  const deleted: string[] = [];
  // 首条失败原因随汇总通知透出（审查修复：只报个数会让「非叶子不可删」这类
  // 原因不可见）。
  let firstFailure = "";
  batchAbortRequested.value = false;
  batchProgress.value = { done: 0, total: dns.length };
  let done = 0;
  for (const dn of dns) {
    if (connectionId.value !== conn || batchAbortRequested.value) break;
    try {
      await ldapApi.entryDelete(dn, false);
      emitEntryDeleted(conn, dn, true);
      deleted.push(dn);
    } catch (cause) {
      failed.add(dn);
      if (!firstFailure) firstFailure = friendlyLdapError(cause instanceof Error ? cause.message : String(cause));
    }
    done += 1;
    batchProgress.value = { done, total: dns.length };
  }
  const aborted = batchAbortRequested.value;
  batchDeleteSubmitting.value = false;
  batchProgress.value = null;
  batchAbortRequested.value = false;
  // 与批量移动/修改同一收尾契约：执行完成后才清空选择，批量条在执行期间
  // 保持可见（batch-busy 禁用入口 + 忙碌指示）。
  resultTableRef.value?.clearSelection();
  showNotice(
    t("result.batchResult", { ok: deleted.length, failed: failed.size })
      + (aborted ? ` ${t("result.batchAborted")}` : "")
      + (firstFailure ? ` ${t("batchFailureHint", { error: firstFailure })}` : ""),
  );
  if (deleted.length === 0) return;
  for (const parent of new Set(deleted.map((dn) => splitFirstDnRdn(dn).parentDn))) treeRef.value?.invalidate(parent);
}

// 批量移动入口（ResultTable 多选 → batchMove 事件，payload 与 batchDelete
// 同为条目顺序的原始大小写 DN）：空数组忽略，只负责打开确认框；真正的移动
// 在 onBatchMoveConfirm 执行，便于单测与防重入。
function onBatchMove(dns: string[]) {
  if (dns.length === 0 || !guardWrite()) return;
  batchMoveDns.value = dns;
  batchMoveOpen.value = true;
}

// 批量修改（F6，ADS BatchOperationWizard modify 型的单步版）：ResultTable
// batchModify 事件 → 打开表单弹窗；执行在 onBatchModifyConfirm（submitting 兼作
// 防重入门闩）。逐条 entryModify 单变更（delete 时 values=[] 删整个属性），
// 单条失败计数不中断；成功条目经事件总线失效详情缓存（changed 不重放结果表——
// 被修改的行仍有效，双击可打开最新值）。
function onBatchModify(dns: string[]) {
  if (dns.length === 0 || !guardWrite()) return;
  batchModifyDns.value = dns;
  batchModifyOpen.value = true;
}

async function onBatchModifyConfirm(payload: { operation: "add" | "replace" | "delete"; attribute: string; values: string[] }) {
  const dns = batchModifyDns.value;
  if (dns.length === 0 || batchModifySubmitting.value || !guardWrite()) return;
  batchModifySubmitting.value = true;
  clearBanner();
  // 连接守卫（审计 L-1）：循环中途切换连接就中止，剩余 DN 不再发往新连接；
  // 汇总通知按实际成功/失败数展示，用户可感知中途停止。
  const conn = connectionId.value;
  const failed = new Set<string>();
  const modified: string[] = [];
  let firstFailure = "";
  batchAbortRequested.value = false;
  batchProgress.value = { done: 0, total: dns.length };
  let done = 0;
  for (const dn of dns) {
    if (connectionId.value !== conn || batchAbortRequested.value) break;
    try {
      await ldapApi.entryModify(dn, [{ operation: payload.operation, attribute: payload.attribute, values: payload.values }]);
      emitEntryChanged(conn, dn);
      modified.push(dn);
    } catch (cause) {
      failed.add(dn);
      if (!firstFailure) firstFailure = friendlyLdapError(cause instanceof Error ? cause.message : String(cause));
    }
    done += 1;
    batchProgress.value = { done, total: dns.length };
  }
  const aborted = batchAbortRequested.value;
  batchModifySubmitting.value = false;
  batchModifyOpen.value = false;
  batchProgress.value = null;
  batchAbortRequested.value = false;
  resultTableRef.value?.clearSelection();
  showNotice(
    t("batchModify.result", { ok: modified.length, failed: failed.size })
      + (aborted ? ` ${t("result.batchAborted")}` : "")
      + (firstFailure ? ` ${t("batchFailureHint", { error: firstFailure })}` : ""),
  );
}

// 书签（F7）：树右键加入；工具栏下拉跳转（revealDn 逐级展开定位）与移除。
function onAddBookmark(dn: string) {
  if (addBookmark(connectionId.value, dn)) {
    reloadBookmarks();
    showNotice(t("bookmark.added"));
  }
}

function onRemoveBookmark(dn: string) {
  removeBookmark(connectionId.value, dn);
  reloadBookmarks();
  showNotice(t("bookmark.removed"));
}

async function onOpenBookmark(dn: string) {
  const revealed = await treeRef.value?.revealDn(dn);
  if (revealed !== "ok") {
    // failed 时树错误横幅已给出原因，不再误报「未找到」。
    if (revealed !== "failed") showNotice(t("goto.notFound"));
    return;
  }
  void openEntry(dn);
}

async function onGotoDn(dn: string) {
  const revealed = await treeRef.value?.revealDn(dn);
  if (revealed === "notFound") showNotice(t("goto.notFound"));
}

// 比较（条目对比）：树右键 → 打开 CompareDialog（弹窗内两次 entryGet 拉取
// 当前/目标条目，做整 DN 属性对比）。
function onCompare(dn: string) {
  compareDn.value = dn;
  compareOpen.value = true;
}

// 逐条 modifyDN 换父（RDN 用原条目首段——splitFirstDnRdn 转义感知，`cn=Doe\,
// John` 不会在转义逗号处被截断；deleteOldRdn=true 为保留原 RDN 的 modifyDN 语义）；
// 单条失败计数、不中断其余条目（与 onBatchDelete 同风格）。全部失败也给出
// failed=count 的通知；成功条目经事件总线失效新旧 DN 并重放结果。
async function onBatchMoveConfirm(targetParentDn: string) {
  const dns = batchMoveDns.value;
  if (dns.length === 0 || batchMoveSubmitting.value || !guardWrite()) return;
  batchMoveSubmitting.value = true;
  clearBanner();
  // 连接守卫（审计 L-1）：循环中途切换连接就中止，剩余 DN 不再发往新连接；
  // 汇总通知按实际成功/失败数展示，用户可感知中途停止。
  const conn = connectionId.value;
  const failed = new Set<string>();
  const moved: string[] = [];
  let firstFailure = "";
  batchAbortRequested.value = false;
  batchProgress.value = { done: 0, total: dns.length };
  let done = 0;
  for (const dn of dns) {
    if (connectionId.value !== conn || batchAbortRequested.value) break;
    const { rdn } = splitFirstDnRdn(dn);
    try {
      await ldapApi.entryModifyDn(dn, rdn, targetParentDn, true);
      emitEntryMoved(conn, dn, joinRdnAndParent(rdn, targetParentDn), true);
      moved.push(dn);
    } catch (cause) {
      failed.add(dn);
      if (!firstFailure) firstFailure = friendlyLdapError(cause instanceof Error ? cause.message : String(cause));
    }
    done += 1;
    batchProgress.value = { done, total: dns.length };
  }
  const aborted = batchAbortRequested.value;
  batchMoveSubmitting.value = false;
  batchMoveOpen.value = false;
  batchProgress.value = null;
  batchAbortRequested.value = false;
  resultTableRef.value?.clearSelection();
  showNotice(
    t("batchMove.result", { ok: moved.length, failed: failed.size })
      + (aborted ? ` ${t("result.batchAborted")}` : "")
      + (firstFailure ? ` ${t("batchFailureHint", { error: firstFailure })}` : ""),
  );
  if (moved.length === 0) return;
  const affectedParents = new Set<string>([targetParentDn, ...moved.map((dn) => splitFirstDnRdn(dn).parentDn)]);
  for (const parent of affectedParents) treeRef.value?.invalidate(parent);
}

// 树右键「复制条目」入口：取源条目 → 预填编辑器 add 态（细节在 useEntryDetail）。
function onCopyEntry(dn: string) {
  void openCopyEntry(dn);
}

function openAddChild(parentDn: string) {
  if (!guardWrite()) return;
  wizardParentDn.value = parentDn || baseDn.value;
  wizardOpen.value = true;
  // 向导自带内置模板兜底，schema 拉取失败静默降级即可，但 rejection 必须
  // 接住（schemaCache 会 rethrow，裸 void 会成 unhandled rejection）。
  void wizardSchemaCache.ensureLoaded(connectionId.value).catch(() => undefined);
}

// 向导提交 = 空白新增的模板化版本：payload 由向导铺好 must 属性。
// 审查 D-M1：entryAdd 慢时双击「创建」会并发两次 add——第一条成功关闭弹窗，
// 第二条失败弹「条目已存在」横幅覆盖成功反馈。submitting 门闩与批量对话框同款。
const wizardSubmitting = ref(false);
async function onWizardCreate(payload: { dn: string; attributes: Record<string, string[]> }) {
  if (!guardWrite()) return;
  if (wizardSubmitting.value) return;
  clearBanner();
  wizardSubmitting.value = true;
  try {
    await ldapApi.entryAdd(payload.dn, payload.attributes);
    wizardOpen.value = false;
    showNotice(t("editor.added"));
    treeRef.value?.invalidate(splitFirstDnRdn(payload.dn).parentDn);
  } catch (cause) {
    showError(cause);
  } finally {
    wizardSubmitting.value = false;
  }
}

// 导入完成：刷新整棵树（批量写可能落在多个父节点下）并反馈汇总。
function onImported(importedCount: number, failed: number) {
  if (importedCount > 0) {
    treeRef.value?.invalidate();
    showNotice(t("ldap.importEntry.summary", { ok: importedCount, failed }));
  }
}

function onEditorSaved(dn: string, mode_: "add" | "edit") {
  emitEntryChanged(connectionId.value, dn);
  closeEditor();
  showNotice(mode_ === "add" ? t("editor.added") : t("editor.saved"));
  // 保存动作本身也应把条目记入最近打开。
  recentEntriesRecord.record(dn);
  treeRef.value?.invalidate(mode_ === "add" ? splitFirstDnRdn(dn).parentDn : dn);
}

function onReferenceSaved(dn: string, mode_: "add" | "edit") {
  emitEntryChanged(connectionId.value, dn);
  const activeId = activeReferenceTabId.value;
  if (activeId) closeReferenceTab(activeId);
  showNotice(mode_ === "add" ? t("editor.added") : t("editor.saved"));
  recentEntriesRecord.record(dn);
  treeRef.value?.invalidate(mode_ === "add" ? splitFirstDnRdn(dn).parentDn : dn);
}

function askDelete(dn: string) {
  if (!guardWrite()) return;
  deleteDn.value = dn;
  deleteOpen.value = true;
}

async function confirmDelete(options?: { recursive?: boolean }) {
  if (!deleteDn.value || deleteSubmitting.value || !guardWrite()) return;
  deleteSubmitting.value = true;
  clearBanner();
  try {
    // 递归标志由确认框勾选（有子条目才出现）；sidecar 优先走 Tree Delete
    // 控件、不支持时回退自底向上逐层删除（上限 1000 条）。
    const recursive = options?.recursive === true;
    await ldapApi.entryDelete(deleteDn.value, recursive);
    emitEntryDeleted(connectionId.value, deleteDn.value, recursive);
    deleteOpen.value = false;
    showNotice(t("deleteDialog.deleted"));
    treeRef.value?.invalidate(splitFirstDnRdn(deleteDn.value).parentDn);
  } catch (cause) {
    showError(cause);
  } finally {
    deleteSubmitting.value = false;
  }
}

function askRename(dn: string) {
  if (!guardWrite()) return;
  modifyDnSource.value = dn;
  modifyDnOpen.value = true;
}

async function confirmRename(newRdn: string, newParentDn: string | undefined, deleteOldRdn: boolean) {
  if (!modifyDnSource.value || modifyDnSubmitting.value || !guardWrite()) return;
  modifyDnSubmitting.value = true;
  clearBanner();
  try {
    await ldapApi.entryModifyDn(modifyDnSource.value, newRdn, newParentDn, deleteOldRdn);
    emitEntryMoved(
      connectionId.value,
      modifyDnSource.value,
      joinRdnAndParent(newRdn, newParentDn || splitFirstDnRdn(modifyDnSource.value).parentDn),
      true,
    );
    modifyDnOpen.value = false;
    showNotice(t("modifyDn.moved"));
    treeRef.value?.invalidate();
  } catch (cause) {
    showError(cause);
  } finally {
    modifyDnSubmitting.value = false;
  }
}

// -- 导出（子树/结果/RootDSE）---------------------------------------------------

// 导出子树单次抓取上限（条）：契约没有分页游标，前端无法逐页续拉；但
// pageSize>0 时 sidecar 会做服务端 paged search 聚合，聚合上限 = sizeLimit，
// 达上限截断并置 truncated=true。这里把导出上限提到契约计数上限量级
// （5000，与 ldap/count 一致，远大于此前硬编码 500），并消费 truncated：
// 仍被截断时通知明确告知"仅导出前 N 条"，不再静默残缺（UI 扫描 P1-3）。
const EXPORT_SIZE_LIMIT = 5000;
const EXPORT_PAGE_SIZE = 500;

async function exportSubtree(dn: string) {
  clearBanner();
  try {
    const result = await ldapApi.search({ baseDn: dn, filter: "(objectClass=*)", scope: "sub", sizeLimit: EXPORT_SIZE_LIMIT, pageSize: EXPORT_PAGE_SIZE });
    const outcome = await saveTextFile({ name: `${splitFirstDnRdn(dn).rdn || "subtree"}.ldif`, contentType: "text/plain", text: serializeEntriesToLdifText(result.entries) });
    if (outcome.status === "cancelled") return;
    if (result.truncated === true) {
      showNotice(t("result.exportTruncated", { count: result.entries.length, limit: EXPORT_SIZE_LIMIT }));
    } else {
      notifyExportSaved(outcome);
    }
  } catch (cause) {
    showError(cause);
  }
}

async function exportResults(format: "ldif" | "csv" | "json") {
  // An incomplete cursor is only the prefix currently rendered in the grid.
  // Exporting it as though it were the complete search would silently lose data.
  if (results.value.length === 0 || !resultsComplete.value) return;
  try {
    const text = format === "ldif" ? serializeEntriesToLdifText(results.value) : format === "csv" ? serializeEntriesToCsv(results.value) : serializeEntriesToJson(results.value);
    const contentType = format === "ldif" ? "text/plain" : format === "csv" ? "text/csv" : "application/json";
    const outcome = await saveTextFile({ name: `ldap-search.${format}`, contentType, text });
    notifyExportSaved(outcome);
  } catch (cause) {
    showError(cause);
  }
}

// 保存成功后的通知：宿主/浏览器对话框保存显示用户最终确认的文件名；只有走
// 旧版匿名下载兜底时才提示"进了浏览器默认下载目录"（否则用户无从找起）。
function notifyExportSaved(outcome: SaveTextOutcome) {
  if (outcome.status === "cancelled") return;
  if (outcome.via === "legacy") showNotice(t("result.exportDownloaded", { name: outcome.name }));
  else showNotice(t("result.exportDone", { name: outcome.name }));
}

// F12：设为浏览基——baseDn 变更由树/搜索的既有 watch 自动跟随（同 resolveAutoBaseDn 语义）。
function setBrowseBase(nextBaseDn: string) {
  baseDn.value = nextBaseDn;
  void searchRef.value?.applyBaseDn(nextBaseDn, false);
  showNotice(t("rootDse.setBaseDone", { baseDn: nextBaseDn }));
}

async function copyDn(dn: string) {
  // 桥缺失或写入失败要如实反馈（此前 catch 也提示"已复制"）。
  showNotice((await writeClipboardText(dn)) ? t("copied") : t("copyFailed"));
}

function openRecent(dn: string) {
  void openEntry(dn);
}

// -- 宿主桥与初始化 --------------------------------------------------------------

function handleEvent(event: DbxPluginEvent) {
  // env（locale/theme）由 shared/frontend/hostThemeRuntime 的订阅分发；
  // 此处只做窄化排除，后端事件走下方 method 分派。
  if (event.type === "env") return;
  if (event.method === "ldap/audit") {
    const params = event.params || {};
    // 与 onEntryEvent 同款连接隔离：宿主广播/切换连接后迟到的旧连接审计事件
    // 不得混入当前工作台（面板记录与 denied/error 横幅都会错误归属）。
    // 审查 D-L8：connectionId 字段缺失（旧 sidecar 不发）时按当前连接接收
    // ——面板全空且无「不支持」信号比错误归属更难排查；仅在「有值但不匹配」
    // 时丢弃（跨连接迟到事件的隔离语义保持）。
    if (params.connectionId !== undefined && String(params.connectionId) !== connectionId.value) return;
    // 数据面：进入最近操作面板（denied/error 高亮）。ok 结果不再弹通知——
    // 面板已承载记录，弹窗反而会覆盖领域反馈（审计 J-9）；denied/error 保留横幅。
    auditItems.value = pushAuditItem(auditItems.value, parseAuditEvent(params, auditSeq++, Date.now()));
    const result = String(params.result ?? "");
    if (result === "denied" || result === "error") {
      // 横幅给本地化文案，`action: result` 原始技术串放 detail（悬浮可见），
      // 不再把未翻译的拼接串直接怼给用户。
      const raw = `${params.action ?? "ldap"}: ${result}`;
      ldapError.value = t(result === "denied" ? "audit.result.denied" : "audit.result.error");
      ldapErrorDetail.value = raw;
    }
  }
}

function clearAuditFeed() {
  auditItems.value = [];
}

// 工作台内打开底部日志面板：经宿主 executeCommand（与菜单执行同径，singleton）。
// 旧宿主无该桥 → { ok:false } 无 error，提示不支持；命令业务失败带 error 文本。
async function onOpenLogsClick() {
  const result = await openLogsPanel();
  if (result.ok) return;
  showNotice(result.error ? `${t("logs.openFailed")}: ${result.error}` : t("logs.openUnsupported"));
}

async function waitForHostApi(timeoutMs = 8000) {
  const deadline = Date.now() + timeoutMs;
  while (!window.dbxPlugin && Date.now() < deadline) await new Promise((resolve) => setTimeout(resolve, 50));
  if (!window.dbxPlugin) throw new Error(t("hostApiUnavailable"));
  return window.dbxPlugin;
}

// Boot 恢复自愈窗口（对标 dbx-plugin-ssh#144 的 BOOT_RESTORE_RETRY 窗口）：
// web/docker 部署整页刷新/宿主重启后恢复的插件页，其首次 ldap/* 调用可能
// 跑赢宿主 connection/connect 重放（凭据重推晚数秒），sidecar 报
// "not connected"。用 whoami 作轻量就绪探测，识别为该暂时态时先请宿主重开
// 连接（旧宿主下这是唯一触发凭据重推的入口，见 requestHostReopenConnection），
// 再在有界窗口内固定节奏重试等待重放落地；其它错误（认证拒绝等）立即放行，
// 交由树/搜索的既有错误面呈现。窗口耗尽同样放行——工作台不吞错，错误面接管。
// 连接本就在线（侧边栏首次打开）时探测一次即过，不发任何重开请求。
async function waitForConnectionReady() {
  for (let attempt = 0; ; attempt++) {
    try {
      await ldapApi.whoami();
      return;
    } catch (cause) {
      const decision = decideConnectionRetry({ cause, attempt });
      if (decision.kind === "fail") return;
      if (attempt === 0) await requestHostReopenConnection();
      bootWaiting.value = true;
      await new Promise((resolve) => window.setTimeout(resolve, decision.delayMs));
      // 等待期间连接上下文被摘除（页签关闭/切换）就放弃等待。
      if (!connectionId.value) return;
    }
  }
}

// 手动重连前请宿主按当前最新配置重开连接（对标 ssh App.vue 的同名函数）：
// 连接在侧边栏被编辑（如改密码）后，宿主会摘掉 connected 标记且不回推插件，
// sidecar 里存的凭据就此过期——不先重开的话后续 ldap/* 只会拿旧凭据反复失败。
// 宿主以打开连接的同款流程重新下发配置（含 vault 里的最新凭据）。重开有界
// （hostReopen 10s Promise.race，双通道 api.reopenConnection 优先回退
// host.reopenConnection 请求）：断链时请求可能永不落定，不设上限会把 boot
// 恢复窗/树重试一起拖死。失败返回 false，由调用方决定重试或落错误面。
async function requestHostReopenConnection(): Promise<boolean> {
  if (!connectionId.value) return false;
  return reopenHostConnection(window.dbxPlugin, connectionId.value);
}

// 树根错误态的恢复出口（排查清单第 5 项）：先请宿主重开连接（含最新凭据
// 回推），再重载树根——重试按钮若只重发 ldap/* 而连接始终未重开，会永远
// 原地失败。DnTree 只发 retry-connection 事件（横幅手动点击与自动重试倒计时
// 到点同源），重开+重载的顺序在本侧保证。重开期间置 treeReconnecting 给
// DnTree 换文案禁按钮；重载走 retryReload 而非 refreshTree——refresh 是用户
// 手动入口（整体复位树的自动重试梯），梯子的续排依赖计数在重载链路上存活。
async function onTreeRetryConnection() {
  treeReconnecting.value = true;
  try {
    await requestHostReopenConnection();
    await treeRef.value?.retryReload();
  } finally {
    treeReconnecting.value = false;
  }
}

async function initialize() {
  const api = await waitForHostApi();
  hostContext.value = await Promise.any([
    api.ready,
    api.request<Record<string, unknown>>("host.getContext"),
  ]);
  setWorkbenchLocale(api.locale || "zh-CN");
  if (api.appearance) applyAppearance(api.appearance);
  else if (isDbxPluginTheme(api.theme)) applyAppearance(themeToAppearance(api.theme));
  // X-P2/P3/P4 收敛：env（locale/theme）+ context + appearance 订阅统一走
  // shared/frontend/hostThemeRuntime 单点（真桥无 onLocaleChange/onContextChange
  // 幽灵 API；onContext 旧桥回退 onContextChange；appearance 契约缺失时经
  // theme 通道兜底，两套不同时挂）。
  unsubscribeEnvironment.push(subscribeHostEnvironment<DbxPluginAppearance, DbxPluginTheme>(api, {
    onLocale: (next) => setWorkbenchLocale(next || "zh-CN"),
    onContext: (context) => {
      hostContext.value = context;
      syncConnectionContext();
    },
    onAppearance: applyAppearance,
    onTheme: (theme) => applyAppearance(themeToAppearance(theme)),
  }, { themeChannel: onHostThemeChange }));
  if (api.onEvent) unsubscribeEvent.push(api.onEvent(handleEvent));
  logsCommandSupported.value = typeof api.executeCommand === "function";
  // 日志面板分支：locale/主题/事件桥已就绪即可渲染（LogPanelView 自管 tail
  // 回填与 ldap/log 订阅），跳过整条工作台初始化——面板 iframe 没有
  // connectionId，往下走只会抛 connectionMissing。
  if (logPanelMode.value) {
    ready.value = true;
    return;
  }
  if (!connectionId.value) throw new Error(t("connectionMissing"));
  setLdapConnectionId(connectionId.value);
  syncConnectionContext();
  void refreshBackendReadOnly();
  connectionProbePending.value = true;
  ready.value = true;
  await nextTick();
  try {
    await waitForConnectionReady();
  } finally {
    connectionProbePending.value = false;
  }
  bootWaiting.value = false;
  // 恢复竞态期间 resolveAutoBaseDn 已空跑过一轮（statuses/RootDSE 在连接未就绪
  // 时全部静默失败，主机名推断又救不了 IP 直连）：就绪后 baseDn 仍为空则重解
  // 一次，避免恢复页落在「未配置 Base DN」的降级态（web 恢复场景 E2E 实测）。
  if (!baseDn.value && !contextBaseDn.value) await resolveAutoBaseDn();
  void treeRef.value?.refresh();
  void searchRef.value?.applyBaseDn(baseDn.value, false);
}

// 连接切换时的状态隔离（UI 扫描 P2-24）：结果表/已开弹窗属于上一个连接，
// 残留会把写操作发往新连接。树随 baseDn watch 自动重载，无需在此处理。
let lastSyncedConnectionId = "";

// 服务器徽章数据源预热（前端评审 M-4）：schemaCache 的 serverInfo 只有
// 向导/详情加载时才回填，不打开它们的用户永远看不到 vendor 徽章。这里在
// 首屏请求（树根/搜索基/statuses）排队之后做一次低优先级预热——延迟触发
// 不与用户可见数据抢带宽（保留 syncConnectionContext 原注释的本意）；
// ensureLoaded 自带 TTL 与 inFlight 去重，重复进入与向导路径零额外代价。
const SCHEMA_WARMUP_DELAY_MS = 2000;
let schemaWarmupTimer = 0;
function scheduleSchemaWarmup() {
  if (schemaWarmupTimer) window.clearTimeout(schemaWarmupTimer);
  schemaWarmupTimer = window.setTimeout(() => {
    schemaWarmupTimer = 0;
    // 预热是尽力而为：失败静默降级（rethrow 接住，避免 unhandled rejection）。
    if (connectionId.value) void wizardSchemaCache.ensureLoaded(connectionId.value).catch(() => undefined);
  }, SCHEMA_WARMUP_DELAY_MS);
}

function syncConnectionContext() {
  setLdapConnectionId(connectionId.value);
  const current = connectionId.value;
  const firstSync = lastSyncedConnectionId === "";
  const switched = lastSyncedConnectionId !== "" && lastSyncedConnectionId !== current;
  lastSyncedConnectionId = current;
  if (switched) {
    resetSearchSession();
    closeEditor();
    editorAddPrefill.value = undefined;
    deleteOpen.value = false;
    modifyDnOpen.value = false;
    batchMoveOpen.value = false;
    batchModifyOpen.value = false;
    wizardOpen.value = false;
    // 比较/导入/Schema/连接面板同属上一个连接的弹窗状态（审计 J-3/L-9）：
    // 残留会把旧连接的 DN/上下文带进新连接的操作里，一并关闭复位。
    compareOpen.value = false;
    compareDn.value = "";
    importOpen.value = false;
    schemaOpen.value = false;
    connectionsOpen.value = false;
    // 服务器信息弹窗同属上一个连接（statuses/whoami 都跟随全局连接语义），
    // 切换时一并关闭，防止把旧连接的 RootDSE 数据带进新连接的视图。
    rootDseOpen.value = false;
    // DN 属性名集合属于上一个连接的 schema，随连接切换一并失效重取。
    dnAttributes.value = [];
    editorSchema.value = undefined;
    dnAttributesReady = false;
    // 最近操作面板同属上一个连接（round-4）：残留会让新连接的写操作反馈
    // 与旧连接的 denied/ok 事件混在一起，误导排查。
    auditItems.value = [];
    // 最近打开条目同样是上一个连接的浏览状态（DN 只在原目录里有意义）。
    recentEntriesRecord.clear();
    openTabs.value = [];
    tabDirty.value = false;
    clearEntryCache();
    // 只读门禁属于上一个连接的探测结果（审查 M-F1）：不重置会让旧连接的
    // readOnly=true 残留到新连接（全部写入口被禁直到重载工作台）。先落
    // 可写初值再重探；探测失败沿用 refreshBackendReadOnly 的 fail-sticky。
    backendReadOnly.value = false;
    void refreshBackendReadOnly();
  }
  // 书签按连接隔离：切换后重载（首次初始化也经此处装载）。
  reloadBookmarks();
  // 审查 L-4：base_dn 只在真正切换连接（或首次同步）时复位——同连接 context
  // 重推不再清掉用户 F12「设为浏览基」/自动定位的结果（未配置 base_dn 的
  // 连接随后还会再弹一次“自动定位”通知）。
  if (switched || firstSync) {
    baseDn.value = contextBaseDn.value;
    void resolveAutoBaseDn();
  }
  // Schema is intentionally not warmed here: a user-visible entry read must
  // always win over metadata.  The wizard and entry detail loaders request it
  // lazily after their own primary data is visible.  服务器徽章的预热走
  // scheduleSchemaWarmup 的延迟路径（见上），不在此处同步抢占首屏带宽。
  scheduleSchemaWarmup();
}

// 协议徽章与服务器徽章（纯函数见 lib/connectionIdentity.ts）。
const protocolBadgeText = computed(() => protocolBadge(connection.value));
const serverBadge = computed(() => serverBadgeLabel(wizardSchemaCache.serverInfo.value));

// 连接未配置 base_dn 时的兜底定位：sidecar 连接表里的显式配置（lifecycle
// external_config.base_dn，issue #2：DBX 旧版工作台 context 可能缺该字段）
// → RootDSE namingContexts（AD 取 defaultNamingContext）→ 主机名推断
// （corp.int.kn → dc=corp,dc=int,dc=kn）。三路都失败则保留空值，
// 由目录树提示用户补配。显式配置永远优先；解析成功后提示实际生效值。
async function resolveAutoBaseDn() {
  if (baseDn.value) return;
  let resolved = "";
  try {
    const statuses = await ldapApi.connectionStatuses();
    const mine = (statuses.statuses || []).find((row) => row.connectionId === connectionId.value);
    resolved = String(mine?.baseDn || "").trim();
  } catch {
    // statuses 不可用（旧 sidecar/瞬断）：继续 RootDSE 兜底。
  }
  if (!resolved) {
    try {
      const result = await ldapApi.rootDse(["namingContexts", "defaultNamingContext"]);
      resolved = pickBaseDnFromRootDse(result.attributes || {});
    } catch {
      // RootDSE 不可读（如配置了 allowed_base_dns）：退回主机名推断。
    }
  }
  if (!resolved) {
    resolved = inferBaseDnFromProfile({ url: connection.value.host, host: connection.value.host });
  }
  if (!resolved || baseDn.value || contextBaseDn.value) return; // 竞态守卫：期间带来显式值则放弃
  baseDn.value = resolved;
  void searchRef.value?.applyBaseDn(resolved, false);
  showNotice(t("tree.autoBaseDn", { baseDn: resolved }));
}

function refreshTree() {
  void treeRef.value?.refresh();
}

// -- 断网/断链自愈：传输看守（对标 ssh 的 useTerminalTransportWatch）-----------
// http(s) 部署（web/docker）里浏览器↔宿主链路中断不会以 ldap/* 报错落到既有
// 错误面：在途 invoke 永不落定（api.ts 的看门狗只救单个调用），后续调用石沉
// 大海。看守以 whoami 作只读轻量探测（走 callLdap，注入 8s 前端超时），超时
// 或 offline 即落横幅；恢复动作先请宿主重开连接（hostReopen 有界版），成功后
// 刷新树根并重解 Base DN。挂载/退订与环境订阅同侧：监听器与周期探测在组合式
// 内部注册，onBeforeUnmount 随组件卸载一并清理。原生 webview（file://）看守
// 整体静默不启动，保持宿主推送的连接生命周期。
const transportWatch = useTransportWatch({
  // boot 恢复窗（waitForConnectionReady）自带 12×1s 重试梯，看守不叠加探测；
  // log 面板/无连接页没有可探测的连接主体。
  active: () => ready.value && !bootWaiting.value && connectionId.value !== "",
  subject: () => connectionId.value,
  probe: () => ldapApi.whoami({ timeoutMs: TRANSPORT_PROBE_TIMEOUT_MS }),
  recover: async () => {
    const restored = await requestHostReopenConnection();
    if (!restored) return false;
    refreshTree();
    // baseDn 已解析时 resolveAutoBaseDn 直接早退（零 RPC），只有恢复竞态吞掉
    // 首轮解析时才补解（与 boot 窗就绪后的重解同语义）。
    await resolveAutoBaseDn();
    // 恢复后不失效 schema/entry 缓存（权衡留痕）：host reopen 只是重建宿主→
    // LDAP 的连接（目录数据本身不变），缓存仍按连接键/DN 有效；整树失效会
    // 放大成一轮全量重拉（每节点 childrenCount + entry），代价远大于收益。
    // 树根 refresh 已覆盖用户可见面，陈旧缓存由既有 TTL/写事件失效路径兜底。
    return true;
  },
  onUnavailable: () => {
    // 复用全局横幅承载断链文案：这不是 LDAP 业务错误，err.* 映射都不贴切。
    ldapError.value = t("transportDown");
    ldapErrorDetail.value = "";
    transportUnavailable.value = true;
  },
  onRecovered: () => {
    transportUnavailable.value = false;
    showNotice(t("transportRecovered"));
  },
});

onMounted(() => {
  setupTooltipLayer();
  void initialize().catch((cause) => showError(cause, "init"));
});

onBeforeUnmount(() => {
  disposeSearchSession();
  disposeEntrySession();
  disposeReferenceTabs();
  // 先清重放防抖定时器再退订事件总线：挂载同 tick 卸载时回调不会随定时器"复活"。
  window.clearTimeout(entryReplayTimer);
  // schema 预热定时器同款（审查 M-F2：重排自清只覆盖重排路径，卸载路径
  // 漏清会让定时器"复活"向已退出的会话发 ldap/schema 请求）。
  window.clearTimeout(schemaWarmupTimer);
  disposeEntryEventWire();
  disposeFeedback();
  uiIntent.stop();
  teardownTooltipLayer();
  for (const dispose of [...unsubscribeEnvironment, ...unsubscribeEvent]) dispose();
});
</script>

<template>
  <div class="workbench">
    <WorkbenchToolbar
      v-if="!logPanelMode"
      :ready="ready"
      :show-spinner="!ready && !initError"
      :identity-text="identityText"
      :protocol-badge="protocolBadgeText"
      :server-badge="serverBadge"
      :can-write="canWrite"
      :connection-color="connection.color"
      :toolbar-style="toolbarStyle"
      :recent-entries="recentEntries"
      :bookmarks="bookmarks"
      :exportable="results.length > 0 && resultsComplete"
      :export-title="resultsComplete ? t('result.exportLdif') : t('result.exportIncomplete')"
      :can-open-logs="logsCommandSupported"
      @root-dse="rootDseOpen = true"
      @open-schema="schemaOpen = true"
      @open-connections="connectionsOpen = true"
      @open-import="importOpen = true"
      @open-logs="onOpenLogsClick"
      @open-recent="openRecent"
      @open-bookmark="onOpenBookmark"
      @remove-bookmark="onRemoveBookmark"
      @goto-dn="onGotoDn"
      @refresh="refreshTree"
      @export-ldif="exportResults('ldif')"
    />

    <!-- 错误横幅改为布局流内（UI 扫描 P2-8）：出现时主区整体下移让位，
         不再遮住 Base DN/范围字段；瞬时且可关闭，位移可接受。 -->
    <div v-if="ldapError" class="error-banner" role="alert">
      <span :title="ldapErrorDetail || ldapError">{{ ldapError }}</span>
      <button type="button" :title="t('close')" :aria-label="t('close')" @click="dismissError"><X aria-hidden="true" /></button>
    </div>

    <div v-if="initError" class="tree-state">{{ initError }}</div>
    <div v-else-if="!ready" class="tree-state">{{ t("tree.loading") }}</div>
    <!-- Boot 恢复等待态：首次调用跑赢宿主 connect 重放时的有界自愈窗口。 -->
    <div v-else-if="bootWaiting" class="tree-state" role="status">{{ t("connectionWaiting") }}</div>

    <!-- 底部 dock 日志面板（logPanelMode）：宿主以 surface=panel 嵌入的独立
         视图，只渲染日志流，不渲染工作台分栏。 -->
    <LogPanelView v-else-if="logPanelMode" />

    <div v-else class="panes">
      <DnTree
        ref="treeRef"
        :base-dn="baseDn"
        :connection-id="connectionId"
        :can-write="canWrite"
        :tree-reconnecting="treeReconnecting"
        :retry-guarded="treeRetryGuarded"
        @select="selectEntry"
        @search-here="searchHere"
        @view="openEntry"
        @members="searchMembersAt"
        @add="openAddChild"
        @copy-entry="onCopyEntry"
        @rename="askRename"
        @remove="askDelete"
        @export="exportSubtree"
        @copy-dn="copyDn"
        @add-bookmark="onAddBookmark"
        @compare="onCompare"
        @retry-connection="onTreeRetryConnection"
      />
      <div class="divider" />
      <main class="main-pane">
        <SearchForm
          ref="searchRef"
          :base-dn="baseDn"
          :disabled="searching"
          :running="searching"
          @run="runSearch"
          @notify="showNotice"
          @error="(message) => showError(message)"
        />
        <p v-if="!baseDn" class="hint" style="padding: 0 10px">{{ t("tree.missingBaseDn") }}</p>
        <ResultTable
          ref="resultTableRef"
          :entries="results"
          :count="resultCount"
          :truncated="resultTruncated"
          :at-limit="resultAtLimit"
          :size-limit="lastSizeLimit"
          :searched="hasSearched"
          :referrals="resultReferrals"
          :disabled="searching"
          :loading="searching"
          :complete="resultsComplete"
          :loading-more="loadingMore"
          :load-more-error="loadMoreError"
          :load-more-error-detail="loadMoreErrorDetail"
          :error="searchError"
          :error-detail="searchErrorDetail"
          :can-write="canWrite"
          :batch-busy="batchDeleteSubmitting || batchMoveSubmitting || batchModifySubmitting"
          :batch-progress="batchProgress"
          @retry="retrySearch"
          @load-more="requestNextSearchPage"
          @retry-more="requestNextSearchPage"
          @open="openEntry"
          @export="exportResults"
          @notify="showNotice"
          @batch-delete="onBatchDelete"
          @batch-move="onBatchMove"
          @batch-modify="onBatchModify"
          @batch-abort="batchAbortRequested = true"
        />
        <AuditFeedPanel :items="auditItems" @clear="clearAuditFeed" />
      </main>
    </div>

    <div v-if="notice" class="notice" role="status">{{ notice }}</div>

    <template v-if="referenceOpen">
      <div class="entry-relation-backdrop" @click.self="closeActiveReference">
        <div class="entry-relation-layout" role="dialog" aria-modal="true" :aria-label="t('editor.relationTitle')">
          <header class="entry-relation-header">
            <div class="entry-relation-heading">
              <strong>{{ t("editor.relationTitle") }}</strong>
            </div>
            <button class="icon-button" :title="t('close')" :aria-label="t('close')" @click="closeEditor">
              <X aria-hidden="true" />
            </button>
          </header>
          <div class="entry-relation-pane">
            <div class="entry-relation-label">
              <strong>{{ t("editor.relationSource") }}</strong>
              <!-- 走查定稿：标签只展示 RDN 短名，完整 DN 收进 hover title。 -->
              <span :title="editorRequestedDn">{{ splitFirstDnRdn(editorRequestedDn).rdn || editorRequestedDn }}</span>
            </div>
            <EntryEditorDialog
              :open="editorOpen"
              :entry="editorEntry"
              :parent-dn="editorParentDn"
              :add-prefill="editorAddPrefill"
              :can-write="canWrite"
              :base-dn="baseDn"
              :dn-attributes="dnAttributes"
              :schema="editorSchema"
              :requested-dn="editorRequestedDn"
              :loading="editorLoading"
              :loading-more="editorLoadingMore"
              :loading-deferred="editorDeferredLoading"
              :deferred-attribute-count="editorDeferredAttributes.length"
              :load-error="editorLoadError"
              :load-error-detail="editorLoadErrorDetail"
              :initial-tab="editorInitialTab"
              presentation="relation"
              @close="closeEditor"
              @retry="openEntry(editorRequestedDn, editorInitialTab)"
              @load-deferred="loadDeferredEditorAttributes"
              @saved="onEditorSaved"
              @error="showError"
              @notify="showNotice"
              @open-related-entry="openReferencedEntry"
            />
          </div>
          <div class="entry-relation-connector" aria-hidden="true">
            <span class="entry-relation-arrow">→</span>
            <span v-if="referenceAttribute" class="entry-relation-field-label">{{ referenceAttribute }}</span>
          </div>
          <div class="entry-relation-pane">
            <div class="entry-relation-tabs" role="tablist" :aria-label="t('editor.relationTarget')">
              <div
                v-for="tab in referenceTabs"
                :key="tab.id"
                class="entry-relation-tab-shell"
                :class="{ 'is-active': tab.id === activeReferenceTabId }"
              >
                <button
                  type="button"
                  class="entry-relation-tab"
                  role="tab"
                  :aria-selected="tab.id === activeReferenceTabId"
                  :title="tab.dn"
                  @click="selectReferenceTab(tab.id)"
                >
                  <span class="entry-relation-tab-name">{{ splitFirstDnRdn(tab.dn).rdn || tab.dn }}</span>
                  <span v-if="tab.attribute" class="entry-relation-tab-attribute">{{ tab.attribute }}</span>
                  <span
                    role="button"
                    tabindex="0"
                    class="entry-relation-tab-close"
                    :title="t('close')"
                    :aria-label="t('close')"
                    @click.stop="closeReferenceTab(tab.id)"
                    @keydown.enter.prevent="closeReferenceTab(tab.id)"
                    @keydown.space.prevent="closeReferenceTab(tab.id)"
                  >
                    <X aria-hidden="true" />
                  </span>
                </button>
              </div>
            </div>
            <div class="entry-relation-label">
              <strong>{{ t("editor.relationTarget") }}</strong>
              <span :title="referenceRequestedDn">{{ splitFirstDnRdn(referenceRequestedDn).rdn || referenceRequestedDn }}</span>
            </div>
            <EntryEditorDialog
              :open="referenceOpen"
              :entry="referenceEntry"
              :can-write="canWrite"
              :base-dn="baseDn"
              :dn-attributes="dnAttributes"
              :schema="editorSchema"
              :requested-dn="referenceRequestedDn"
              :loading="referenceLoading"
              :load-error="referenceLoadError"
              :load-error-detail="referenceLoadErrorDetail"
              presentation="relation"
              @close="closeActiveReference"
              @retry="retryReference"
              @saved="onReferenceSaved"
              @error="showError"
              @notify="showNotice"
              @open-related-entry="openReferencedEntry"
            />
          </div>
        </div>
      </div>
    </template>
    <EntryEditorDialog
      v-else
      :open="editorOpen"
      :entry="editorEntry"
      :parent-dn="editorParentDn"
      :add-prefill="editorAddPrefill"
      :can-write="canWrite"
      :base-dn="baseDn"
      :dn-attributes="dnAttributes"
      :schema="editorSchema"
      :requested-dn="editorRequestedDn"
      :loading="editorLoading"
      :loading-more="editorLoadingMore"
      :loading-deferred="editorDeferredLoading"
      :deferred-attribute-count="editorDeferredAttributes.length"
      :load-error="editorLoadError"
      :load-error-detail="editorLoadErrorDetail"
      :initial-tab="editorInitialTab"
      :open-tabs="openTabs"
      :active-tab-dn="editorRequestedDn"
      @close="closeEditor"
      @retry="openEntry(editorRequestedDn, editorInitialTab)"
      @dirty-change="tabDirty = $event"
      @switch-tab="onSwitchTab"
      @close-tab="onCloseTab"
      @load-deferred="loadDeferredEditorAttributes"
      @saved="onEditorSaved"
      @error="showError"
      @notify="showNotice"
      @open-entry="openEntryFromDialog"
      @open-related-entry="openReferencedEntry"
    />
    <DeleteEntryDialog
      :open="deleteOpen"
      :dn="deleteDn"
      :submitting="deleteSubmitting"
      @close="deleteOpen = false"
      @confirm="confirmDelete"
    />
    <ModifyDnDialog
      :open="modifyDnOpen"
      :dn="modifyDnSource"
      :base-dn="baseDn"
      :submitting="modifyDnSubmitting"
      @close="modifyDnOpen = false"
      @confirm="confirmRename"
    />
    <BatchMoveDialog
      :open="batchMoveOpen"
      :dns="batchMoveDns"
      :submitting="batchMoveSubmitting"
      @close="batchMoveOpen = false"
      @confirm="onBatchMoveConfirm"
    />
    <BatchModifyDialog
      :open="batchModifyOpen"
      :dns="batchModifyDns"
      :submitting="batchModifySubmitting"
      @close="batchModifyOpen = false"
      @confirm="onBatchModifyConfirm"
    />
    <CompareDialog :open="compareOpen" :dn="compareDn" @close="compareOpen = false" @notify="showNotice" />
    <NewEntryWizard
      :open="wizardOpen"
      :parent-dn="wizardParentDn"
      :schema="wizardSchema"
      :can-write="canWrite"
      :submitting="wizardSubmitting"
      @submit="onWizardCreate"
      @cancel="wizardOpen = false"
    />
    <SchemaPanel :open="schemaOpen" :connection-id="connectionId" @close="schemaOpen = false" @error="showError" />
    <ImportEntryDialog
      :open="importOpen"
      :can-write="canWrite"
      :parent-dn="baseDn"
      @close="importOpen = false"
      @imported="onImported"
      @error="showError"
      @notify="showNotice"
    />
    <ConnectionsPanel :open="connectionsOpen" :disabled="!ready" @close="connectionsOpen = false" @error="showError" @notify="showNotice" />
    <RootDseDialog :open="rootDseOpen" :connection="connection" @close="rootDseOpen = false" @error="showError" @notify="showNotice" @set-base="setBrowseBase" />
  </div>
</template>

