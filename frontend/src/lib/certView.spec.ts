// certView.spec.ts：证书查看器纯函数层（验证状态映射 / 有效期判定 / PEM→DER
// 解码）。不挂组件——契约外的 mock 返回形状必须安全降级，与 ldapCheck 同款
// 约定。
import { describe, expect, it } from "vitest";
import { describeCertVerify, isCertExpired, isCertNotYetValid, pemToDer } from "./certView";
import type { LdapCertificateInfo, LdapTLSCertificateResult } from "./api";

function certInfo(overrides: Partial<LdapCertificateInfo> = {}): LdapCertificateInfo {
  const now = Date.now();
  return {
    index: 0,
    subject: "CN=ldap.example.com",
    issuer: "CN=Demo Root CA",
    serialNumber: "5678",
    version: 3,
    notBefore: now - 86_400_000,
    notAfter: now + 86_400_000,
    isCa: false,
    signatureAlgorithm: "SHA256-RSA",
    publicKeyAlgorithm: "RSA",
    keySize: 2048,
    dnsNames: ["ldap.example.com"],
    ipAddresses: [],
    emailAddresses: [],
    uris: [],
    sha1Fingerprint: "AA:BB",
    sha256Fingerprint: "CC:DD",
    pem: "-----BEGIN CERTIFICATE-----\nAAECAwQ=\n-----END CERTIFICATE-----\n",
    ...overrides,
  };
}

function certResult(overrides: Partial<LdapTLSCertificateResult> = {}): LdapTLSCertificateResult {
  return {
    available: true,
    tlsMode: "ldaps",
    verified: true,
    verifyEnforced: true,
    trustOnce: false,
    chain: [certInfo()],
    ...overrides,
  };
}

describe("describeCertVerify", () => {
  it("verified under enforced config → ok tone", () => {
    expect(describeCertVerify(certResult())).toMatchObject({ key: "cert.verifyOk", tone: "ok" });
  });

  it("verification failure under enforced config → error tone with reason", () => {
    const message = describeCertVerify(certResult({ verified: false, verifyError: "x509: boom" }));
    expect(message).toMatchObject({ key: "cert.verifyFail", tone: "error", params: { error: "x509: boom" } });
  });

  it("disabled enforcement → warn (config choice, not a failure)", () => {
    expect(
      describeCertVerify(certResult({ verified: false, verifyEnforced: false, verifyError: "x509: boom" })),
    ).toMatchObject({ key: "cert.verifyDisabled", tone: "warn" });
  });

  it("trust-once overrides both (session approval wins the display)", () => {
    expect(
      describeCertVerify(certResult({ verified: false, trustOnce: true, verifyError: "x509: boom" })),
    ).toMatchObject({ key: "cert.verifyTrustedOnce", tone: "warn" });
  });

  it("contract-outer shape degrades to failure without throwing", () => {
    const message = describeCertVerify({} as LdapTLSCertificateResult);
    expect(message.tone).toBe("error");
  });
});

describe("isCertExpired / isCertNotYetValid", () => {
  it("expired when notAfter is in the past", () => {
    const now = Date.now();
    const info = certInfo({ notAfter: now - 1000, notBefore: now - 2000 });
    expect(isCertExpired(info)).toBe(true);
    expect(isCertNotYetValid(info)).toBe(false);
  });

  it("not yet valid when notBefore is in the future", () => {
    const now = Date.now();
    const info = certInfo({ notBefore: now + 60_000, notAfter: now + 120_000 });
    expect(isCertNotYetValid(info)).toBe(true);
    expect(isCertExpired(info)).toBe(false);
  });

  it("valid window is neither", () => {
    const now = Date.now();
    const info = certInfo({ notBefore: now - 1000, notAfter: now + 1000 });
    expect(isCertExpired(info)).toBe(false);
    expect(isCertNotYetValid(info)).toBe(false);
  });
});

describe("pemToDer", () => {
  it("decodes the base64 body", () => {
    expect(Array.from(pemToDer(certInfo().pem))).toEqual([0, 1, 2, 3, 4]);
  });

  it("rejects non-PEM input", () => {
    expect(() => pemToDer("not a pem")).toThrow();
  });
});
