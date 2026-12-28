// @vitest-environment happy-dom
// ConnectionsPanel × 证书管理（GAP §2 ADS 证书管理对标）UI 测试：
//   - 每行「查看证书」按钮打开 CertificateDialog（探测按行 connectionId）；
//   - 检查失败且错误属 TLS 证书类 → 行内「查看证书」内联入口；非证书类不出现；
//   - 信任决策流：dialog 信任 → trusted 事件 → 面板自动重跑该行检查（第二次
//     check mock 返回成功 → 行文案转绿 muted）；
//   - dialog 关闭复位。
// mock 方式对照 ConnectionsPanel.check.spec（本文件额外 mock tlsCertificate/
// tlsTrust/fileSave/clipboard/dialog 内部依赖链）。
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { flushPromises, mount } from "@vue/test-utils";

vi.mock("../lib/api", () => ({
  getLdapConnectionId: vi.fn(() => "conn-a"),
  ldapApi: {
    connectionStatuses: vi.fn(),
    check: vi.fn(),
    whoami: vi.fn(),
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

import { getLdapConnectionId, ldapApi, type LdapCheckResult, type LdapTLSCertificateResult } from "../lib/api";
import { t } from "../lib/i18n";
import ConnectionsPanel from "./ConnectionsPanel.vue";

const connectionStatusesMock = vi.mocked(ldapApi.connectionStatuses);
const checkMock = vi.mocked(ldapApi.check);
const whoamiMock = vi.mocked(ldapApi.whoami);
const tlsCertificateMock = vi.mocked(ldapApi.tlsCertificate);
const tlsTrustMock = vi.mocked(ldapApi.tlsTrust);
const currentConnectionMock = vi.mocked(getLdapConnectionId);

function statusOf(connectionId: string) {
  return { connectionId, status: "idle" as const };
}

function okResult(latencyMs = 12): LdapCheckResult {
  return { ok: true, network: { ok: true, latencyMs }, bind: { ok: true } };
}

function certFailureResult(): LdapTLSCertificateResult {
  const now = Date.now();
  return {
    available: true,
    tlsMode: "ldaps",
    verified: false,
    verifyError: "x509: certificate signed by unknown authority",
    verifyEnforced: true,
    trustOnce: false,
    capturedAt: now,
    chain: [
      {
        index: 0,
        subject: "CN=ldap.example.com",
        issuer: "CN=Demo Root CA",
        serialNumber: "5678",
        version: 3,
        notBefore: now - 1000,
        notAfter: now + 1000,
        isCa: false,
        signatureAlgorithm: "SHA256-RSA",
        publicKeyAlgorithm: "RSA",
        keySize: 2048,
        sha1Fingerprint: "AA:11",
        sha256Fingerprint: "CC:22",
        pem: "-----BEGIN CERTIFICATE-----\nAAECAwQ=\n-----END CERTIFICATE-----\n",
      },
    ],
  };
}

async function mountedRows(statusIds: string[]) {
  connectionStatusesMock.mockResolvedValue({ statuses: statusIds.map(statusOf) });
  const wrapper = mount(ConnectionsPanel, { props: { open: true } });
  await flushPromises();
  return { wrapper, rows: wrapper.findAll("li") };
}

beforeEach(() => {
  connectionStatusesMock.mockReset();
  checkMock.mockReset();
  whoamiMock.mockReset();
  tlsCertificateMock.mockReset();
  tlsTrustMock.mockReset();
  currentConnectionMock.mockReset().mockReturnValue("conn-a");
  tlsCertificateMock.mockResolvedValue(certFailureResult());
  tlsTrustMock.mockResolvedValue({ success: true });
});

afterEach(() => {
  for (const wrapper of tracked.splice(0)) wrapper.unmount();
});

type PanelWrapper = ReturnType<typeof mount>;
const tracked: PanelWrapper[] = [];

describe("ConnectionsPanel × 证书管理", () => {
  it("每行「查看证书」按钮打开 CertificateDialog（按行 connectionId 探测）", async () => {
    const { wrapper, rows } = await mountedRows(["conn-a"]);
    tracked.push(wrapper);
    const button = rows[0].find(".cert-button");
    expect(button.attributes("title")).toBe(t("connections.viewCert"));
    await button.trigger("click");
    await flushPromises();
    expect(tlsCertificateMock).toHaveBeenCalledWith("conn-a");
    // dialog 主体出现（链列表与详情就位）。
    expect(wrapper.find(".cert-details").exists()).toBe(true);
    expect(wrapper.find(".cert-chain-item").exists()).toBe(true);
  });

  it("TLS 证书类检查失败 → 行内「查看证书」内联入口；点击打开证书弹窗", async () => {
    checkMock.mockResolvedValue({
      ok: false,
      network: { ok: false, error: "tls: failed to verify certificate: x509: certificate signed by unknown authority" },
      bind: { ok: false, skipped: true },
    });
    const { wrapper, rows } = await mountedRows(["conn-a"]);
    tracked.push(wrapper);
    await rows[0].find(".check-button").trigger("click");
    await flushPromises();
    const hint = rows[0].get(".cert-hint-button");
    expect(hint.text()).toContain(t("connections.viewCert"));
    await hint.trigger("click");
    await flushPromises();
    expect(tlsCertificateMock).toHaveBeenCalledWith("conn-a");
    expect(wrapper.find(".cert-details").exists()).toBe(true);
  });

  it("非证书类检查失败 → 不出现内联入口", async () => {
    checkMock.mockResolvedValue({
      ok: false,
      network: { ok: false, error: "dial tcp 10.0.0.1:636: i/o timeout" },
      bind: { ok: false, skipped: true },
    });
    const { wrapper, rows } = await mountedRows(["conn-a"]);
    tracked.push(wrapper);
    await rows[0].find(".check-button").trigger("click");
    await flushPromises();
    expect(rows[0].find(".cert-hint-button").exists()).toBe(false);
  });

  it("信任决策流：dialog 信任 → 面板重跑检查并转绿", async () => {
    checkMock
      .mockResolvedValueOnce({
        ok: false,
        network: { ok: false, error: "tls: failed to verify certificate: x509: unknown authority" },
        bind: { ok: false, skipped: true },
      })
      .mockResolvedValueOnce(okResult(9));
    const { wrapper, rows } = await mountedRows(["conn-a"]);
    tracked.push(wrapper);
    await rows[0].find(".check-button").trigger("click");
    await flushPromises();
    // 失败行打开证书弹窗 → 信任（校验失败 + 强制校验 + 未信任时入口在场）。
    await rows[0].get(".cert-hint-button").trigger("click");
    await flushPromises();
    await wrapper.get(".cert-trust-once").trigger("click");
    await flushPromises();
    expect(tlsTrustMock).toHaveBeenCalledWith("conn-a");
    // trusted 事件触发该行检查重跑（第二次 check → 成功 → muted 非错误色）。
    expect(checkMock).toHaveBeenCalledTimes(2);
    expect(checkMock).toHaveBeenNthCalledWith(2, "conn-a");
    expect(rows[0].text()).toContain("网络 9ms · 认证通过");
    expect(rows[0].find(".settings-list-main .form-error").exists()).toBe(false);
  });

  it("关闭证书弹窗复位（下次打开重新探测）", async () => {
    const { wrapper, rows } = await mountedRows(["conn-a"]);
    tracked.push(wrapper);
    await rows[0].find(".cert-button").trigger("click");
    await flushPromises();
    expect(tlsCertificateMock).toHaveBeenCalledTimes(1);
    // dialog 的 footer 用其根类 .panel-modal 限定（面板自身的 footer 在前）。
    await wrapper.get(".panel-modal footer button:last-of-type").trigger("click");
    await flushPromises();
    expect(wrapper.find(".cert-details").exists()).toBe(false);
    await rows[0].find(".cert-button").trigger("click");
    await flushPromises();
    expect(tlsCertificateMock).toHaveBeenCalledTimes(2);
  });
});
