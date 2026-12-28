// tlsinfo_test.go：证书查看器/信任决策单测（GAP §2 ADS 证书管理对标）。
//
// 覆盖三块：
//   - 探测式证书捕获 probeTLSCertificates：ldaps（自签/CA 链）、StartTLS
//     （fake LDAP 应答器现场 BER 应答 StartTLS 扩展响应）、plain（不拨号）、
//     不可达（错误面）——校验失败也必须拿到证书链（InsecureSkipVerify +
//     事后按连接配置口径 report-only 校验）；
//   - 证书解析视图 tlsCertificateInfos：链序/指纹/PEM 往返/SAN/密钥位宽；
//   - trust-once 信任决策：生效于 check/connect/dedicated 全部拨号路径
//     （effective 口径 TLSVerify=false），存储 Profile 不变，换配置即失效，
//     审计记 tls-trust-once（替代 tls-insecure 的误导文案）。
//
// 网络面全部落在 127.0.0.1 临时监听；证书现场生成，密钥不进测试日志。
package ldapconn

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ldap "github.com/go-ldap/ldap/v3"

	"io.dbx.ldap.plugin/internal/lifecycle"
)

// --- 测试证书工厂 -------------------------------------------------------------

// testCertPair 是一张证书 + 私钥（测试内用，密钥只进内存）。
type testCertPair struct {
	cert *x509.Certificate
	der  []byte
	key  *ecdsa.PrivateKey
}

func genTestCert(t *testing.T, template *x509.Certificate, parent *testCertPair) *testCertPair {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	var signerParent *x509.Certificate
	var signerKey *ecdsa.PrivateKey
	if parent != nil {
		signerParent, signerKey = parent.cert, parent.key
	} else {
		signerParent, signerKey = template, key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, signerParent, &key.PublicKey, signerKey)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	return &testCertPair{cert: parsed, der: der, key: key}
}

func genTestCA(t *testing.T, cn string) *testCertPair {
	t.Helper()
	return genTestCert(t, &x509.Certificate{
		SerialNumber:          big.NewInt(0x1234),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}, nil)
}

func genTestServerCert(t *testing.T, ca *testCertPair, cn string) *testCertPair {
	t.Helper()
	uri, err := url.Parse("ldaps://ldap.test.example:636")
	if err != nil {
		t.Fatalf("parse uri: %v", err)
	}
	return genTestCert(t, &x509.Certificate{
		SerialNumber: big.NewInt(0x5678),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"ldap.test.example"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		URIs:         []*url.URL{uri},
	}, ca)
}

func certPEM(pair *testCertPair) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.der})
}

// expectedFingerprint 计算冒号分隔大写十六进制指纹（与 tlsCertificateInfos
// 的展示口径一致）。
func expectedFingerprint(t *testing.T, sum []byte) string {
	t.Helper()
	parts := make([]string, len(sum))
	for i, b := range sum {
		parts[i] = fmt.Sprintf("%02X", b)
	}
	return strings.Join(parts, ":")
}

// --- 探测服务端 ---------------------------------------------------------------

// startPureTLSServer 起一个 ldaps 风格的纯 TLS 监听（不做 LDAP 应答——探测只
// 需要 TLS 握手）。第一个 pair 持私钥，其余作为链上附加证书一并下发（贴近
// 真实服务器的 intermediate 行为）。返回拨号地址。
func startPureTLSServer(t *testing.T, leaf *testCertPair, chainExtra ...*testCertPair) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	certChain := [][]byte{leaf.der}
	for _, pair := range chainExtra {
		certChain = append(certChain, pair.der)
	}
	serverTLS := &tls.Config{
		Certificates: []tls.Certificate{{Certificate: certChain, PrivateKey: leaf.key}},
		MinVersion:   tls.VersionTLS12,
	}
	server := tls.NewListener(ln, serverTLS)
	go func() {
		for {
			conn, err := server.Accept()
			if err != nil {
				return
			}
			go func(raw net.Conn) {
				_ = raw.SetDeadline(time.Now().Add(5 * time.Second))
				buf := make([]byte, 512)
				for {
					if _, err := raw.Read(buf); err != nil {
						break
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().String()
}

// --- fake StartTLS 应答器 ------------------------------------------------------

// readOneBERMessage 读一条 BER TLV（单字节长形式 + 长形式长度都支持），
// 返回完整包。探测的 StartTLS 请求是小包，够用。
func readOneBERMessage(conn net.Conn) ([]byte, error) {
	tag := make([]byte, 1)
	if _, err := io.ReadFull(conn, tag); err != nil {
		return nil, err
	}
	lenByte := make([]byte, 1)
	if _, err := io.ReadFull(conn, lenByte); err != nil {
		return nil, err
	}
	raw := append([]byte{tag[0]}, lenByte...)
	length := int(lenByte[0])
	if length&0x80 != 0 {
		n := int(length & 0x7f)
		if n <= 0 || n > 4 {
			return nil, fmt.Errorf("unsupported BER length form: %d", n)
		}
		lenBytes := make([]byte, n)
		if _, err := io.ReadFull(conn, lenBytes); err != nil {
			return nil, err
		}
		raw = append(raw, lenBytes...)
		length = 0
		for _, b := range lenBytes {
			length = length<<8 | int(b)
		}
	}
	content := make([]byte, length)
	if _, err := io.ReadFull(conn, content); err != nil {
		return nil, err
	}
	return append(raw, content...), nil
}

// berMessageID 从一条 BER 消息的第一个 INTEGER 子项取 messageID（go-ldap
// 客户端的消息头形状：02 LL bytes）。
func berMessageID(packet []byte) (int64, error) {
	if len(packet) < 3 {
		return 0, fmt.Errorf("packet too short: %d", len(packet))
	}
	offset := 2 // 外层 tag + 长度
	if packet[offset] != 0x02 {
		return 0, fmt.Errorf("first child is not INTEGER: 0x%02x", packet[offset])
	}
	idLen := int(packet[offset+1])
	if idLen <= 0 || offset+2+idLen > len(packet) {
		return 0, fmt.Errorf("bad message id length %d", idLen)
	}
	var id int64
	for _, b := range packet[offset+2 : offset+2+idLen] {
		id = id<<8 | int64(b)
	}
	return id, nil
}

// buildStartTLSSuccessResponse 构造 StartTLS 扩展响应（resultCode success、
// matchedDN/diagnostic 空、无附加项）：
//
//	30 LL { 02 01 <id> | 78 RR { 0a 01 00 | 04 00 | 04 00 } }
func buildStartTLSSuccessResponse(msgID int64) []byte {
	const (
		tagExtendedResponse = 0x78 // [APPLICATION 24] constructed
	)
	resultContent := []byte{0x0a, 0x01, 0x00, 0x04, 0x00, 0x04, 0x00}
	extended := append([]byte{tagExtendedResponse, byte(len(resultContent))}, resultContent...)
	idBytes := []byte{byte(msgID)}
	idElement := append([]byte{0x02, byte(len(idBytes))}, idBytes...)
	body := append(idElement, extended...)
	return append([]byte{0x30, byte(len(body))}, body...)
}

// startFakeStartTLSServer 起一个最小 LDAP 服务器：对每条连接读一条 BER
// 消息（StartTLS 扩展请求）→ 回成功扩展响应 → 升级 TLS → 读到 EOF 为止。
func startFakeStartTLSServer(t *testing.T, leaf *testCertPair, chainExtra ...*testCertPair) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	certChain := [][]byte{leaf.der}
	for _, pair := range chainExtra {
		certChain = append(certChain, pair.der)
	}
	serverTLS := &tls.Config{
		Certificates: []tls.Certificate{{Certificate: certChain, PrivateKey: leaf.key}},
		MinVersion:   tls.VersionTLS12,
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(raw net.Conn) {
				defer raw.Close()
				_ = raw.SetDeadline(time.Now().Add(5 * time.Second))
				packet, err := readOneBERMessage(raw)
				if err != nil {
					return
				}
				id, err := berMessageID(packet)
				if err != nil {
					return
				}
				if _, err := raw.Write(buildStartTLSSuccessResponse(id)); err != nil {
					return
				}
				tc := tls.Server(raw, serverTLS)
				if tc.Handshake() != nil {
					return
				}
				buf := make([]byte, 512)
				for {
					if _, err := tc.Read(buf); err != nil {
						break
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().String()
}

// --- 探测参数构造 ---------------------------------------------------------------

func probeProfile(url string, mutate func(*Profile)) Profile {
	profile := NormalizeProfile(Profile{ID: "probe", URL: url, TLSVerify: true})
	if mutate != nil {
		mutate(&profile)
	}
	return profile
}

// --- 单测 -------------------------------------------------------------------

// 解析视图：链序（0=服务器证书）、DN、序列号、指纹口径、PEM 往返、SAN、
// 密钥算法/位宽、版本、有效期毫秒。
func TestTLSCertificateInfosChain(t *testing.T) {
	ca := genTestCA(t, "dbx-test-ca")
	leaf := genTestServerCert(t, ca, "ldap.test.example")
	chain := []*x509.Certificate{leaf.cert, ca.cert}

	infos := tlsCertificateInfos(chain)
	if len(infos) != 2 {
		t.Fatalf("infos = %d, want 2", len(infos))
	}
	server, issuerCert := infos[0], infos[1]
	if server.Index != 0 || issuerCert.Index != 1 {
		t.Fatalf("indexes = %d/%d, want 0/1 (0 = server cert)", server.Index, issuerCert.Index)
	}
	if !strings.Contains(server.Subject, "ldap.test.example") || !strings.Contains(server.Issuer, "dbx-test-ca") {
		t.Fatalf("server DN = subject %q issuer %q", server.Subject, server.Issuer)
	}
	if !strings.Contains(issuerCert.Subject, "dbx-test-ca") {
		t.Fatalf("issuer DN = %q", issuerCert.Subject)
	}
	if server.Issuer != issuerCert.Subject {
		t.Fatalf("issuer DN mismatch: %q vs %q", server.Issuer, issuerCert.Subject)
	}
	if server.SerialNumber != "5678" {
		t.Fatalf("serial = %q, want 5678", server.SerialNumber)
	}
	if server.IsCA || !issuerCert.IsCA {
		t.Fatalf("isCA leaf=%v issuer=%v, want false/true", server.IsCA, issuerCert.IsCA)
	}
	wantSHA1 := expectedFingerprint(t, sha1Sum(leaf.der))
	wantSHA256 := expectedFingerprint(t, sha256Sum(leaf.der))
	if server.SHA1Fingerprint != wantSHA1 {
		t.Fatalf("sha1 = %q, want %q", server.SHA1Fingerprint, wantSHA1)
	}
	if server.SHA256Fingerprint != wantSHA256 {
		t.Fatalf("sha256 = %q, want %q", server.SHA256Fingerprint, wantSHA256)
	}
	if !strings.Contains(server.SHA256Fingerprint, ":") {
		t.Fatalf("sha256 %q should be colon-separated", server.SHA256Fingerprint)
	}
	block, rest := pem.Decode([]byte(server.PEM))
	if block == nil || len(rest) != 0 || block.Type != "CERTIFICATE" {
		t.Fatalf("PEM did not decode cleanly: block=%v rest=%d", block != nil, len(rest))
	}
	if string(block.Bytes) != string(leaf.der) {
		t.Fatalf("PEM roundtrip mismatch")
	}
	if !containsAll(server.DNSNames, "ldap.test.example") {
		t.Fatalf("dnsNames = %v", server.DNSNames)
	}
	if !containsAll(server.IPAddresses, "127.0.0.1") {
		t.Fatalf("ipAddresses = %v", server.IPAddresses)
	}
	if !containsAll(server.URIs, "ldaps://ldap.test.example:636") {
		t.Fatalf("uris = %v", server.URIs)
	}
	if server.PublicKeyAlgorithm != "ECDSA" || server.KeySize != 256 {
		t.Fatalf("key = %s/%d bits, want ECDSA/256", server.PublicKeyAlgorithm, server.KeySize)
	}
	if server.Version != 3 {
		t.Fatalf("version = %d, want 3", server.Version)
	}
	if server.SignatureAlgorithm == "" || issuerCert.SignatureAlgorithm == "" {
		t.Fatalf("signature algorithms empty: %q/%q", server.SignatureAlgorithm, issuerCert.SignatureAlgorithm)
	}
	if server.NotBefore == 0 || server.NotAfter == 0 || server.NotAfter <= server.NotBefore {
		t.Fatalf("validity window = %d..%d", server.NotBefore, server.NotAfter)
	}
}

func containsAll(values []string, wants ...string) bool {
	for _, want := range wants {
		found := false
		for _, value := range values {
			if value == want {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func sha1Sum(data []byte) []byte {
	sum := sha1.Sum(data)
	return sum[:]
}

func sha256Sum(data []byte) []byte {
	sum := sha256.Sum256(data)
	return sum[:]
}

// ldaps 探测：自签证书（tls_verify=true 会拒绝）也要拿到完整链 + 校验结论。
func TestProbeTLSCertificatesLDAPSSelfSigned(t *testing.T) {
	ca := genTestCA(t, "dbx-test-ca")
	server := genTestServerCert(t, ca, "ldap.test.example")
	addr := startPureTLSServer(t, server, ca)
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("split addr: %v", err)
	}
	var port int
	fmt.Sscanf(portStr, "%d", &port)

	profile := probeProfile(fmt.Sprintf("ldaps://%s:%d", host, port), nil)
	result := probeTLSCertificates(profile, connTarget{Host: host, Port: port}, 3*time.Second)

	if !result.Available {
		t.Fatalf("probe not available: tlsMode=%s probeError=%q", result.TLSMode, result.ProbeError)
	}
	if result.TLSMode != "ldaps" {
		t.Fatalf("tlsMode = %q, want ldaps", result.TLSMode)
	}
	if len(result.Chain) != 2 {
		t.Fatalf("chain = %d certs, want 2", len(result.Chain))
	}
	if result.Chain[0].Subject == "" || result.Chain[0].PEM == "" {
		t.Fatalf("chain[0] incomplete: %+v", result.Chain[0])
	}
	// 自签 + 系统信任库 → 校验必然失败，但失败原因必须给出（trust 决策依据）。
	// 文案随平台校验器不同（macOS "not trusted" / Linux "unknown authority"），
	// 只断言非空。
	if result.Verified {
		t.Fatalf("self-signed cert unexpectedly verified")
	}
	if strings.TrimSpace(result.VerifyError) == "" {
		t.Fatalf("verifyError empty, want platform verifier message")
	}
	if !result.VerifyEnforced {
		t.Fatalf("verifyEnforced should reflect tls_verify=true config")
	}
	if result.TrustOnce {
		t.Fatalf("trustOnce should default to false")
	}
	if result.CapturedAt == 0 {
		t.Fatalf("capturedAt not set")
	}
}

// ldaps 探测 + tls_ca_path CA 文件：校验必须通过（Verified=true）。
func TestProbeTLSCertificatesLDAPSViaCustomCA(t *testing.T) {
	ca := genTestCA(t, "dbx-test-ca")
	server := genTestServerCert(t, ca, "ldap.test.example")
	caPath := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caPath, certPEM(ca), 0o600); err != nil {
		t.Fatalf("write ca pem: %v", err)
	}
	addr := startPureTLSServer(t, server, ca)
	host, portStr, _ := net.SplitHostPort(addr)
	var port int
	fmt.Sscanf(portStr, "%d", &port)

	profile := probeProfile(fmt.Sprintf("ldaps://%s:%d", host, port), func(p *Profile) {
		p.TLSCAPath = caPath
	})
	result := probeTLSCertificates(profile, connTarget{Host: host, Port: port}, 3*time.Second)
	if !result.Available {
		t.Fatalf("probe not available: %q", result.ProbeError)
	}
	if !result.Verified || result.VerifyError != "" {
		t.Fatalf("verified=%v verifyError=%q, want verified with custom CA", result.Verified, result.VerifyError)
	}
}

// StartTLS 探测：fake LDAP 应答器升级 TLS 后同样拿到链（starttls 语义）。
func TestProbeTLSCertificatesStartTLS(t *testing.T) {
	ca := genTestCA(t, "dbx-test-ca")
	server := genTestServerCert(t, ca, "ldap.test.example")
	addr := startFakeStartTLSServer(t, server)
	host, portStr, _ := net.SplitHostPort(addr)
	var port int
	fmt.Sscanf(portStr, "%d", &port)

	profile := probeProfile(fmt.Sprintf("ldap://%s:%d", host, port), func(p *Profile) {
		p.UseStartTLS = true
	})
	result := probeTLSCertificates(profile, connTarget{Host: host, Port: port}, 3*time.Second)
	if !result.Available {
		t.Fatalf("probe not available: tlsMode=%s probeError=%q", result.TLSMode, result.ProbeError)
	}
	if result.TLSMode != "starttls" {
		t.Fatalf("tlsMode = %q, want starttls", result.TLSMode)
	}
	if len(result.Chain) == 0 {
		t.Fatalf("starttls chain empty")
	}
}

// plain（tls none）不拨号：Available=false 且无 probe error（不是错误，
// 只是连接未启用 TLS）。
func TestProbeTLSCertificatesPlainModeDoesNotDial(t *testing.T) {
	profile := probeProfile("ldap://127.0.0.1:1", nil)
	result := probeTLSCertificates(profile, connTarget{Host: "127.0.0.1", Port: 1}, 3*time.Second)
	if result.Available || result.TLSMode != "none" || result.ProbeError != "" || len(result.Chain) != 0 {
		t.Fatalf("plain probe = %+v, want unavailable without dialing", result)
	}
}

// 不可达目标：Available=false + ProbeError 说明原因。
func TestProbeTLSCertificatesUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close() // 制造已关闭端口
	host, portStr, _ := net.SplitHostPort(addr)
	var port int
	fmt.Sscanf(portStr, "%d", &port)

	profile := probeProfile(fmt.Sprintf("ldaps://%s:%d", host, port), nil)
	result := probeTLSCertificates(profile, connTarget{Host: host, Port: port}, 3*time.Second)
	if result.Available || result.ProbeError == "" {
		t.Fatalf("unreachable probe = %+v, want probe error", result)
	}
}

// --- Service 层 ---------------------------------------------------------------

func registerTLSEntry(t *testing.T, s *Service, id, url string, port int) *connEntry {
	t.Helper()
	entry := &connEntry{
		profile: NormalizeProfile(Profile{ID: id, URL: url, AuthType: LDAPAuthSimple, TimeoutSeconds: 5, TLSVerify: true}),
		target:  connTarget{Host: "127.0.0.1", Port: port},
		status:  "idle",
	}
	s.mu.Lock()
	s.conns[id] = entry
	s.mu.Unlock()
	return entry
}

func TestServiceTLSCertificate(t *testing.T) {
	s := NewService()
	if _, err := s.TLSCertificate(context.Background(), LDAPTLSCertificateRequest{ConnectionID: "absent"}); err == nil {
		t.Fatalf("unknown connection must error")
	}

	ca := genTestCA(t, "dbx-test-ca")
	server := genTestServerCert(t, ca, "ldap.test.example")
	addr := startPureTLSServer(t, server, ca)
	host, portStr, _ := net.SplitHostPort(addr)
	var port int
	fmt.Sscanf(portStr, "%d", &port)

	registerTLSEntry(t, s, "cert", fmt.Sprintf("ldaps://%s:%d", host, port), port)
	result, err := s.TLSCertificate(context.Background(), LDAPTLSCertificateRequest{ConnectionID: "cert"})
	if err != nil {
		t.Fatalf("TLSCertificate: %v", err)
	}
	if !result.Available || len(result.Chain) != 2 {
		t.Fatalf("service probe = %+v", result)
	}
}

// trust-once：生效于 check network 段拨号口径（TLSVerify=false），但存储的
// Profile 不变（仅内存会话态）；证书查询结果带出 TrustOnce。
func TestTLSTrustOnceEffectiveProfile(t *testing.T) {
	s := NewService()
	entry := registerTLSEntry(t, s, "cert", "ldaps://ldap.example.com:636", 636)

	if err := s.TLSTrustOnce("absent"); err == nil {
		t.Fatalf("trust for unknown connection must error")
	}
	if err := s.TLSTrustOnce("cert"); err != nil {
		t.Fatalf("TLSTrustOnce: %v", err)
	}

	entry.mu.Lock()
	stored := entry.profile
	entry.mu.Unlock()
	if !stored.TLSVerify {
		t.Fatalf("stored profile mutated: TLSVerify=%v", stored.TLSVerify)
	}

	var captured []Profile
	s.checkDialFn = func(profile Profile, _ connTarget, _ time.Duration) (*ldap.Conn, error) {
		captured = append(captured, profile)
		return nil, errors.New("stop at dial")
	}
	result, err := s.Check(context.Background(), LDAPCheckRequest{ConnectionID: "cert", Level: checkLevelNetwork})
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if result.Network.OK {
		t.Fatalf("check should surface dial error")
	}
	if len(captured) != 1 {
		t.Fatalf("check dial calls = %d", len(captured))
	}
	if captured[0].TLSVerify {
		t.Fatalf("trust-once not applied to check dial profile: TLSVerify=true")
	}

	cert, err := s.TLSCertificate(context.Background(), LDAPTLSCertificateRequest{ConnectionID: "cert"})
	if err != nil {
		t.Fatalf("TLSCertificate: %v", err)
	}
	if !cert.TrustOnce {
		t.Fatalf("certificate result should report trustOnce=true")
	}
}

// 换配置重连（连接编辑）必须清 trust-once（新条目默认未信任）。
func TestTLSTrustOnceClearedOnReconnectWithChangedConfig(t *testing.T) {
	s := NewService()
	params, err := lifecycle.Parse([]byte(`{
	  "connection": {"id": "cert", "name": "cert", "host": "ldap.example.com"},
	  "runtime": {"host": "ldap.example.com", "port": 636}
	}`))
	if err != nil {
		t.Fatalf("lifecycle parse: %v", err)
	}
	if err := s.Connect(params); err != nil {
		t.Fatal(err)
	}
	if err := s.TLSTrustOnce("cert"); err != nil {
		t.Fatal(err)
	}
	// 同 id 换配置（改 base_dn）→ 新条目 → trust 清零。
	params2, err := lifecycle.Parse([]byte(`{
	  "connection": {"id": "cert", "name": "cert", "host": "ldap.example.com",
	    "external_config": {"base_dn": "dc=example,dc=com"}},
	  "runtime": {"host": "ldap.example.com", "port": 636}
	}`))
	if err != nil {
		t.Fatalf("lifecycle parse: %v", err)
	}
	if err := s.Connect(params2); err != nil {
		t.Fatal(err)
	}
	cert, err := s.TLSCertificate(context.Background(), LDAPTLSCertificateRequest{ConnectionID: "cert"})
	if err != nil {
		t.Fatal(err)
	}
	if cert.TrustOnce {
		t.Fatalf("trust-once survived a config change")
	}
}

// trust-once 建连审计：tls-trust-once（而非误导性的 tls-insecure）。
func TestTrustOnceAudit(t *testing.T) {
	s := NewService()
	entry := registerTLSEntry(t, s, "cert", "ldaps://ldap.example.com:636", 636)
	s.connectDialFn = func(context.Context, Profile, connTarget, bindSecrets) (*ldap.Conn, error) {
		return newPipeConn(t), nil
	}
	var records []AuditRecord
	s.Audit = func(rec AuditRecord) {
		records = append(records, rec)
	}

	// 未信任 + tls_verify=true：不应有任何 TLS 审计。
	if err := s.WithConn(context.Background(), "cert", func(*ldap.Conn) error { return nil }); err != nil {
		t.Fatalf("withConn: %v", err)
	}
	if len(records) != 0 {
		t.Fatalf("untrusted tls_verify=true produced audit records: %+v", records)
	}

	// 信任后：恰好一条 tls-trust-once，结果 ok、target 为 URL。
	if err := s.TLSTrustOnce("cert"); err != nil {
		t.Fatal(err)
	}
	records = nil
	entry.mu.Lock()
	entry.conn = nil
	entry.mu.Unlock()
	if err := s.WithConn(context.Background(), "cert", func(*ldap.Conn) error { return nil }); err != nil {
		t.Fatalf("withConn after trust: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("trust-once audit records = %d, want 1: %+v", len(records), records)
	}
	rec := records[0]
	if rec.Action != "tls-trust-once" || rec.Result != "ok" {
		t.Fatalf("audit = %s/%s, want tls-trust-once/ok", rec.Action, rec.Result)
	}
	if !strings.Contains(rec.Target, "ldaps://") {
		t.Fatalf("audit target = %q", rec.Target)
	}
	if strings.Contains(rec.Detail, "bind") || strings.Contains(rec.Detail, "password") {
		t.Fatalf("audit detail must not hint credentials: %q", rec.Detail)
	}
}

// dedicated 独立拨号同样尊重 trust-once 并记 tls-trust-once。
func TestTrustOnceDedicatedDialAudit(t *testing.T) {
	s := NewService()
	registerTLSEntry(t, s, "cert", "ldaps://ldap.example.com:636", 636)
	if err := s.TLSTrustOnce("cert"); err != nil {
		t.Fatal(err)
	}
	rec := stubDialOK(t, &dialStubRecord{})
	s.dedicatedDialFn = func(ctx context.Context, profile Profile, target connTarget, secrets bindSecrets) (*ldap.Conn, error) {
		if profile.TLSVerify {
			return nil, errors.New("trust-once not applied to dedicated dial profile")
		}
		return rec(ctx, profile, target, secrets)
	}
	var records []AuditRecord
	s.Audit = func(r AuditRecord) {
		records = append(records, r)
	}
	if err := s.withDedicatedConn(context.Background(), "cert", func(*ldap.Conn) error { return nil }); err != nil {
		t.Fatalf("withDedicatedConn: %v", err)
	}
	if len(records) != 1 || records[0].Action != "tls-trust-once" {
		t.Fatalf("dedicated dial audit = %+v, want single tls-trust-once", records)
	}
}
