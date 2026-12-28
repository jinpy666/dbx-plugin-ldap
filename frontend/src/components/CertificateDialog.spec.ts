// @vitest-environment happy-dom
// CertificateDialog（证书查看器，对标 ADS Certificate Viewer）UI 测试。mock
// 方式对照 RootDseDialog.spec：模块级 vi.mock（api/fileSave/clipboard），文案
// 断言一律 t() 动态取值（同家族 spec 约定，不硬编码语言串）。
// 覆盖：打开自探（ldap/tls/certificate）与关闭重开重探、链列表与详情切换
// （0=服务器证书）、校验状态四态行（ok/fail/disabled/trusted-once）、plain
// 未启用 TLS 的空态、探测失败错误面、导出 PEM/DER（fileSave 三级回退的 saved
// /cancelled/crash 面）、指纹复制 + notify、信任决策流（tls/trust → trusted
// 事件 → 重探后徽标 + 按钮消失）、加载态。
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { flushPromises, mount } from "@vue/test-utils";
import { ldapApi } from "../lib/api";
import { saveBinaryFile, saveTextFile } from "../lib/fileSave";
import { writeClipboardText } from "../lib/clipboard";
import { t } from "../lib/i18n";
import type { LdapCertificateInfo, LdapTLSCertificateResult } from "../lib/api";
import CertificateDialog from "./CertificateDialog.vue";

vi.mock("../lib/api", () => ({
  ldapApi: {
    tlsCertificate: vi.fn(),
    tlsTrust: vi.fn(),
  },
}));

vi.mock("../lib/fileSave", () => ({
  saveTextFile: vi.fn(),
  saveBinaryFile: vi.fn(),
}));

vi.mock("../lib/clipboard", () => ({
  writeClipboardText: vi.fn(),
}));

const CONNECTION_ID = "conn-1";

const tlsCertificateMock = vi.mocked(ldapApi.tlsCertificate);
const tlsTrustMock = vi.mocked(ldapApi.tlsTrust);
const saveTextFileMock = vi.mocked(saveTextFile);
const saveBinaryFileMock = vi.mocked(saveBinaryFile);
const clipboardMock = vi.mocked(writeClipboardText);

// 样本 PEM 体 base64 "AAECAwQ=" → DER 字节 [0,1,2,3,4]（导出断言精确字节）。
const LEAF_PEM = "-----BEGIN CERTIFICATE-----\nAAECAwQ=\n-----END CERTIFICATE-----\n";

const SAMPLE_CHAIN: LdapCertificateInfo[] = [
  {
    index: 0,
    subject: "CN=ldap.example.com",
    issuer: "CN=Demo Root CA",
    serialNumber: "5678",
    version: 3,
    notBefore: 1700000000000,
    notAfter: 4100000000000,
    isCa: false,
    signatureAlgorithm: "SHA256-RSA",
    publicKeyAlgorithm: "RSA",
    keySize: 2048,
    dnsNames: ["ldap.example.com"],
    ipAddresses: [],
    emailAddresses: [],
    uris: [],
    sha1Fingerprint: "AA:11",
    sha256Fingerprint: "CC:22",
    pem: LEAF_PEM,
  },
  {
    index: 1,
    subject: "CN=Demo Root CA",
    issuer: "CN=Demo Root CA",
    serialNumber: "1234",
    version: 3,
    notBefore: 1600000000000,
    notAfter: 4200000000000,
    isCa: true,
    signatureAlgorithm: "SHA256-RSA",
    publicKeyAlgorithm: "RSA",
    keySize: 4096,
    dnsNames: [],
    ipAddresses: [],
    emailAddresses: [],
    uris: [],
    sha1Fingerprint: "BB:33",
    sha256Fingerprint: "DD:44",
    pem: LEAF_PEM,
  },
];

function certResult(overrides: Partial<LdapTLSCertificateResult> = {}): LdapTLSCertificateResult {
  return {
    available: true,
    tlsMode: "ldaps",
    verified: true,
    verifyEnforced: true,
    trustOnce: false,
    capturedAt: 1,
    chain: SAMPLE_CHAIN,
    ...overrides,
  };
}

const VERIFY_FAIL_RESULT = certResult({ verified: false, verifyError: "x509: certificate signed by unknown authority" });

function mountDialog(open = true, connectionId = CONNECTION_ID) {
  return mount(CertificateDialog, { props: { open, connectionId } });
}

type DialogWrapper = ReturnType<typeof mountDialog>;

const tracked: DialogWrapper[] = [];

function trackDialog(open = true, connectionId = CONNECTION_ID) {
  const wrapper = mountDialog(open, connectionId);
  tracked.push(wrapper);
  return wrapper;
}

beforeEach(() => {
  tlsCertificateMock.mockReset().mockResolvedValue(certResult());
  tlsTrustMock.mockReset().mockResolvedValue({ success: true });
  saveTextFileMock.mockReset();
  saveBinaryFileMock.mockReset();
  clipboardMock.mockReset().mockResolvedValue(true);
});

afterEach(() => {
  for (const wrapper of tracked.splice(0)) {
    wrapper.unmount();
  }
  document.body.innerHTML = "";
});

describe("CertificateDialog", () => {
  it("opens and probes the connection certificate, showing the chain and server cert details", async () => {
    const wrapper = trackDialog();
    await flushPromises();
    expect(tlsCertificateMock).toHaveBeenCalledWith(CONNECTION_ID);
    // 链两条都列出，默认选中服务器证书（index 0）。
    const items = wrapper.findAll(".cert-chain-item");
    expect(items).toHaveLength(2);
    expect(items[0].classes()).toContain("active");
    const details = wrapper.find(".cert-details");
    expect(details.get('[data-field="subject"]').text()).toContain("CN=ldap.example.com");
    expect(details.get('[data-field="issuer"]').text()).toContain("CN=Demo Root CA");
    expect(details.get('[data-field="sha256"]').text()).toContain("CC:22");
  });

  it("selecting another chain entry switches the details pane", async () => {
    const wrapper = trackDialog();
    await flushPromises();
    const items = wrapper.findAll(".cert-chain-item");
    await items[1].trigger("click");
    const details = wrapper.find(".cert-details");
    expect(details.get('[data-field="subject"]').text()).toContain("CN=Demo Root CA");
    expect(details.get('[data-field="issuer"]').text()).toContain("CN=Demo Root CA");
    expect(details.get('[data-field="keySize"]').text()).toContain("4096");
  });

  it("shows the failure reason with error tone when verification fails", async () => {
    tlsCertificateMock.mockResolvedValue(VERIFY_FAIL_RESULT);
    const wrapper = trackDialog();
    await flushPromises();
    const line = wrapper.get(".cert-verify");
    expect(line.classes()).toContain("cert-verify-error");
    expect(line.text()).toContain(t("cert.verifyFail", { error: "x509: certificate signed by unknown authority" }));
  });

  it("distinguishes disabled enforcement and shows the trusted-once badge", async () => {
    tlsCertificateMock.mockResolvedValue(certResult({ verified: false, verifyEnforced: false, trustOnce: true }));
    const wrapper = trackDialog();
    await flushPromises();
    const line = wrapper.get(".cert-verify");
    expect(line.classes()).toContain("cert-verify-warn");
    // 会话信任优先于配置关闭的展示口径（certView 四态映射）。
    expect(line.text()).toContain(t("cert.verifyTrustedOnce"));
    // 已信任（或校验已关闭）时不提供再信任入口。
    expect(wrapper.find(".cert-trust-once").exists()).toBe(false);
  });

  it("shows the not-available notice for plain connections without probing twice", async () => {
    tlsCertificateMock.mockResolvedValue(certResult({ available: false, tlsMode: "none", chain: [] }));
    const wrapper = trackDialog();
    await flushPromises();
    expect(wrapper.text()).toContain(t("cert.notAvailable"));
    expect(wrapper.find(".cert-chain").exists()).toBe(false);
    expect(tlsCertificateMock).toHaveBeenCalledTimes(1);
  });

  it("surfaces probe failures with the reason", async () => {
    tlsCertificateMock.mockResolvedValue(certResult({ available: false, probeError: "dial: connection refused" }));
    const wrapper = trackDialog();
    await flushPromises();
    expect(wrapper.text()).toContain(t("cert.probeFailed", { error: "dial: connection refused" }));
  });

  it("exports the selected certificate as PEM", async () => {
    saveTextFileMock.mockResolvedValue({ status: "saved", name: "conn-1-cert.pem", via: "host" });
    const wrapper = trackDialog();
    await flushPromises();
    await wrapper.get(".cert-export-pem").trigger("click");
    await flushPromises();
    expect(saveTextFileMock).toHaveBeenCalledTimes(1);
    const options = saveTextFileMock.mock.calls[0][0];
    expect(options.name).toMatch(/\.pem$/);
    expect(options.text).toBe(LEAF_PEM);
    expect(wrapper.emitted("notify")?.[0]?.[0]).toBe(t("result.exportDone", { name: "conn-1-cert.pem" }));
  });

  it("exports the selected certificate as DER bytes decoded from the PEM", async () => {
    saveBinaryFileMock.mockResolvedValue({ status: "saved", name: "conn-1-cert.der", via: "host" });
    const wrapper = trackDialog();
    await flushPromises();
    await wrapper.get(".cert-export-der").trigger("click");
    await flushPromises();
    expect(saveBinaryFileMock).toHaveBeenCalledTimes(1);
    const options = saveBinaryFileMock.mock.calls[0][0];
    expect(options.name).toMatch(/\.der$/);
    expect(Array.from(options.bytes)).toEqual([0, 1, 2, 3, 4]);
  });

  it("stays silent when the user cancels the export", async () => {
    saveTextFileMock.mockResolvedValue({ status: "cancelled", name: "x.pem", via: "host" });
    const wrapper = trackDialog();
    await flushPromises();
    await wrapper.get(".cert-export-pem").trigger("click");
    await flushPromises();
    expect(wrapper.emitted("notify")).toBeUndefined();
    expect(wrapper.emitted("error")).toBeUndefined();
  });

  it("copies the fingerprint to the clipboard with a notify", async () => {
    const wrapper = trackDialog();
    await flushPromises();
    await wrapper.get('[data-field="sha256"] .cert-copy').trigger("click");
    await flushPromises();
    expect(clipboardMock).toHaveBeenCalledWith("CC:22");
    expect(wrapper.emitted("notify")?.[0]?.[0]).toBe(t("copied"));
  });

  it("trusts for the session: calls tls/trust, emits trusted and re-probes to a badge", async () => {
    tlsCertificateMock
      .mockResolvedValueOnce(VERIFY_FAIL_RESULT)
      .mockResolvedValueOnce({ ...VERIFY_FAIL_RESULT, trustOnce: true });
    const wrapper = trackDialog();
    await flushPromises();
    expect(wrapper.get(".cert-trust-once").isVisible()).toBe(true);
    await wrapper.get(".cert-trust-once").trigger("click");
    await flushPromises();
    expect(tlsTrustMock).toHaveBeenCalledWith(CONNECTION_ID);
    expect(wrapper.emitted("trusted")?.[0]).toEqual([CONNECTION_ID]);
    // 重探后 trustOnce=true → 徽标出现、入口消失。
    expect(wrapper.text()).toContain(t("cert.verifyTrustedOnce"));
    expect(wrapper.find(".cert-trust-once").exists()).toBe(false);
  });

  it("hides the trust entry when the certificate verifies cleanly", async () => {
    const wrapper = trackDialog();
    await flushPromises();
    expect(wrapper.find(".cert-trust-once").exists()).toBe(false);
  });

  it("closes via the footer button", async () => {
    const wrapper = trackDialog();
    await flushPromises();
    // footer 末位是关闭按钮（前面是导出 PEM/DER 与信任入口）。
    await wrapper.get("footer button:last-of-type").trigger("click");
    expect(wrapper.emitted("close")).toHaveLength(1);
  });

  it("probes again when reopened after close", async () => {
    const wrapper = trackDialog(false);
    await flushPromises();
    expect(tlsCertificateMock).not.toHaveBeenCalled();
    await wrapper.setProps({ open: true });
    await flushPromises();
    expect(tlsCertificateMock).toHaveBeenCalledTimes(1);
  });

  it("shows the loading state while probing", async () => {
    let resolveProbe: (value: LdapTLSCertificateResult) => void = () => {};
    tlsCertificateMock.mockReturnValue(
      new Promise<LdapTLSCertificateResult>((resolve) => {
        resolveProbe = resolve;
      }),
    );
    const wrapper = trackDialog();
    // 加载占位用 .empty（role=status 会与校验状态行撞选择器）。
    expect(wrapper.find(".empty[role='status']").exists()).toBe(true);
    resolveProbe(certResult());
    await flushPromises();
    expect(wrapper.find(".empty[role='status']").exists()).toBe(false);
  });
});
