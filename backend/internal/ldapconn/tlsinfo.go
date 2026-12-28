// tlsinfo.go：证书查看器与信任决策（GAP §2，对标 ADS Certificate Viewer /
// 信任对话框）。
//
// 设计（probe-first）：证书查看器不依赖建连路径的状态——Service 层方法对
// 连接端点做一次独立探测式 TLS 握手（无 bind、零目录副作用、不建会话，
// 语义对齐 ldap/check network 段），因此「校验失败连不上」的场景照样能
// 拿到证书链：探测跳过强制校验（InsecureSkipVerify），校验结论事后按连接
// 配置口径（tls_ca_path/tls_server_name/系统信任库）独立计算并只上报不强制。
// trust-once（ldap/tls/trust）是会话级信任：connEntry 内存标志把拨号口径的
// TLSVerify 折成 false（与 tls_verify=false 走完全同一条建连路径），断开或
// 换配置重连即失效；每次后续建连发一条 tls-trust-once 审计替代误导性的
// tls-insecure 文案（来源可区分，承诺不变：每次建连一条）。
package ldapconn

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	ldap "github.com/go-ldap/ldap/v3"

	"io.dbx.ldap.plugin/internal/logbuf"
)

// TLSCertificateInfo 是链内单张证书的解析视图（0 = 服务器证书，其余为
// 上级 CA；与 wire 顺序一致）。PEM 内嵌完整 DER，导出/复制零再加工。
type TLSCertificateInfo struct {
	Index              int      `json:"index"`
	Subject            string   `json:"subject"`
	Issuer             string   `json:"issuer"`
	SerialNumber       string   `json:"serialNumber"` // 大整数的十六进制（SerialNumber.Hex()）
	Version            int      `json:"version"`
	NotBefore          int64    `json:"notBefore"` // unix ms
	NotAfter           int64    `json:"notAfter"`  // unix ms
	IsCA               bool     `json:"isCa"`
	SignatureAlgorithm string   `json:"signatureAlgorithm"`
	PublicKeyAlgorithm string   `json:"publicKeyAlgorithm"`
	KeySize            int      `json:"keySize,omitempty"` // RSA/ECDSA/Ed25519 位宽；未知缺省 0
	DNSNames           []string `json:"dnsNames,omitempty"`
	EmailAddresses     []string `json:"emailAddresses,omitempty"`
	IPAddresses        []string `json:"ipAddresses,omitempty"`
	URIs               []string `json:"uris,omitempty"`
	SHA1Fingerprint    string   `json:"sha1Fingerprint"` // 冒号分隔大写十六进制
	SHA256Fingerprint  string   `json:"sha256Fingerprint"`
	PEM                string   `json:"pem"`
}

// TLSCertificateResult 对应 ldap/tls/certificate 出参。Available=false 时
// Chain 为空：TLSMode=none（连接未启用 TLS，非错误、无 ProbeError）或探测
// 失败（ProbeError 说明原因：TCP 不通、StartTLS 升级被拒、无证书等）。
// Verified/VerifyError 是 report-only 校验结论（探测握手不强制），口径与
// 真实建连一致：tls_ca_path → 自定义池，否则系统信任库 + DNSName。
// VerifyEnforced 反映连接配置（tls_verify）——false 表示用户已选择跳过
// 强制校验，前端据此区分「校验失败」与「校验已关闭」。TrustOnce 是会话级
// 信任状态（ldap/tls/trust 设置）。
type TLSCertificateResult struct {
	Available      bool                 `json:"available"`
	TLSMode        string               `json:"tlsMode"` // ldaps | starttls | none
	ProbeError     string               `json:"probeError,omitempty"`
	Verified       bool                 `json:"verified"`
	VerifyError    string               `json:"verifyError,omitempty"`
	VerifyEnforced bool                 `json:"verifyEnforced"`
	TrustOnce      bool                 `json:"trustOnce"`
	CapturedAt     int64                `json:"capturedAt,omitempty"` // unix ms
	Chain          []TLSCertificateInfo `json:"chain,omitempty"`
}

// LDAPTLSCertificateRequest 对应 ldap/tls/certificate 入参。
type LDAPTLSCertificateRequest struct {
	ConnectionID string `json:"connectionId"`
}

// LDAPTLSTrustRequest 对应 ldap/tls/trust 入参。
type LDAPTLSTrustRequest struct {
	ConnectionID string `json:"connectionId"`
}

// TLSCertificate 处理 ldap/tls/certificate：探测当前连接端点的服务器证书
// 链。检查段同款 3s 收紧窗口（探测要快），无状态、零目录副作用。
func (s *Service) TLSCertificate(ctx context.Context, req LDAPTLSCertificateRequest) (TLSCertificateResult, error) {
	entry := s.lookup(req.ConnectionID)
	if entry == nil {
		return TLSCertificateResult{}, errConnectionNotFound(strings.TrimSpace(req.ConnectionID))
	}
	entry.mu.Lock()
	profile, target := entry.profile, entry.target
	trustOnce := entry.trustOnce
	entry.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, checkNetworkTimeout)
	defer cancel()
	timeout := checkNetworkTimeout
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining < timeout {
			timeout = remaining
		}
	}

	result := probeTLSCertificates(profile, target, timeout)
	result.TrustOnce = trustOnce
	return result, nil
}

// TLSTrustOnce 处理 ldap/tls/trust：会话级信任当前连接的服务器证书。仅
// connEntry 内存标志，不落盘；断开/换配置重连即失效。生效后的每次建连
// （共享、独立、检查段）发一条 tls-trust-once 审计。
func (s *Service) TLSTrustOnce(connectionID string) error {
	entry := s.lookup(connectionID)
	if entry == nil {
		return errConnectionNotFound(strings.TrimSpace(connectionID))
	}
	entry.mu.Lock()
	entry.trustOnce = true
	entry.mu.Unlock()
	s.EmitLog(logbuf.Entry{
		Level:        "info",
		Method:       "tls-trust-once",
		ConnectionID: entry.profile.ID,
		Target:       entry.profile.URL,
		Result:       "ok",
		Source:       "system",
	})
	return nil
}

// probeTLSCertificates 做一次独立探测：dial → (StartTLS) → 读 TLS 状态 →
// report-only 校验。plain 连接（TLSMode=none）直接返回不拨号——未启用 TLS
// 不是错误。拨号目标与 TLS 语义照抄 dialTransport（runtime.host:port、SNI
// 用连接逻辑主机），保证「探测看到的证书」与真实建连一致。
func probeTLSCertificates(profile Profile, target connTarget, timeout time.Duration) TLSCertificateResult {
	result := TLSCertificateResult{
		TLSMode:        tlsModeLabel(profile),
		VerifyEnforced: profile.TLSVerify,
	}
	parsed, err := url.Parse(profile.URL)
	if err != nil {
		result.ProbeError = fmt.Sprintf("parse ldap url: %v", err)
		return result
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "ldaps" && !profile.UseStartTLS {
		// 未启用 TLS：不是错误，探测直接短路（不发任何网络流量）。
		return result
	}

	host := firstLDAPNonEmpty(target.Host, parsed.Hostname())
	if host == "" {
		result.ProbeError = "ldap url host is required"
		return result
	}
	port := target.Port
	if port <= 0 {
		port = ldapURLPort(parsed)
	}
	host, port = normalizeDialHost(host, port)
	logicalHost := parsed.Hostname()
	clone := *parsed
	clone.Host = net.JoinHostPort(host, strconv.Itoa(port))
	dialURL := clone.String()

	cfg := &tls.Config{
		// 探测专用：不传任何凭据（无 bind），跳过强制校验以便在「校验失败
		// 连不上」的场景拿到链；结论由 verifyServerCertificateChain 按连接
		// 配置口径独立计算并上报。
		InsecureSkipVerify: true, //nolint:gosec // 探测语义即为此（证书查看器）
		ServerName:         firstLDAPNonEmpty(profile.TLSServerName, logicalHost),
		MinVersion:         tls.VersionTLS12,
	}
	opts := []ldap.DialOpt{ldap.DialWithDialer(&net.Dialer{Timeout: timeout})}
	if scheme == "ldaps" {
		opts = append(opts, ldap.DialWithTLSConfig(cfg))
	}
	conn, err := ldap.DialURL(dialURL, opts...)
	if err != nil {
		result.ProbeError = fmt.Sprintf("dial: %v", err)
		return result
	}
	defer conn.Close()
	conn.SetTimeout(timeout)
	if profile.UseStartTLS {
		if err := conn.StartTLS(cfg); err != nil {
			result.ProbeError = fmt.Sprintf("startTLS: %v", err)
			return result
		}
	}
	state, ok := conn.TLSConnectionState()
	if !ok || len(state.PeerCertificates) == 0 {
		result.ProbeError = "server presented no certificate"
		return result
	}
	result.Available = true
	result.CapturedAt = time.Now().UnixMilli()
	result.Chain = tlsCertificateInfos(state.PeerCertificates)
	verified, verifyErr := verifyServerCertificateChain(state.PeerCertificates, profile, logicalHost)
	result.Verified = verified
	if verifyErr != nil {
		result.VerifyError = verifyErr.Error()
	}
	return result
}

// tlsModeLabel 折算连接配置的 TLS 口径标签（探测结果与前端展示共用）。
func tlsModeLabel(profile Profile) string {
	if parsed, err := url.Parse(profile.URL); err == nil && strings.EqualFold(parsed.Scheme, "ldaps") {
		return "ldaps"
	}
	if profile.UseStartTLS {
		return "starttls"
	}
	return "none"
}

// verifyServerCertificateChain 按连接配置口径 report-only 校验服务器证书
// 链：DNSName 用 tls_server_name / 逻辑主机，Roots 用 tls_ca_path 自定义池
// 或系统信任库，中间级取链内其余证书。返回 (false, err) 时 err 即校验失败
// 原因（x509 错误原文，与建连失败文案同源）。
func verifyServerCertificateChain(chain []*x509.Certificate, profile Profile, logicalHost string) (bool, error) {
	if len(chain) == 0 {
		return false, fmt.Errorf("no certificate presented")
	}
	leaf := chain[0]
	opts := x509.VerifyOptions{
		DNSName:       firstLDAPNonEmpty(profile.TLSServerName, logicalHost),
		Intermediates: x509.NewCertPool(),
	}
	for _, intermediate := range chain[1:] {
		opts.Intermediates.AddCert(intermediate)
	}
	if path := strings.TrimSpace(profile.TLSCAPath); path != "" {
		pool, err := loadLDAPCAPool(path)
		if err != nil {
			return false, err
		}
		opts.Roots = pool
	}
	if _, err := leaf.Verify(opts); err != nil {
		return false, err
	}
	return true, nil
}

// tlsCertificateInfos 把 x509 链折算为解析视图（顺序保持 wire 语义：
// index 0 = 服务器证书）。
func tlsCertificateInfos(chain []*x509.Certificate) []TLSCertificateInfo {
	infos := make([]TLSCertificateInfo, 0, len(chain))
	for index, cert := range chain {
		infos = append(infos, TLSCertificateInfo{
			Index:              index,
			Subject:            cert.Subject.String(),
			Issuer:             cert.Issuer.String(),
			SerialNumber:       cert.SerialNumber.Text(16),
			Version:            cert.Version,
			NotBefore:          cert.NotBefore.UnixMilli(),
			NotAfter:           cert.NotAfter.UnixMilli(),
			IsCA:               cert.IsCA,
			SignatureAlgorithm: cert.SignatureAlgorithm.String(),
			PublicKeyAlgorithm: cert.PublicKeyAlgorithm.String(),
			KeySize:            tlsPublicKeyBits(cert.PublicKey),
			DNSNames:           append([]string(nil), cert.DNSNames...),
			EmailAddresses:     append([]string(nil), cert.EmailAddresses...),
			IPAddresses:        ipStrings(cert.IPAddresses),
			URIs:               uriStrings(cert.URIs),
			SHA1Fingerprint:    sha1FingerprintDER(cert.Raw),
			SHA256Fingerprint:  sha256FingerprintDER(cert.Raw),
			PEM:                string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})),
		})
	}
	return infos
}

func ipStrings(ips []net.IP) []string {
	values := make([]string, 0, len(ips))
	for _, ip := range ips {
		values = append(values, ip.String())
	}
	return values
}

func uriStrings(uris []*url.URL) []string {
	values := make([]string, 0, len(uris))
	for _, uri := range uris {
		values = append(values, uri.String())
	}
	return values
}

// fingerprintHex 冒号分隔大写十六进制（证书管理器的通行展示口径）。
func fingerprintHex(sum []byte) string {
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":")
}

func sha1FingerprintDER(der []byte) string {
	sum := sha1.Sum(der)
	return fingerprintHex(sum[:])
}

func sha256FingerprintDER(der []byte) string {
	sum := sha256.Sum256(der)
	return fingerprintHex(sum[:])
}

// tlsPublicKeyBits 折算公钥位宽（RSA 模长 / EC 曲线位宽 / Ed25519 恒 256；
// 未知算法返回 0，前端省略该行）。
func tlsPublicKeyBits(pub crypto.PublicKey) int {
	switch key := pub.(type) {
	case *rsa.PublicKey:
		return key.N.BitLen()
	case *ecdsa.PublicKey:
		if params := key.Curve.Params(); params != nil {
			return params.BitSize
		}
		return 0
	case ed25519.PublicKey:
		return ed25519.PublicKeySize * 8
	default:
		return 0
	}
}
