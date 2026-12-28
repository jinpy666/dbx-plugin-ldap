// Package ldapconn 是 dbx-ldap-plugin 的连接与领域层，移植自 tiny-rdm
// backend/services/ldap_service.go（迁移映射见 docs/IMPL_PLAN_DBX_LDAP.zh-CN.md §3）。
//
// service.go（L-A 路）：连接表与生命周期。
// 相对 tiny-rdm 的改造：
//   - profile 从 SQLite/参数 → lifecycle params 构造（M0 文档 §3.1）；
//   - 去 ConnectionPoolService 多窗口引用跟踪 → 自管 map[connectionID]*connEntry；
//   - withConn 惰性建连 + ldapNeedsReconnect 断线重连一次语义原样保留；
//   - 凭据（bind_password/ntlm_hash）与 Profile 分离，只存内存 connEntry。
package ldapconn

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/go-ldap/ldap/v3"

	"io.dbx.ldap.plugin/internal/lifecycle"
	"io.dbx.ldap.plugin/internal/logbuf"
)

// connTarget 是一次拨号需要的运行时端点（方案 D5：一律拨 runtime.host:port）。
type connTarget struct {
	Host string
	Port int
}

// connEntry 是单个宿主连接的 sidecar 内状态。
type connEntry struct {
	mu sync.Mutex

	profile Profile     // 已 NormalizeProfile 的连接配置（不含凭据）
	secrets bindSecrets // binding: secret；仅存内存，禁止落日志/审计/事件
	target  connTarget  // runtime 拨号端点

	// trustOnce 是会话级证书信任（证书查看器的「信任本次会话」）：内存标志，
	// 断开/换配置重连（条目重建）即失效，不落盘。生效时拨号口径的
	// TLSVerify=false（effectiveProfileLocked），每次建连发 tls-trust-once 审计。
	trustOnce   bool
	conn        *ldap.Conn
	connectedAt int64 // unix ms
	lastUsedAt  int64 // unix ms
	status      string
	lastError   string
}

// effectiveProfileLocked 返回拨号口径的 Profile（调用方须持 entry.mu）：
// trust-once 生效时把 TLSVerify 折成 false——会话级信任与 tls_verify=false
// 走完全同一条建连代码路径，审计层区分来源（tls-trust-once）。存储的
// profile 不动（不可变契约保持）。
func (e *connEntry) effectiveProfileLocked() Profile {
	profile := e.profile
	if e.trustOnce {
		profile.TLSVerify = false
	}
	return profile
}

// closeLocked 关闭底层连接（调用方须持 entry.mu）。
func (e *connEntry) closeLocked() {
	if e.conn != nil {
		_ = e.conn.Close()
		e.conn = nil
	}
	e.status = "closed"
}

// Service 持有全部活动连接；并发安全（SDK 每请求一个 goroutine）。
type Service struct {
	mu    sync.Mutex
	conns map[string]*connEntry

	// searchSessions keep dedicated LDAP connections for incremental paged
	// searches. They are deliberately separate from connEntry.conn: an RFC 2696
	// cookie is connection-scoped, so normal operations must never interleave on
	// the socket that owns a cursor.
	searchSessionsMu sync.Mutex
	searchSessions   map[string]*ldapSearchSession

	// 后台搜索会话回收器（search_sessions.go）：CloseAll 停止并等待退出。
	searchSessionReapStop chan struct{}
	searchSessionReapDone chan struct{}

	// presetsMu 串行化预设的 Load→upsert→Save 读改写（operations.go
	// SavePreset/RemovePreset）：无锁时并发保存互相覆盖（lost update）。
	presetsMu sync.Mutex

	// SchemaCache 供 ldap/schema 实现使用（L-B schema.go 提供的类型）。
	SchemaCache *SchemaCache

	// Audit 是写操作审计回调（§5.3）：由 main 注入（audit.jsonl 落盘 +
	// ldap/audit 事件）。ldapconn 不直接依赖 store/SDK。nil 时静默跳过。
	Audit func(rec AuditRecord)

	// Log 是请求/连接生命周期日志回调（日志面板）：由 main 注入（logbuf
	// 环形缓冲 + ldap/log 事件）。只承载非敏感摘要。nil 时静默跳过。
	Log func(entry logbuf.Entry)

	// Presets 提供预设持久化（main.go 注入 store-backed 实现，见
	// operations.go 的 PresetStore 契约）。nil 时 ldap/presets/* 报错。
	Presets PresetStore

	// dedicatedDialFn 是聚合型大读（K-5：ldap/search 聚合与 ldap/count）
	// 独立短连接的拨号函数（缺省 dialProfile，与真实建连同一套语义）。抽成
	// 字段只为单测注入 stub——真网络拨号不可进单测；领域代码勿在别处改写
	// （与 checkDialFn 同款约束）。
	dedicatedDialFn func(ctx context.Context, profile Profile, target connTarget, secrets bindSecrets) (*ldap.Conn, error)
	// connectDialFn 是 WithConn 惰性建连/断线重连（connectLocked）的拨号
	// 函数（缺省 dialProfile，与真实建连同一套语义）。抽成字段只为单测注入
	// stub（L1 身份双检竞态路径）；领域代码勿在别处改写（同上款约束）。
	connectDialFn func(ctx context.Context, profile Profile, target connTarget, secrets bindSecrets) (*ldap.Conn, error)
	// checkDialFn 是 ldap/check network 段的拨号函数（缺省 dialTransport，
	// 与真实建连同一套 host/port/TLS 语义）。抽成字段只为单测注入 stub——
	// 真网络拨号不可进单测；领域代码勿在别处改写。
	checkDialFn func(profile Profile, target connTarget, timeout time.Duration) (*ldap.Conn, error)
	// checkProbeFn 是 ldap/check bind 段的会话探活（缺省 probeBindSession，
	// RootDSE base 读取）。同上，仅单测注入用。
	checkProbeFn func(conn *ldap.Conn) error
}

// NewService 创建空连接表。
func NewService() *Service {
	svc := &Service{
		conns:           map[string]*connEntry{},
		searchSessions:  map[string]*ldapSearchSession{},
		SchemaCache:     NewSchemaCache(0), // 0 → schema.go 默认 10 分钟 TTL
		dedicatedDialFn: dialProfile,
		connectDialFn:   dialProfile,
		checkDialFn:     dialTransport,
		checkProbeFn:    probeBindSession,
	}
	svc.startSearchSessionReaper(searchSessionReapInterval)
	return svc
}

// NewProfileFromLifecycle 把 lifecycle params 映射为 Profile（manifest §4
// 字段表 → binding 落点，M0 文档 §3.1；M3 补 krb_* / SASL 字段接线）。
// 第二个返回值是连接表内保存的 bind 凭据（不进 Profile，只存 connEntry）。
func NewProfileFromLifecycle(params *lifecycle.Params) (Profile, bindSecrets, error) {
	profile := Profile{
		ID:   params.ConnectionID(),
		Name: params.Connection.Name,
	}
	// use_starttls 审查 M1：严格布尔解析。缺省 false（无 StartTLS）；字段在场
	// 且不可识别时 fail-closed 取 true——宁可连接报错也不静默明文（bind 凭据
	// 会过网）。
	legacyStartTLS := false
	if raw, present := params.Connection.ExternalConfig["use_starttls"]; present {
		if value, ok := configBoolForms(raw); ok {
			legacyStartTLS = value
		} else {
			legacyStartTLS = true
		}
	}
	ldapURL, useStartTLS, err := buildLDAPURL(
		params.Connection.Host,
		params.ConfigString("tls_mode"),
		legacyStartTLS,
	)
	if err != nil {
		return Profile{}, bindSecrets{}, err
	}
	profile.URL = ldapURL
	profile.UseStartTLS = useStartTLS
	profile.BaseDN = params.ConfigString("base_dn")
	profile.AuthType = params.ConfigString("auth_type")
	profile.BindDN = params.ConfigString("bind_dn")
	profile.Username = firstLDAPNonEmpty(params.ConfigString("username"), params.Connection.Username)
	profile.Domain = params.ConfigString("domain")
	profile.AuthzID = params.ConfigString("authz_id")
	profile.NTLMHash = params.SecretString("ntlm_hash")
	// tls_verify 缺省 true（manifest §4 默认值）：字段未下发时保持 true。
	// fail-closed：ConfigBool 对不可解析值缺省返回 false，会让 "yes"/数字 1
	// 这类宿主表单形态静默关闭证书校验（MITM 可截获 bind 凭据），故此处
	// 单独解析——只有显式 false 形态才关校验，其余一律保持 true。
	if raw, present := params.Connection.ExternalConfig["tls_verify"]; present {
		profile.TLSVerify = configTLSVerify(raw)
	} else {
		profile.TLSVerify = true
	}
	profile.TLSCAPath = params.ConfigString("tls_ca_path")
	profile.TLSServerName = params.ConfigString("tls_server_name")
	// mTLS 客户端证书路径（tls_mode ∈ starttls|ldaps 时表单可见）。
	profile.TLSClientCertPath = params.ConfigString("tls_client_cert_path")
	profile.TLSClientKeyPath = params.ConfigString("tls_client_key_path")
	profile.SASLHost = params.ConfigString("sasl_host")
	profile.SASLQoP = params.ConfigString("sasl_qop")
	profile.SASLMutualAuth = false
	// sasl_mutual_auth 审查 M1：严格布尔解析；缺省/不可识别均 false（非安全
	// 门禁，保持与字段缺失时一致的缺省行为）。
	if raw, present := params.Connection.ExternalConfig["sasl_mutual_auth"]; present {
		if value, ok := configBoolForms(raw); ok {
			profile.SASLMutualAuth = value
		}
	}
	// M3 kerberos：manifest krb_* 字段（auth_type=kerberos 时 visible）。
	profile.Kerberos = &LDAPKerberosConfig{
		CredentialType: params.ConfigString("krb_credential_type"),
		Username:       params.ConfigString("krb_username"),
		Realm:          params.ConfigString("krb_realm"),
		KDCHost:        params.ConfigString("krb_kdc_host"),
		KDCPort:        params.ConfigInt("krb_kdc_port"),
		KeytabPath:     params.ConfigString("krb_keytab_path"),
		CCachePath:     params.ConfigString("krb_ccache_path"),
		Krb5ConfPath:   params.ConfigString("krb5_conf_path"),
	}
	profile.TimeoutSeconds = params.ConfigInt("timeout_secs")
	// 拨号窗口独立档（dial/read 两档超时）：0/缺省 = 回落 timeout_secs。
	profile.DialTimeoutSeconds = params.ConfigInt("dial_timeout_secs")
	// 只读门禁收敛：连接表单 read_only（插件特定配置项）∥ 宿主标准 read_only
	// （ConnectionConfig 通用连接设置）。审查 M1：表单 read_only 走严格布尔
	// 解析——不可识别形态 fail-closed 取 true（写操作被放行比被拒危险）。
	readOnlyForm := false
	if raw, present := params.Connection.ExternalConfig["read_only"]; present {
		if value, ok := configBoolForms(raw); ok {
			readOnlyForm = value
		} else {
			readOnlyForm = true
		}
	}
	profile.ReadOnly = readOnlyForm || params.Connection.ReadOnly
	profile.AllowedBaseDNs = params.ConfigStringSlice("allowed_base_dns")
	profile.AllowedWriteBaseDNs = params.ConfigStringSlice("allowed_write_base_dns")
	profile.BlockedAttributes = params.ConfigStringSlice("blocked_attributes")
	if len(profile.BlockedAttributes) == 0 {
		profile.BlockedAttributes = DefaultLDAPBlockedAttributes()
	}

	secrets := bindSecrets{
		BindPassword:     params.SecretString("bind_password"),
		KerberosPassword: params.SecretString("krb_password"),
	}
	return NormalizeProfile(profile), secrets, nil
}

// configBoolForms 严格布尔解析：真值形态（true/t/yes/y/on/非零数字/bool）→
// (true,true)，假值形态（false/f/no/n/off/数字0）→ (false,true)，不可识别
// 形态 → (_,false)。ConfigBool 对不可识别值缺省 false——"yes"/数字 1 这类
// 宿主表单形态会静默变 false，read_only 门禁 fail-open、use_starttls 明文
// 降级都源于此（审查 M1）；安全相关布尔一律走本解析并按调用方 fail-closed
// 方向定不可识别时的缺省。字段在场但为 JSON null 同样落「不可识别」：
// 复审 C-L4 确认这是接受的设计取舍——宿主按 manifest 默认值落盘不会产
// null，一旦出现宁取安全方向（read_only=true、use_starttls=true）。
func configBoolForms(raw any) (value, ok bool) {
	switch typed := raw.(type) {
	case bool:
		return typed, true
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "true", "t", "yes", "y", "on", "1":
			return true, true
		case "false", "f", "no", "n", "off", "0":
			return false, true
		}
		return false, false
	case float64:
		return typed != 0, true
	default:
		return false, false
	}
}

// configTLSVerify tls_verify 的 fail-closed 解析：只有显式 false 形态才关闭
// 证书校验，bool/字符串/数字之外的形态一律保持 true（MITM 可截获 bind 凭据
// 的方向绝不能是缺省）。
func configTLSVerify(raw any) bool {
	if value, ok := configBoolForms(raw); ok {
		return value
	}
	return true
}

// buildLDAPURL 由连接表单组装 profile.URL：host 绑定按 ssh 族约定存裸主机名
// （加密由 tls_mode 选择：none/starttls/ldaps），端口经 binding port →
// runtime.port 下发，拨号时空缺按 scheme 缺省（dial.go ldapURLPort）。
// 兼容旧连接：host 绑定存的是完整 ldap/ldaps/ldapi URL 时原样透传，
// StartTLS 沿用旧 use_starttls 字段（落在 ldaps URL 上时在配置解析期拒绝）。
func buildLDAPURL(connHost, tlsMode string, legacyStartTLS bool) (string, bool, error) {
	connHost = strings.TrimSpace(connHost)
	if connHost == "" {
		return "", false, fmt.Errorf("connection host is required")
	}
	if strings.Contains(connHost, "://") {
		parsed, err := url.Parse(connHost)
		if err != nil {
			return "", false, fmt.Errorf("parse ldap url: %w", err)
		}
		switch strings.ToLower(parsed.Scheme) {
		case "ldap", "ldaps", "ldapi":
			// 互斥冲突前置到配置解析期（dial 层保留同义兜底）：带 StartTLS 的
			// 旧字段落在 ldaps URL 上是逻辑矛盾，保存连接时就应报错，而不是
			// 等拨号建立后才失败。
			if legacyStartTLS && (strings.EqualFold(parsed.Scheme, "ldaps") || strings.EqualFold(parsed.Scheme, "ldapi")) {
				// ldapi 同拒：unix socket 上发起 StartTLS 必败（与 dial 层守卫
				// 对称，配置解析期就报错，审查修复）。
				return "", false, fmt.Errorf("startTLS cannot be combined with an %s url", parsed.Scheme)
			}
			return connHost, legacyStartTLS, nil
		default:
			return "", false, fmt.Errorf("unsupported ldap url scheme %q", parsed.Scheme)
		}
	}
	// 裸主机名（含 IPv6 字面量）；误填 host:port 时明确指向端口字段。
	if _, _, err := net.SplitHostPort(connHost); err == nil {
		return "", false, fmt.Errorf("host %q must not include a port; use the port field", connHost)
	}
	scheme := "ldap"
	useStartTLS := false
	switch strings.ToLower(strings.TrimSpace(tlsMode)) {
	case "", "none":
	case "starttls":
		useStartTLS = true
	case "ldaps":
		scheme = "ldaps"
	default:
		return "", false, fmt.Errorf("unsupported tls mode %q", tlsMode)
	}
	if strings.Contains(connHost, ":") {
		// 裸 IPv6 字面量（host:port 形态已被上方守卫拒绝）。
		connHost = "[" + connHost + "]"
	}
	ldapURL := scheme + "://" + connHost
	if _, err := url.Parse(ldapURL); err != nil {
		return "", false, fmt.Errorf("parse ldap url: %w", err)
	}
	return ldapURL, useStartTLS, nil
}

// Connect 处理 connection/connect：解析 lifecycle params → 存连接表。
// 惰性建连（首个领域调用才 dial+bind，对齐 tiny-rdm withConn 语义）；
// 配置变化的重注册覆盖配置并断开旧实例；配置逐字段一致的同 id 重注册
// （审查 H-B1：宿主桥接的 MCP 调用每次都带 lifecycle 重放 connect）是
// 无操作——不换条目、不断搜索会话、不失效 schema 缓存。此前无条件替换
// 会让每次工具调用重置在跑连接：用户进行中的分页搜索全部作废、10 分钟
// schema 缓存清空、下次操作被迫重连。
func (s *Service) Connect(params *lifecycle.Params) error {
	profile, bindPassword, err := NewProfileFromLifecycle(params)
	if err != nil {
		return err
	}
	if profile.ID == "" {
		return fmt.Errorf("connection.id is required")
	}
	target := connTarget{Host: params.Runtime.Host, Port: params.Runtime.Port}

	entry := &connEntry{
		profile: profile,
		secrets: bindPassword,
		target:  target,
		status:  "idle",
	}

	s.mu.Lock()
	old := s.conns[profile.ID]
	sameConfig := old != nil && !connectionConfigChanged(old, profile, bindPassword, target)
	if !sameConfig {
		s.conns[profile.ID] = entry
	}
	s.mu.Unlock()
	if sameConfig {
		return nil
	}

	// 覆盖旧实例：断开旧连接（closeLocked 置 closed；条目已被替换，直接丢弃）。
	if old != nil {
		old.mu.Lock()
		old.closeLocked()
		old.mu.Unlock()
	}
	// A reconnect/reconfiguration invalidates any cursor made for this id.
	s.cancelSearchSessionsForConnection(profile.ID)
	// 同 id 重复 connect 可能换了服务器/凭据（连接编辑后重连），旧 schema
	// 元数据必须失效，否则最长 10 分钟内会拿到上一台服务器的 schema。
	s.invalidateSchema(profile.ID)
	return nil
}

// connectionConfigChanged 判定重注册的连接配置是否变化：凭据与拨号端点
// 直接比较（均为可比结构体），Profile 逐字段 DeepEqual（含 slice/指针，
// 两侧都出自 NormalizeProfile，表示法确定）。profile/secrets/target 在
// connEntry 构造后不可变，无锁读安全（同 Disconnect 处的既有约定）。
func connectionConfigChanged(old *connEntry, profile Profile, secrets bindSecrets, target connTarget) bool {
	if old.secrets != secrets || old.target != target {
		return true
	}
	return !reflect.DeepEqual(old.profile, profile)
}

// Test 处理 connection/test：立即 dial + bind +（有 baseDn 时）base scope
// 读 1 条；成功返回描述 message。不缓存连接、不残留状态（§5.1）。
func (s *Service) Test(ctx context.Context, params *lifecycle.Params) (string, error) {
	profile, secrets, err := NewProfileFromLifecycle(params)
	if err != nil {
		return "", err
	}
	if profile.ID == "" {
		return "", fmt.Errorf("connection.id is required")
	}
	// 审查 L2：baseDN 与其他读路径同款裸控制字符拒绝（H1 纵深），探测请求
	// 不把配置里的裸换行/空字节 DN 原样发往服务端。
	if profile.BaseDN != "" {
		normalized, err := normalizeLDAPReadDN(profile.BaseDN)
		if err != nil {
			return "", err
		}
		profile.BaseDN = normalized
	}
	target := connTarget{Host: params.Runtime.Host, Port: params.Runtime.Port}

	ctx, cancel := contextWithTimeout(ctx, profile)
	defer cancel()

	conn, err := dialProfile(ctx, profile, target, secrets)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	s.emitTLSInsecureAudit(profile)

	message := fmt.Sprintf("connected to %s (auth=%s)", profile.URL, profile.AuthType)
	if baseDN := profile.BaseDN; baseDN != "" {
		result, err := conn.Search(newBaseProbeRequest(baseDN))
		if err != nil {
			return "", fmt.Errorf("read base dn: %w", err)
		}
		message = fmt.Sprintf("%s; base %s returned %d entrie(s)", message, baseDN, len(result.Entries))
	}
	return message, nil
}

// Disconnect 处理 connection/disconnect：关闭并移除连接表条目；幂等。
func (s *Service) Disconnect(connectionID string) {
	if connectionID == "" {
		return
	}
	s.mu.Lock()
	entry := s.conns[connectionID]
	delete(s.conns, connectionID)
	s.mu.Unlock()
	if entry == nil {
		return
	}
	entry.mu.Lock()
	entry.closeLocked()
	entry.mu.Unlock()
	// profile 构造后不可变，解锁后读安全；主动断开留痕（幂等路径 entry==nil
	// 不记，避免重复 disconnect 刷屏）。
	s.EmitLog(logbuf.Entry{
		Level:        "info",
		Method:       "disconnect",
		ConnectionID: connectionID,
		Target:       entry.profile.URL,
		Result:       "ok",
		Source:       "system",
	})
	s.cancelSearchSessionsForConnection(connectionID)
	s.invalidateSchema(connectionID)
}

// CloseAll 在进程退出前释放全部连接（Serve() 返回后调用，M0 §3.2）。
func (s *Service) CloseAll() {
	s.stopSearchSessionReaper()
	s.mu.Lock()
	entries := make([]*connEntry, 0, len(s.conns))
	for id, entry := range s.conns {
		entries = append(entries, entry)
		delete(s.conns, id)
	}
	s.mu.Unlock()
	for _, entry := range entries {
		entry.mu.Lock()
		entry.closeLocked()
		entry.mu.Unlock()
	}
	s.cancelAllSearchSessions()
}

// Get 返回连接的 Profile 副本（凭据字段不在 Profile 上）。
func (s *Service) Get(connectionID string) (Profile, error) {
	entry := s.lookup(connectionID)
	if entry == nil {
		return Profile{}, errConnectionNotFound(connectionID)
	}
	return entry.profile, nil
}

// WithConn 语义对照 tiny-rdm ldap_service.go withConn(:970)：
// 惰性建连（conn == nil 时 dial+bind）→ 执行 fn → 判定可重连错误时
// 关闭旧连接并重连一次重试 fn。同一连接的操作经 entry.mu 串行化。
// 读路径专用：重试对可安全重放的操作；写操作必须走 WithConnOnce（M-B1）。
func (s *Service) WithConn(ctx context.Context, connectionID string, fn func(conn *ldap.Conn) error) error {
	return s.withConn(ctx, connectionID, true, fn)
}

// WithConnOnce 与 WithConn 同语义但不重试：连接级可重连错误只关闭死连接
// 并原样上抛（审查 M-B1：写操作——Add/Modify/Del/ModifyDN/PasswdModify/
// 子树删除——的响应包丢失时服务端可能已应用变更，自动重试会把已生效的
// 写入重放成向用户报 AlreadyExists/NoSuchObject 类错误，且审计同时出现
// 失败行与真实服务端变更）。关闭后由下一次领域调用惰性重连。
func (s *Service) WithConnOnce(ctx context.Context, connectionID string, fn func(conn *ldap.Conn) error) error {
	return s.withConn(ctx, connectionID, false, fn)
}

func (s *Service) withConn(ctx context.Context, connectionID string, retry bool, fn func(conn *ldap.Conn) error) error {
	entry := s.lookup(connectionID)
	if entry == nil {
		return errConnectionNotFound(connectionID)
	}

	entry.mu.Lock()
	defer entry.mu.Unlock()

	ctx, cancel := contextWithTimeout(ctx, entry.profile)
	defer cancel()

	if entry.conn == nil {
		if err := s.connectLocked(ctx, entry); err != nil {
			return err
		}
	}

	entry.conn.SetTimeout(time.Duration(entry.profile.TimeoutSeconds) * time.Second)
	err := fn(entry.conn)
	entry.lastUsedAt = time.Now().UnixMilli()
	if err == nil {
		entry.status = "connected"
		entry.lastError = ""
		return nil
	}
	if !ldapNeedsReconnect(err) {
		entry.status = "error"
		entry.lastError = err.Error()
		return err
	}
	// 断线：retry=true 重连一次重试 fn；retry=false 只关死连接上抛
	//（写路径 at-most-once）。
	entry.closeLocked()
	if !retry {
		entry.status = "error"
		entry.lastError = err.Error()
		return err
	}
	if reconnectErr := s.connectLocked(ctx, entry); reconnectErr != nil {
		return reconnectErr
	}
	err = fn(entry.conn)
	entry.lastUsedAt = time.Now().UnixMilli()
	if err != nil {
		entry.status = "error"
		entry.lastError = err.Error()
		return err
	}
	entry.status = "connected"
	entry.lastError = ""
	// 请求中途透明重连成功：warn 留痕（请求层只会看到本次请求 ok，连接抖动
	// 只有这里有痕）。
	s.EmitLog(logbuf.Entry{
		Level:        "warn",
		Method:       "reconnect",
		ConnectionID: entry.profile.ID,
		Target:       fmt.Sprintf("%s:%d", entry.target.Host, entry.target.Port),
		Result:       "ok",
		Source:       "system",
	})
	return nil
}

// SnapshotStatuses 返回连接状态表（契约 §5.2 ldap/connections/statuses；
// operations.go 的占位方法由 L-B 包装此快照）。凭据不出现。
func (s *Service) SnapshotStatuses() []LDAPConnectionStatus {
	s.mu.Lock()
	entries := make([]*connEntry, 0, len(s.conns))
	for _, entry := range s.conns {
		entries = append(entries, entry)
	}
	s.mu.Unlock()

	statuses := make([]LDAPConnectionStatus, 0, len(entries))
	for _, entry := range entries {
		entry.mu.Lock()
		statuses = append(statuses, LDAPConnectionStatus{
			ConnectionID: entry.profile.ID,
			Name:         entry.profile.Name,
			URL:          entry.profile.URL,
			BaseDN:       entry.profile.BaseDN,
			Status:       statusForContract(entry.status),
			ReadOnly:     entry.profile.ReadOnly,
			ConnectedAt:  entry.connectedAt,
			LastUsedAt:   entry.lastUsedAt,
			Error:        entry.lastError,
		})
		entry.mu.Unlock()
	}
	return statuses
}

// EmitAudit 触发审计回调（nil 安全）。领域层写操作成功/拒绝后调用。
func (s *Service) EmitAudit(rec AuditRecord) {
	if s.Audit == nil {
		return
	}
	s.Audit(rec)
}

// EmitLog 触发生命周期日志回调（nil 安全）。Level/Result 由调用方给定；
// Seq/At 由 logbuf.Buffer.Append 统一填充，此处无需预置。
func (s *Service) EmitLog(entry logbuf.Entry) {
	if s.Log == nil {
		return
	}
	s.Log(entry)
}

// connectLocked 拨号并 bind（调用方须持 entry.mu），语义对照
// tiny-rdm connectRuntimeLocked(:1035)。审查 L1：拨号前后对连接表条目做
// 身份双检（对齐 search_sessions.go addSearchSession）——Disconnect 幂等
// 且不等 entry.mu，本条目可能在拨号期间已被移出连接表；此时把新连接装进
// 孤儿条目会永久泄漏 fd，改为关闭新连接并放弃重建（调用方拿到错误后对
// （重新）注册的连接重试）。
func (s *Service) connectLocked(ctx context.Context, entry *connEntry) error {
	if !s.connectionEntryCurrent(entry) {
		return errEntryDetached(entry.profile.ID)
	}
	conn, err := s.connectDialFn(ctx, entry.effectiveProfileLocked(), entry.target, entry.secrets)
	if err != nil {
		entry.status = "error"
		entry.lastError = err.Error()
		return err
	}
	if !s.connectionEntryCurrent(entry) {
		_ = conn.Close()
		return errEntryDetached(entry.profile.ID)
	}
	entry.conn = conn
	now := time.Now().UnixMilli()
	entry.connectedAt = now
	entry.lastUsedAt = now
	entry.status = "connected"
	entry.lastError = ""
	// 调用方（withConn）已持 entry.mu：trustOnce/effectiveProfile 直接读。
	s.emitTLSAudit(entry.effectiveProfileLocked(), entry.trustOnce)
	// 惰性建连成功留痕（首次领域调用/断线重连都会走到这里；失败路径由请求
	// 层日志覆盖，不在此重复记 error）。
	s.EmitLog(logbuf.Entry{
		Level:        "info",
		Method:       "connect",
		ConnectionID: entry.profile.ID,
		Target:       fmt.Sprintf("%s:%d", entry.target.Host, entry.target.Port),
		Result:       "ok",
		Source:       "system",
	})
	return nil
}

// connectionEntryCurrent 身份双检（search_sessions.go addSearchSession 同款）：
// entry 是否仍是连接表中该 id 的当前条目。
func (s *Service) connectionEntryCurrent(entry *connEntry) bool {
	s.mu.Lock()
	current := s.conns[entry.profile.ID]
	s.mu.Unlock()
	return current == entry
}

// errEntryDetached 条目已被并发 Disconnect 移出连接表（身份双检失败）的
// 统一错误面：指向重试而非误导为配置错误。
func errEntryDetached(connectionID string) error {
	return fmt.Errorf("connection %q was disconnected while connecting; retry the operation", connectionID)
}

// emitTLSAudit 在本次建连实际启用 TLS（ldaps 或 StartTLS）且证书校验被跳过
// 时发一条审计记录（每次建连一条，检查/独立拨号与共享建连同承诺；dial 成功
// 后触发）。trust-once 优先记 tls-trust-once（用户在证书查看器显式信任、
// 未持久化），否则按连接配置的 tls_verify=false 记 tls-insecure。
// target 不含凭据，仅记录 URL；审查 M1：Result 保持 ok/denied/error 三值
// 契约（不引入第四值 warning——前端 auditFeed 会把越约值折算成红色 error
// 误导排障），警示语义放 Detail 字段透出。
func (s *Service) emitTLSAudit(profile Profile, trustOnce bool) {
	if profile.TLSVerify {
		return
	}
	scheme := ""
	if parsed, err := url.Parse(profile.URL); err == nil {
		scheme = strings.ToLower(parsed.Scheme)
	}
	if scheme != "ldaps" && !profile.UseStartTLS {
		return
	}
	if trustOnce {
		s.EmitAudit(AuditRecord{
			ConnectionID: profile.ID,
			Action:       "tls-trust-once",
			Target:       profile.URL,
			Result:       "ok",
			Detail:       "warning: TLS certificate verification bypassed for this session (user-approved in certificate viewer); not persisted",
		})
		return
	}
	s.EmitAudit(AuditRecord{
		ConnectionID: profile.ID,
		Action:       "tls-insecure",
		Target:       profile.URL,
		Result:       "ok",
		Detail:       "warning: tls_verify=false, TLS server certificate verification skipped (InsecureSkipVerify)",
	})
}

// emitTLSInsecureAudit 是 emitTLSAudit 的非信任入口（连接配置口径）。
func (s *Service) emitTLSInsecureAudit(profile Profile) {
	s.emitTLSAudit(profile, false)
}

func (s *Service) lookup(connectionID string) *connEntry {
	connectionID = strings.TrimSpace(connectionID)
	if connectionID == "" {
		return nil
	}
	s.mu.Lock()
	entry := s.conns[connectionID]
	s.mu.Unlock()
	return entry
}

func (s *Service) invalidateSchema(connectionID string) {
	if s.SchemaCache != nil {
		s.SchemaCache.Invalidate(connectionID)
	}
}

func errConnectionNotFound(connectionID string) error {
	return fmt.Errorf("connection %q is not connected; call connection/connect first", connectionID)
}

// statusForContract 把内部 status 折算为契约三态：connected | idle | error。
func statusForContract(status string) string {
	switch status {
	case "connected":
		return "connected"
	case "error":
		return "error"
	default: // idle（connect 后未建连）、closed
		return "idle"
	}
}
