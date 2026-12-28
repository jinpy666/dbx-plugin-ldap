<script setup lang="ts">
// 证书查看器弹窗（GAP §2，对标 ADS Certificate Viewer / 信任对话框）：
// 打开即对当前连接端点做探测式取证（ldap/tls/certificate——校验失败/未信任
// 也返回链），按链层级选择渲染详情（0 = 服务器证书）；校验状态行区分四态
// （通过 / 失败带原因 / 配置关闭 / 已信任本次会话），有效期过期/未生效另加
// 警示。导出 PEM（文本）与 DER（PEM 解码字节）走 fileSave 三级回退，反馈
// 语义同 RootDse（legacy 兜底提示下载目录，用户取消静默收场）。信任决策
// （trust-once）仅在「校验失败且配置强制校验且尚未信任」时提供入口：调
// ldap/tls/trust → emit("trusted") 给控制方（连接面板重跑检查）→ 重探刷新
// 徽标。指纹行可一键复制（writeClipboardText，结果经 notify 通知）。关闭
// 重开重新探测（不缓存旧数据）。
import { computed, ref, watch } from "vue";
import { Copy, Download, ShieldCheck, X } from "@lucide/vue";
import { ldapApi, type LdapCertificateInfo, type LdapTLSCertificateResult } from "../lib/api";
import { friendlyLdapError } from "../lib/ldapErrors";
import { describeCertVerify, isCertExpired, isCertNotYetValid, pemToDer } from "../lib/certView";
import { writeClipboardText } from "../lib/clipboard";
import { saveBinaryFile, saveTextFile, type SaveFileOutcome } from "../lib/fileSave";
import { useModalA11y } from "../lib/modal";
import { t, workbenchLocale } from "../lib/i18n";

const props = defineProps<{
  open: boolean;
  /** 被查看的连接（探测与信任都以该 id 为准，不跟随全局当前连接）。 */
  connectionId: string;
}>();

const emit = defineEmits<{
  (e: "close"): void;
  (e: "error", message: string): void;
  (e: "notify", message: string): void;
  /** 信任决策完成（会话级）：控制方据此重跑连接检查刷新绿/红状态。 */
  (e: "trusted", connectionId: string): void;
}>();

const loading = ref(false);
const loadError = ref("");
const loadErrorRaw = ref("");
const result = ref<LdapTLSCertificateResult | null>(null);
const selected = ref(0);

const chain = computed<LdapCertificateInfo[]>(() => result.value?.chain ?? []);
const selectedInfo = computed<LdapCertificateInfo | null>(() => chain.value[selected.value] ?? chain.value[0] ?? null);

// 校验状态行（certView 纯函数映射；契约外形状安全降级为失败态，不抛错）。
const verify = computed(() => (result.value ? describeCertVerify(result.value) : null));

// 信任入口只在「校验失败 + 配置强制校验 + 尚未信任」时出现：校验已关闭或
// 已信任时再提供入口都是无意义操作。
const trustAvailable = computed(
  () =>
    !!result.value?.available &&
    result.value.verified === false &&
    result.value.verifyEnforced &&
    !result.value.trustOnce,
);

const pemVisible = ref(false);

function formatTime(value?: number): string {
  if (!value) return "—";
  // 跟随工作台 locale（与 ConnectionsPanel/RootDseDialog 时间行同口径）。
  return new Intl.DateTimeFormat(workbenchLocale.value, { dateStyle: "short", timeStyle: "medium" }).format(new Date(value));
}

const validityText = computed(() => {
  const info = selectedInfo.value;
  if (!info) return "—";
  return `${formatTime(info.notBefore)} — ${formatTime(info.notAfter)}`;
});

function publicKeyText(info: LdapCertificateInfo): string {
  const size = info.keySize ? t("cert.keySizeBits", { bits: info.keySize }) : "";
  return size ? `${info.publicKeyAlgorithm} · ${size}` : info.publicKeyAlgorithm;
}

// SAN 分组行：只渲染服务器实际下发的类型（空组不渲染，同 RootDse 空组约定）。
interface SanRow {
  label: string;
  values: string[];
}

const sanRows = computed<SanRow[]>(() => {
  const info = selectedInfo.value;
  if (!info) return [];
  const rows: SanRow[] = [
    { label: t("cert.sanDns"), values: info.dnsNames ?? [] },
    { label: t("cert.sanIp"), values: info.ipAddresses ?? [] },
    { label: t("cert.sanEmail"), values: info.emailAddresses ?? [] },
    { label: t("cert.sanUri"), values: info.uris ?? [] },
  ];
  return rows.filter((row) => row.values.length > 0);
});

// -- 数据加载 ----------------------------------------------------------------

// 打开序号：关闭在途的旧请求晚于新开请求返回时，不得覆盖新一轮数据。
let loadSeq = 0;

async function load() {
  const seq = ++loadSeq;
  loading.value = true;
  loadError.value = "";
  loadErrorRaw.value = "";
  result.value = null;
  selected.value = 0;
  pemVisible.value = false;
  try {
    const probed = await ldapApi.tlsCertificate(props.connectionId);
    if (seq !== loadSeq) return;
    loading.value = false;
    result.value = probed;
    selected.value = 0;
  } catch (cause) {
    if (seq !== loadSeq) return;
    loading.value = false;
    const raw = cause instanceof Error ? cause.message : String(cause);
    loadError.value = friendlyLdapError(raw);
    loadErrorRaw.value = loadError.value === raw ? "" : raw;
    emit("error", loadError.value);
  }
}

// 打开即探测，关闭重开重新探测（旧数据不跨次复用）。
watch(
  () => [props.open, props.connectionId] as const,
  ([open]) => {
    if (open) void load();
  },
  { immediate: true },
);

// 链外层被替换（重探）时选中项收拢到安全范围。
watch(chain, (items) => {
  if (selected.value >= items.length) selected.value = 0;
});

// -- 动作 --------------------------------------------------------------------

async function copyValue(value: string) {
  emit("notify", (await writeClipboardText(value)) ? t("copied") : t("copyFailed"));
}

// 导出文件名：连接 id + 链层级，无 CN 解析（DN 展示形态随服务器，避免脆弱）。
function exportBaseName(): string {
  const info = selectedInfo.value;
  return `${props.connectionId}-cert-${info?.index ?? 0}`;
}

async function exportPem() {
  const info = selectedInfo.value;
  if (!info) return;
  try {
    const outcome: SaveFileOutcome = await saveTextFile({
      name: `${exportBaseName()}.pem`,
      contentType: "application/x-pem-file",
      text: info.pem,
    });
    if (outcome.status === "cancelled") return;
    emit("notify", outcome.via === "legacy" ? t("result.exportDownloaded", { name: outcome.name }) : t("result.exportDone", { name: outcome.name }));
  } catch (cause) {
    emit("error", friendlyLdapError(cause instanceof Error ? cause.message : String(cause)));
  }
}

async function exportDer() {
  const info = selectedInfo.value;
  if (!info) return;
  try {
    const bytes = pemToDer(info.pem);
    const outcome: SaveFileOutcome = await saveBinaryFile({
      name: `${exportBaseName()}.der`,
      contentType: "application/pkix-cert",
      bytes,
    });
    if (outcome.status === "cancelled") return;
    emit("notify", outcome.via === "legacy" ? t("result.exportDownloaded", { name: outcome.name }) : t("result.exportDone", { name: outcome.name }));
  } catch (cause) {
    emit("error", friendlyLdapError(cause instanceof Error ? cause.message : String(cause)));
  }
}

// 信任本次会话：后端置 connEntry 会话标志（断开/换配置即失效），控制方在
// trusted 事件里重跑检查；本地重探刷新状态行与徽标。
async function trustOnce() {
  try {
    await ldapApi.tlsTrust(props.connectionId);
  } catch (cause) {
    emit("error", friendlyLdapError(cause instanceof Error ? cause.message : String(cause)));
    return;
  }
  emit("trusted", props.connectionId);
  emit("notify", t("cert.trustDone"));
  void load();
}

// Esc 关闭 + Tab 焦点陷阱（useModalA11y 统一接线；探测为只读在途，关闭
// 无害，不做 allowClose 否决）。
useModalA11y(
  () => props.open,
  { close: () => emit("close") },
);
</script>

<template>
  <div v-if="open" class="modal-backdrop" @click.self="emit('close')">
    <div class="modal panel-modal" role="dialog" aria-modal="true" :aria-label="t('cert.title')">
      <header>
        <h2>
          <ShieldCheck aria-hidden="true" style="width: 14px; height: 14px" />
          {{ t("cert.title") }}
          <span class="muted mono">{{ connectionId }}</span>
          <span v-if="result" class="muted mono">{{ result.tlsMode }}</span>
        </h2>
        <button class="icon-button" :title="t('close')" :aria-label="t('close')" @click="emit('close')"><X aria-hidden="true" /></button>
      </header>
      <!-- 探测中：现有 .empty 占位 + .spinning 旋转图标（家族同款）。 -->
      <div v-if="loading" class="empty" role="status"><span class="spinning">…</span></div>
      <template v-else>
        <!-- 探测失败：友好文案行内展示，原始串挂 title 供排查（DnTree 同款）。 -->
        <p v-if="loadError" class="form-error" role="alert" :title="loadErrorRaw || loadError">{{ loadError }}</p>
        <template v-else-if="result">
          <!-- plain 连接：未启用 TLS，没有可看的证书（非错误）。 -->
          <p v-if="!result.available && !result.probeError" class="empty compact">{{ t("cert.notAvailable") }}</p>
          <template v-else>
            <p v-if="result.probeError" class="form-error" role="alert">{{ t("cert.probeFailed", { error: result.probeError }) }}</p>

            <!-- 校验状态行：ok 绿 / warn 弱化 / error 红（四态见 certView）。 -->
            <p v-if="verify" class="cert-verify" :class="`cert-verify-${verify.tone}`" role="status">
              {{ t(verify.key, verify.params) }}
            </p>

            <!-- 链列表：0 = 服务器证书，其余为上级 CA；点选切换详情。 -->
            <div v-if="chain.length > 0" class="cert-chain" role="listbox" :aria-label="t('cert.chain')">
              <button
                v-for="info in chain"
                :key="info.index"
                type="button"
                class="cert-chain-item"
                :class="{ active: info.index === selected }"
                role="option"
                :aria-selected="info.index === selected"
                @click="selected = info.index"
              >
                <span class="mono">{{ info.index === 0 ? t("cert.serverCert") : t("cert.caCert") }}</span>
                <span class="cert-chain-subject">{{ info.subject }}</span>
                <span v-if="isCertExpired(info)" class="form-error">{{ t("cert.expired") }}</span>
                <span v-else-if="isCertNotYetValid(info)" class="form-error">{{ t("cert.notYetValid") }}</span>
              </button>
            </div>

            <!-- 详情：所选证书的解析视图；指纹行可复制。 -->
            <div v-if="selectedInfo" class="cert-details">
              <dl class="kv-grid cert-kv">
                <dt>{{ t("cert.subject") }}</dt>
                <dd data-field="subject"><span class="mono" :title="selectedInfo.subject">{{ selectedInfo.subject }}</span></dd>
                <dt>{{ t("cert.issuer") }}</dt>
                <dd data-field="issuer"><span class="mono" :title="selectedInfo.issuer">{{ selectedInfo.issuer }}</span></dd>
                <dt>{{ t("cert.serialNumber") }}</dt>
                <dd><span class="mono">{{ selectedInfo.serialNumber }}</span></dd>
                <dt>{{ t("cert.validPeriod") }}</dt>
                <dd>
                  <span class="mono">{{ validityText }}</span>
                  <span v-if="isCertExpired(selectedInfo)" class="form-error">{{ t("cert.expired") }}</span>
                  <span v-else-if="isCertNotYetValid(selectedInfo)" class="form-error">{{ t("cert.notYetValid") }}</span>
                </dd>
                <dt>{{ t("cert.signatureAlgorithm") }}</dt>
                <dd><span class="mono">{{ selectedInfo.signatureAlgorithm }}</span></dd>
                <dt>{{ t("cert.publicKey") }}</dt>
                <dd data-field="keySize"><span class="mono">{{ publicKeyText(selectedInfo) }}</span></dd>
                <template v-for="row in sanRows" :key="row.label">
                  <dt>{{ row.label }}</dt>
                  <dd>
                    <span v-for="value in row.values" :key="value" class="mono cert-san-value" :title="value">{{ value }}</span>
                  </dd>
                </template>
                <dt>{{ t("cert.sha1") }}</dt>
                <dd class="cert-fingerprint">
                  <span class="mono" :title="selectedInfo.sha1Fingerprint">{{ selectedInfo.sha1Fingerprint }}</span>
                  <button type="button" class="icon-button cert-copy" :aria-label="t('result.copyValue')" @click="copyValue(selectedInfo.sha1Fingerprint)">
                    <Copy aria-hidden="true" />
                  </button>
                </dd>
                <dt>{{ t("cert.sha256") }}</dt>
                <dd data-field="sha256" class="cert-fingerprint">
                  <span class="mono" :title="selectedInfo.sha256Fingerprint">{{ selectedInfo.sha256Fingerprint }}</span>
                  <button type="button" class="icon-button cert-copy" :aria-label="t('result.copyValue')" @click="copyValue(selectedInfo.sha256Fingerprint)">
                    <Copy aria-hidden="true" />
                  </button>
                </dd>
                <dt>{{ t("cert.pem") }}</dt>
                <dd>
                  <button type="button" class="toolbar-button" @click="pemVisible = !pemVisible">
                    {{ pemVisible ? t("cert.hidePem") : t("cert.showPem") }}
                  </button>
                </dd>
              </dl>
              <pre v-if="pemVisible" class="mono cert-pem">{{ selectedInfo.pem }}</pre>
            </div>
          </template>
        </template>
      </template>
      <footer>
        <button type="button" class="toolbar-button cert-export-pem" :disabled="!selectedInfo" @click="exportPem">
          <Download aria-hidden="true" /><span>{{ t("cert.exportPem") }}</span>
        </button>
        <button type="button" class="toolbar-button cert-export-der" :disabled="!selectedInfo" @click="exportDer">
          <Download aria-hidden="true" /><span>{{ t("cert.exportDer") }}</span>
        </button>
        <button v-if="trustAvailable" type="button" class="toolbar-button cert-trust-once" @click="trustOnce">
          <ShieldCheck aria-hidden="true" /><span>{{ t("cert.trustOnce") }}</span>
        </button>
        <button type="button" @click="emit('close')">{{ t("close") }}</button>
      </footer>
    </div>
  </div>
</template>

<style scoped>
/* 弹窗主体：链列表 + 详情纵向排布，panel-modal 固定高度内自行滚动。 */
.cert-chain {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-bottom: 10px;
}
/* 链条目：层级标签 + 主题 DN 一行放不下时换行，选中态随主题色。 */
.cert-chain-item {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 26px;
  padding: 3px 8px;
  border: 1px solid var(--border);
  border-radius: 4px;
  background: transparent;
  cursor: pointer;
  text-align: left;
}
.cert-chain-item.active {
  border-color: var(--primary);
  background: color-mix(in srgb, var(--primary) 10%, transparent);
}
.cert-chain-subject {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
/* 校验状态行三色：ok 绿、warn 弱化、error 红（复用 form-error 色板变量）。 */
.cert-verify {
  display: flex;
  align-items: center;
  gap: 6px;
  margin: 0 0 10px;
  flex-wrap: wrap;
}
.cert-verify-ok {
  color: var(--success, #2e7d32);
}
.cert-verify-warn {
  color: var(--muted-foreground);
}
.cert-verify-error,
.cert-chain-item .form-error {
  color: var(--destructive, #c62828);
}
/* 详情：值列起点对齐（左列固定宽，同 RootDse 的 kv-grid 覆盖）。 */
.cert-kv {
  grid-template-columns: 150px minmax(0, 1fr);
}
.cert-fingerprint {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}
.cert-fingerprint .mono {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.cert-san-value {
  display: inline-block;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.cert-san-value + .cert-san-value {
  margin-top: 2px;
}
/* PEM 原文：等宽小字号 + 滚动，避免长证书把弹窗撑爆。 */
.cert-pem {
  max-height: 160px;
  overflow: auto;
  font-size: 11px;
  line-height: 1.4;
  border: 1px solid var(--border);
  border-radius: 4px;
  padding: 6px;
  margin: 6px 0 0;
  overflow-wrap: anywhere;
  white-space: pre-wrap;
}
</style>
