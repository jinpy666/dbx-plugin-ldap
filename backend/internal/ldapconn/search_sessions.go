package ldapconn

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	ldap "github.com/go-ldap/ldap/v3"

	"github.com/google/uuid"
)

// Search sessions intentionally have a modest lifetime and cap. A paging
// cookie keeps server-side state, so allowing abandoned cursors to accumulate
// would otherwise consume both server and sidecar connections indefinitely.
const (
	defaultSearchSessionPageSize = 50
	searchSessionTTL             = 2 * time.Minute
	maxSearchSessions            = 16
)

// searchSessionReapInterval 后台回收器扫描周期（var 供测试注入短周期）。
// TTL 2 分钟：被弃游标的独立连接最迟约 2.5 分钟内释放——此前回收只依赖
// 下一次 SearchStart/Next 惰性触发，客户端弃游标后连接会驻留到进程退出。
var searchSessionReapInterval = 30 * time.Second

// startSearchSessionReaper 启动后台回收循环；stopSearchSessionReaper 停止
// 并等待退出（CloseAll 调用，避免 goroutine 与循环泄漏）。周期以参数在
// 创建时捕获：goroutine 不回读包级变量，杜绝与测试注入的写竞争。
func (s *Service) startSearchSessionReaper(interval time.Duration) {
	stop := make(chan struct{})
	done := make(chan struct{})
	s.searchSessionReapStop = stop
	s.searchSessionReapDone = done
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				s.pruneExpiredSearchSessions()
			}
		}
	}()
}

func (s *Service) stopSearchSessionReaper() {
	if s.searchSessionReapStop == nil {
		return
	}
	close(s.searchSessionReapStop)
	<-s.searchSessionReapDone
	s.searchSessionReapStop = nil
	s.searchSessionReapDone = nil
}

// ldapSearchSession owns one independently bound LDAP connection. RFC 2696
// does not permit its opaque cookie to be moved to another connection.
type ldapSearchSession struct {
	mu sync.Mutex

	id           string
	connectionID string
	profile      Profile
	conn         *ldap.Conn
	baseDN       string
	filter       string
	scope        int
	derefAliases int
	attributes   []string
	typesOnly    bool
	pageSize     uint32
	remaining    int // 0 means no client-side size limit
	cookie       []byte
	// referrals 是会话级累计的延续引用 URI（referral report 语义，封顶
	// maxReportedReferrals）；所有读写都在 session.mu（nextSearchSession）内。
	referrals []string
	// sortKey 是可选的 RFC 2891 排序键（nil = 不排序）。排序控件随每个分页
	// 请求重复下发，服务器才能在 RFC 2696 cookie 翻页时保持同一排序序。
	sortKey   *ldap.SortKey
	expiresAt time.Time
	closed    bool
}

// SearchStart opens an isolated, short-lived RFC 2696 paging session and
// returns exactly its first page. Existing Search keeps its aggregate API for
// compatibility; callers that need a responsive first paint use this method.
func (s *Service) SearchStart(ctx context.Context, req LDAPSearchSessionRequest) (LDAPSearchSessionResult, error) {
	// 先取条目并在同一次 entry.mu 临界区快照 profile/secrets/target：拆成
	// "validate 里 Get 一次 + 这里 lookup 一次" 时，并发 Connect 换代可能
	// 组合出旧 profile（TLS 策略/超时）配新 secrets/target 的错配拨号。
	// 拨号期间的换代仍由 addSearchSession 的 identity 复查兜底（会话不安装）。
	entry := s.lookup(req.ConnectionID)
	if entry == nil {
		return LDAPSearchSessionResult{}, errConnectionNotFound(req.ConnectionID)
	}
	// Snapshot the current connection settings, then dial a connection owned by
	// this cursor. Holding entry.mu only for the copy avoids blocking all normal
	// LDAP operations while the user pages through a large result set.
	entry.mu.Lock()
	profile := entry.effectiveProfileLocked()
	secrets := entry.secrets
	target := entry.target
	trustOnce := entry.trustOnce
	entry.mu.Unlock()

	baseDN, filter, attrs, err := s.validateSearchSessionRequest(req, profile)
	if err != nil {
		return LDAPSearchSessionResult{}, err
	}

	pageSize := normalizeLDAPPageSize(req.PageSize)
	if pageSize == 0 {
		pageSize = defaultSearchSessionPageSize
	}
	if err := s.ensureSearchSessionCapacity(); err != nil {
		return LDAPSearchSessionResult{}, err
	}

	requestCtx, cancel := contextWithTimeout(ctx, profile)
	defer cancel()
	conn, err := dialProfile(requestCtx, profile, target, secrets)
	if err != nil {
		return LDAPSearchSessionResult{}, err
	}
	// TLS 校验跳过审计留痕（trust-once / tls_verify=false）：会话专属连接
	// 与共享建连同承诺。
	s.emitTLSAudit(profile, trustOnce)

	session := &ldapSearchSession{
		id:           uuid.NewString(),
		connectionID: strings.TrimSpace(req.ConnectionID),
		profile:      profile,
		conn:         conn,
		baseDN:       baseDN,
		filter:       filter,
		scope:        ldapSearchScope(req.Scope),
		derefAliases: ldapDerefAliases(req.DerefAliases),
		attributes:   attrs,
		typesOnly:    req.TypesOnly,
		pageSize:     pageSize,
		remaining:    normalizeLDAPSizeLimit(req.SizeLimit),
	}
	// RFC 2891 可选排序：sortBy 空 = sortKey nil（不注入控件）。
	if sortControl, ok := newLDAPSortControl(req.SortBy, req.SortOrder).(*ldap.ControlServerSideSorting); ok && sortControl != nil && len(sortControl.SortKeys) == 1 {
		session.sortKey = sortControl.SortKeys[0]
	}

	// Do not install a cursor if a concurrent reconnect/disconnect replaced the
	// connection configuration while this dedicated connection was being dialed.
	if err := s.addSearchSession(entry, session); err != nil {
		_ = conn.Close()
		return LDAPSearchSessionResult{}, err
	}
	result, err := s.nextSearchSession(ctx, session)
	if err != nil {
		s.removeAndCloseSearchSession(session.id, session)
		return LDAPSearchSessionResult{}, err
	}
	if !result.HasMore {
		s.removeAndCloseSearchSession(session.id, session)
	}
	return result, nil
}

// SearchNext returns the next server page without repeating the LDAP search.
func (s *Service) SearchNext(ctx context.Context, req LDAPSearchSessionNextRequest) (LDAPSearchSessionResult, error) {
	session, err := s.findSearchSession(req.ConnectionID, req.SearchID)
	if err != nil {
		return LDAPSearchSessionResult{}, err
	}
	result, err := s.nextSearchSession(ctx, session)
	if err != nil {
		s.removeAndCloseSearchSession(session.id, session)
		return LDAPSearchSessionResult{}, err
	}
	if !result.HasMore {
		s.removeAndCloseSearchSession(session.id, session)
	}
	return result, nil
}

// SearchCancel explicitly stops a cursor. It is idempotent so UI cleanup may
// safely call it after a final page auto-releases the cursor.
func (s *Service) SearchCancel(_ context.Context, req LDAPSearchSessionCancelRequest) error {
	connectionID := strings.TrimSpace(req.ConnectionID)
	searchID := strings.TrimSpace(req.SearchID)
	if searchID == "" {
		return fmt.Errorf("searchId is required")
	}
	s.searchSessionsMu.Lock()
	session := s.searchSessions[searchID]
	if session != nil && session.connectionID == connectionID {
		delete(s.searchSessions, searchID)
	} else {
		session = nil
	}
	s.searchSessionsMu.Unlock()
	if session != nil {
		session.close()
	}
	return nil
}

// validateSearchSessionRequest 校验请求（profile 由调用方传入：SearchStart
// 在同一 entry 快照里取，避免二次查找的跨代错配）。
func (s *Service) validateSearchSessionRequest(req LDAPSearchSessionRequest, profile Profile) (string, string, []string, error) {
	baseDN := strings.TrimSpace(req.BaseDN)
	if baseDN == "" {
		baseDN = profile.BaseDN
	}
	if baseDN == "" {
		return "", "", nil, fmt.Errorf("baseDn is required")
	}
	// 控制字符 DN 门控与 Search/Count/GetEntry/Compare 对齐（H1 纵深）：
	// go-ldap ParseDN 接受裸换行等控制字符，缺这道门会让分页会话路径
	// 重新引入注入面并落进 read-policy 审计 Target。
	if _, err := normalizeLDAPReadDN(baseDN); err != nil {
		return "", "", nil, err
	}
	filter := strings.TrimSpace(req.Filter)
	if filter == "" {
		filter = "(objectClass=*)"
	}
	if err := validateLDAPFilter(filter); err != nil {
		return "", "", nil, err
	}
	if err := ensureLDAPReadAllowed(profile, baseDN); err != nil {
		s.EmitAudit(AuditRecord{ConnectionID: req.ConnectionID, Action: "read-policy", Target: baseDN, Result: "denied", Detail: err.Error()})
		return "", "", nil, err
	}
	return baseDN, filter, effectiveReadAttributes(profile, req.Attributes), nil
}

func (s *Service) ensureSearchSessionCapacity() error {
	s.pruneExpiredSearchSessions()
	s.searchSessionsMu.Lock()
	count := len(s.searchSessions)
	s.searchSessionsMu.Unlock()
	if count >= maxSearchSessions {
		return fmt.Errorf("too many active LDAP search sessions (maximum %d); cancel or wait for an existing search to expire", maxSearchSessions)
	}
	return nil
}

func (s *Service) addSearchSession(entry *connEntry, session *ldapSearchSession) error {
	// See SearchStart: re-check identity at installation to avoid retaining a
	// cursor made against a profile just replaced by connection/connect.
	s.mu.Lock()
	current := s.conns[session.connectionID]
	s.mu.Unlock()
	if current != entry {
		return fmt.Errorf("connection %q changed while starting search; start a new search", session.connectionID)
	}
	s.searchSessionsMu.Lock()
	defer s.searchSessionsMu.Unlock()
	if len(s.searchSessions) >= maxSearchSessions {
		return fmt.Errorf("too many active LDAP search sessions (maximum %d); cancel or wait for an existing search to expire", maxSearchSessions)
	}
	s.searchSessions[session.id] = session
	return nil
}

func (s *Service) findSearchSession(connectionID, searchID string) (*ldapSearchSession, error) {
	s.pruneExpiredSearchSessions()
	connectionID = strings.TrimSpace(connectionID)
	searchID = strings.TrimSpace(searchID)
	if searchID == "" {
		return nil, fmt.Errorf("searchId is required")
	}
	s.searchSessionsMu.Lock()
	session := s.searchSessions[searchID]
	s.searchSessionsMu.Unlock()
	if session == nil || session.connectionID != connectionID {
		return nil, fmt.Errorf("unknown or expired searchId; start a new search")
	}
	return session, nil
}

func (s *Service) nextSearchSession(ctx context.Context, session *ldapSearchSession) (LDAPSearchSessionResult, error) {
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.closed {
		return LDAPSearchSessionResult{}, fmt.Errorf("search session is closed")
	}
	if time.Now().After(session.expiresAt) && !session.expiresAt.IsZero() {
		return LDAPSearchSessionResult{}, fmt.Errorf("search session expired; start a new search")
	}

	requestCtx, cancel := contextWithTimeout(ctx, session.profile)
	defer cancel()
	if err := requestCtx.Err(); err != nil {
		return LDAPSearchSessionResult{}, err
	}
	session.conn.SetTimeout(time.Duration(session.profile.TimeoutSeconds) * time.Second)
	paging := ldap.NewControlPaging(session.pageSize)
	paging.SetCookie(session.cookie)
	controls := []ldap.Control{paging}
	// 排序控件随每页重复下发：RFC 2696 的 cookie 只表达游标位置，排序键
	// 必须由每个请求自带，服务器才能续用同一排序（GAP §5；与 Search 的
	// pagedSearchEntries 路径同一语义）。
	if session.sortKey != nil {
		controls = append(controls, ldap.NewControlServerSideSortingWithSortKeys([]*ldap.SortKey{session.sortKey}))
	}
	request := ldap.NewSearchRequest(session.baseDN, session.scope, session.derefAliases, 0, 0, session.typesOnly, session.filter, session.attributes, controls)
	ldapResult, err := session.conn.Search(request)
	if err != nil {
		return LDAPSearchSessionResult{}, err
	}
	for _, uri := range ldapResult.Referrals {
		if len(session.referrals) >= maxReportedReferrals {
			break
		}
		session.referrals = append(session.referrals, uri)
	}

	entries := ldapEntriesToTypes(ldapResult.Entries, s.ldapBinaryValuePredicate(session.connectionID))
	blockedFilter := newLDAPBlockedAttributeFilter(session.profile)
	for i := range entries {
		entries[i] = blockedFilter(entries[i])
	}
	truncated := false
	if session.remaining > 0 {
		if len(entries) >= session.remaining {
			entries = entries[:session.remaining]
			truncated = true
			session.remaining = 0
		} else {
			session.remaining -= len(entries)
		}
	}

	var nextCookie []byte
	if control, ok := ldap.FindControl(ldapResult.Controls, ldap.ControlTypePaging).(*ldap.ControlPaging); ok && control != nil {
		nextCookie = append([]byte(nil), control.Cookie...)
	}
	session.cookie = nextCookie
	hasMore := len(nextCookie) > 0 && !truncated
	session.expiresAt = time.Now().Add(searchSessionTTL)
	response := LDAPSearchSessionResult{
		SearchID:   session.id,
		Entries:    entries,
		Count:      len(entries),
		HasMore:    hasMore,
		Truncated:  truncated,
		BaseDN:     session.baseDN,
		Filter:     session.filter,
		SortResult: sortResultFromControls(ldapResult.Controls),
		// 累计快照：调用方无需跨页合并，以最新响应为准。
		Referrals: append([]string(nil), session.referrals...),
	}
	return response, nil
}

func (s *Service) pruneExpiredSearchSessions() {
	now := time.Now()
	var expired []*ldapSearchSession
	s.searchSessionsMu.Lock()
	for id, session := range s.searchSessions {
		// TryLock：正在翻页/关闭的会话（session.mu 被网络请求持有，最长一
		// 个读超时）直接跳过本轮。绝不能在持有 searchSessionsMu 时阻塞在
		// session.mu——否则一条慢搜索会把 SearchStart/Next/Cancel 乃至连接
		// connect/disconnect 的会话清理整条级联堵死。繁忙会话下一轮再回收。
		if !session.mu.TryLock() {
			continue
		}
		isExpired := !session.expiresAt.IsZero() && !now.Before(session.expiresAt)
		session.mu.Unlock()
		if isExpired {
			delete(s.searchSessions, id)
			expired = append(expired, session)
		}
	}
	s.searchSessionsMu.Unlock()
	for _, session := range expired {
		session.close()
	}
}

func (s *Service) removeAndCloseSearchSession(id string, expected *ldapSearchSession) {
	s.searchSessionsMu.Lock()
	session := s.searchSessions[id]
	if session == expected {
		delete(s.searchSessions, id)
	} else {
		session = nil
	}
	s.searchSessionsMu.Unlock()
	if session != nil {
		session.close()
	}
}

func (s *Service) cancelSearchSessionsForConnection(connectionID string) {
	var sessions []*ldapSearchSession
	s.searchSessionsMu.Lock()
	for id, session := range s.searchSessions {
		if session.connectionID == connectionID {
			delete(s.searchSessions, id)
			sessions = append(sessions, session)
		}
	}
	s.searchSessionsMu.Unlock()
	for _, session := range sessions {
		session.close()
	}
}

func (s *Service) cancelAllSearchSessions() {
	s.searchSessionsMu.Lock()
	sessions := make([]*ldapSearchSession, 0, len(s.searchSessions))
	for id, session := range s.searchSessions {
		delete(s.searchSessions, id)
		sessions = append(sessions, session)
	}
	s.searchSessionsMu.Unlock()
	for _, session := range sessions {
		session.close()
	}
}

func (session *ldapSearchSession) close() {
	session.mu.Lock()
	if session.closed {
		session.mu.Unlock()
		return
	}
	session.closed = true
	conn := session.conn
	cookie := append([]byte(nil), session.cookie...)
	session.conn = nil
	// baseDN/scope/derefAliases/typesOnly/filter/attributes 构造后只读，
	// 锁外引用安全。
	session.mu.Unlock()

	// RFC 2696 cancellation uses paging size zero with the last cookie. Best
	// effort is intentional: closing the dedicated connection is still enough
	// to free resources when the server rejects cancellation or is unreachable.
	// 取消搜索放锁外执行：它最多耗一个读超时的网络往返，不能把 session.mu
	// 一起拖住（否则 prune 的 TryLock 整轮跳过，取消期间该会话无法回收，
	// 等待它的 close 调用方也被级联拖慢）。
	if conn != nil && len(cookie) > 0 {
		cancelPaging := ldap.NewControlPaging(0)
		cancelPaging.SetCookie(cookie)
		request := ldap.NewSearchRequest(session.baseDN, session.scope, session.derefAliases, 0, 0, session.typesOnly, session.filter, session.attributes, []ldap.Control{cancelPaging})
		_, _ = conn.Search(request)
	}
	if conn != nil {
		_ = conn.Close()
	}
}
