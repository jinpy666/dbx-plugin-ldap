import { describe, expect, it } from "vitest";
import { friendlyLdapError, isLdapTLSCertError, isTransientLdapError, parseLdapErrorMeta } from "./ldapErrors";
import { setWorkbenchLocale } from "./i18n";

describe("friendlyLdapError", () => {
    it("maps the go-ldap network error (original runtime bug) to a friendly message", () => {
        const mapped = friendlyLdapError(
            'dial ldap: LDAP Result Code 200 "Network Error": parse "ldaps://[ldaps:%2F%2Fdc]:636": invalid URL escape "%2F"',
        );
        expect(mapped).not.toContain("Result Code");
        expect(mapped.length).toBeGreaterThan(0);
    });

    it("maps invalid credentials", () => {
        expect(friendlyLdapError('LDAP Result Code 49 "Invalid Credentials": password wrong')).not.toBe("");
    });

    it("maps no such object", () => {
        expect(friendlyLdapError('search: LDAP Result Code 32 "No Such Object": dn mismatch')).not.toBe("");
    });

    it("maps tls certificate failures ahead of network rules", () => {
        expect(friendlyLdapError("tls: failed to verify certificate: x509: certificate signed by unknown authority")).not.toBe("");
    });

    it("maps dial timeouts to the network message", () => {
        expect(friendlyLdapError("dial tcp 10.0.0.1:636: i/o timeout")).not.toBe("");
    });

    it("maps connection lost / closed transport failures to the network message (P2-1)", () => {
        const raw = "connection lost (fixture error injection)";
        expect(friendlyLdapError(raw)).not.toBe(raw);
        expect(friendlyLdapError(raw)).toBe(friendlyLdapError("connection reset"));
        expect(friendlyLdapError("ldap: connection closed unexpectedly")).not.toContain("connection closed");
    });

    it("passes unknown messages through unchanged", () => {
        const raw = "some completely unknown sidecar failure";
        expect(friendlyLdapError(raw)).toBe(raw);
    });

    it("handles empty input", () => {
        expect(friendlyLdapError("")).toBe("");
    });
});

describe("parseLdapErrorMeta (后端 [ldap-code=..] 前缀契约)", () => {
    it("parses code and matchedDn from the machine-readable prefix", () => {
        const meta = parseLdapErrorMeta(
            '[ldap-code=65] [ldap-matched=dc=example,dc=com] LDAP Result Code 65 "Object Class Violation": missing must',
        );
        expect(meta.resultCode).toBe(65);
        expect(meta.matchedDn).toBe("dc=example,dc=com");
    });

    it("parses the code prefix without matchedDn", () => {
        const meta = parseLdapErrorMeta(
            '[ldap-code=68] LDAP Result Code 68 "Entry Already Exists": cn=dup,ou=people',
        );
        expect(meta.resultCode).toBe(68);
        expect(meta.matchedDn).toBeUndefined();
    });

    it("returns an empty object for messages without the prefix", () => {
        expect(parseLdapErrorMeta('LDAP Result Code 49 "Invalid Credentials": password wrong')).toEqual({});
        expect(parseLdapErrorMeta("plain sidecar failure")).toEqual({});
        expect(parseLdapErrorMeta("")).toEqual({});
    });
});

describe("friendlyLdapError 对结果码 68 / 带前缀消息的行为", () => {
    it("maps result code 68 (entry already exists) to the localized message", () => {
        const raw = 'LDAP Result Code 68 "Entry Already Exists": cn=dup,ou=people';
        const mapped = friendlyLdapError(raw);
        expect(mapped).not.toBe("");
        expect(mapped).not.toBe(raw);
    });

    it("maps the [ldap-code=68] prefixed message the same as the plain text form", () => {
        const raw = '[ldap-code=68] LDAP Result Code 68 "Entry Already Exists": cn=dup,ou=people';
        const plain = 'LDAP Result Code 68 "Entry Already Exists": cn=dup,ou=people';
        expect(friendlyLdapError(raw)).toBe(friendlyLdapError(plain));
        expect(friendlyLdapError(raw)).not.toBe(raw);
    });

    it("still maps prefixed code-49 messages via the original invalidCredentials rule", () => {
        const raw = '[ldap-code=49] LDAP Result Code 49 "Invalid Credentials": password wrong';
        const plain = 'LDAP Result Code 49 "Invalid Credentials": password wrong';
        expect(friendlyLdapError(raw)).toBe(friendlyLdapError(plain));
        expect(friendlyLdapError(raw)).not.toBe(raw);
    });

    it("keeps non-prefixed behavior unchanged (unknown pass-through)", () => {
        const raw = "some completely unknown sidecar failure";
        expect(friendlyLdapError(raw)).toBe(raw);
    });
});

describe("referral (code 10) contract", () => {
    it("parses the [ldap-referral=..] prefix into a URI list (bizError contract)", () => {
        const meta = parseLdapErrorMeta(
            '[ldap-code=10] [ldap-referral=ldap://a.example/dc=x|ldaps://b.example/dc=x] LDAP Result Code 10 "Referral": ...',
        );
        expect(meta.resultCode).toBe(10);
        expect(meta.referrals).toEqual(["ldap://a.example/dc=x", "ldaps://b.example/dc=x"]);
    });

    it("omits referrals when the prefix is absent or empty", () => {
        expect(parseLdapErrorMeta("[ldap-code=10] plain referral failure").referrals).toBeUndefined();
        expect(parseLdapErrorMeta("[ldap-code=10] [ldap-referral=| | ] x").referrals).toBeUndefined();
        expect(parseLdapErrorMeta("[ldap-code=68] unrelated").referrals).toBeUndefined();
    });

    it("maps code-10 messages to the friendly referral text", () => {
        const mapped = friendlyLdapError('[ldap-code=10] [ldap-referral=ldap://a.example/dc=x] LDAP Result Code 10 "Referral": ...');
        expect(mapped).not.toBe("");
        expect(mapped).not.toContain("Result Code");
    });

    it("keeps the referral rule ahead of the generic network/timeout rules", () => {
        const message = "ldap search: referral chase deadline exceeded";
        expect(friendlyLdapError(message)).toBe(friendlyLdapError('[ldap-code=10] referral'));
    });
});

describe("numeric code prefix collisions (LDAP-DEV mislocalization fix)", () => {
    it("maps code 206 (empty password bind) to its own message, not attributeExists", () => {
        const mapped = friendlyLdapError(
            "[ldap-code=206]bind ldap: LDAP Result Code 206 \"Empty password not allowed by the client\": ldap: empty password not allowed by the client",
        );
        expect(mapped).toBe(friendlyLdapError("[ldap-code=206] x"));
        expect(mapped).not.toBe(friendlyLdapError("[ldap-code=20] attribute or value exists"));
    });

    it("keeps exact code 20 on attributeExists while 200/206 diverge", () => {
        const attr = friendlyLdapError("[ldap-code=20] LDAP Result Code 20 \"Attribute Or Value Exists\": x");
        const net = friendlyLdapError('[ldap-code=200] dial ldap: LDAP Result Code 200 "Network Error": connection refused');
        const empty = friendlyLdapError("[ldap-code=206] empty password");
        expect(new Set([attr, net, empty]).size).toBe(3);
    });

    it("still routes prefixed TLS errors to the certificate message ahead of code mapping", () => {
        const mapped = friendlyLdapError('[ldap-code=200] dial ldap: LDAP Result Code 200 "Network Error": tls: failed to verify certificate: x509: unknown authority');
        expect(mapped).toBe(friendlyLdapError("tls: failed to verify certificate"));
    });

    it("anchors raw-text codes so 206 does not hit the 20 text rule", () => {
        const raw = 'bind ldap: LDAP Result Code 206 "Empty password not allowed by the client"';
        expect(friendlyLdapError(raw)).toBe(friendlyLdapError("[ldap-code=206] empty password"));
        expect(friendlyLdapError(raw)).not.toBe(friendlyLdapError("[ldap-code=20] x"));
    });
});

describe("connection not connected (web restore self-heal)", () => {
    const inactive = 'connection "abc" is not connected; call connection/connect first';

    it("maps the sidecar not-connected error to the reopen guidance", () => {
        const mapped = friendlyLdapError(inactive);
        expect(mapped).not.toBe(inactive);
        // 同一暂时态不同连接 id 命中同一文案；指引指向「关闭页签重开」。
        expect(mapped).toBe(friendlyLdapError('connection "x.y" is not connected; call connection/connect first'));
        // 英文 locale 下确认指引语义（默认 locale 为 zh-CN，不依赖具体语言断言全量文案）。
        setWorkbenchLocale("en");
        try {
            expect(friendlyLdapError(inactive)).toContain("reopen");
        } finally {
            setWorkbenchLocale("zh-CN");
        }
    });

    it("keeps the not-connected rule ahead of the generic network/timeout rules", () => {
        const raw = `${inactive} (i/o timeout)`;
        expect(friendlyLdapError(raw)).toBe(friendlyLdapError(inactive));
    });
});

describe("isTransientLdapError", () => {
    it("只有会被映射为 network 或 timeout 文案的失败才算瞬时", () => {
        expect(isTransientLdapError("[ldap-code=200] dial tcp 10.0.0.1:389: connect: connection refused")).toBe(true);
        expect(isTransientLdapError("read tcp 10.0.0.1:389: i/o timeout")).toBe(true);
        expect(isTransientLdapError("context deadline exceeded")).toBe(true);
    });

    it("确定性失败（TLS, 凭据, referral, 206, 未知）不是瞬时", () => {
        expect(isTransientLdapError("[ldap-code=200] x509: certificate has expired")).toBe(false);
        expect(isTransientLdapError('[ldap-code=49] invalid credentials')).toBe(false);
        expect(isTransientLdapError("[ldap-code=10] referral: ldap://other")).toBe(false);
        expect(isTransientLdapError("[ldap-code=206] empty password not allowed")).toBe(false);
        expect(isTransientLdapError('connection "c1" is not connected; call connection/connect first')).toBe(false);
        expect(isTransientLdapError("some completely unknown sidecar failure")).toBe(false);
        expect(isTransientLdapError("")).toBe(false);
    });
});

describe("isLdapTLSCertError", () => {
    it("matches x509 / certificate / handshake failures (view-certificate entry)", () => {
        expect(isLdapTLSCertError("tls: failed to verify certificate: x509: certificate signed by unknown authority")).toBe(true);
        expect(isLdapTLSCertError("remote error: tls: bad certificate")).toBe(true);
        expect(isLdapTLSCertError("connection reset by peer: certificate is valid for host.invalid, not ldap.example.com")).toBe(true);
        expect(isLdapTLSCertError("startTLS: LDAP Result Code 2")).toBe(false);
        expect(isLdapTLSCertError("dial tcp 10.0.0.1:636: i/o timeout")).toBe(false);
        expect(isLdapTLSCertError("")).toBe(false);
    });
});
