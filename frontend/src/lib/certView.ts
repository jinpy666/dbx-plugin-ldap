/**
 * 证书查看器纯函数层（CertificateDialog 供形，从组件抽出便于单测）：
 * 校验状态四态映射（ok / fail / disabled / trusted-once）、证书有效期判定、
 * PEM → DER 解码（导出用）。契约外的返回形状一律安全降级不抛错——查看器
 * 绝不能弄挂控制方（与 ldapCheck 同款约定）；只有 pemToDer 对非 PEM 输入
 * 抛错（导出按钮把它折成 error 事件提示）。
 */
import type { LdapCertificateInfo, LdapTLSCertificateResult } from "./api";

export interface CertVerifyMessage {
  /** i18n key（cert.* 命名空间），由组件 t() 渲染。 */
  key: string;
  /** key 的插值参数（verifyFail 带 {error}）；值类型对齐 t()。 */
  params?: Record<string, string | number>;
  /** 视觉口径：ok=通过，warn=关闭/已信任（用户选择，非故障），error=校验失败。 */
  tone: "ok" | "warn" | "error";
}

/**
 * 校验状态行：trust-once（会话级信任）优先——它覆盖校验结论的展示口径；
 * 其次是连接配置关闭校验（verifyEnforced=false，用户选择而非故障）；
 * 再按 enforced 口径给出通过/失败。
 */
export function describeCertVerify(result: LdapTLSCertificateResult): CertVerifyMessage {
  if (result?.trustOnce) return { key: "cert.verifyTrustedOnce", tone: "warn" };
  // 显式 false 才算「配置关闭」；契约外形状（字段缺失）按强制校验处理落到失败
  // 分支——未知状态宁可报错也不静默报安全（与后端 fail-closed 口径一致）。
  if (result && result.verifyEnforced === false) return { key: "cert.verifyDisabled", tone: "warn" };
  if (result?.verified) return { key: "cert.verifyOk", tone: "ok" };
  return { key: "cert.verifyFail", params: { error: result?.verifyError ?? "" }, tone: "error" };
}

/** 已过期：notAfter 落在过去（0/缺省视为未知，不误报）。 */
export function isCertExpired(info: LdapCertificateInfo): boolean {
  return info?.notAfter > 0 && info.notAfter < Date.now();
}

/** 尚未生效：notBefore 在未来（0/缺省视为未知，不误报）。 */
export function isCertNotYetValid(info: LdapCertificateInfo): boolean {
  return info?.notBefore > Date.now();
}

/** 从 PEM 文本解出 DER 字节（导出 DER 用）：截取首尾标记间的 base64 主体。 */
export function pemToDer(pem: string): Uint8Array {
  const body = /-----BEGIN CERTIFICATE-----([A-Za-z0-9+/=\s]+)-----END CERTIFICATE-----/.exec(pem ?? "")?.[1];
  if (!body) throw new Error("invalid certificate PEM");
  const binary = atob(body.replace(/\s+/g, ""));
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i += 1) bytes[i] = binary.charCodeAt(i);
  return bytes;
}
