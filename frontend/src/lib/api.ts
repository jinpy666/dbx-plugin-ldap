/**
 * Sidecar call wrapper for the LDAP workbench.
 *
 * All `ldap/*` domain methods take only `connectionId` (the workbench never
 * receives credentials — the host drives `connection/test|connect|disconnect`
 * itself). The current connection id comes from the host context delivered
 * over `window.dbxPlugin`. Errors surface through `showError(cause, "ldap")`.
 */

export type LdapScope = "base" | "one" | "sub";
export type LdapDerefAliases = "never" | "searching" | "finding" | "always";
/** RFC 2891 服务器端排序方向（sortOrder 仅在 sortBy 非空时随请求下发）。 */
export type LdapSortOrder = "asc" | "desc";

export interface LdapEntry {
  dn: string;
  attributes: Record<string, string[]>;
}

/** Programmatic filters are rendered before crossing the DBX JSON boundary. */
export interface LdapFilterValue {
  toString(): string;
}

export interface LdapSearchRequest {
  baseDn?: string;
  filter: string;
  scope: LdapScope;
  attributes?: string[];
  sizeLimit?: number;
  pageSize?: number;
  typesOnly?: boolean;
  derefAliases?: LdapDerefAliases;
  /** RFC 2891 服务器端排序属性（空缺省 = 不请求排序）。 */
  sortBy?: string;
  /** 排序方向，缺省 asc；仅 sortBy 非空时生效。 */
  sortOrder?: LdapSortOrder;
}

export interface LdapSearchResult {
  entries: LdapEntry[];
  count: number;
  truncated: boolean;
  /** 延续引用 URI（referral report 语义：只透出不追随）。 */
  referrals?: string[];
  /** RFC 2891 SortResult 控件状态码：0/缺省 = 排序成功；非 0 = 服务器未按
   * 请求排序（优雅降级——条目照常返回，旧 sidecar 缺省该字段）。 */
  sortResult?: number;
}

/**
 * A server-side LDAP paged-search session. `entries` is deliberately only the
 * page just read; callers must keep using the returned searchId until
 * `hasMore` is false instead of restarting the same query with a larger limit.
 */
export interface LdapSearchPage {
  entries: LdapEntry[];
  hasMore: boolean;
  /**
   * sizeLimit 配额打满的页被服务端截断（后端 `hasMore := len(cookie) > 0 &&
   * !truncated`，search_sessions.go）：截断页 hasMore=false 但结果不完整，
   * 调用方必须消费该字段否则静默残缺被当成完整结果。
   */
  truncated?: boolean;
  /** 会话级累计的延续引用 URI；每个响应都带全量累计，以最新响应为准。 */
  referrals?: string[];
  /** RFC 2891 SortResult 降级状态码（语义同 LdapSearchResult.sortResult）。 */
  sortResult?: number;
}

export interface LdapSearchSessionResult extends LdapSearchPage {
  searchId: string;
}

type LdapSearchRequestInput = Omit<LdapSearchRequest, "filter"> & { filter: string | LdapFilterValue };

export interface LdapModifyChange {
  operation: "add" | "replace" | "delete";
  attribute: string;
  values: string[];
}

export interface LdapSearchPreset {
  id: string;
  name: string;
  baseDn?: string;
  filter?: string;
  scope?: LdapScope;
  attributes?: string[];
  sizeLimit?: number;
  /** 预设分组名（F11，可选；旧 sidecar/旧预设缺省 = 未分组）。 */
  group?: string;
}

export interface LdapConnectionStatus {
  connectionId: string;
  /** 后端 LDAPConnectionStatus.Status（契约三态：connected | idle | error）。 */
  status: "connected" | "idle" | "error";
  /** 连接显式配置的 base_dn（lifecycle external_config），旧 sidecar 可能缺省。 */
  baseDn?: string;
  /** 策略层只读门禁（表单 read_only ∥ 宿主标准 read_only），旧 sidecar 可能缺省。 */
  readOnly?: boolean;
  lastError?: string;
  /** 建连时间，unix 毫秒（旧 sidecar 可能缺省）。 */
  connectedAt?: number;
  /** unix 毫秒时间戳（sidecar JSON number）。 */
  lastUsedAt?: number;
}

/** ldap/check 连接体检结果（契约定死：network 段 + bind 段；level 缺省 = 两段）。 */
export interface LdapCheckResult {
  ok: boolean;
  network: { ok: boolean; latencyMs?: number; error?: string };
  bind: { ok: boolean; skipped?: boolean; error?: string };
}

/** ldap/tls/certificate 链内单张证书（index 0 = 服务器证书，其余为上级 CA）。 */
export interface LdapCertificateInfo {
  index: number;
  subject: string;
  issuer: string;
  /** 序列号十六进制（无分隔）。 */
  serialNumber: string;
  version: number;
  /** unix 毫秒时间戳（sidecar JSON number）。 */
  notBefore: number;
  notAfter: number;
  isCa: boolean;
  signatureAlgorithm: string;
  publicKeyAlgorithm: string;
  /** 公钥位宽（未知算法缺省）。 */
  keySize?: number;
  dnsNames?: string[];
  emailAddresses?: string[];
  ipAddresses?: string[];
  uris?: string[];
  /** 冒号分隔大写十六进制指纹。 */
  sha1Fingerprint: string;
  sha256Fingerprint: string;
  pem: string;
}

/**
 * ldap/tls/certificate 探测结果：available=false 时 chain 为空——tlsMode=none
 * （未启用 TLS，非错误、无 probeError）或探测失败（probeError 说明原因）。
 * verified/verifyError 是 report-only 校验结论（探测不强制），口径与真实
 * 建连一致；verifyEnforced=false 表示连接配置已选择跳过强制校验。
 */
export interface LdapTLSCertificateResult {
  available: boolean;
  tlsMode: "ldaps" | "starttls" | "none";
  probeError?: string;
  verified: boolean;
  verifyError?: string;
  verifyEnforced: boolean;
  /** 会话级信任（ldap/tls/trust 设置；断开/换配置即失效）。 */
  trustOnce: boolean;
  /** unix 毫秒时间戳。 */
  capturedAt?: number;
  chain?: LdapCertificateInfo[];
}

export interface SchemaResult {
  /** attributeTypes / objectClasses：真实 sidecar 返回结构体数组
   *（{oid,name,names,syntax,...}），mock / 旧 sidecar 返回 raw 定义串数组。 */
  attributeTypes: unknown[];
  objectClasses: unknown[];
  /** 原始 RFC 4512 定义串（阶段1 起由 sidecar 透出；mock/旧 sidecar 缺省）。 */
  rawAttributeTypes?: string[];
  rawObjectClasses?: string[];
  /** Schema 三类补充定义（F2b；旧 sidecar 缺省 = 空数组不显示分类页签）。 */
  matchingRules?: Array<{ oid: string; names?: string[]; desc?: string; syntax?: string }>;
  matchingRuleUses?: Array<{ oid: string; names?: string[]; attributeTypes?: string[] }>;
  ldapSyntaxes?: Array<{ oid: string; desc?: string }>;
  /** 服务器方言检测摘要（dialect.go；RootDSE 不可读时缺省）。 */
  dialect?: string;
  vendorName?: string;
  productName?: string;
}

/** Current connection id, injected by App.vue once the host context resolves. */
let currentConnectionId = "";

export function setLdapConnectionId(connectionId: string) {
  currentConnectionId = String(connectionId || "");
}

export function getLdapConnectionId(): string {
  return currentConnectionId;
}

function requireConnectionId(): string {
  if (!currentConnectionId) {
    throw new Error("LDAP connection context is not ready (missing connectionId)");
  }
  return currentConnectionId;
}

// -- 前端 invoke 看门狗（断网/断链自愈） ---------------------------------------
// options.timeoutMs 是宿主侧超时：宿主只有在收到 HTTP 请求后才计时，卡在
// 浏览器与宿主之间（断网/断链）的请求它永远收不到、永不落定——mock 宿主
// （mockDbxHost 的 invoke）甚至不接收 options。因此上限必须在页面内用
// Promise.race 兜底，收口在 callLdap / callLdapForConnection 两个封装。
// 缺省 15s 与 count/childrenCount/check 三处既有显式值一致；调用点显式
// timeoutMs 优先（探测类可传更短值）。落败错误 message 含 "timed out"，
// 会被 friendlyLdapError 的 timeout 规则映射为既有 err.timeout 七语文案，
// 无需新增 i18n 键。
export const LDAP_INVOKE_DEFAULT_TIMEOUT_MS = 15_000;

export class LdapInvokeTimeoutError extends Error {
  readonly timeoutMs: number;
  constructor(timeoutMs: number) {
    super(`LDAP request timed out after ${timeoutMs} ms (no response from the DBX host bridge)`);
    this.name = "LdapInvokeTimeoutError";
    this.timeoutMs = timeoutMs;
  }
}

function withInvokeTimeout<T>(operation: Promise<T>, timeoutMs: number): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const watchdog = new Promise<never>((_, reject) => {
    timer = setTimeout(() => reject(new LdapInvokeTimeoutError(timeoutMs)), timeoutMs);
  });
  // race 落定即清看门狗定时器（成功/失败都走 finally）；落定后 watchdog 再
  // reject 也已被 race 挂接处理器，不会成为 unhandled rejection。
  return Promise.race([operation, watchdog]).finally(() => {
    if (timer !== undefined) clearTimeout(timer);
  });
}

function effectiveInvokeTimeout(options?: { timeoutMs?: number }): number {
  return typeof options?.timeoutMs === "number" && options.timeoutMs > 0 ? options.timeoutMs : LDAP_INVOKE_DEFAULT_TIMEOUT_MS;
}

async function callLdap<T>(method: string, params: Record<string, unknown> = {}, options?: { timeoutMs?: number }): Promise<T> {
  const api = window.dbxPlugin;
  if (!api) throw new Error("DBX Host API unavailable");
  const invoke = (api.invoke ?? api.request).bind(api);
  // options 原样透传（含 undefined）：App.spec 契约断言 invoke 的第三参形状。
  return withInvokeTimeout(invoke<T>(method, { connectionId: requireConnectionId(), ...params }, options), effectiveInvokeTimeout(options));
}

// Search sessions can outlive the currently selected connection briefly while
// a host context change is being processed. Cancellation must be routed to the
// connection which created the session, not whichever connection is current.
async function callLdapForConnection<T>(connectionId: string, method: string, params: Record<string, unknown> = {}, options?: { timeoutMs?: number }): Promise<T> {
  const api = window.dbxPlugin;
  if (!api) throw new Error("DBX Host API unavailable");
  const invoke = (api.invoke ?? api.request).bind(api);
  return withInvokeTimeout(invoke<T>(method, { connectionId, ...params }, options), effectiveInvokeTimeout(options));
}

// -- domain methods (§5.2 of IMPL_PLAN_DBX_LDAP) -----------------------------

function search(params: LdapSearchRequestInput, options?: { timeoutMs?: number }): Promise<LdapSearchResult>;
function search(params: LdapSearchRequest, options?: { timeoutMs?: number }): Promise<LdapSearchResult>;
function search(params: LdapSearchRequestInput, options?: { timeoutMs?: number }) {
  const filter = typeof params.filter === "string" ? params.filter : params.filter.toString();
  return callLdap<LdapSearchResult>("ldap/search", { ...params, filter }, options);
}

export const ldapApi = {
  search,

  searchStart(params: LdapSearchRequest, options?: { timeoutMs?: number }) {
    return callLdap<LdapSearchSessionResult>("ldap/search/start", { ...params }, options);
  },

  // `connectionId` is only used while disposing a search started by a
  // connection that has since been switched away from.  callLdap deliberately
  // permits this explicit value to override the current UI context.
  searchNext(searchId: string, connectionId?: string, options?: { timeoutMs?: number }) {
    return callLdap<LdapSearchPage>(
      "ldap/search/next",
      { searchId, ...(connectionId ? { connectionId } : {}) },
      options,
    );
  },

  searchCancel(searchId: string, connectionId?: string) {
    return callLdap<{ success: boolean }>(
      "ldap/search/cancel",
      { searchId, ...(connectionId ? { connectionId } : {}) },
    );
  },

  count(baseDn: string, filter?: string) {
    return callLdap<{ count: number; truncated?: boolean }>(
      "ldap/count",
      { baseDn, ...(filter ? { filter } : {}) },
      { timeoutMs: 15000 },
    );
  },

  entryGet(dn: string, attributes?: string[], options?: { typesOnly?: boolean }) {
    return callLdap<{ entry: LdapEntry }>("ldap/entry/get", {
      dn,
      ...(attributes ? { attributes } : {}),
      ...(options?.typesOnly ? { typesOnly: true } : {}),
    });
  },

  rootDse(attributes?: string[]) {
    // RootDSE metadata is operational; '*' alone only requests user attributes.
    return callLdap<{ attributes: Record<string, string[]> }>(
      "ldap/rootDse",
      { attributes: attributes?.length ? attributes : ["*", "+"] },
    );
  },

  schema(refresh = false, connectionId?: string) {
    // 审查 B-M2：显式连接路由（callLdapForConnection 同款语义）——schema 的
    // 缓存键与拉取目标必须同源。缺省仍走全局 connectionId（requireConnectionId
    // 校验在位）；连接切换竞态窗口里 ensureLoaded 用缓存键显式路由，避免
    // 新连接的 schema 被缓存到旧连接键下（30min TTL 内切回会读到错串的
    // attributeInfo/rawAttributeTypes，影响 DN 值属性识别）。
    if (connectionId) {
      return callLdapForConnection<SchemaResult>(connectionId, "ldap/schema", refresh ? { refresh: true } : {});
    }
    return callLdap<SchemaResult>("ldap/schema", refresh ? { refresh: true } : {});
  },

  entryAdd(dn: string, attributes: Record<string, string[]>) {
    return callLdap<{ success: boolean }>("ldap/entry/add", { dn, attributes });
  },

  entryModify(dn: string, changes: LdapModifyChange[]) {
    return callLdap<{ success: boolean }>("ldap/entry/modify", { dn, changes });
  },

  entryDelete(dn: string, recursive = false) {
    return callLdap<{ success: boolean }>(
      "ldap/entry/delete",
      recursive ? { dn, recursive: true } : { dn },
    );
  },

  childrenCount(dn: string) {
    return callLdap<{ count: number; truncated?: boolean }>(
      "ldap/entry/childrenCount",
      { dn },
      { timeoutMs: 15000 },
    );
  },

  entryModifyDn(dn: string, newRdn: string, newParentDn: string | undefined, deleteOldRdn: boolean) {
    return callLdap<{ success: boolean }>(
      "ldap/entry/modifyDn",
      { dn, newRdn, ...(newParentDn ? { newSuperior: newParentDn } : {}), deleteOldRdn },
    );
  },

  /** WhoAmI（RFC 4531 扩展操作，F3）：返回服务器认可的授权身份。timeoutMs
   *  供传输看守的轻量探测覆盖缺省（8s，与探测窗对齐）。 */
  whoami(options?: { timeoutMs?: number }) {
    return callLdap<{ authzId: string }>("ldap/whoami", {}, options);
  },

  /**
   * 密码修改扩展操作（RFC 3062，F3）：write 路径，受 read_only/审计约束。
   * 线缆契约（与 sidecar passwdModify 一致，勿改）：identity/oldPassword/
   * newPassword 空串一律「省略该参数」而非「传空值」——后端对空值同样省略，
   * 「清空密码」这类需要显式空值的场景不在本通道表达（审查 B-L7 留痕）。
   */
  entryPasswdModify(dn: string, options: { identity?: string; oldPassword?: string; newPassword?: string }) {
    return callLdap<{ success: boolean }>("ldap/entry/passwdModify", {
      dn,
      ...(options.identity ? { identity: options.identity } : {}),
      ...(options.oldPassword ? { oldPassword: options.oldPassword } : {}),
      ...(options.newPassword ? { newPassword: options.newPassword } : {}),
    });
  },

  connectionStatuses() {
    return callLdap<{ statuses: LdapConnectionStatus[] }>("ldap/connections/statuses");
  },

  // 连接体检：level 缺省（不传）= network+bind 两段；此处显式传 connectionId
  // （覆盖全局上下文）以支持连接面板逐行检查任意连接。连接未知等业务错误走 reject。
  check(connectionId: string, level?: "network" | "bind") {
    return callLdap<LdapCheckResult>(
      "ldap/check",
      { connectionId, ...(level ? { level } : {}) },
      { timeoutMs: 15000 },
    );
  },

  // 证书探测（ldap/tls/certificate）：探测式独立握手（无 bind、零目录副
  // 作用），校验失败/未信任也返回链。探测窗口后端收紧到 3s，这里给足排队
  // 余量。
  tlsCertificate(connectionId: string) {
    return callLdap<LdapTLSCertificateResult>("ldap/tls/certificate", { connectionId }, { timeoutMs: 15000 });
  },

  // 信任本次会话（ldap/tls/trust）：会话级，断开/换配置重连即失效。
  tlsTrust(connectionId: string) {
    return callLdap<{ success: boolean }>("ldap/tls/trust", { connectionId }, { timeoutMs: 15000 });
  },

  presetsList() {
    return callLdap<{ presets: LdapSearchPreset[] }>("ldap/presets/list");
  },

  presetsSave(preset: LdapSearchPreset) {
    return callLdap<{ success: boolean; preset: LdapSearchPreset }>("ldap/presets/save", { preset });
  },

  presetsRemove(id: string) {
    return callLdap<{ success: boolean }>("ldap/presets/remove", { id });
  },

  uiStateReport(body: LdapUiStateReport) {
    return callLdap<{ success: boolean }>("ldap/ui/state/report", { ...body });
  },
};

// -- MCP UI intent 通道（M1，shared/frontend/uiIntent 消费） ------------------

export interface LdapUiIntentSummary {
  count?: number;
  truncated?: boolean;
  rows?: Array<Record<string, unknown>>;
  anchor?: string;
  reason?: string;
}

export interface LdapUiStateReport {
  /** 缺省 = 快照型 report（sidecar 缓存最新快照）。 */
  intentId?: string;
  status: "applied" | "rejected" | "snapshot";
  summary?: LdapUiIntentSummary;
}

// -- audit event -------------------------------------------------------------

export interface LdapAuditEvent {
  connectionId: string;
  action: string;
  target: string;
  result: "ok" | "denied" | "error";
}

// -- 底部日志面板命令 ----------------------------------------------------------

/** manifest open-ldap-logs 命令 id（presentation:"panel"、singleton 复用）。 */
export const LOG_PANEL_COMMAND = "open-ldap-logs";

export interface LogsPanelOpenResult {
  ok: boolean;
  /** 宿主返回的业务结果（未知命令 / enablement 拒绝）；桥缺失时缺省。 */
  error?: string;
}

/** 经宿主 executeCommand 打开底部日志面板——与菜单执行同径（panel 命令停靠
 *  底部 dock，singleton 复用）。旧宿主无该桥方法时返回 { ok: false }（无
 *  error），调用方按"宿主不支持"降级。 */
export async function openLogsPanel(): Promise<LogsPanelOpenResult> {
  const api = window.dbxPlugin;
  if (typeof api?.executeCommand !== "function") return { ok: false };
  const result = await api.executeCommand(LOG_PANEL_COMMAND);
  return result?.error ? { ok: false, error: result.error } : { ok: true };
}
