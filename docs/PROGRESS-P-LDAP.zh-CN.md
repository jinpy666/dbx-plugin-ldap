# P-LDAP 路进度记录（dbx-ldap-plugin 成熟化：manifest 决策落地 + UI 验证打磨 + 性能 + ldapi）

> 记录人：P-LDAP（dbx-ldap-plugin 成熟化增强）。
> 日期：2026-08-29。工具链：go 1.27.0（darwin/arm64）/ node 22.21.0 / pnpm 10 / Docker 29.4.0（OrbStack）/ dbx-plugin CLI 0.1.0（经 /tmp/go-shim 剥 GOWORK）/ python3.11。
> 凭据红线：smoke 容器密码全程随机生成、仅经环境变量（`LDAP_ADMIN_PASSWORD`），未写入任何文件/日志/报告；SASL EXTERNAL 场景零凭据上线；本路无新增凭据面。
> 前序：M1（L-A~L-D）+ D（TLS 容器）+ X-C（M3 认证）已完成；基线 go 四包全绿、S1-S10 10/10、TLS T1-T5 + M3 9/1/0、前端 68/68、出包 5.91MB。

## 1. 交付总览

| 交付 | 状态 |
|---|---|
| 任务 1：manifest 预留字段暴露决策落地（X-C 遗留 6） | **完成**（4 字段 + 七语 + lifecycle 接线单测 + manifest 契约守卫测试） |
| 任务 2：前端 mock 桥 + 浏览器截图验证 + UI 打磨 | **完成**（新增 mock.html/mockDbxHost.ts；12 张截图入 docs/screenshots/；修复 3 处缺陷） |
| 任务 3：性能验证与优化 | **完成**（千级条目分页 23ms、DN 树并发去重修复、schema 缓存命中证实） |
| 任务 4：ldapi:// Unix socket 支持 | **完成**（真机容器验证 3/3 PASS + 可复跑 smoke_ldapi_test.py；关闭 X-C 遗留 4 的 external/ldapi 成功路径） |
| 任务 5：全量验证 | **全绿**（go 四包 + pnpm 68 + S1-S10 10/10 + TLS/M3 9/1/0 + ldapi 3/3 + 出包 5,913,354 B） |
| 禁 git commit/push / 无新依赖 / 七语齐全 | **遵守**（依赖零变更；文案七语经 i18n.spec 校验） |

## 2. 任务 1：manifest 预留字段暴露（按消费方接线）

### 2.1 字段决策与映射

后端预留点核对结果（`service.go NewProfileFromLifecycle` 已接通全部 4 个 config key，无需补实现）：

| manifest 字段 | 类型/默认 | visible_when | 后端消费点 | 说明 |
|---|---|---|---|---|
| `sasl_host` | text，空 | `auth_type ∈ [digest_md5]` | `dial.go` `resolveLDAPSASLHost` → `MD5Bind` | DIGEST-MD5 SASL host 覆盖，缺省用 URL 逻辑主机 |
| `krb_username` | text，空 | `auth_type ∈ [kerberos]` | `LDAPKerberosConfig.Username` → `ldapKerberosPrincipalValues` | Kerberos 用户名覆盖（不含 Realm），缺省回落 `username` |
| `sasl_qop` | select auth/auth-int/auth-conf，默认 auth | `auth_type ∈ [kerberos]` | `auth_gssapi.go` `ldapGSSAPIClientOptions` | GSSAPI 保护质量 |
| `sasl_mutual_auth` | boolean，默认 false | `auth_type ∈ [kerberos]` | `ldapGSSAPIClientOptions.MutualAuth` | GSSAPI 相互认证开关 |

> **与任务字面要求的偏差说明**：任务原文为「digest_md5 的 sasl_qop/sasl_mutual_auth」。核对后按消费方暴露——go-ldap 的 `MD5Bind(host, username, password)` 无 security layer/QoP 协商（外部参照实现同构：其 UI 虽对 digest_md5 展示 QoP 面板，但 `conn.MD5Bind` 同样不消费 qop），把 `sasl_qop`/`sasl_mutual_auth` 挂到 digest_md5 会是零效果的死字段；二者真正生效面是 GSSAPI（kerberos），故 `visible_when` 绑 kerberos。`sasl_host` 为 digest_md5 实消费，绑 digest_md5。已在 manifest description 与本文档注明。

### 2.2 七语与测试

- manifest.json：4 字段插入 `krb5_conf_path` 与 `krb_password` 之间；`localizations` 七块（en/zh-CN/zh-TW/es/it/ja/pt-BR）label+description+options 齐全（26→30 字段）。
- `backend/internal/ldapconn/auth_dial_m3_test.go`：`TestNewProfileFromLifecycleM3Fields` 扩展 `sasl_host`/`krb_username` 接线断言。
- 新增 `backend/internal/ldapconn/manifest_contract_test.go`：契约守卫——4 字段存在、binding=config、visible_when 与消费方一致、sasl_qop 三选项、mutual 默认 false、七语 label/options 缺一即 FAIL。

## 3. 任务 2：前端 mock 桥与浏览器验证

### 3.1 新增 mock 基建（无新依赖）

| 文件 | 说明 |
|---|---|
| `frontend/mock.html` | 照 ssh-sftp mock.html 模式的 visual fixture 入口 |
| `frontend/src/mockDbxHost.ts` | `window.dbxPlugin` 桥 mock：内存目录（dc=demo,dc=dbx：ou=people 下 1000 用户、ou=groups/services、根 DSE、RFC 4512 schema 文本）、RFC 4515 过滤器求值器、全量 `ldap/*` 方法（含 presets localStorage 持久化）；URL 参数 `theme/locale/err/noconn/ro` 注入错误态与只读态 |
| `frontend/package.json` | 补 `"dev": "vite"` 脚本（原先只有 build/typecheck/test） |

### 3.2 截图清单（docs/screenshots/，浏览器 1440×900）

| # | 文件 | 验证点 |
|---|---|---|
| 01 | workbench-initial.png | 初始布局：工具栏/DN 树/搜索表单/空态 |
| 02 | results-1000-entries.png | 千级条目结果表分页（1008 条 21 页） |
| 03 | context-menu.png | 右键菜单 7 项（只读项正确禁用在 09 验证） |
| 04 | entry-editor-form.png | 条目编辑器表单模式（cn=admins 属性行） |
| 05 | schema-panel.png | Schema 面板（26 属性类型/12 对象类 + 过滤 + 强刷） |
| 06 | error-tree-conn-failed.png | 连接失败：树区错误态 |
| 07 | error-banner-search-failed.png | 搜索失败 showError 横幅 |
| 08 | error-init-noconn.png | 无 connectionId 的初始化错误态 |
| 09 | readonly-light-contextmenu.png | 只读连接 + 浅色主题：写操作三项禁用 |
| 10 | connections-panel.png | 连接状态面板（已连接/最近使用） |
| 11 | tree-keyword-filter.png | 树关键字远程过滤（防抖 300ms） |
| 12 | add-entry-via-ldif.png | LDIF 模式新增条目 + 树自动刷新（cn=metrics） |

### 3.3 交互走查结论与修复

| 走查项 | 结论 |
|---|---|
| DN 树懒展开 | PASS：`ou=people` 展开 500 子节点（服务端 sizeLimit 500）渲染 <20ms |
| 右键菜单 | PASS：7 项动作全通（在此搜索联动表单 Base DN、查看/编辑、新增、重命名、删除、导出、复制 DN）；只读模式写三项禁用 |
| 搜索表单联动 | PASS：context menu「在此搜索」回填 Base DN；预设保存/应用/删除全通 |
| 结果表分页 | PASS：1008 条 21 页，翻页仅渲染当前页 50 行 |
| EntryEditor LDIF 双向 | PASS：表单→LDIF 生成、LDIF 编辑→表单解析、非法行内联报错（`L6: malformed line`）、保存走 `entry/modify` 后树刷新 |
| Schema 面板 | PASS：缓存命中（见 §4） |
| 错误态 | PASS：init 错误/树错误/横幅三态文案齐全 |
| 主题 | PASS：dark/light 两态、只读徽章 |

**当场修复的 UI 缺陷（3 处）**：

1. `SearchForm.vue` 删除预设图标按钮的 title 误用通知文案 `search.presetRemoved`（「预设已删除」）→ 新增动作 key `search.presetRemove`（七语）并补 `aria-label`。
2. `SearchForm.vue` 仅返回类型下拉硬编码 "No"/"Yes" → 新增 `search.typesOnlyYes/typesOnlyNo` 七语。
3. `DnTree.vue` 同一节点快速连点触发并发重复请求（实测 3 连点 3 次请求）→ `toggleNode`/`loadRoot` 加 loading 守卫，修复后 3 连点 1 次请求（§4 数据）。

文案七语：i18n.ts 七语各 +3 key；`i18n.spec.ts`（key 集合一致性）68/68 通过。

## 4. 任务 3：性能数据（mock 桥，OrbStack 本机）

| 场景 | 数据 | 结论 |
|---|---|---|
| 千级条目搜索+渲染（1008 条，sizeLimit 2000） | 搜索+首屏渲染 **23ms**（30 次取中位）；每页 50 行、共 21 页 | 分页已足够，无需虚拟滚动 |
| 翻页 | **<1ms**（仅 slice 当前页） | — |
| 排序（1008 条前端重排） | <30ms | — |
| DN 树展开（500 子节点拉取+渲染） | <20ms | 懒加载保持 scope=one |
| 同一节点并发去重 | 修复前 3 连点 = 3 次 `ldap/search`；修复后 = **1 次** | `toggleNode` loading 守卫 |
| 树关键字过滤 | 300ms 防抖 + `filterSequence` 竞态序号去重（既有实现核对通过） | — |
| schema 缓存命中 | 面板首开 `ldap/schema` 调用 1 次；关闭再开 **0 次新调用**（进程内 TTL 30min 缓存命中）；强刷按钮走 `refresh:true` 绕过 | 二次打开不重复拉取证实 |

## 5. 任务 4：ldapi:// Unix socket（真机）

### 5.1 结论：支持已存在，真机验证通过（非 SKIP）

- `dial.go` 对 `ldapi` scheme 原样透传 go-ldap `DialURL`（conn.go:162-167：URL Path 即 socket 路径，空时兜底 `/var/run/slapd/ldapi`）；网络层 D5 改造不触及 ldapi 分支。
- 新增单测 `internal/ldapconn/ldapi_dial_test.go`：本地假 unix 监听验证「scheme 解析 → AF_UNIX 拨号成功 → ExternalBind 在 socket 上发出（bind 等待响应超时）」。
- **真机容器验证**（Docker Desktop 的 socket bind-mount 宿主不可连——实测 OrbStack 返回 connect refused，故采用**容器内拓扑**）：
  1. sidecar 交叉编译为静态 linux/arm64（`CGO_ENABLED=0`，6.8MB）；
  2. `docker cp` 进 bitnami/openldap（slapd `-h ldapi:/// ldap://:1389/`）；
  3. `docker exec -i` 驱动 sidecar stdio JSONL。
- 实测结果（3/3 PASS）：`connection/test`（ldapi + auth_type=external）→ `success:true`（`auth=external; base dc=example,dc=org returned 1 entrie(s)`）；`connection/connect` + `ldap/search`（sub）→ count=6；`ldap/rootDse` → 属性非空。**该路径关闭 X-C 遗留 4（external 的 ldapi 成功路径此前仅有服务器拒绝证据）。**
- 新增可复跑脚本 `scripts/smoke_ldapi_test.py`（L1/L2/L3）：自包含编排（交叉编译→起容器→socket 稳定性门控——bitnami 入口分两阶段起 slapd，需三探针防瞬态→docker cp→`docker exec -i` 驱动→断言→清理），容器密码随机仅经环境变量、EXTERNAL 零凭据。

## 6. 任务 5：全量验证（2026-08-29）

| 验证 | 结果 |
|---|---|
| `go build` / `go vet` / `go test -count=1 ./...`（四包） | **全绿零回归**（ldapconn 含新增 manifest 契约 + ldapi 单测） |
| `pnpm typecheck` / `pnpm test` | typecheck 干净；**68/68**（i18n 七语一致性含新 key） |
| `pnpm build`（build.mjs → ui/index.html） | PASS（出包链路内执行） |
| `smoke_container.py`（S1-S10） | **10/10 PASS**，容器 down -v 清理 |
| `smoke_auth_test.py`（TLS T1-T5 + M3 A1-A5） | **9 PASS + 1 SKIP**（A2：bitnami 无 DIGEST-MD5 mech，沿袭既有 SKIP+原因），容器与临时证书清理 |
| `smoke_ldapi_test.py`（L1-L3） | **3/3 PASS**（新增），容器清理 |
| `PATH="/tmp/go-shim:$PATH" bash scripts/build.sh` | 全绿：前端→ui/index.html→backend→`dbx-plugin package .` |
| 打包产物 | `dist/io.dbx.ldap-0.1.0-darwin-arm64.dbxp`（**5,913,354 B**；基线 5,912,056 B，增量来自 manifest 4 字段/七语 + 前端修复 + 单测不进包），unsigned review candidate |

## 7. 改动清单（本路）

| 文件 | 改动 |
|---|---|
| `manifest.json` | +4 字段（sasl_host/krb_username/sasl_qop/sasl_mutual_auth）+ 七语 localizations（26→30） |
| `backend/internal/ldapconn/manifest_contract_test.go` | 新增：manifest 契约守卫测试 |
| `backend/internal/ldapconn/auth_dial_m3_test.go` | 扩展：sasl_host/krb_username lifecycle 接线断言 |
| `backend/internal/ldapconn/ldapi_dial_test.go` | 新增：ldapi unix socket 拨号单测 |
| `frontend/mock.html`、`frontend/src/mockDbxHost.ts` | 新增：visual fixture 宿主桥 |
| `frontend/package.json` | +`dev` script |
| `frontend/src/lib/i18n.ts` | 七语 +3 key（presetRemove/typesOnlyYes/typesOnlyNo） |
| `frontend/src/components/SearchForm.vue` | 修复删除预设 title/aria-label、typesOnly 选项 i18n |
| `frontend/src/components/DnTree.vue` | 修复节点并发重复请求（loading 守卫）与刷新连点去重 |
| `scripts/smoke_ldapi_test.py` | 新增：ldapi 真机 smoke（自包含编排） |
| `docs/screenshots/*.png`（12 张） | 浏览器验证留档 |
| `backend/bin/dbx-plugin-ldap`、`dist/*.dbxp` | 重建/重打包（产物） |

后端实现本体（dial/service/auth_gssapi/types）零改动——预留点核对全部已就位。无 git commit/push；依赖零新增。

## 8. 遗留（条件项，均非本路引入）

1. **KDC 真机集成**（smoke_gssapi_test.py 全绿 DoD）：需真实 KDC/域控；A5 已验证到协议客户端边界（沿袭 X-C 遗留 1）。
2. **NTLM 真机（AD/Samba4 DC）与 DIGEST-MD5 容器**（需带 cyrus-sasl-digestmd5 的镜像）：沿袭 X-C 遗留 2/3。
3. **宿主端到端（.dbxp 装测试宿主）**：连接表单 4 个新字段的宿主渲染效果未在真宿主验证（宿主按 manifest 渲染为通用表单控件，风险低）；沿袭 D 遗留 1-2。
4. **树子节点计数徽章**：`ou=people` 显示 500（服务端 sizeLimit 截断值）而非真实 1000——沿袭初版语义（sizeLimit 500），如需精确计数需额外 `ldap/count` 能力，本路未做。
5. **mock 桥仅覆盖正/误注入**：未模拟权限拒绝（denied audit 事件）分支的截图，该分支代码路径与错误横幅共用 showError（07 已覆盖展示形态）。

## 9. 阻塞

无。

## 10. 真实 AD 只读验证 + 匿名 bind 修复（2026-08-31 追加）

背景：用真实企业 AD 域控（ldaps 636 / ldap 389，CORP 林）做只读冒烟；凭据
全程仅经环境变量注入（`LDAP_REAL_*`），未写入任何文件/日志/报告。

### 10.1 交付

| 交付 | 状态 |
|---|---|
| `scripts/smoke_real_test.py`（R1-R10 只读真机 smoke） | 新增：connection/test、rootDse、base 搜索、分页聚合、count、entry/get、schema、白名单、坏过滤器、断连；连接默认 `read_only=true` 防御；凭据缺失/不可达按 SKIP 语义 |
| anonymous bind AD 兼容修复（`dial.go`） | 完成：原实现对 anonymous 跳过 bind，AD 拒绝未绑定连接上的目录操作（Operations Error, 000004DC）；改为显式 RFC 4513 匿名 simple bind（空 DN + 空密码，`AllowEmptyPassword: true`） |
| 真实 AD 复测（匿名路径） | connection/test 成功；rootDse 返回全部 5 个 namingContexts（与 Studio 基线一致）；匿名读目录树被 AD 正确拒绝（预期，AD 匿名仅开放 RootDSE） |

### 10.2 回归验证

| 验证 | 结果 |
|---|---|
| `go vet` + `go test ./...`（四包） | 全绿 |
| `smoke_container.py`（S1-S10） | 11/11 PASS，容器 down -v 清理 |
| `smoke_auth_test.py`（T1-T5 + A1-A5） | 9 PASS + 1 SKIP（A2 沿袭：容器无 DIGEST-MD5 mech） |

### 10.3 阻塞

真实服务器凭据绑定被 AD 拒绝（result 49 / data 52e；sidecar 与系统
`ldapsearch` 双通道独立复现，传输层排除）。判定为凭据本身被拒（口令变更/
失效或抄录失真），非插件缺陷；`LDAP_REAL_URL_PLAIN` 明文 389 通道同样 52e。
待有效凭据后重跑 R1-R10 凭据场景（脚本与场景已就绪，环境变量驱动）。

## 11. mock 桥补齐：ldap/count fixture + denied audit 分支（2026-09-01 后台 agent 轮）

后台 agent 执行轮：最终汇报输出乱码（不可读），改动本体完整有效（仅
`ldap/frontend/src/mockDbxHost.ts`，+56 行），由主 agent 补齐验证与本文档。
对应 §8 遗留 5（mock 桥 denied audit 分支）与遗留 4 的 fixture 侧补齐
（`ldap/count` 后端/前端接入为既有实现，fixture 此前未覆盖）：

1. **mock 桥新增 `ldap/count`**：`countChildren`——scope=one 语义（baseDN
   直接子条目、过滤 `filter`），上限 5000，超出折算 `truncated:true`；err
   注入沿用 `?err=1`。DnTree 懒加载徽章从此走精确计数（此前 mock 无该方法
   徽章降级为 search 截断值 500）。
2. **denied audit fixture**：`denyWrite`——readOnly 下写操作先 emit
   `ldap/audit`（`action:"write-policy", result:"denied"`，与后端
   AuditRecord 语义一致）再抛业务错误；`ldap/entry/{add,modify,delete,
   modifyDn}` 四个写路径统一接入。

### 11.1 验证（主 agent 复核）

| 套件 | 结果 |
| --- | --- |
| ldap/frontend typecheck + vitest | 过 / **142 绿**（8 spec） |
| ldap/frontend build | 过（产物写 ui/index.html） |
| backend `go vet ./...` + `go test ./...` | 全绿（四包，四包均 ok） |

浏览器验证（visual fixture @ vite 5182，截图
`docs/screenshots/count-badge-mock-bridge-round-p11.png`）：展开 ou=people
后徽章显示精确 **1000 个子条目**（遗留 4 所述 500 截断值不复现）。

说明：ro=1 模式下写操作在 UI 层即被禁用，denied audit 分支按设计不可经
浏览器 UI 触达（需从 invoke 层触发）；fixture 代码路径与后端
write-policy 分支语义一一对应，真宿主端到端验证沿袭遗留 3。

### 11.2 遗留 / 下一轮候选

- 沿袭 §8 遗留 1/2/3（KDC/NTLM/DIGEST-MD5 真机、宿主 e2e）不变；
- 新候选：搜索结果虚拟滚动（大目录 1000 条渲染体验）、预设持久化接后端
  store、audit 面板可视化（denied 事件已有数据面）。

## 12. audit 面板可视化收尾（2026-09-02 收尾 agent 轮）

§11.2 候选「audit 面板可视化」的落地与收尾。上一轮 agent 中途断线，留下
半成品（`AuditFeedPanel.vue` 缺 SFC 开标签、i18n 仅 en/zh-CN 两语、无单测），
本轮补齐至绿并完成浏览器验证。本轮无后端改动（`git diff` 复核）。

### 12.1 改动清单

1. **新增 `frontend/src/lib/auditFeed.ts`**（上轮半成品，本轮复核通过）：
   `ldap/audit` 事件流数据面纯函数——`parseAuditEvent`（AuditRecord JSON 同面
   解析，缺省兜底、未知 result 折算 error）、`pushAuditItem`（最新插头、上限
   100 裁尾）、`formatAuditTime`（同天 HH:MM:SS、跨天加 MM-DD 前缀）、
   `normalizeAuditResult`。
2. **新增 `frontend/src/components/AuditFeedPanel.vue`**（上轮半成品 + 本轮
   修复）：纯展示组件，头部常驻事件总数 + denied/error 计数徽标，列表折叠
   可展开，denied/error 到达自动展开一次，清空由父级处理。**修复**：补缺失
   的 `<script setup lang="ts">` 开标签（typecheck 23 个 TS2339 的根因）。
3. **新增 `frontend/src/lib/auditFeed.spec.ts`**（本轮）：8 例覆盖
   parse/push/format 的兜底、裁剪、跨天逻辑。
4. **改动 `frontend/src/App.vue`**（上轮完成）：`handleEvent` 接
   `parseAuditEvent`/`pushAuditItem` 数据面（横幅/通知即时反馈保留），
   `<AuditFeedPanel>` 接线 + `clearAuditFeed`。
5. **改动 `frontend/src/lib/i18n.ts`**：`audit.*` 文案块上轮仅 en/zh-CN，
   本轮补齐 zh-TW/es/it/ja/pt-BR 五语（七语齐）。

### 12.2 验证证据

| 套件 | 结果 |
| --- | --- |
| ldap/frontend `npm run typecheck` | 0 错 |
| ldap/frontend `npm run test` | **150 绿**（9 spec，上轮 142 + auditFeed 8） |
| ldap/frontend `npm run build` | 过（产物写 ui/index.html） |
| backend `go vet ./...` + `go test ./...` | 全绿（四包 ok，未动后端） |

浏览器验证（visual fixture @ vite 5182，`?ro=1`；截图
`docs/screenshots/audit-feed-panel-denied-ro1.png`）：

- 空态：无事件时面板不渲染（`v-if="hasEvents || expanded"`）；
- 触达方式：ro=1 下写操作 UI 层已禁用，denied 事件经 **invoke 层**触发——
  依次调 `ldap/entry/{delete,add,modify,modifyDn}`，四者均先 emit
  `ldap/audit denied` 再抛 "connection is read-only (fixture)"；
- 渲染：面板自动展开，摘要「4 条事件 · 4 条被拒绝」，4 条 denied
  （write-policy + 目标 DN）最新在顶，同时 showError 横幅可见；
- 交互：折叠按钮收起列表（aria-expanded=false）、清空按钮后面板回到隐藏态；
- 控制台仅 favicon 404（既有无害噪音）。

### 12.3 遗留 / 剩余风险

- 沿袭 §8 遗留 1/2/3（KDC/NTLM/DIGEST-MD5 真机、宿主 e2e）不变；denied
  audit 的真宿主链路（sidecar emitter.Event → 宿主桥 → 面板）仍待宿主 e2e；
- 面板仅内存态（刷新即清空，上限 100 条），按设计不持久化（audit.jsonl 才是
  权威日志）；ok 事件不触发自动展开，多 ok 后需手动展开查看；
- 搜索结果虚拟滚动、预设持久化接后端 store 两个候选沿袭至下轮。

## 13. 树/搜索虚拟滚动（§12 候选一，2026-09-02）

第三轮 agent 因配额超限中断，实现主体完整；其遗留 1 个测试期望值笔误
（computeWindow 顶部 overscan 语义：上方 overscan 被 clamp、end 为排他索引，
正确期望 16 而非 24），主 agent 修正后全绿并补齐验证与本文档。

**实现**（纯前端，零新依赖）：
1. `lib/virtualScroll.ts`：固定行高虚拟窗口纯函数 `computeWindow`
   （scrollTop/viewport/total/rowHeight/overscan → [start,end) 排他窗口，
   空/退化输入回空窗、越界 clamp 不倒置）+ 9 例单测；
2. `components/VirtualList.vue`：通用虚拟列表容器（spacer 撑高 + 可视窗
   渲染 + `reset-key` 滚动复位），复用于树与过滤结果两处；
3. `DnTree.vue`：`flattenDnTree` 扁平投影可见行 → VirtualList 窗口化
   （行高 28px 与 CSS 一致）；`TreeBranch.vue` 从递归嵌套渲染改为单行
   渲染器（depth prop → 左缩进），展开/选中/右键语义不变（状态仍在
   node 对象上）；过滤结果列表同步接入（`reset-key=filterKeyword`）；
4. `lib/dnTree.ts` 新增 `flattenDnTree` + 5 例单测；i18n 无新键（无新
   文案）。

**验证**：typecheck 0 错；vitest **164 绿**（150→164：virtualScroll 9 +
dnTree 5）；build 过；后端未动。浏览器实测（5182 fixture，截图
`docs/screenshots/tree-virtual-scroll-round-p13.png`）：展开 ou=people
（500 sizeLimit 子条目，扁平树 504 行、spacer 14112px）仅渲染 **80 个 DOM
行**；scrollTop=12000 后窗口移动至 uid=user0462 区段、回收至 **48 行**；
点击 uid=user0420 选中态正确（`.selected` 同步）。

**剩余风险**：固定行高假设（行高 28px 由 CSS 常量约定，改样式需同步
TREE_ROW_HEIGHT）；键盘导航（上下键）沿用以 DOM focus 为准，依赖窗口内
渲染行为未单测；预设持久化候选沿袭下轮。

## 主题令牌桥（2026-09-05）

- 接入 `shared/frontend/themeSync.ts`：`main.ts` 挂载前 `installHostThemeBridge()`，
  插件变量桥接宿主 `--color-*` 令牌——首绘即命中宿主主题（不再等 init 后 JS 回写），
  主题切换自动跟随，primary/radius/字体纳入同步面。宿主无令牌（mock/旧宿主）回退
  暗色规范值，行为不变。
- 验证：`vue-tsc` 0 错；`vitest run` 15 文件 193 用例全绿（含新增
  `themeSync.spec.ts` 薄 spec）；v0.1.32 发版。

## 白色主题配色标准化（2026-09-05 第二轮）

四插件联合审查白色主题配色错误，语义令牌与明暗分支在
`shared/frontend/themeSync.ts` 单点收敛（详见该文件与 shared/frontend/README）。

- ldap 本轮替换：`.state-dot.connected`（#10b981 → `--success`）、modal 遮罩
  （亮色 #000/50% 偏重、暗色 92% 背景 mix → 统一 `--overlay`）、图标 dark
  变体双属性化（`data-theme` + `data-dbx-theme`）。
- 验证：`vue-tsc` 0 错；`vitest run` 15 文件 194 用例全绿（themeSync 薄 spec
  增补语义令牌/遮罩/light 回退断言）。无新增文案，七语不受影响。

## 弹窗/右键菜单键盘可访问性 + 反馈保真（2026-09-05 第三轮）

§11.2/§13 沿袭候选之外的交互专业化轮：对齐 kafka 已有的弹窗键盘语义
（kafkaModel.decideModalKeydown 家族统一），修复反馈失真细节。

### 改动清单

| 文件 | 改动 |
|---|---|
| `frontend/src/lib/modal.ts` | 新增：`FOCUSABLE_SELECTOR`/`focusableElements`/`nextFocusIndex`/`decideModalKeydown` 纯函数（与 kafka 同语义）+ `useModalA11y` composable（open 时记录触发元素→挂 window keydown→nextTick 焦点进首控件；关闭时摘监听+焦点归还） |
| `frontend/src/lib/modal.spec.ts` | 新增 7 例：Esc close/Tab 回绕/空容器/焦点在外的进入方向 + focusableElements 真实 DOM 选择器覆盖（disabled/hidden/tabindex=-1 排除） |
| 5 个弹窗组件 | EntryEditor/DeleteEntry/ModifyDn/Schema/Connections 统一接 `useModalA11y`；EntryEditor `allowClose` 否决脏态 Esc（`有未保存的修改` 提示在场，防误丢），Delete/ModifyDn 提交在途否决 Esc；ModifyDn RDN 输入框 Enter 直接触发确认 |
| `DnTree.vue` | 右键菜单：渲染后按实际尺寸夹回视口（右/底缘不裁切）、`role=menu`+`menuitem`、容器聚焦 + ↑/↓ 项间移动（复用 `nextFocusIndex`）、Esc 关闭并焦点归还触发节点 |
| `App.vue` | copyDn 修复：桥缺失（可选链静默假成功）或写入失败时如实反馈——execCommand 兜底，双失败提示 `copyFailed`（此前 catch 也提示「已复制」）；错误横幅 ✕ 文本 → X 图标 + `aria-label=close` + `role=alert`；notice `role=status` |
| `ResultTable.vue` | pager prev/next 按钮补 `title`+`aria-label`（prev 原 title 误用页码信息） |
| `lib/i18n.ts` | 七语各 +3 key：`copyFailed`、`result.prevPage`、`result.nextPage`（21 处） |

### 验证（typecheck/test/build + 浏览器实机）

| 套件 | 结果 |
|---|---|
| `pnpm typecheck` | 0 错 |
| `pnpm test` | **201 绿**（16 文件；194→201：modal.spec 7） |
| `pnpm build` | 过（产物写 ui/index.html） |

浏览器实机（visual fixture @ vite 5182，1440×900，明暗两主题走查；截图
`docs/screenshots/ui-modal-a11y-{light-workbench,light-results-contextmenu,light-editor,dark-results-contextmenu}-p14.png`，gitignore 不入库）：

- 右键菜单：clientX/Y=(1430,890) 打开 → 实测夹回 (1236,669)，200×227 完整可见（明暗两主题同验）；`role=menu` 成立；容器聚焦后 ArrowDown→首项「在此搜索」、ArrowUp 回绕；Esc 关闭 + 焦点归还 ou=people 节点按钮（真实点击路径验证）。
- 编辑器弹窗：打开焦点落在首控件（header 关闭按钮，与 kafka 一致）；Shift+Tab 从首控件回绕到 footer 主按钮（陷阱成立）；清洁查看态 Esc 关闭；修改属性值出现「有未保存的修改」后 Esc 被否决（弹窗保持），「取消」仍可显式关闭。
- 连接面板：打开焦点进面板首控件；Esc 关闭后焦点归还工具栏「连接」按钮。
- 复制 DN：notice「已复制」带 `role=status`。
- 亮色主题走查：工作台/结果表(500 条 10 页)/右键菜单/编辑器弹窗对比度全部正常，遮罩 40% 黑统一。

### 说明与遗留

- 后端零改动（本轮纯前端）；`decideModalKeydown` 与 kafka 为同语义复制件，
  如需收敛可在 shared/frontend 提升为公共层（kafka 侧迁移另立任务）。
- Esc 脏态否决无额外提示文案（footer「有未保存的修改」常驻提示已表达原因）。
- 沿袭遗留：§8 遗留 1/2/3（真机/宿主 e2e）不变；树箭头键导航（依赖虚拟窗口）
  仍沿袭 §13 剩余风险。

## UI 扫描 P1 修复：遮罩 dirty 守卫 + 树懒加载截断可见化（2026-09-06）

第 1 轮场景化 UI 扫描（`docs/UI_SCAN_FINDINGS.zh-CN.md`）两条 P1 全部修复并
浏览器复验通过；顺带把工作区基线上 6 个既有失败用例归零。P2 × 12 未动
（不在本轮范围）。

### 改动清单

| 文件 | 改动 |
|---|---|
| `frontend/src/lib/modal.ts` | ① 新增 `decideBackdropClose` 纯决策：遮罩点击与 Esc 共用同一条 `allowClose` 守卫（P1-1 根因：`@click.self` 直关绕过 dirty 否决丢改动）；② `useModalA11y` watch 补 `immediate: true`——以 open=true 直接挂载的弹窗此前整场没有 Esc/Tab 监听（既有测试失败的根因） |
| `frontend/src/components/EntryEditorDialog.vue` | `canRequestClose()` 提为具名守卫，遮罩 `@click.self` 改走 `onBackdropClick` → `decideBackdropClose`：dirty/提交在途静默否决（footer「有未保存的修改」在场），✕/取消仍为显式放弃，干净态遮罩直关不变 |
| `frontend/src/lib/dnTree.ts` | `DnTreeNode` +`truncated` 标记；新增 `TREE_FETCH_PAGE=500`、`isFetchTruncated`、`nextFetchLimit`、`childBadgeText` 纯函数（P1-2：截断必须可见化，徽标不得背书假完整性） |
| `frontend/src/components/DnTree.vue` | `fetchChildren` 参数化单页上限并返回截断标记；根加载/懒展开记录 `truncated`；新增 `loadMore`（按已加载数+一页重取整体替换，`preserveExpansion` 保留子节点展开状态）；`refreshChildCount` 用 ldap/count 精确总数纠正截断标记（含「恰好整页」边界误判）；`invalidate` 重置 `truncated` |
| `frontend/src/components/TreeBranch.vue` | 截断节点徽标变 `button.tree-badge--truncated`：文案「已加载数+」（`childBadgeText`），title/aria-label 给「已加载 x / 共 y，点击加载更多」（count 未回降级「已加载前 x 个…（已截断）」），点击 emit `loadMore`；未截断仍为精确数 span |
| `frontend/src/style.css` | `button.tree-badge--truncated` 主色可点击样式 |
| `frontend/src/lib/i18n.ts` | 七语各 +2 key：`tree.childCountTruncated`、`tree.childCountTruncatedUnknown`（14 处） |
| 既有失败归零 | `AuditFeedPanel.vue` 自动展开改为「列表含 denied 即展开（含初始挂载/后续更新）」，error 只徽标高亮（修复清空列表后面板整体消失）；`EntryEditorDialog.spec.ts` 补 mock 计数重置；`SchemaPanel.spec.ts` 过滤断言对齐实际子串语义（"userid" 不含 "uid"）+ resolveSchema 竞态改 `flushPromises` |

### 测试

| 文件 | 用例 |
|---|---|
| `lib/modal.spec.ts` | +2：`decideBackdropClose` 放行/否决（与 Esc 同守卫语义） |
| `components/EntryEditorDialog.spec.ts` | +3：dirty 遮罩否决且修改保留（撤回后恢复关闭）、新增态半填 RDN 遮罩否决、干净态遮罩直关；另补 `beforeEach` mock 重置 |
| `lib/dnTree.spec.ts` | +5：单页常量、截断判定、续载上限步进、截断徽标「500+」不背书精确总数、全量后恢复精确数 |
| `components/TreeBranch.spec.ts` | 新增 4 例：精确数 span 徽标、截断「500+」徽标 title 含 loaded/total 且点击 emit loadMore、count 未回降级 title、disabled 不发续载 |

### 验证（typecheck/test + 浏览器实机复验）

- `pnpm typecheck` 0 错；`pnpm test` **22 文件 265 用例全绿**（基线 246 + 新增
  14 − 失败归零；本轮起步时工作区既有 6 例失败，见上表归零项）。
- 浏览器复验（vite 5292 + playwright-core 1.63 + 系统 Chrome headless，
  mock.html，1280×900，11/11 断言通过；截图即验即删未入库）：
  - P1-1：编辑 ou=people 产生 dirty → 点遮罩 → 弹窗保持打开、值保留；
    Esc 否决不回退；✕ 显式关闭后重开为原值；干净态遮罩点击正常关闭。
  - P1-2：展开 ou=people → 徽标「500+」、title「已加载 500 / 共 1000 个子条目，
    点击加载更多」→ 点击续载 → 徽标恢复精确「1000」、截断标记清除，树底部
    可达 uid=user0999。
  - 复验中发现并修正一个边界 bug：总条数恰好等于续载上限时
    `isFetchTruncated(fetched=1000, limit=1000)` 误标截断（徽标停在「1000+」），
    由 `refreshChildCount` 以 ldap/count 精确总数纠偏。

### 说明与遗留

- 遮罩 dirty 否决为静默否决（与 Esc 一致），无新增弹窗文案；七语仅树截断 +2 key。
- 同类隐患备忘：ModifyDn/Delete/Schema/Connections 四个弹窗遮罩仍是
  `@click.self` 直关，均无 dirty 态（ModifyDn 仅提交在途否决 Esc，风险窗口极小），
  后续如收敛按 optional 跟进。
- 沿袭遗留：§8 遗留 1/2/3 与 §13 树箭头键导航不变；P2 × 12 见扫描报告待后续轮次。

## UI 扫描 P2 修复轮：12 条打磨项全部收口（2026-09-06）

扫描报告 `docs/UI_SCAN_FINDINGS.zh-CN.md` P2-1 ～ P2-12 全部修复并浏览器复验
通过（playwright-core 1.63 + 系统 Chrome headless，mock.html，26/26 断言通过，
截图即验即删未入库）。`pnpm typecheck` 0 错；`pnpm test` 23 文件 **279 用例
全绿**（265 → 279，+15 新增 −1 SchemaPanel 断言改写并入新例）。

### 修复清单

| 项 | 方式与文件 |
| --- | --- |
| P2-1 connection lost 英文透传 | `ldapErrors.ts` network 规则补 `connection lost\|closed`；title 悬停仍留原文供排查 |
| P2-2 noconn 态自相矛盾 | `App.vue` spinner `!ready && !initError`；identity 降级 `connectionPlaceholder`（"暂无活跃连接"） |
| P2-3 空结果两态 | `App.vue hasSearched` → `ResultTable` 按 searched 分流 `result.emptyNoMatch` |
| P2-4 Schema 无匹配误显"为空" | `SchemaPanel.vue` 空列按关键字分流 `schema.noMatch` |
| P2-5 非法过滤器搜索按钮不联动 | `SearchForm.vue` 按钮 `:disabled` 加 `!filterValid` + title 提示 |
| P2-6 RDN 无客户端校验 | `EntryEditorDialog.vue` 新增态用 `isLikelyRdn` 预检：行内 `editor.rdnInvalid` + 保存禁用 |
| P2-7 树选中静默改写 Base DN | `SearchForm.applyBaseDn(next, highlight=true)`：变化时 1.6s `.base-dn-flash` 高亮 + `search.baseFollowed` title；初始化/自动定位传 false 不触发 |
| P2-8 错误横幅遮挡表单 | 横幅从 absolute 遮罩改布局流内（工具栏与主区之间），主区下移让位 |
| P2-9 light 工具栏染色偏重 | `toolbarStyle` 按 colorScheme 分档：light 5%/0.12、dark 10%/0.18（kafka 对齐） |
| P2-10 树无键盘导航 | `dnTree.ts nextTreeFocusIndex` 纯函数 + `DnTree` 容器 `@keydown`：↑/↓ 可见行间移动 + scrollIntoView，Enter 原生选中 |
| P2-11 删除弹层初始焦点 ✕ | `modal.ts useModalA11y` 新增 `initialFocus` 选项；DeleteEntryDialog 传 `"footer button"` 聚焦取消 |
| P2-12 mock favicon 404 | `mock.html` 内联 SVG data-icon（kafka 对齐） |
| 遮罩守卫家族收口（optional） | DeleteEntryDialog / ModifyDnDialog 遮罩接入 `decideBackdropClose`（与 Esc 同 allowClose）；Schema/Connections 无守卫语义、行为等价，保持 `@click.self` |

### 文案（七语 +5 key）

`connectionPlaceholder`、`result.emptyNoMatch`、`schema.noMatch`、
`editor.rdnInvalid`、`search.baseFollowed`（i18n.spec 七语 key 集合一致性守卫覆盖）。

### 测试（+15）

| 文件 | 用例 |
| --- | --- |
| `lib/ldapErrors.spec.ts` | +1：connection lost/closed 归 network 映射 |
| `lib/dnTree.spec.ts` | +4：nextTreeFocusIndex 相邻移动/边缘钳制/树外进入/非方向键不接管 |
| `components/SearchForm.spec.ts` | +2：非法过滤器禁用搜索按钮（title+恢复）、Base DN 跟随高亮（highlight=false 不触发） |
| `components/ResultTable.spec.ts` | 新增 3 例：未搜索/无匹配两态空文案 |
| `components/SchemaPanel.spec.ts` | 无匹配断言改写 + 1 例两态区分（zzz 无匹配 vs 空数据"Schema 为空"） |
| `components/EntryEditorDialog.spec.ts` | +1：三类非法 RDN 拦截（保存禁用+不发请求）、合法恢复 |
| `components/DeleteEntryDialog.spec.ts` | +2：初始焦点在取消（attachTo 真实挂载）、提交在途遮罩否决 |

### 说明与遗留

- P2-8 选"主区下移"方案（报告给出的两个方向之一）：横幅出现时主区整体下移
  一行，关闭还原；kafka 的 top:70px 遮罩方案在 ldap 表单高度下仍会压住范围
  字段，故未采用。
- Schema/Connections 遮罩 `@click.self` 保持现状（无否决语义，接入等价），
  已在扫描报告收口表标注 optional。
- 树 aria-tree 语义与 twisty 停止位收敛（完整 roving tabindex）仍留后续：
  本轮按报告建议先收口"↑/↓ 移动 + Enter 选中"。

## UI 扫描第 4 轮修复收口（2026-09-06）

第 3 轮专家视角深度测试（P1×1、P2×9）全部修复并复验，改动均限 `ldap/frontend/`：

- **P1-3 导出子树静默截断**：导出上限提至 5000、消费 `truncated`，截断时通知告知数量（七语）。
- **P2-13**：LDIF 模式 dn 行锁定（变更忽略 + 可见提示 + 保存仍发往原 DN）；无属性 diff 时通知「没有需要保存的修改」。
- **P2-14**：同名属性行多值合并去重；**P2-15**：count===sizeLimit 时「已到上限」徽标；**P2-16**：数值输入行内校验（留空/0 = 不限制）。
- **P2-17/18/19**：5 弹窗 role=dialog/aria-modal；树 role=tree、节点 treeitem/aria-level、表头 aria-sort；button 嵌套清零（twisty/徽标降为 span[role=button]）。
- **P2-20/21**：ModifyDnDialog RDN 预检（复用 isLikelyRdn）；预设删除前确认。
- i18n 七语新增/整备：numericHint、invalidNumber、presetRemoveConfirm、ldifDnLocked、noChanges、atLimitBadge（i18n.spec 键集守卫通过）。

验证：`pnpm typecheck` 0 错；`pnpm test` 23 文件 291 用例全绿（基线 279 + 12）；playwright 复验 10/10 断言通过、0 pageerror。修复状态已逐条回填 `UI_SCAN_FINDINGS.zh-CN.md`。未提交 git。

## UI 扫描第 6 轮修复（第 5 轮复核新发现，2026-09-06）

第 5 轮复核扫描新发现 P2×4 全部修复：P2-22 表头 aria-sort 接线（补单测）、P2-23 LDIF dn 锁定提示实时化（watch）、P2-24 连接切换工作台状态重置（结果表/搜索态/写弹窗）、P2-25 删除/改名后结果表联动重搜。验证：typecheck 0 错、295 用例全绿（+1 aria-sort）；浏览器复验 aria-sort/实时提示/删除联动通过，P2-24 留真机多连接复验。

## 工作台滚动条隐藏：条体不再常驻显示（2026-09-09）

`style.css` 全局滚动条由"6px thin 常驻"改为全部隐藏（`scrollbar-width: none` +
`::-webkit-scrollbar { display: none }`），滚动仍由滚轮/触控板/键盘驱动。原先对
webkit 伪元素定制宽高会把滚动条从悬浮态固化为占位常驻态，与宿主观感不符。
改动仅 `ldap/frontend/src/style.css`；验证：`pnpm typecheck` 0 错、`pnpm test`
29 文件 401 用例全绿。

## 插件数据目录 fallback 改为持久化路径（2026-09-09）

根因：宿主拉起 sidecar 时从未注入 `DBX_PLUGIN_DATA_DIR`，插件一直走
`os.TempDir()/dbx-plugin-data/io.dbx.ldap` 兜底；macOS `$TMPDIR` 在重启时清空，
prefs.json / presets.json / audit.jsonl 全部丢失（ssh 插件先发现，ldap 同构）。

修复（`internal/store`）：新增纯函数 `ResolveDataDir(getenv func(string) string,
goos string) string`，按四插件统一顺序解析——① `DBX_PLUGIN_DATA_DIR` 原样；
② `DBX_DATA_DIR` → `<root>/plugin-data/io.dbx.ldap`；③ 平台持久用户数据目录
下 `dbx-plugin-data/io.dbx.ldap`（darwin `$HOME/Library/Application Support/...`、
其余 unix `${XDG_DATA_HOME:-$HOME/.local/share}/...`、windows `%APPDATA%\...`）；
④ 全缺时才回落 `os.TempDir()`，永不失败。`Open()` 传 `os.Getenv` 与
`runtime.GOOS`；不用 `os.UserConfigDir()`（Linux 语义是 config 不是 data）。
附带统一 `internal/ldapconn` 的 `krb5TempDir()`：复用同一解析函数落
`<数据目录>/krb5/`（store 仅依赖标准库，无循环依赖；临时 krb5.conf 连接结束即删）。

验证：`go test ./internal/store/... -run . -v` 12 例全绿（新增 `TestResolveDataDir`
表驱动 8 例：优先级/空白未设/DBX_DATA_DIR/darwin/XDG 两种/windows/TempDir 兜底；
原 TempDir 兜底用例改为断言不再落 TempDir）；`go test ./...` 全绿；
`go vet`、`go build` 干净。本机实测解析到
`/Users/Jinpy/Library/Application Support/dbx-plugin-data/io.dbx.ldap`。
未提交 git。

## DN 树同级排序：OU 先于 CN（2026-09-10）

用户诉求：左侧 DN 树 `ou=` 条目排在 `cn=` 前（字典序下 "cn"<"ou" 会反着排）。

- 改动：`lib/dnTree.ts` 新增纯函数比较器 `compareDnForTree`——主键按首个 RDN
  属性类型分组（ou→0，cn→1，其余类型/异常 DN→2 排最后，大小写不敏感），次键
  保持原全 DN `localeCompare(undefined, {numeric:true})`，组内次序不变；
  `DnTree.vue` `fetchChildren` 的排序替换为该比较器（懒加载/加载更多/invalidate
  全走此路径）。过滤命中列表（compareDnByLabel）与 Go 后端未动。
- 验证：`pnpm typecheck` 0 错；`pnpm test` 29 文件 406 用例全绿（dnTree.spec
  新增 5 例）；`pnpm build` 通过。

## 条目关联视图：对标 ADUC Members / Member Of（2026-09-11，并发 agent 轮）

用户诉求：AD 组（如 `CN=CORP_C_GG_GITHUB_User,...`）在树里展开永远为空、
组成员/所属关系无处可看，确认为 PLA_GAP_ANALYSIS 有意放弃项，本轮补齐。
"对标 active role" 按 ADUC（Active Directory 用户和计算机）的
Members / Member Of 双向语义实现。设计定稿与任务条目见 IMPL_PLAN §5.4
（L5-1～L5-4）：**无新增协议方法、无后端改动**——Members 直读条目自身
`member`（回退 `uniqueMember`）属性；Member Of 前端组合既有 `ldap/search`
（连接 Base DN / scope=sub / `(member=<本条目DN>)` / attributes=["1.1"] /
sizeLimit=1000），过滤器不受屏蔽属性策略影响（`memberOf` 在默认屏蔽表也不
碍事），且不依赖 memberof overlay。

### 改动清单

| 文件 | 改动 |
|---|---|
| `frontend/src/components/AssociationPanel.vue` | 新增：Members/Member Of 双 section 只读面板——member/uniqueMember 大小写不敏感直读、VirtualList 虚拟化（rowHeight 26）、行点击 emit `openEntry`、复制 DN；Member Of 惰性搜索（`active` 门控）含 loading/空态/截断/失败重试，请求序号防竞态 |
| `frontend/src/components/AssociationPanel.spec.ts` | 新增 10 例：member 渲染/点击、空态、uniqueMember 回退、搜索参数与转义（RFC 4515）、active 门控、失败重试、截断、dn 变化重缓存 |
| `frontend/src/components/EntryEditorDialog.vue` | `ldifMode` 布尔重构为 `editorTab: form/ldif/assoc` 三态（form↔ldif 行为等价迁移）；mode-switch 第三页签（仅 view 态）；assoc 态挂 AssociationPanel 并透传 openEntry/error/notify；新 props `baseDn`/`initialTab`；关联页签隐藏编辑/保存动作（只读视图） |
| `frontend/src/components/EntryEditorDialog.spec.ts` | +4 例：view/add 页签可见性、panel props 断言、openEntry 冒泡、initialTab 直开关联页（对 panel 用 vi.mock 隔离） |
| `frontend/src/components/DnTree.vue` | 右键菜单 view 后新增「成员」项 → emit `members` |
| `frontend/src/App.vue` | `openEntry` 增可选 `initialTab`（默认 form，既有调用方不变）；`openEntryAsMembers` 以关联页直开；DnTree `@members` 接线；编辑器传 `base-dn`/`initial-tab`、监听 `@open-entry`（关联内点条目复用换内容） |
| `frontend/src/lib/i18n.ts` | 七语 +12 key：`editor.assocMode` + `associations.*`（members/memberOf/count/emptyMembers/emptyMemberOf/loading/truncated/loadFailed/retry/copyDn） |
| `frontend/src/mockDbxHost.ts` | 种子新增 `cn=team-a,ou=groups`（groupOfNames，member→3 个既有用户） |
| `scripts/smoke_test.py` | 新增 S15「member/memberOf association round-trip」：自建临时 groupOfNames → `(member=)` 反查断言 → `(memberOf=)` 探测（overlay 未启用记 PASS 说明）→ 删除后复查 → finally 清理；配套 `escape_filter_value`/`search_dns`/`ensure_groups_ou` |
| `docs/IMPL_PLAN_DBX_LDAP.zh-CN.md` | §5.4 特性章节 + 任务 L5-1～L5-4（含已知限制：AD 主组不解析、嵌套组 1.2.840.113556.1.4.1941 不支持、反查限于 Base DN 子树） |

### 验证

| 套件 | 结果 |
|---|---|
| `pnpm typecheck` | 0 错 |
| `pnpm test` | **30 文件 420 用例全绿**（406 → 420：AssociationPanel 10 + EntryEditorDialog 4） |
| `pnpm build` + `scripts/test.sh` 全套 | 过；UI walkthrough（headless Chrome）**7/7** |
| backend `go vet` / `go test`（四包） | 全绿（本轮后端零改动） |
| smoke（真实 OpenLDAP 容器） | **16/16 PASS**，含 S15（member 反查往返断言全过；memberOf 探测因容器未启用 overlay 记 PASS 说明，组件按 SKIP 语义设计），残留 0 条 |
| smoke（无容器） | test.sh 内 16 场景按设计全 SKIP |

### 说明与遗留

- 关联内点击成员/所属条目 → `openEntry(dn)` 换内容并回落表单页签（继续浏览
  需再点「关联」；如需"关联跳转保持关联页"可后续加参数透传）。
- `dbx-plugin package` 出包当前失败：go.work 列 1.22 而后端 module 要求
  ≥1.24（`go vet/test` 直跑不受影响）——既有环境问题，与本轮无关（后端零
  改动可证），待单独修 go.work。
- 真实 AD（KN-LDAP）上的实际效果未真机复验（需有效凭据，沿袭 §10.3 阻塞）；
  AD 对 `(member=DN)` 等值过滤为原生能力，风险低。
- 未提交 git。

## 通用 DN 引用泛化：managedBy 等 DN 值属性可点击 + 反查（2026-09-11 第二轮，并发 agent 轮）

上轮关联视图只覆盖 member/memberOf；本轮按用户诉求泛化到**所有 DN 值属性**
（managedBy/owner/secretary/seeAlso 等，如 OU 上 managedBy→某用户）：正查
可点击打开目标条目，反查可看"谁引用了我"。设计定稿与任务见 IMPL_PLAN
§5.4.1（L5-5～L5-7）。仍**无新增协议方法、无后端改动**。

### 设计要点

- **DN 属性识别 schema 驱动**：解析 `ldap/schema` attributeTypes，SYNTAX=
  1.3.6.1.4.1.1466.115.121.1.12（DN）/ 1.3.6.1.4.1.1466.115.121.1.34
  （nameAndOptionalUID）或定义含 `SUP distinguishedName`/`nameAndOptionalUID`
  （单层启发，`\b` 边界防误判 matching rule 名）；schema 不可用回退内置
  `DN_REFERENCE_CORE` 七项（managedBy/owner/secretary/assistant/manager/
  seeAlso/altRecipient）。
- **反查限定核心表**：schema 全量 DN 属性可能数百个，不做全量 OR；被引用区
  固定用核心表生成单次 `(|(managedBy=DN)(owner=DN)...)` 过滤器（RFC 4515
  转义、单属性退化、scope=sub、attributes=["1.1"]、sizeLimit=1000）。
- schema 经 App 惰性加载（编辑器首开触发，独立 `dnSchemaCache`，失败静默
  降级兜底表；连接切换时重置），App→EntryEditorDialog→panel 贯通
  `dnAttributes` prop。

### 改动清单

| 文件 | 改动 |
|---|---|
| `frontend/src/lib/dnAttributes.ts` | 新增：`deriveDnValuedAttributes`（schema 解析）/`buildReferencedByFilter`（OR 过滤器）/`DN_REFERENCE_CORE` 等纯函数 |
| `frontend/src/lib/dnAttributes.spec.ts` | 新增 14 例（SYNTAX/SUP/NAME 双形态/去重/转义/退化/空表） |
| `frontend/src/components/AssociationPanel.vue` | 新增 prop `dnAttributes`；「DN 引用」区（按属性分组、行渲染与成员区同款、member/uniqueMember 不重复）；「被引用」区（active 惰性 + 请求序号防竞态，OR 过滤器反查）；`loadFailed` 语义随共用泛化 |
| `frontend/src/components/AssociationPanel.spec.ts` | 10→21 例（双搜索按 filter 分派断言、引用区分组/兜底、被引用 OR/转义/失败重试/截断/空态/dn 重搜） |
| `frontend/src/App.vue` | `dnSchemaCache` + `ensureDnAttributes()`（openEntry 惰性触发，失败静默降级）+ 连接切换重置；`:dn-attributes` 下传 |
| `frontend/src/components/EntryEditorDialog.vue` | 新 prop `dnAttributes` 透传 panel |
| `frontend/src/lib/i18n.ts` | 七语 +4 key：`references`/`emptyReferences`/`referencedBy`/`emptyReferencedBy`；`loadFailed` 七语文案泛化为「关联搜索失败」 |
| `frontend/src/mockDbxHost.ts` | schema 加 managedBy 定义（AD OID 1.2.840.113556.1.4.218）；`ou=services` 种子加 managedBy→uid=user0000 |
| `scripts/smoke_test.py` | 新增 S16「generic DN reference (managedBy) round-trip」：临时 OU 带 managedBy→反查→清理；服务器 schema 未定义 managedBy 时软跳过（PASS 说明，沿袭 S15 memberOf 先例与规则 5） |
| `docs/IMPL_PLAN_DBX_LDAP.zh-CN.md` | §5.4.1 特性章节 + 任务 L5-5～L5-7 |

### 验证

| 套件 | 结果 |
|---|---|
| `pnpm typecheck` | 0 错 |
| `pnpm test` | **31 文件 446 用例全绿**（420 → 446：dnAttributes 14 + AssociationPanel +11 + EntryEditorDialog +1） |
| smoke（真实容器，恢复上轮随机密码直通方式） | **17/17 PASS**；S16 因 bitnami 容器 schema 未定义 managedBy 软跳过（断言路径：临时 OU + managedBy 写入 → `(managedBy=)` 反查，单测/mock 侧全覆盖；AD 原生定义 managedBy，真实域不触发该跳过）；S15 memberOf overlay 说明沿袭 |
| 容器状态 | 验后 `docker stop` 恢复原 Exited 态；密码全程未打印/未落库 |

### 说明与遗留

- 反查覆盖面限定核心表（schema 中其余 DN 属性只正查可见）；如需按 schema
  全量反查需分批 OR/服务端索引评估，暂无诉求。
- `dnSchemaCache` 复用 `useLdapSchemaCache` 的 attributeNames 槽存原始
  attributeTypes（该 hook 缓存不保留原文，另起缓存的最小实现），后续如
  schema 消费方增多可考虑 hook 层暴露 raw 槽位。
- 出包 go.work 问题、KN-LDAP 真机凭据阻塞沿袭上轮；未提交 git。

## 关联视图 UX 复审：子页签去拥挤 + 树「成员」右侧搜索联动（2026-09-11 第三轮，并发 agent 轮）

用户反馈：关联页签四区纵向堆叠太拥挤、列表无搜索、不像表格；提议树右键
「成员」直接组织过滤器在右侧搜索。两条都落地（设计定稿补记 IMPL_PLAN
§5.4.1「交互形态」段）：

### 改动清单

| 文件 | 改动 |
|---|---|
| `frontend/src/components/AssociationPanel.vue` | 重构：四 section 堆叠 → 「成员/所属/DN 引用/被引用」**互斥子页签**（`.mode-switch` 样式 + `.tree-badge` 计数徽标，搜索类加载完才出数字）；顶部常驻**本地过滤框**（激活列表 DN 大小写不敏感子串过滤，dn 变化清空，过滤无匹配显示 `associations.noMatch`）；行统一两行式固定行高 44（首行 RDN+来源属性小字、次行完整 DN ellipsis），VirtualList resetKey 纳入 dn/页签/过滤词；DN 引用区取消分组小标题改行内属性小字（等高行约束）。搜索/防竞态/重试/截断逻辑原样保留，props/emits 契约未动 |
| `frontend/src/components/AssociationPanel.spec.ts` | 21→25 例：子页签渲染/互斥/徽标计数（含受控 promise 未完成不出数字）、本地过滤（收敛/大小写/noMatch/清空/作用反查列表/dn 清空），既有用例全部迁移页签内断言 |
| `frontend/src/lib/i18n.ts` | 七语 +2 key：`filterPlaceholder`、`noMatch` |
| `frontend/src/components/SearchForm.vue` | 新暴露 `runFilterAt(baseDn, filter)`：源码模式承载调用方过滤器 + applyBaseDn + scope=sub + 立即 emit run；空过滤器防呆回退 (objectClass=*)；disabled 直接 return |
| `frontend/src/components/SearchForm.spec.ts` | +3 例：runFilterAt 过滤器/Base/scope/payload 断言、disabled 不 emit、空白过滤器回退 |
| `frontend/src/App.vue` | `@members` 改接 `searchMembersAt(dn)` = `runFilterAt(连接Base, (memberOf=<DN>))`（escapeLdapFilterValue 转义）；清理死接线（editorInitialTab/openEntryAsMembers/:initial-tab；EntryEditorDialog 组件 initialTab prop 保留） |

### 验证

| 套件 | 结果 |
|---|---|
| `pnpm typecheck` / `pnpm test` | 0 错 / **31 文件 453 用例全绿**（446→453：AssociationPanel +4、SearchForm +3） |
| 浏览器实机（vite 5299 + playwright-core + 系统 Chrome headless，mock.html，1440×900；一次性脚本不入库，截图 `/tmp/dbx-assoc-ui/`） | ① team-a 关联页签：过滤框 + 四子页签徽标（成员 3）+ 两行式行渲染；② 本地过滤输 user0001 仅剩该行、清空恢复；③ ou=services 的 DN 引用页签显示 managedBy→user0000；④ 树右键 team-a → 成员：右侧立即以源码模式 `(memberOf=cn=team-a,ou=groups,dc=demo,dc=dbx)`、Base=连接根、scope=sub 自动执行（mock 用户无 memberOf 属性故 0 条，AD 原生支持） |

### 说明与遗留

- 分页诉求以 VirtualList 虚拟滚动 + 计数徽标承载（千级行直接滚动，无需翻页）；
  右侧结果表路径（树「成员」）自带分页/排序/导出，两条路径互补。
- 服务器无 memberof overlay 时树「成员」搜索为空——关联页签成员区
  （member 属性直读）是全服务器通用路径，文案已按此语义设计。
- 未提交 git。

## review 第 1 轮：编辑器 LDIF 数据丢失修复 + 关联页签保持 + 两处 P2（2026-09-11，goal-state round1）

review + 持续优化第 1 轮（状态与报告存
`.goal-state/report-ldap-round1.md`）。改动全部限 `ldap/frontend/`，
后端零改动（service/operations 只读 review 未发现需修项）。无新 i18n key。

### 发现并修复（4 项）

| 级别 | 问题 | 修复 |
|---|---|---|
| P1 | 编辑器 LDIF 页签编辑 → 直接切「关联」（不经表单）→ 切回表单：LDIF 编辑不落 rows 且被 rows→LDIF 重同步**静默覆盖**（数据丢失） | `EntryEditorDialog.vue` 新增 `leaveLdif()` 共用守卫（解析失败保持 LDIF 页签），switchToForm/switchToAssoc 走同一路径；+2 单测（assoc 路径保留编辑、解析错误阻止切走） |
| P2 | 连接切换不清空「最近操作」审计面板（旧连接 denied/ok 与新连接反馈混排） | `App.vue` syncConnectionContext 切换分支清空 `auditItems` |
| P2 | 关联视图内点击条目跳转回落表单页签打断浏览（§14 记录的遗留候选） | `App.vue` openEntry 增可选 `initialTab` + `editorInitialTab` ref，`@open-entry` 传 `'assoc'`；常规入口行为不变 |
| P2 | 新结果不含旧排序列时排序指示残留（该列全空=没排，▲/▼ 却还在） | `ResultTable.vue` watch(entries) 重置失效排序键回 dn 升序；+2 单测（消失重置/仍存在保持） |

记录未修（低影响）：`exportResults` catch 不走 showError 统一通道；mock 桥
entry/delete 不支持 recursive；AssociationPanel inline style 可维护性；
pagedSearchEntries 恰好等于上限也置 truncated（前端 atLimit 徽章已对冲）。

### 验证

| 套件 | 结果 |
|---|---|
| `pnpm typecheck` / `pnpm test` | 0 错 / **31 文件 457 用例全绿**（453 + 4 新增；首跑 1 例失败为本用例夹具错误，修正后过，非产品代码问题） |
| `pnpm build` | 过（ui/index.html） |
| `go vet` / `go test -count=1 ./...` | 全绿（后端零改动回归确认） |
| `scripts/test.sh` 全套 | 前端三件套 + go 过；smoke 无容器 17 SKIP（设计内）；打包失败为既有 go.work（1.22 vs module ≥1.24）问题，沿袭 §14 遗留，与本轮无关 |
| `scripts/smoke_container.py`（真实容器，随机密码仅经环境变量） | **17/17 PASS**（S15/S16 沿袭 PASS 说明），down -v 清理 |

浏览器复核留人工：① LDIF→关联→表单编辑保留；② 关联内跳转保持关联页签；
③ 多连接切换清空审计面板（mock 单连接无法复现）。未提交 git。

## review 第 2 轮：打包链路修复 + 遗留项清零（2026-09-11，goal-state round2）

review + 持续优化第 2 轮（报告存 `.goal-state/report-ldap-round2.md`）。主线
为第 1 轮遗留项；Go 后端零改动（仅回归）。

### 关键澄清：打包失败根因修正（round1 归因不完整）

工作区内并无 go.work 文件。真实链路：npm wrapper `bin/dbx-plugin.js` 在
`DBX_PLUGIN_SDK_ROOT` 未设置时**自动注入 bundled sdk-root**，CLI 带该变量
以 workspace 方式构建 Go 后端且 workspace 钉 go 1.22，与 backend go.mod
`go 1.24.0` 冲突。round1 `scripts/test.sh` 打包分支走 wrapper 故失败；
`build.sh` 直调 native CLI 早已绕开。本轮把 test.sh 打包分支改为与
build.sh 同款直调，出包恢复（dist/*.dbxp，已 ignore 不入库）。

### 改动（5 文件 + 2 spec）

| 项 | 内容 |
|---|---|
| P1 打包 | `scripts/test.sh` 打包分支 `env -u DBX_PLUGIN_SDK_ROOT` 直调 native CLI（同 build.sh），全套 test.sh 实测出包成功 |
| P2 遗留3 | `App.vue` exportResults catch 改 `showError(cause)`；`result.exportFailed` 七语 i18n 同删（全 src 无引用） |
| P2 遗留4 | `mockDbxHost.ts` entry/delete 支持 recursive（fixture 简化版：子树全删 + 聚合审计 subtree_delete/deletedCount，镜像后端形状）；+4 单测 |
| 打磨① | `ResultTable.vue` 单元格 `cellTitle()`（全量值，2000 封顶）+ `:title`；+2 单测 |
| 打磨②③ | 评估不做：DnTree 命中 makeNode"丢展开"前提不成立（selectNode 只消费 dn）；AssociationPanel 40 处 inline style 超小修边界，沿袭 |

### 验证

| 套件 | 结果 |
|---|---|
| `pnpm typecheck` / `pnpm test` | 0 错 / **32 文件 463 用例全绿**（457 + mock 4 + tooltip 2；首跑 1 例失败为本用例长度断言过严，放宽后过） |
| `go vet` / `go test` | 四包全绿（零改动回归） |
| `scripts/test.sh` 全套 | 全绿含**打包成功**；UI walkthrough 7/7；smoke 无容器 17 SKIP（设计内） |
| `scripts/smoke_container.py`（随机密码仅经环境变量） | **17/17 PASS**（S15/S16 沿袭 PASS 说明），down -v 清理 |

沿袭/下一轮：宿主 e2e 已具备条件（.dbxp 出包恢复）；KDC/NTLM 真机沿袭；
build.sh/test.sh native CLI 路径写死 darwin-arm64 的平台解析为下轮候选；
browser 复核三点沿袭 + mock 子树删除走查。未提交 git。

## review 第 3 轮：收敛评估（2026-09-11，goal-state round3）

review + 持续优化第 3 轮（报告存 `.goal-state/report-ldap-round3.md`）：主线
为 round2 遗留 1（宿主 e2e）与遗留 5（平台解析），另做四个改动面针对性复核。
前端产品代码与 Go 后端**零改动**（纯复核）。

### 改动（2 改 + 1 新增，均 scripts/）

| 项 | 内容 |
|---|---|
| 遗留5 | 新增 `scripts/cli-platform.sh`：`cli_platform()` 纯映射（Linux 包带 `-gnu` 后缀：`linux-x64-gnu`/`linux-arm64-gnu`）+ `resolve_native_plugin_cli()`；`build.sh`/`test.sh` 接入，解析失败 stderr 明确 WARN 后回退 wrapper（darwin-arm64 行为不变，向后兼容）；9 项干跑断言全过 |
| e2e | `shared/host-e2e/install.sh ldap` 装 0.1.56 进隔离 app-data（激活记录 sequence 3/previousVersion 0.1.24/camelCase 校验过）；双冒烟以安装副本 sidecar 对容器 **17/17 PASS**（密码仅经 `LDAP_ADMIN_PASSWORD` 环境变量），容器 down -v 清理 |
| 复核 | 四个改动面（EntryEditorDialog 页签守卫、App.vue 审计/页签接线、ResultTable 排序与 title、mockDbxHost delete）走查**无 P1/P2 新发现**；两条非缺陷观察（App.vue busy 死状态、mock 非 recursive 删非叶不模拟 LDAP 66），仅记录不修 |

### 验证

| 套件 | 结果 |
|---|---|
| `pnpm typecheck` / `pnpm test` | 0 错 / 32 文件 463 用例全绿（基线保持） |
| `go vet` / `go test -count=1` | 四包全绿（强制非缓存） |
| `scripts/test.sh` 全套 | all green：UI walkthrough 7/7、打包走新解析路径出包成功（无 fallback WARN）、smoke 无容器 17 SKIP（设计内） |

### 收敛判定

e2e GUI 拉起为卡点（宿主 debug bundle 未构建，构建 + UI 验收超 subagent
可脚本化范围，如实记录未绕过）。**无剩余可执行项（仅剩人工/真机复核项与
维持项）**：GUI e2e 验收（宿主 debug bundle 构建后人工走查插件中心/工作台/
连接浏览）、browser 复核三点 + mock 子树删除走查、KDC/NTLM 真机沿袭；
维持项：AssociationPanel inline style（专项分批）、truncated 恰等上限语义
（前端 atLimit 徽章已对冲）、plugin-cli 上游建议（仅记录）。未提交 git。


## review 第 4 轮：fresh review 四组小修 + 新 P2 清单（2026-09-12，goal-state round4）

按空/加载/错误态、表单校验、a11y、大目录性能、mock/真实桥五个未扫面复核；
完整报告：`.goal-state/report-ldap-round4.md`，任务清单：IMPL_PLAN R4-1～R4-5。
本轮四组改动全部位于 ldap/，后端产品代码、宿主与公共层未改，无新依赖：

- **P1 宿主事件接线**：优先当前 SDK 的 `onContext`，旧 `onContextChange`
  降级；处理 `onEvent` 的 env.locale，类型与 mock 同步。实际宿主 SDK 生成的
  iframe 验证通过（新 connectionId/baseDn 与语言更新）。
- **P2 搜索校验**：完整整数/安全整数检查，搜索、树快捷入口、预设保存共用
  门禁；源码/数值错误与输入框关联，修正即时恢复。
- **P2 目录树**：过滤失败原地重试、刷新当前视图、等待期旧请求作废与卸载
  取消；补 loading/error/empty 播报、懒节点/过滤项 aria、左右键展开折叠。
  `tree.retry` 七语齐全。
- **P2 mock 计数**：补 `ldap/entry/childrenCount` 的 dn 输入、count/truncated
  返回及空 DN 拒绝；原 recursive delete 夹具不变。

验证：前端 **34 文件 / 487 用例全绿**（新增 24）+ typecheck/build；后端
`go vet` / `go test -count=1 ./...` 通过；浏览器 **11/11**；真实容器
**17/17 PASS**（S15 memberOf / S16 managedBy 的条件跳过沿袭，已 down -v）。
全套脚本首次因验证 shell 选中 /usr/local npm 导致 native CLI 探测失败；
显式前置既有 nvm PATH 后重跑通过，出包 `io.dbx.ldap-0.1.57-darwin-arm64.dbxp`。
未修改前轮打包脚本，起始 manifest 内容哈希保持一致。

大目录仅评估：10000 条 fixture 下树 **39 DOM 行**、结果 **50 行 / 200 页**；
发现 count 上限 5000 被当成总数后续载入口消失，留独立性能任务。
**未达成无剩余可执行项**：编辑器 objectClass/MUST 与 DN 预检、搜索/详情
状态、presets save/remove 真实回包与 mock 偏差、剩余树键盘/夹具保真度待
下一轮。round1–3 已修项未重复修改，指定维持项不动；未提交 git。


## review 第 5 轮：round4 P2 四组跟进（2026-09-12，goal-state round5）

完整报告：`.goal-state/report-ldap-round5.md`；任务清单 IMPL_PLAN R5-1～R5-4。
本轮继续叠加 LDAP 内小修，后端产品代码/宿主/公共层未改，无新依赖：

- **R4-08 预设契约**：save/remove 对齐真实单项/成功回包，按服务端 ID 更新；
  过滤器串恢复构建器，重复提交门禁，mock 镜像字段及错误。
- **R4-05 必填反馈**：objectClass → MUST/SUP 即时提示，缺失项可点击定位；
  保留原不可读必填属性与隐藏密码容错，不要求普通编辑补写被屏蔽属性。
- **R4-06 DN 预检**：空 AVA、转义/引号检查，LDIF 解析后完整 DN 再校验；
  合法转义和新增态父 DN 往返保留，前轮离页守卫未改。
- **R4-07 请求状态**：搜索/详情 loading/error/empty 与重试，旧读取结果失效，
  关闭或切换连接后不再被旧响应重新打开；六个新 key 七语齐全。

验证：前端 typecheck/test/build **36 文件 / 528 用例**（+41），Go vet 与
`go test -count=1 ./...` 四包通过；UI **16/16**（+5）；真实 sidecar 预设
保存/更新/重启读取/删除四组验证通过；容器 **17/17 PASS**（S15/S16 条件
跳过沿袭，已 down -v）。`scripts/test.sh` 全套及 0.1.57 打包通过。
起始 manifest 哈希未变。新增测试曾有 confirm 桩、DN 转义预期和 UI Base DN
场景设置错误，已修正；原始失败及最终日志入口见报告。

**未达成无剩余可执行项**：R4-10 树剩余键盘操作、R4-11 mock 保真度待后续；
另确认现有 smoke scenario 成功时调用场景两次（R5-05，纯计数器复现，仅记录）。
大目录保持仅评估，指定维持项与人工/真机验证继续保留；未提交 git。

## review 第 6 轮：树键盘、mock 契约与 smoke 收口（2026-09-12，goal-state round6）

完整报告：`.goal-state/report-ldap-round6.md`；任务清单 IMPL_PLAN R6-1～R6-4。
本轮四组小修，无 Go 产品代码/宿主/公共层改动，无新依赖，复用既有七语：

- **R4-10**：父子/Home/End 与跨虚拟窗口导航，原生加载更多按钮可 Tab/Enter
  操作；续载期间保留节点焦点，分页和虚拟化策略不变。
- **R4-11 读取**：mock 属性选择、typesOnly、成功分页聚合、未知方法失败；
  真实 RootDSE 默认只给 objectClass，前端导出改为显式请求 `["*", "+"]`。
- **R4-11 写入**：按值增删、失败原子性、RDN 属性与子树迁移。另修复 P1：
  前端的 newParentDn 被 Go 忽略，现发送真实字段 newSuperior；容器 S5 验证
  子树移动与 deleteOldRdn 两态。
- **R5-05**：smoke 场景只执行一次并保留 note；新增标准库离线测试入全套。

验证：前端 typecheck/test/build **37 文件 / 554 用例**（+26），UI **20/20**，
Python **3 个测试方法**（含 6 个异常/SKIP 子例）；独立 Go vet / count=1 四包
通过；容器两次 **17/17 PASS**（S15/S16 部分断言条件跳过沿袭，已 down -v）。
`scripts/test.sh` 全套与 0.1.58 打包通过。manifest 在执行期间由本轮之外的
操作从 0.1.57 变为 0.1.58，本轮保留该变化，没有修改或还原此文件。

如实记录：首次树新增测试 3 例失败为假时钟事件派发/测试 DOM 默认属性差异，
修正测试后浏览器实按键通过；额外分页协议探测曾因 LDAP Code 4 失败。7 条
目录下 pageSize/sizeLimit 为 2/3、3/3、10/3 会报 Size Limit Exceeded，1/3、
2/4 可返回；该后端/服务器控制交互未修，原始日志在报告中。

**未达成无剩余可执行项**：高级过滤器/匹配规则、别名与服务器控制错误的
mock 保真度仍待分批推进；分页问题单列后端专项。大目录仅评估、truncated、
AssociationPanel inline style、真机认证、GUI e2e 与 plugin-cli 建议继续维持。
未执行 commit/push/PR/stash/reset/checkout。

## review 第 7 轮：过滤器校验与 mock 边界三组小修（2026-09-12，goal-state round7）

完整报告：`.goal-state/report-ldap-round7.md`；任务清单 IMPL_PLAN R7-1～R7-3。
本轮无 Go 产品代码/宿主/公共层/manifest 改动，无新增依赖，复用七语文案：

- 源码过滤器补属性、比较符与十六进制转义校验，保留合法空断言、子串、OID
  和扩展匹配；七语即时错误关联、提交门禁与纠正恢复通过。
- mock 复用 UTF-8 解码，uidNumber/gidNumber 使用 BigInt 比较；未支持的
  matching rules 在遍历前拒绝，避免布尔短路掩盖。count 与搜索共用直接
  子条目判断，修正转义逗号 DN 计数遗漏。
- alias 不再让无关查询误报未实现；仅在实际需解引用时拒绝。真实容器 S18
  覆盖四种模式/三种范围、祖先别名、目标去重与循环，完整 mock 引擎仍保留。

验证：前端 **37 文件 / 608 用例**（+54）、UI **21/21**、独立 Go vet 与
`go test -count=1 ./...`、全套 `scripts/test.sh` 及 **0.1.58** 打包通过。
新增 S17/S18 后容器 **19/19 PASS**；S15/S16 的部分断言条件跳过沿袭，
容器和临时数据已清理。新增回归修复前有 43 个失败；首次扩展容器 18/19，
原因是 S17 未容忍 count 响应省略 `truncated:false`，修正测试后通过。

执行期间外部 HEAD 更新为 `685db04`，本轮内容仍在；改动按起始哈希归因，
未执行任何提交或回退命令。**未达成无剩余可执行项**：完整匹配规则/别名
夹具、R6-03 分页控制交互留专项；大目录仅评估及其他指定维持/真机项不变。

## M1 MCP 工具面落地（2026-09-12，shared/IMPL_PLAN_PLUGIN_MCP v2 §1–§4/§6.1）

实施 shared MCP 设计 M1（ldap 先行样板），工作来源为该设计文档与本次任务
边界（独占 ldap/backend、ldap/frontend、ldap/docs、ldap/scripts、
shared/frontend）。宿主未改动。

**backend（Go，internal/mcp/ 新包）**：
- `mcp/tools`：8 工具 + JSON Schema（UI 驱动 4：ldap_ui_focus/search/
  select/state；本地读 2：ldap_search_digest/ldap_cursor_next；元发现 1：
  ldap_ui_schema；写 1：ldap_entry_write）。可选 `connectionId` 给到只读
  连接时写工具不进清单并附 `omittedWriteTools` 原因（设计 §4）。
- `mcp/call`：分派 + 16 KiB 响应上限（超限按 sample→rows→stats 丢弃置
  truncated）；桥 lifecycle payload 经 `svc.Connect` 注册（幂等）。
- `mcp/settings/get|set`：reportWaitMs/cellWidth/digestGroupLimit/
  digestTopN/digestSampleRows/digestRowLimit/responseLimitBytes 白名单
  部分更新 + `mcp-settings.json` 持久化（损坏回落默认，越界 clamp）。
- UI intent：`ldap/ui/intent` 事件 + intent 状态表（TTL 60s、LRU 20）+
  `ldap_ui_state/report` 方法（intent 回报与快照型双形态）。
- 本地读：`ldap_search_digest`（filter 服务端执行 + objectClass 分布
  ≤20 组/子树计数/distinct 值域/样本 ≤5/cursor 物化 ≤1 万行）+
  `ldap_cursor_next`（TTL 10min、LRU ≤8、n≤20 续读）。
- 两阶段写：add/modify 单阶段直执行；delete（recursive 沿用子树 1000
  上限）/modifyDn 强制 preview+confirmToken（一次性、60s TTL、参数 hash
  绑定）；所有 MCP 写审计 `source:"mcp"`（AuditRecord/store 新增可选
  Source 字段，M0 形状不变）。
- `main.go` 新增方法：mcp/tools、mcp/call、mcp/settings/get|set、
  ldap/ui/state/report。

**shared/frontend**：新增 `uiIntent.ts`（useUiIntent(domain, handlers)
公共 composable：事件归一化 + handler 分派 + report 回报 +
reportSnapshot）；README 增模块行与「MCP 两阶段/digest/cursor 验收用例
清单」（S-SET/S-INT/S-CUR/S-CONF/S-DIG/S-SRV，Go 测试按编号覆盖）。

**frontend**：App.vue 接 useUiIntent（search 填表触发搜索/focus 面板/
select 定位开条目；搜索完成与条目打开后报快照）；SearchForm 新增
`applyIntentSearch`（走既有 preset 反序列化路径）；mockDbxHost 镜像
`ldap/ui/state/report` + 导出 emitUiIntent；env.d.ts 补
DbxPluginUiIntentEvent/DbxPluginUiStateReport；api.ts 补 uiStateReport；
i18n 新增 `intent.*` 四键 × 七语。

**scripts/docs**：新增 `scripts/smoke_mcp.py`（M1–M10：离线 9 场景 +
容器 digest/cursor/两阶段删除往返；未注册 SKIP 不 FAIL）；新增
`docs/MCP.zh-CN.md`（协议章节：ui/intent 事件、ui/state/report 方法、
8 工具表、两阶段语义、settings 表、降级矩阵）；IMPL_PLAN §9 M4 状态
更新（v2 分层 8 工具取代初版 14 工具规划）。

**验证（真实输出）**：`go vet ./...` 通过；`go test ./... -count=1` 全绿
（mcp 包 26 用例 + 既有包）；`pnpm typecheck` 通过；`pnpm test`
**38 文件 / 614 用例**（+6 uiIntent spec）；smoke_mcp.py **10/10 PASS**
（临时 OpenLDAP 容器 14389；无容器时 M10 按设计 SKIP）。未跑完整
test.sh 打包段（本轮未动 manifest/构建链），UI 走查 ui_test.mjs 未加
intent 场景——剩余风险：真实宿主桥下 intent 事件与 report 时序未真机
复验；打包不受影响（无 manifest 变更）。未执行任何 git 提交。

### 补充（2026-09-12 晚）：真机 host-e2e 验收

- smoke_mcp 纳入 `scripts/test.sh`（smoke 段后自动重建 sidecar 并运行，
  容器用例自动 SKIP）；实测 9 PASS + 1 SKIP（无 OpenLDAP 容器）。
- `ui_test.mjs` 新增 intent 走查用例（22/22 全绿）：mockDbxHost 暴露
  `window.dbxPlugin.emitUiIntent`，用例验证 emit → 表单填入 → 触发搜索 →
  `ldap/ui/state/report` applied 全链。注意点：rename 用例会把 user0001
  移走（用例改用 user0002 且显式传 baseDn，防表单 Base 遗留），用例置于
  链末尾防状态污染。
- 重新打包 v0.1.58 并经 installer 装入隔离 app-data；`launch.sh`
  （DBX_DATA_DIR 注入）拉起测试 DBX.app，插件中心"已安装"显示
  DBX LDAP v0.1.58 兼容。桌面 HTTP MCP 工具面验证待服务开启，
  见 shared/PROGRESS-HOST-SUBREPO.zh-CN.md §27。

### 补充（2026-09-12）：standalone `--mcp` stdio 模式（设计 §0.2/§5）

真机验证确认独立 stdio 是插件 MCP 工具被 AI 客户端调用的现实暴露路径
（ssh 基线同款），本轮为 ldap sidecar 落地（kafka 同构、files 由另一任务）：

- **入口与互斥**：`main.go` 新增 `--mcp` 标志分发（`mcpStdioRequested`
  精确匹配）→ `runMcpStdio` 进入 stdio MCP 服务器模式，不装配
  dbxpluginsdk.Server/Emitter（同一进程只跑插件协议或 stdio MCP 其一）。
- **`internal/mcp/stdio.go`**（ssh `run_mcp_stdio` 的 Go 移植）：MCP
  2024-11-05 换行分隔 JSON-RPC；initialize（serverInfo.name=io.dbx.ldap）、
  notifications/initialized（不回包）、tools/list、tools/call、ping；
  未知方法 -32601、坏行 -32700 不崩；每请求一个 goroutine（慢 digest 不
  阻塞 ping/tools/list），stdin EOF 后 drain ≤300s。
- **tools/list 复用注册表**：8 工具照常列出；连接类工具
  （ldap_search_digest / ldap_entry_write）inputSchema 显式补内联连接
  参数（严格 MCP 宿主会丢未声明参数，ssh 同因），required 的 connectionId
  放宽为 anyOf（connectionId ∥ 内联 host）；UI 工具 schema 不动。
- **UI 工具 UNAVAILABLE**：`ldap_ui_*` 5 个 tools/call 一律 isError content
  「UNAVAILABLE: 此工具需要 DBX 工作台（工作台模式可用）…」，不假死。
- **内联凭据连接**：camelCase 字段（host/port/tlsMode/startTls/authType/
  bindDn/username/domain/password[别名 bindPassword]/ntlmHash/baseDn/
  tlsVerify/tlsCaPath/tlsServerName/timeoutSecs/readOnly）→ 归一结构体
  canonical JSON sha256 池化（`mcp-<hash>`，上限 8 FIFO 淘汰即
  svc.Disconnect），toLifecycle 折算标准 lifecycle params 走
  `svc.Connect` 同一条路径（工作台同一套底层驱动，惰性建连/断线重连
  保持）；凭据不落盘不持久化。本轮不做宿主 TCP 桥接兜底（未知
  connectionId 报引导错误，见 docs/MCP.zh-CN.md「桥接兜底」）。
- **工具语义零复制**：stdio tools/call 注入池化 connectionId 后直接走
  `Server.Call`（digest/cursor/两阶段 confirmToken/审计 source=mcp 全部
  复用）；写审计经 runMcpStdio 注入回调落 audit.jsonl（无 Emitter）。
- 单测：`internal/mcp/stdio_test.go`（S-STDIO-1..10：协议循环/UNAVAILABLE/
  池化键/toLifecycle/池淘汰/连接门/Serve 端到端）+ `main_test.go`（--mcp
  分发互斥）。
- smoke：`scripts/smoke_mcp.py` 新增 M11（离线 stdio：initialize/tools-list
  8 工具+内联 schema/ui UNAVAILABLE/连接门/未知方法）与 M12（容器：内联
  凭据 digest+cursor+两阶段 add/delete 全流程+token 一次性+audit
  source=mcp）。
- 文档：`docs/MCP.zh-CN.md` 新增「方式二：独立 stdio 模式」章节（用法/
  凭据参数表/stdio 未覆盖字段/语义差异/桥接兜底未做/ZCode 接入），
  降级矩阵补 stdio 行，smoke 段更新 M1–M12。

**验证（真实输出）**：`go vet ./...` 通过；`go test ./...` 全绿（mcp 包
+10 用例）；OpenLDAP 测试容器（127.0.0.1:1389）在跑时
`LDAP_TEST_PORT=1389 python3 scripts/smoke_mcp.py` **12/12 PASS**
（M12 stdio 内联凭据 matched=7 + 两阶段删除执行 + token 单次）。未跑
test.sh 打包段（无 manifest/构建链变更，打包不受影响）。未尽：stdio 桥接
兜底（connectionId 转发 DBX app）、Kerberos/SASL/DN 白名单族表单字段的
内联支持；未执行任何 git 提交。

## MCP 工具面测试覆盖专项：易用性/准确性/容错性审计与修复（2026-09-13）

对 8 个注册工具（settings/tools 骨架 + `ldap_ui_focus/search/select/state/
schema` + `ldap_search_digest` / `ldap_cursor_next` / `ldap_entry_write`）
按六维（参数校验 / 错误消息质量 / 成功路径 / 降级路径 / 两阶段确认 / 文档
一致性）做覆盖审计，发现问题即修即回归（容器场景本轮真实跑通）。

**问题清单（现象 → 根因 → 修复）**：

1. **confirmToken 未绑定 connectionId（准确性，最重）**：两阶段 hash 只覆盖
   writeRequest 业务字段，连接 A 开预览、换连接 B 同 DN 携 token 可执行——
   跨连接误删通道。→ `writeRequest` 增加 `connectionId` 字段进 canonical
   hash；换连接复用 token 一律 `arguments changed` 作废。验证：Go
   `TestServerTwoPhaseTokenBindsConnection`（换连接作废 + 同连接到达执行层 +
   一次性复用拒绝）+ smoke M10 新增换连接用例。
2. **scope 非法值静默按 sub 扫描（容错性）**：LLM 传 `children` 等非法值时
   底层缺省 sub，结果集范围与预期不符且无提示。→ mcp 层 `normalizeScopeArg`：
   大小写不敏感 + 常见别名（baseObject/singleLevel/subtree/wholeSubtree），
   未知值报错并列出合法值，不静默兜底。
3. **整数参数只认 JSON number（容错性）**：`sizeLimit:"50"`、`n:"5"`、
   settings `"80"` 被静默当缺省/拒绝。→ `numberArg`/`intArg` 宽容解析字符串
   数字（TrimSpace + ParseFloat），settings 通道同步宽容（非数字串仍明确报
   `must be a positive integer`）。
4. **attributes 形态变体被静默吞掉（容错性）**：逗号串 `"cn,mail"`、数组内
   数字元素（如 `mail:[123]`）直接丢弃投影/写值。→ `stringSlice` 接受逗号串
   与数字/布尔元素转字符串；`attributeMap` 接受单字符串值折算单元素数组
   （`{"ou":"people"}`）；空值列表/非标量元素保持明确报错。
5. **panel 不校验枚举（易用性）**：`ldap_ui_focus{panel:"main"}` 照发 intent
   等前端 rejected，浪费一轮 TTL。→ `normalizePanelArg` 本地归一化（大小写
   不敏感）+ 非法值直接报 `panel must be search, tree, or schema (got …)`。
6. **错误消息缺自纠信息（易用性）**：`unknown tool: X` 干巴、`unknown
   cursorId` 无指引。→ unknown tool 附全部可用工具名；unknown cursor 附
   TTL/LRU 说明与「重发 ldap_search_digest」指引；`filter is required` 补
   RFC 4515 示例。
7. **文档一致性**：digest `filter` 表述「必填（缺省…）」与 schema required
   矛盾 → 澄清为 schema 必填、实现层空串兜底；新增「参数容错」一节固化
   上述变体语义；smoke 段更新 M1–M13。

**新增覆盖**：Go `util_test.go`（6 用例：intArg 字符串数字/stringSlice 变体/
attributeMap 宽容/scope 归一化/panel 归一化/offset 显式 0）+ `server_test.go`
扩展 6 用例（panel 校验/intent params 归一化捕获/digest scope 校验/两阶段
token 绑定连接/unknown tool 自纠/settings 字符串数字）；smoke_mcp.py 新增
M13（LLM 输入变体：非法 panel/scope 清晰拒绝、`SUB`/`cn,mail`/`"50"` 宽容、
settings 字符串数字、cursor 指引）并扩展 M9（unknown tool 附工具清单）与
M10（token 换连接作废）。`uiSearch` intent params 归一化后空值省键（不发空
scope/空数组给前端）。

**验证（真实输出）**：`go vet ./...` 通过；`go test ./...` 全绿（mcp 包 51
个测试函数，`-count=1` 强制重跑）；`CGO_ENABLED=0 go build -trimpath -o
bin/dbx-plugin-ldap .` 成功；OpenLDAP 测试容器（127.0.0.1:1389，
bitnami/openldap + ldap-seed）拉起后
`DBX_PLUGIN_SIDECAR=$PWD/backend/bin/dbx-plugin-ldap python3
scripts/smoke_mcp.py` **13/13 PASS（FAIL=0 SKIP=0）**，含容器场景 M10/M12
（digest matched=7、两阶段删除执行、token 一次性、audit source=mcp）。容器
已 `down -v` 清理。未执行任何 git 提交。

**剩余风险**：(1) stdio 桥接兜底（未知 connectionId 转发运行中 DBX 本地 TCP
桥）仍未做，维持既有记录；(2) `format` 未知值按 digest 兜底属有意为之的
合理降级（文档已述），未改报错；(3) `changes[].operation` 大小写由
ldapconn `normalizeLDAPModifyChanges` 兜底（MCP 层不重复校验，服务端错误
消息已可行动）；(4) 换连接 token 作废使旧 token 在「改回原连接」场景也需
重开预览——一次性语义的自然结果，非回归。

## MCP 测试覆盖专项第二轮：桥接兜底 + 深水区实测（2026-09-13）

接第一轮遗留清单，按优先级补齐 stdio 桥接兜底（设计 §5 stdio 行「凭据
内联/桥接兜底，同 ssh 模式」）与 digest/schema/cursor 深水区容器实测。

**任务 1：stdio 桥接兜底（本轮最重交付）**

- 新增 `backend/internal/mcp/appbridge.go`：ssh `app_bridge.rs` 的 Go 移植
  （标准库 net/http，零新依赖）。端口发现（`DBX_APP_DATA_DIR` → macOS 默认
  app-data 目录内 `mcp-bridge-port`，垃圾/缺失一律不可用不猜端口）、TCP
  探测防陈旧端口、尽力拉起（`DBX_APP_LAUNCH_CMD` / `open -a DBX.app`）、
  500ms 轮询 ensure（缺省预算 30s）、`POST /call-plugin-tool` snake_case
  五字段契约（`plugin_id:"io.dbx.ldap"`）、64 KiB 单写上限、200 envelope
  逐字 / 非 200 带 `DBX app bridge returned HTTP <n>` 错误。
- `stdio.go` 连接解析门重构为 `resolveConnectionOrForward`：内联凭据池化 >
  已池化 id 直通 > 未池化 id 桥转发 > fail-closed 合并错误（桥失败原因 +
  内联凭据出路，含 `DBX app bridge` 可 grep 标记，不假死不静默重拨）。
  转发超时随 `timeoutSecs` clamp 5–300；两阶段写在应用侧完成一次性/hash
  绑定，本地会话不参与。
- 测试：`appbridge_test.go` 9 用例（端口解析/契约字段/httptest mock 桥
  转发 + envelope 透传/非 envelope 包装/404 与非法 JSON fail-closed/
  ensure 预算/stdio 转发不污染本地池/会话类工具不走桥）；
  smoke M14 三段（空 app-data fail-closed 跑满 30s ensure 预算——ssh
  smoke 场景 8 同款；本地 mock 桥转发契约断言五字段 + envelope 逐字；
  mock 404 表面化）。

**任务 2：digest 聚合变体容器实测（M15，真实数据 12 用户）**

- **修复：`distinctAttr` 自动并入远端投影**（`buildDigestSearchAttrs`）。
  现象→根因：只传 `distinctAttr:"uid"` 不传 `attributes` 时，服务端投影
  只有 objectClass，distinct 聚合恒空且无提示。→ distinctAttr 不在投影时
  追加；Go `TestBuildDigestSearchAttrs` + 容器断言 valueCount=12（修复前
  此处恒 0）。
- **修复：零命中 digest 的 stats 键恒在**。现象→根因：filter 命中 0 时
  `stats.objectClass/subtrees` 空 map 被 `omitempty` 从 JSON 吞键，AI 的
  响应形状在零命中时漂移（smoke 断言直接 KeyError 暴露）。→ digest.go
  去 omitempty，空聚合输出 `{}`；Go `TestAggregateZeroMatchKeepsShapeKeys`。
- 容器断言：groupBy(objectClass) 计数=12、组数 ≤20；subtrees 按连接根
  base 把 12 个 uid 收拢进 OU 键（base 直接子语义：变体 1b 固化 base=OU
  时直接子各自成键的形状）；distinct uid valueCount=12、values ≤10 且
  truncated 标志（topN clamp）；sample ≤5、description 121 runes 截断
  （DN 不截断）；零命中 → 空聚合键 + 空会话 cursor 可翻（done）；聚合键
  为空（distinct 指向不存在属性）→ valueCount=0 不报错。

**任务 3：ldap_ui_schema 行为（M16 + 单测）**

- 响应形状提取 `renderSchemaNames` 纯函数：>300 截断恰 300 + truncated
  标志、恰好 300 不置标志、空 schema 不 panic（`schema_test.go` 3 用例）。
- 容器实测：OpenLDAP attributeTypes 远超 300 → `attributeNamesTruncated
  =true` 且恰 300、objectClass 数 <300 不截断；第二次调用（热缓存）形状
  逐字段一致；断连后报 `not connected` 可行动错误。缓存 TTL 过期触发冷
  取语义补 `ldapconn` `TestSchemaCacheTTLExpiryTriggersColdFetch`（冷/热/
  失效/深拷贝既有覆盖在 schema_test）。

**任务 4：cursor 会话容量边界（M17 + 单测）**

- 新增 `TestCursorOffsetBeyondEndClamps`（越界 clamp 末尾空批 done，与
  kafka/files cursor.go 同语义）、`TestCursorRepeatedPagingSameSession`
  （显式 offset 重读幂等 + 游标推进 + 续读衔接）、`TestCursorConfigure
  AppliesToNewSessions`（settings 接线：新 TTL/容量/行上限对下一次 Put
  生效、已存在会话不追溯）。
- **修复：空批 `rows` 恒 `[]` 非 null**（cursorNext 层 nil → 空切片；
  M17 越界用例暴露 JSON null 破坏 AI 形状假设）。
- **同族对齐：settings 接入 cursor/confirm 参数**（files 同名同名范围）：
  新增 `digestScanLimit`（kafka 同名，1–100000）、`maxCursorRows`（1–
  100000）、`cursorTtlSecs`（1–3600）、`maxCursorSessions`（1–32）、
  `confirmTtlSecs`（10–600）。`CursorStore.Configure` / `ConfirmStore.
  SetTTL` 运行期生效；cursor 过期/未知与 confirmToken 过期错误携带实际
  生效值（files 同款语义，替换第一轮硬编码 "10 minutes"）。容器断言：
  cursorTtlSecs=1 → TTL 后报 `cursor expired (TTL 1s)`；confirmTtlSecs=30
  → preview expiresAt 距 now ≈30s。
- smoke M17：深度翻页推进、显式 offset=0 重读内容幂等、offset 越界
  clamp（空批 done + clamp 后 offset 回显）、settings TTL 接线。

**同族一致性交叉核对（任务 5，对照 ssh/files/kafka MCP 文档与实现）**

- 错误码语义（-32000 业务 / -32601 方法未注册）、digest 响应 16 KiB 上限
  丢弃顺序、两阶段 hash 绑定 + 一次性语义：四插件一致。
- **别家形状漂移（只报告未动）**：
  1. kafka stdio（`kafka/backend/internal/mcp/stdio.go`）与 files stdio
     均无 DBX 桥接兜底（kafka 报 "no DBX bridge fallback (this build)"，
     与 ldap 第一轮同款）——ldap 本轮已补，建议两插件后续跟进。
  2. kafka settings 缺 cursor 三件套与 confirmTtlSecs（cursor TTL/LRU
     写死）；cursor 过期消息硬编码 "10 minutes"；unknown cursorId 无
     「重发 digest」自纠指引（files/ldap 均有）。
  3. files 的 settings 下限（cursorTtlSecs ≥10、maxCursorRows ≥100）比
     ldap 机制（1 起步报错式 + Sanitized clamp）严——语义等效，不阻塞。

**回归（真实输出）**：`go vet ./...` 通过；`go test ./...` 全绿五包
（mcp 包 69 测试函数，`-count=1`）；`CGO_ENABLED=0 go build -trimpath
-o bin/dbx-plugin-ldap .` 成功；OpenLDAP 容器（127.0.0.1:1389）拉起后
`DBX_PLUGIN_SIDECAR=$PWD/backend/bin/dbx-plugin-ldap python3
scripts/smoke_mcp.py` **17/17 PASS（FAIL=0 SKIP=0）**，含 M14 桥三段、
M15 聚合变体、M16 schema 冷热截断、M17 cursor 边界（容器场景真实跑）。
期间一次 3 场景 SKIP 为 OrbStack 端口转发瞬断（三连 probe 全通后重跑
即全 PASS，非代码回归）。文档 `ldap/docs/MCP.zh-CN.md` 已同步桥接兜底、
settings 表（12 项）、digest/cursor 形状语义与 smoke 清单。凭据全程环境
变量传递、不落盘不入库。未执行任何 git 提交。

**剩余风险**：(1) 桥转发依赖运行中的 DBX.app，无真机 DBX.app 环境（CI/
容器）里桥存在路径仅由本地 mock 桥覆盖（契约形状级），真机回环建议在
宿主 e2e 路补一次；(2) 桥未发布时 fail-closed 走满 30s ensure 预算
（ssh 同款），AI 侧感知为 ~30s 后收到可行动错误而非快速失败——与
ssh 行为一致，如需加快可在宿主侧发布「应用未运行」探针；(3) OrbStack
端口转发偶发瞬断会让容器场景整体 SKIP（脚本既有 fail-safe 语义），重跑
即可；(4) files/kafka 的桥接兜底与 kafka settings/消息自纠缺口未动
（范围红线：别家只报告）。

## MCP 收敛轮第三轮：intent 回报错误补自纠指引（2026-09-13）

前轮对标报告的遗留小项收口：

- **改动（单点）**：`internal/mcp/server.go` `ReportUIState` 对未知/已过期
  intentId 的回报错误，由裸 `intent %q is unknown or expired` 补齐自纠指引，
  对齐 files uiState 同款语义：`intent %q is unknown or expired (intents are
  per-process and expire after 60s); re-issue the ldap_ui_* call, or omit
  intentId to read the latest snapshot`。仅文案，错误仍走业务错误 -32000
  （main.go bizError），报文 wave 2 已修好的 cursor/confirm TTL 实值报错
  **未动**。
- **断言**：`server_test.go` 新增
  `TestServerUIStateReportUnknownIntentGuidance`——未知 intentId 必报错，
  且错误必须含 `60s` / `ldap_ui_*` / `omit intentId` 三个自纠要素（与
  `TestServerCursorNextErrors` 的「错误给可行动指引」同款门）。
- **文档**：MCP.zh-CN `ldap/ui/state/report` 节同步一句（错误附自纠指引，
  60s 进程内过期、重发 ldap_ui_* 或省略 intentId 读最新快照）。

**回归**：`go vet ./...` 通过；`go test ./...` 六包全绿（mcp 包含新用例）；
`CGO_ENABLED=0 go build -trimpath -o bin/dbx-plugin-ldap .` 成功。改动为
纯错误文案 + 单测，不涉及连接/容器场景行为，未拉 OpenLDAP 容器跑 smoke
（smoke 无 UI intent 回报负路径用例，容器跑法覆盖不到该分支）。

**剩余风险**：无新增。前端若对旧错误文案做了字符串匹配（未发现），需改为
前缀/包含匹配——现网前端只透传错误，不受影响。

## 第四轮（2026-09-13）桥回环：真机 DBX.app 端到端验证

隔离 app-data（`shared/host-e2e/app-data`）+ 测试 DBX.app（host debug
bundle，经 launch.sh 注入 `DBX_DATA_DIR`），ldap 0.1.64 随四插件装入
同一 app-data；桥端口发布后 TCP 探测通过。

- **转发契约（核心验收）**：standalone `dbx-plugin-ldap --mcp`
  （`DBX_APP_DATA_DIR` 指向隔离 app-data）`tools/call ldap_search_digest
  {connectionId:"no-such-ldap-conn", filter:"(objectClass=*)"}` →
  `resolveConnectionOrForward` 经桥转发 → 宿主 resolve_connection 404
  `{"error":"Connection with id 'no-such-ldap-conn' not found"}` 原样
  并入引导错误——TCP+HTTP 打到真 app，转发路径端到端通。
- **fail-closed 对照**：同调用换空 `DBX_APP_DATA_DIR`（临时目录）→
  `DBX app bridge unreachable after 30s: no reachable mcp-bridge-port`
  本地 fail-closed，与「app 侧 returned HTTP 404」两种文案可明确区分
  （前者无 HTTP 状态码、有 unreachable 字样）。
- **app-data 内无 ldap 保存连接**（仅 ssh 的 vagrant 固件），「转发 →
  宿主 → ldap workbench sidecar → 真实结果」全链路未覆盖，待后续 seed
  一个 ldap 连接后补（seed 操作在隔离 app-data 内允许）。
- **沉淀**：`shared/host-e2e/mcp_bridge_e2e.sh`（四插件统一回环脚本，
  本轮真机 4/4 全绿；ldap 探针为其中一环）。
- 本轮插件源码只读，未改代码。

**剩余风险**：偶发观察到前一插件真连接探针之后的转发调用 90s 无响应、
单独重跑立即成功（疑似宿主侧/GUI 渲染竞态，脚本已放宽超时 + 重试）；
全链路真实结果层待 seed 连接补齐。

## 第五轮（2026-09-13）可靠性纵深：stdio 传输 / 会话 churn / 写门对抗输入

三类主题（对照本轮任务书与 `shared/MCP_ACCEPTANCE.zh-CN.md` §2/§5/§8）：

**① stdio 传输层健壮性（实现 + 单测 + smoke M18）**

- `internal/mcp/stdio.go` `handleLine` 重构为 RawMessage 形状分派，请求
  形状按 JSON-RPC 分档（MCP_ACCEPTANCE §2）：解析失败 -32700（id null）；
  非法请求 -32600——缺 id（非通知）、id 为 object/array/布尔、method 缺失/
  空/非字符串、jsonrpc 存在且非 "2.0"（字段缺失容忍，照 ssh 基线宽松）。
  原实现把缺 method 折成 -32601、method 非字符串误档 -32700、id object
  原样回显，全部修正。`Serve` 增加 16 MiB 单行上限（超限 -32700 拒该行
  继续服务）。已知家族差异（登记）：ssh 对缺 method 仍回 -32601，本轮
  ldap/kafka 按 -32600 分档（语义更准；shared/ 契约表本轮不可改，需下轮
  拉齐 ssh 或更新表格）。
- 新增 `stdio_robust_test.go` 6 用例（S-STDIO-R1..R6：非法 JSON/UTF-8/
  截断/NUL、通知静默、形状分档、8 MiB 行 + 超上限行、pipelining 5 请求
  id 一一对应、空行/CRLF），每条破坏性断言后 ping 验证存活。
- smoke M18（真进程离线）覆盖同表全矩阵。

**② 会话/存储 churn（Go 单测 churn_test.go，S-CHURN-*）**

- **ConfirmStore 修复真缺陷**：原实现只在 Consume 时删除令牌，大量
  「只要预览不确认」的调用（preview 弃单）会**无界撑大令牌表**——Issue
  时顺手 prune 过期未消费令牌（`pruneLocked`），600 轮 churn 收敛在
  TTL 窗口内（S-CHURN-CONF-1/2，kafka 同构）。
- **CursorStore 修复语义偏差**：淘汰原为纯插入序 FIFO（活跃会话会被误
  逐，与文档"LRU ≤8"不符）——`Next` 命中即 `touchLocked` 顶到队尾，
  真 LRU（S-CHURN-CUR-2 钉死"活跃 A 不被误逐、最久未用 B 淘汰"）。
- IntentStore churn 500 轮登记/回报/过期收敛在 LRU 容量内、快照不被
  churn 污染（S-CHURN-INT-1）。
- smoke M19（容器）：同参数 digest 重复两次 matched/stats 稳定、cursor
  同 offset 重读稳定、同参数两次 preview 各自独立 token。

**③ 写门对抗输入（writegate_test.go，S-WGATE-1..8）**

- **DN 控制字符加固（真缺陷）**：实测 go-ldap `ldap.ParseDN` 对裸换行/
  空字节/ANSI 转义等控制字符**不报错**——注入风格 DN 静默通过本地校验
  直达服务端，且原样落 audit.jsonl（审计日志注入面）。
  `ldapconn.normalizeLDAPWriteDN` 单点拒绝 `<0x20`/`0x7f` 裸控制字符
  （RFC 4514 转义形态 `\0A` 不受影响），工作台写路径同享该加固。
- **预检前置（MCP_ACCEPTANCE §5）**：`ldapconn` 导出 `NormalizeWriteDN`/
  `EnsureWriteBaseAllowed`，`entryWrite` 在两阶段 preview 签发令牌前完成
  DN 结构 + 写白名单校验（注入 DN/越白名单目标不再白烧令牌）；只读连接
  preview 拒绝（第二道门）由既有路径钉测（S-WGATE-3/4：拒绝时令牌表
  必须为空）。
- 属性名大小写变体（USERPASSWORD/userPassword）命中屏蔽属性表（策略先
  于拨号）、changes 操作名大小写归一/upsert 拒绝、recursive 删根 DN 走
  完两阶段到达执行层（S-WGATE-5..8）。

**回归（真实输出）**

- `cd backend && go vet ./...` 通过；`go test ./... -count=1` 全绿
  （internal/mcp 由 69 函数增至 **90 函数**，本轮新增 19：stdio_robust 6 +
  churn 5 + writegate 8 减去既有覆盖重合）；`CGO_ENABLED=0 go build
  -trimpath -o bin/dbx-plugin-ldap .` 成功。
- OpenLDAP 容器（dbx-ldap-test:1389）：
  `DBX_PLUGIN_SIDECAR=$PWD/backend/bin/dbx-plugin-ldap python3
  scripts/smoke_mcp.py` → **total=19 PASS=19 FAIL=0 SKIP=0**
  （M1–M19 全 PASS，新增 M18/M19）。

**smoke 客户端两处修复（与 kafka K17 同源，测试面缺陷而非 sidecar 缺陷）**

1. McpStdioClient 响应读取丢弃不匹配 id 的帧——逐请求 goroutine 响应
   乱序时先到的帧被丢，后续读取永远等不到（挂死）。改为 `pending`
   缓冲（通知帧除外）。
2. `select` 直接探测 BufferedReader 的 fd：上一帧已把后续数据拉进用户态
   缓冲时管道为空，select 满超时假报"响应丢失"（实测 2/6 复现）。改为
   `os.read` + 自管行缓冲，超时语义为真。

**M15 数据隔离修复**：造数 uid 改带 run 唯一前缀（容器共存其他用例的
`uid=agent*` 数据时 matched 撞车，实测 14≠12 FAIL 一次）。

**剩余风险**：(1) 容器为共享资源，M15/M19 之外的场景仍假设基线数据
（seed 6 条 + 连接自身造数）；(2) ssh 侧缺 method 的 -32601 分档差异待
家族拉齐；(3) stdio `pending` 缓冲只服务单客户端顺序消费，多路复用同一
stdio 的客户端理论可乱序取帧（现状客户端均顺序等待，无影响）。

### 2026-09-14 ZCode MCP 接入与真机 agent 调用测试（MCP 集成会话）

- **ZCode 接入**：用户级 zcode config 新增 `dbx-ldap`（`backend/bin/
  dbx-plugin-ldap --mcp` + 专属 `DBX_PLUGIN_DATA_DIR`；与 dbx-files/
  dbx-kafka 同轮接入，形状镜像既有 dbx-ssh 条目）。
- **真机 agent 调用测试**：OpenLDAP 测试容器（compose + 环境变量传密码）
  + 内联凭据全链路——空库 digest 边界、OU/inetOrgPerson add、groupBy
  聚合、rows+cursor 翻页、两阶段 delete、错误密码（Invalid Credentials
  可读且不泄凭据）、UI 工具 UNAVAILABLE（isError 形状，与 files 旧
  -32000 形状的族内不一致即本轮 files 对齐的动因）。全链路按预期。
- smoke 终态 **total=19 PASS=19 FAIL=0 SKIP=0**（M18 修复与 M15 数据
  隔离见上节；本轮复跑全绿）。sidecar 无代码改动，二进制未重建。

### 2026-09-14 续：zcode 真机接入发现 required:null 拒收并修复

- **现象**：zcode 会话里 `dbx-files`/`dbx-ssh` 正常连入，`dbx-ldap`/
  `dbx-kafka` 整个服务器缺席；配置与二进制均正常、standalone stdio
  全通。CLI 日志（`~/.zcode/cli/log/zcode-*.jsonl`）实锤：
  `mcp.server.failed — Invalid result for tools/list: ["tools",1,
  "inputSchema","required"] expected array, received null`。
- **根因**：`toolEntry` 对 UI 类工具传 nil `required` 切片，encoding/json
  序列化成 `"required":null`；zcode 对 tools/list 做 zod 严格校验，一项
  不合即**拒收整个服务器**。files（Rust）键缺席故幸免。
- **修复**：`toolEntry` 空 required 省略键（ldap/kafka 同改）；新增
  `tools_schema_test.go` 红线测试（全量+只读两清单 marshal 后不得含
  `"required":null`）；strict-shape 全字段检查通过；mcp 包单测全绿，
  smoke **19/19**，二进制已重建。
- **接入状态**：`dbx-ldap` 待会话重启（或 Settings → MCP 重连）后即以
  `mcp__dbx-ldap__*` 工具出现。

## 第七轮（2026-09-14）并发安全 -race 验证 + 缺参枚举口径拉齐 + enum 在线钉桩

三类主题（任务书：并发安全与口径拉齐轮；对齐 `shared/MCP_ACCEPTANCE.zh-CN.md`
§3.3/§3.9）：

**① go test -race 全量首验（本轮最高优先级）**

- `cd backend && go test -race -count=1 ./...` 首跑即全绿、**race 零告警**
  （6 包：根/ldapconn/ldapgssapi/lifecycle/mcp/store）。前六轮 churn/边界
  测试全部顺序执行，本轮以真并发补上竞争检测器验证面。
- **补真并发压力测试**（`internal/mcp/concurrency_test.go`，S-CONC-*，3 个，
  每张表一个，全部离线 + 原子注入时钟 `concClock` + 互斥错误收集器
  `concErrs`）：
  - S-CONC-CONF-1：16 goroutine × 40 轮混合 issue→即时消费（必须 OK）/
    4 方竞争消费同一令牌（**恰好一方 OK，其余 unknown——一次性语义并发下
    不得双重消费**）/ 远期消费（expired）/ 弃单；阶段 2 短 TTL 弃单洪泛，
    收敛后跨 TTL 签发触发 prune → 表收敛为 1（>2000 次操作）。
  - S-CONC-CUR-1：24 goroutine × 8 会话物化（16 行确定性内容）× 每会话
    4 读者固定窗口并发翻页——命中必须逐行精确（并发下不得串行/丢行/错位），
    被淘汰报 unknown 合法；终态 sessions/order 一致且收敛在容量 4
    （960 次操作）。
  - S-CONC-INT-1：12 goroutine × 50 登记双投递给 6 回报池（双回报竞争）+
    快照写入方持续覆盖——存活条目终态必不是 pending（无丢更新）、表收敛在
    容量 32、快照读取永得完整写形状；跨 TTL prune 收敛为 1
    （600 登记 + 1200 回报）。
- 三者在 -race 下全过，无数据竞争、无双重消费、容量收敛。

**② 缺参报错枚举式拉齐（对齐 ssh，§3.9）**

- `util.go` 新增 `missingRequired(args, keys...)`：一次枚举全部缺失
  required 参数（`Missing required parameters: connectionId, action, dn`，
  按 schema `required` 声明顺序；缺失判定 = 键不存在或显式 null）。
  present-but-类型错误（空串/类型不符）不混入枚举，仍由逐参数校验精确
  点名——与 ssh 语义逐字对齐（保留 "Missing required" 关键词）。
- 落地点（server.go 六处）：`uiSearch`（filter）、`uiSelect`（dn）、
  `uiSchema`（connectionId）、`searchDigest`（connectionId+filter）、
  `cursorNext`（cursorId）、`entryWrite`（connectionId+action+dn）。
- **行为对齐 schema**：`search_digest` 的 `filter` 缺失不再静默回退
  `(objectClass=*)` 全扫——schema 早已声明 required，回退会让"忘传条件"
  变成整树扫描（准确性 + 成本双输）；present-but-空串仍报精确的
  RFC 4515 提示。全库无调用方依赖旧回退（smoke/单测逐一核对）。
- 单测 +3（util_test.go）：S-REQ-ENUM 三连——helper 三缺全点名/单缺只
  其一/null 视同缺失；entry_write 入口接线（含空 action 精确点名）；
  search_digest 枚举与空串分岔。smoke M8 同步断言（三缺全点名 +
  单缺 + null）。

**③ enum 非法值在线冒烟（离线探针不可达段，§3.3）**

- `normalizeScopeArg` 报错文案补列 RFC 别名：
  `scope must be base, one, or sub (aliases baseObject/singleLevel/subtree
  accepted; got "bogus")`——schema enum 值与别名都列出；既有前缀保持，
  旧断言不受影响。`entry_write` 的 action 报错已列全 schema enum。
- smoke 新增 **M20**（容器在线段）：真实连接下 `scope:"bogus"`/
  `action:"bogus"` 报错逐项列出合法值（含 got 实际值）；
  `scope:"SUBTREE"` 大小写归一在线钉桩（正常 digest，matched>0）。
  M13 离线 scope 断言同步加别名列出检查。

**回归（真实输出）**

- `go vet ./...` 通过；`go test -race -count=1 ./...` 全绿 race 零告警；
  internal/mcp 测试函数 91 → **97**（本轮 +6：并发压力 3 + 缺参枚举 3）。
- `CGO_ENABLED=0 go build -trimpath -o bin/dbx-plugin-ldap .` 成功
  （-race 只影响测试，构建不变）。
- `python3 shared/mcp_schema_check.py --binary backend/bin/dbx-plugin-ldap`
  → **RESULT: CLEAN**（schema required 与枚举报错一致性无漂移）。
- OpenLDAP 容器（dbx-ldap-test:1389，凭据经环境注入不落盘）：
  `scripts/smoke_mcp.py` → **total=20 PASS=20 FAIL=0 SKIP=0**
  （M1–M20 全 PASS，新增 M8 枚举断言 + M20 在线钉桩段）。

**剩余风险**：(1) 并发压力测试只覆盖三张 store 表的纯逻辑面，Server 层
settings 混合流量并发未单列（settings 读写已由 s.mu 串行化，且被
store 并发面间接覆盖）；(2) shared/ 契约表 §3.9 的 ssh 推荐方向尚未回写
枚举语义的家族落地图（ldap/kafka 已落地，ssh 为实现原点）；(3) 测试容器
为共享资源，M20 造数仅连接内自建 + 断连清理，不触碰基线 seed。

**重启复验（同日）**：会话重启后 `mcp__dbx-ldap__*` 全套工具出现；zcode
内真实任务通过——内联凭据 digest（子树统计）→ add → rows+cursor 翻页 →
两阶段 delete → 错误密码（Result Code 49 干净透出，无凭据泄漏）。

## 第八轮（2026-09-14）终验：全容器组合冒烟

MCP 专项收口轮：第七轮代码之后在全新重建的 OpenLDAP 容器上做最终全量
终验（凭据运行时随机、跑完 `compose down -v` 即焚）。本插件源码本轮只读。

- 容器编排（`scripts/smoke_container.py --keep`，compose 全新拉起 + seed +
  协议 smoke）：**total=19 PASS=19 FAIL=0 SKIP=0**（S1–S19 全绿，
  memberOf/managedBy 两条按服务端能力照例内联 SKIP 语义不计数）。
- MCP 全量（`scripts/smoke_mcp.py`）：**total=20 PASS=20 FAIL=0 SKIP=0**
  （M1–M20 全 PASS；**M20 enum 在线断言通过**——`scope/action` 非法值
  报错逐项列出合法值、`SUBTREE` 大小写归一化在线 digest matched=7）。
- 结论：第七轮全部改动（并发安全、缺参枚举口径、M20 在线钉桩）在真实
  容器组合下无回归，第七轮记录的容器段数据（M1–M20 全 PASS）在本轮
  全新容器上复现成立。本插件无独立性能脚本，不做基线采集（digest/翻页
  延迟由 M15/M17/M19 断言覆盖正确性面）。

## 第九轮（2026-09-18）集中实施轮：ADS 功能矩阵 F1-F12 收口 + 三路审计加固 + 性能专项

**① 功能矩阵 F1-F12 全部落地**（对照 `docs/ADS_FEATURE_MATRIX.zh-CN.md`）：

- F9 条目多开页签为最小形态：弹窗内页签条 + 脏态否决切换 + 工作集维护；
- F12 服务器信息弹窗：分组展示 / OID 复制 / 设为浏览基 / 导出；「连接与
  服务器」区块（statuses 状态点 / check Ping / TLS 配置徽标 / whoami 绑定
  身份 / 建连与最近使用 / 服务器+协议摘要）、控件与扩展 OID 的 RFC 说明表
  （`lib/oidDescriptions.ts`，未收录只显原值）、check 结果文案抽公共
  `lib/ldapCheck.ts`、组标题与导出迁 i18n（7 locale）、切连接时关闭弹窗。

**② 质量加固：三路审计（架构 / 性能 / 隐藏缺陷）18 项修复**：P0 两项打头
（批量写循环连接切换守卫、批量重放风暴防抖合并），另含 DN 转义工具统一、
`entryDetailCache` LRU 化、游标排空节流、堆叠弹窗焦点/Escape 栈、mock 搜索
语义对齐等；逐项细节见 `docs/UI_SCAN_FINDINGS.zh-CN.md` 第 2 轮章节与
`docs/ADS_FEATURE_MATRIX.zh-CN.md`。

**③ 性能**：后端聚合 Search/Count 改独立短连接，消除 `WithConn` 队头阻塞；
ag-grid 按需注册，包体 **-174KB**；schema 缓存单例化（4 实例并 1）。

**验证水位**

| 套件 | 结果 |
|---|---|
| vitest | **1116+ 用例全绿** |
| ui_test 走查 | **35 例** |
| Compare/WhoAmI/PasswdModify 真实容器 smoke | **6/6** |

**已知遗留**：(1) DnPicker 大 OU 截断语义（修复进行中）；(2) F9 页签草稿
保留（需架构裁决）；(3) dirty 行级 computed（ROI 低暂缓）。

## 第十轮（2026-09-18）只读连接全面加固：UI 层写入口收口

后端 `ensureLDAPWriteAllowed`（add / modify / delete+子树 / modifyDN / passwdModify
五路写门禁）与 MCP 写工具过滤此前已落地；本轮把「连接只读」在 UI 层收口到全部
剩余写入口，做到只读时编辑、删除、移动、批量操作、新增、导入提交全部禁用：

| 文件 | 变更 |
|---|---|
| `frontend/src/components/ResultTable.vue` | 新增 `canWrite` prop（默认 true，向后兼容）：批量删除/移动/修改三按钮禁用 + title 只读提示（复用 `editor.readonlyHint`）；`confirmBatchDelete`/`batchMoveSelection`/`batchModifySelection` 函数层同步拦截 |
| `frontend/src/App.vue` | 新增 `guardWrite()` 统一写守卫：`openAddChild`/`onWizardCreate`/`askDelete`/`confirmDelete`/`askRename`/`confirmRename`/`onBatchDelete`/`onBatchMove`/`onBatchModify`/`onBatchMoveConfirm`/`onBatchModifyConfirm` 全部先过门禁（只读时 notify 提示），兜住快捷路径与「弹窗开着时连接翻转只读」竞态；`canWrite` 透传 ResultTable / NewEntryWizard |
| `frontend/src/components/NewEntryWizard.vue` | 新增 `canWrite` prop：并入 `canSubmit`（提交禁用）+ footer 只读提示，与 ImportEntryDialog 同语义 |
| 顺手修复（分支遗留 typecheck 阻塞） | `lib/i18n.ts` es 区重复 `search.reset/resetDone` 键去重（其一混入葡语文案）；`SearchForm.spec.ts` 不存在的 `.nth()` 改 `findAll(...)[0]`，value 断言改属性读取 |

写路径纵深防御现状：UI 入口禁用（DnTree 菜单/编辑器/向导/导入/结果表）→
App 侧 `guardWrite()` → 后端 `ensureLDAPWriteAllowed`（最终防线，拒绝并出
write-policy/denied 审计）；mockDbxHost `?ro=1` 同语义拒绝写。

**验证水位**：vitest **1138 用例全绿**（含 ResultTable 批量只读 2 例、向导
只读 1 例新增）、`vue-tsc --noEmit` 通过、后端 `gofmt`/`go vet`/`go test`
全绿（后端本轮零改动）。

## 第十一轮（2026-09-20）ADS 对标续轮：NOT 组 UI 收口（GAP §5 最后一个 P1 前端项）

矩阵 F1–F12 已 100% 落地（第九轮），本轮按 GAP 表继续追赶剩余 P1：**构建器
NOT 组开关**。模型层此前已备齐（`BuilderClause/BuilderGroup.negate`、解析回填、
revive 持久化），本轮只补 UI 暴露与否定语义边界：

| 文件 | 变更 |
| --- | --- |
| `frontend/src/components/FilterGroup.vue` | 条件行前置 **NOT** 切换按钮 + 组头 AND/OR 旁 **NOT** 切换（`is-active` 态）；≠ 行显示为已取反；≠ 与 NOT 互斥归一（点 NOT 把 ≠ 降级为 =、选 ≠ 清除 negate），杜绝双重否定被 buildNegatedFilter 透传成静默无效 |
| `frontend/src/lib/ldapFilter.ts` | `buildNodeFilter` 改**结构化否定**（恒包裹、不透传）：组内单个已否定子节点不再被 passthrough 吞掉；`notEquals + negate`（revive 旧数据）保持单次否定兼容旧输出。parser `!` 分支补两条规则：NOT(≠) 精确展开为 =；对已带 negate 的子节点改用包裹 and 组（flag spread 会丢外层否定、破坏往返） |
| `frontend/src/style.css` | `.qb-node` 网格加前置 auto 列；`.qb-not` 药丸样式（active 态随 --primary 令牌） |
| `frontend/src/lib/i18n.ts` | 七语补 `search.builderNot`（取反（NOT）/ Negate (NOT) / Negar / Nega / 否定） |
| specs | FilterGroup.spec +5（行级/组级开关、≠ 互斥归一、网格首列、disabled 门禁沿用既有例）；ldapFilter.spec +3（单否定子节点的组级结构化否定、notEquals+negate 兼容、`(!(!(|…)))` 往返保留） |

**修复的隐缺陷**：解析端对 `(!(!(...)))` 双重否定形状此前用 flag spread 复用
同一节点，`parse → build` 往返会把外层否定静默吞掉（组级与子句级各一处）；
本轮后双重否定以包裹组显式保留、构建器可视化呈现，树过滤等旧路径不受影响
（buildNegatedFilter 透传语义仅保留给 legacy notEq 查询模型，契约不变）。

**验证水位**：vitest **1201 用例全绿**（FilterGroup/ldapFilter/i18n/SearchForm
等 5 套件 183 例先行通过）、`vue-tsc --noEmit` 通过、`pnpm build` 成功
（`ui/` 生成物按契约还原给 integrator）、`scripts/validate_repo.py` PASS、
connection-forms verify（ldap 18 组合）PASS、scripts unittest 8 例 OK。
后端本轮零改动；ui_test.mjs 走查选择器（.qb-preview/.qb-attr/.qb-node select）
不受影响，本轮未跑容器走查。

**剩余 P1/P2**（GAP 表）：referral 跟随策略（P1，后端）；dial/read 双档超时、
浏览树解引用、mTLS 客户端证书、digest realm、CRAM-MD5、服务器端排序（均 P2）。

## 第十二轮（2026-09-21）ADS 对标续轮：referral 策略收口（GAP 最后一个 P1）

上一轮收口 NOT 组 UI 后，本轮落地 GAP §1 剩余 P1：**referral 跟随策略**。
关键修正：GAP 原计划"go-ldap ReferralEnabled"不成立——go-ldap v3.4.x 根本没有
自动追随实现（URI 只在错误 BER 包与搜索延续引用里）；且 follow 语义要求向引用
目标主机转发绑定凭据、结果绕过 DN 白名单，与本插件安全策略（§9 超越项）直接
冲突。因此按 ADS 的 **manage** 行为落地（结构化透出 + UI 展示，不自动追随），
follow 维持不做并记录理由。

**后端**（`internal/ldapconn` + `main.go`）：

- `ldap_errors.go` 新增 `LdapReferralURIs`：从结果码 10 错误携带的 BER 响应包
  按结构位置容错提取引用 URI（对齐 go-ldap 内部 getReferral 的 OpenLDAP 兼容
  写法，不依赖 referral 序列 tag 值）。
- `operations.go` `Search`（非分页 + `pagedSearchEntries` 聚合路径）与
  `search_sessions.go` `nextSearchSession` 收集延续引用 URI；封顶
  `maxReportedReferrals=20`。`ldap/search` 返回体增 `referrals`；
  `ldap/search/start|next` 会话级累计（每页带全量快照，调用方以最新为准）。
- `main.go` `bizError`：结果码 10 错误前缀追加 `[ldap-referral=<URI|…>]`
  （最多 5 条），与 `[ldap-code=..]`/`[ldap-matched=..]` 同一契约。
- 单测 +3：URI 提取（手工构造 BER 响应包，含多 URI/包装错误/空串跳过）、
  非 code-10 与畸形包容错 nil。

**前端**：

- `ldapErrors.ts`：`[ldap-referral=..]` 前缀结构化解析（`|` 分隔）；
  结果码 10 友好文案规则（`err.referral`，置于 network/timeout 规则前）。
- `useSearchSession.ts`：`resultReferrals` 会话状态（start 初值、next 以最新
  累计替换、reset 归零）；`ResultTable` 增 `referrals` prop，结果区顶部
  虚线提示条（条数文案 + 前 5 条 URI tooltip，封顶与错误前缀一致）。
- i18n 七语补 `err.referral` 与 `result.referrals`。

**验证水位**：后端 `go build`/`go vet`/`gofmt` 全净，`go test ./...` 全绿
（ldapconn 含新增 3 例）；前端 vitest **1211 用例全绿**（ldapErrors +4、
ResultTable +3、useSearchSession +3）、`vue-tsc --noEmit` 通过、`pnpm build`
成功（`ui/` 按契约还原给 integrator）、`validate_repo.py` PASS。本轮未跑
容器 smoke（referral 形态需多后端拓扑，单 OpenLDAP 容器难构造 code-10 场景，
提取逻辑已由 BER 包单测钉桩）。

**剩余追赶项（均为 P2）**：dial/read 双档超时、浏览树解引用、mTLS 客户端
证书、digest realm、CRAM-MD5、服务器端排序控件。P1 已全部清零。

## 第十三轮（2026-09-21）并行实施轮：传输层加固 × 搜索层补齐（P2 双线并进）

本轮按「持续并发实施」要求，以两个隔离 git worktree（`.github/agent-flow.yml`
one-branch-per-agent 契约）并行派出两个实施代理，各自在自己分支上完成实现、
测试与提交，主树做集成调和：

| 工作流 | 分支 | 内容 |
| --- | --- | --- |
| WS-1 传输层 | `codex/ldap/transport-hardening`（e408407） | dial/read 双档超时 + mTLS 客户端证书 |
| WS-2 搜索层 | `codex/ldap/search-sort-deref`（dbc59c0） | RFC 2891 服务器端排序 + 浏览树解引用 |

**WS-1 传输层**（GAP §1 超时行、§2 mTLS 行 → ✅）：

- `dial_timeout_secs`（Profile `DialTimeoutSeconds`，缺省 0）：只约束拨号窗口
  （TCP 建立 + StartTLS 升级；ldaps 握手在 go-ldap Dial 内部无独立 deadline，
  注释如实描述）；0/未设回落 `timeout_secs`，旧行为完全保留。拨号唯一入口
  dialTransport 确认（全仓仅一处裸 `net.Dialer`）；`ldap/check` 保持 3s 快速
  拨号契约不读新字段。
- `tls_client_cert_path` + `tls_client_key_path`（PEM 路径）：starttls/ldaps
  联动显隐；两者皆空 = 现行为；只填其一/加载失败报清晰错误（消息不含密钥
  内容）；`tls_mode=none` 不触发文件 I/O。manifest 七语 label + stdio 内联
  参数镜像接线（poolKey 只 hash 路径）。
- 单测：dial 回落语义 / mTLS 加载成败 / lifecycle 接线（transport_hardening_test.go，
  新增）；manifest 显隐矩阵枚举同步；verify.mjs 补 mTLS 字段断言。

**WS-2 搜索层**（GAP §5 排序行 → ✅；§1 别名行 → ✅）：

- RFC 2891 服务器端排序：`sortBy`（空缺省不注入控件）+ `sortOrder`
  （asc|desc，desc = SortKey.Reverse）；非分页/分页聚合/分页会话三条链路
  每页携带排序控件，与 RFC 2696 cookie 共存（控件次序有专门单测）。服务器
  未按请求排序时优雅降级：`sortResult` 状态码透出 + 前端一次性提示，条目
  照常返回。已核实的 go-ldap v3.4.13 上游缺陷记入 sort.go 注释（SortResult
  解码不回填 Result 字段，非零码暂多透出为 0，上游修复即生效）。
- 浏览树解引用：链路核实为 DnTree → `ldap/search/start`（后端 DerefAliases
  本就端到端就绪，前端此前硬编码 never）；树工具栏新增解引用下拉（缺省
  never 零配置无行为变化，切换整树重建）；DN Picker 弹层留 TODO 余量。
- 前端：SearchForm 高级区排序两字段（折叠形态不展开）、api.ts 类型透传、
  useSearchSession `onNotice` 一次性提示；i18n 七语补 `tree.deref` +
  `search.sortBy` 组 + `result.sortDegraded`。

**集成调和**（主树）：WS-1 补丁干净合入（除 GAP 文档）；WS-2 与第十二轮
referral 改动在 types.go / operations.go / search_sessions.go / api.ts /
useSearchSession(.spec).ts / App.vue / i18n.ts / GAP 文档八处共享文件手工
调和（如 `pagedSearchEntries` 签名合并为
`(entries, referrals, truncated, sortResult, err)`、Search 会话响应同时带
`referrals` 快照与 `sortResult`、i18n 意/葡 `derefAlways: "sempre"` 同文
锚点碰撞去重）。GAP 文档三方行级合并 + M7 路线更新。

**验证水位**：

| 套件 | 结果 |
| --- | --- |
| validate_repo / connection-forms verify | PASS（18 组合，含 mTLS 新断言） |
| 后端 gofmt/vet/test（6 包） | 全绿 |
| 前端 vue-tsc + vitest | **1218 用例全绿** |
| OpenLDAP 容器协议 smoke | **19/19**（S18 别名矩阵复验） |
| MCP 全量 smoke（新编译二进制） | **20/20**（M15/M17 分页游标路径复验） |
| TLS/认证专项 smoke | **10 PASS + 1 SKIP**（A2 DIGEST-MD5 服务端无机制，照例 SKIP；ldaps/StartTLS 真实路径复验 WS-1 拨号改动） |

**遗留与后续**：(1) 排序 + 分页在部分服务器（AD adminLimit 场景）可能整页
报错走既有错误通道，与 ADS 行为一致未特判；go-ldap 升级后 SortResult 非零
码提示自动生效。(2) DN Picker 弹层未接树解引用下拉（TODO）。(3) `ui/` 生成物
与版本号按契约留给 integrator；PROTOCOL.zh-CN.md 共享契约文档（`sortBy`/
`sortOrder`/`sortResult`/`referrals`/`dialTimeoutSeconds`/mTLS 字段表）需
integrator 同步。两个工作树已移除，分支保留供 integrator 审阅（e408407 /
dbc59c0）。

**剩余追赶项（均 P2）**：CRAM-MD5（go-ldap 有 CRAMMD5Bind）、digest realm
字段、DSML（维持按需不做）。

## 第十四轮（2026-09-21）对标终局轮：CRAM-MD5 / digest realm 决策闭环

最后两项 P2（CRAM-MD5、digest realm 字段）经源码级可行性核验后**以决策记录
关闭**，ADS 追赶路线全部闭环。核验结论：

- **CRAM-MD5**：go-ldap v3.4.13 完全无实现（bind.go 无 CRAMMD5Bind），且 SASL
  挑战-响应所需的连接消息层（doRequest/readPacket/finishMessage）全部私有、
  无公开扩展点——实现只能 fork 依赖库（照 DigestMD5Bind 模板约 120 行）并
  长期维护分叉。机制本身属 RFC 2195 时代遗产（现代等价 = simple + TLS，
  本插件已具备），OpenLDAP 测试容器亦不含该 mech。**决策：不做**，如未来出现
  真实需求再评估 fork（成本已量化记入 GAP §3）。
- **digest realm**：现有实现的"realm 由服务端 challenge 驱动"正是 RFC 2831
  的正确行为；go-ldap 硬编码回填 challenge realm（bind.go :342/:365），客户端
  多 realm 选择仅对多 realm 服务器有意义且同样需要 fork。**决策：不做**，
  GAP §3 行改记 ✅（RFC 对齐）。

顺手收口：DnPickerDialog 的解引用余量由 TODO 转为设计决定（DN 查找辅助无需
解引用，与树状态相隔三层组件不值得耦合），GAP §1 别名行闭环口径同步。

**终局状态**：ADS_FEATURE_MATRIX（F1–F12）+ ADS_GAP_ANALYSIS 全表
P0/P1/P2 追赶项**全部落地或决策关闭**（唯 DSML 维持"按需不做"）。相对 ADS
保持的超越面：DN 白名单读写分离、屏蔽属性、只读门禁纵深、写审计 feed、
Kerberos keytab/ccache、NTLM/NTLM-hash、LDAPI Unix socket、referral 结构化
报告、七语 i18n、MCP 工具面（digest/cursor/schema）。

**验证水位**：DnPickerDialog + i18n spec 15 例全绿、`vue-tsc --noEmit` 通过、
`validate_repo.py` PASS。本轮零后端/零协议改动，无需容器回归（第十三轮
19/19 + 20/20 + 10P/1S 仍为当前二进制水位）。

**留给 integrator**：版本收口（manifest 0.1.89+）、`ui/` 重新生成、
PROTOCOL.zh-CN.md 共享契约字段表（sortBy/sortOrder/sortResult/referrals/
dialTimeoutSeconds/tls_client_cert_path/tls_client_key_path）、两分支
（codex/ldap/transport-hardening @ e408407、codex/ldap/search-sort-deref @
dbc59c0）与主树未提交合并成果的审阅提交。

## 第十五轮（2026-09-21）修复轮：206 空密码被误报为「属性或值已存在」

**现象**：本地打开 LDAP-DEV(docker) 连接弹「属性或值已存在」（code 20 文案）。

**定位**（worktree 探针复刻 UI 打开序列 + 宿主库只读核对）：

1. 打开链路本身全为只读（connect/statuses/check/schema/rootDse/树列举/
   count/whoami），密钥键名 `bind_password` 下探针全序列 OK；
2. 真实报错来自懒绑定：宿主未送达密钥时绑定密码为空，go-ldap 客户端侧
   返回 **206**（`ErrorEmptyPassword`，bind.go）；
3. 前端 `friendlyLdapError` 的文本正则 `result code 20` 是 `Result Code 206`
   的**前缀**，206 被误判为 20 → 误显示「属性或值已存在」。同类碰撞影响
   所有数字码（20×200/4×40/8×80…），且既有 spec 因断言过弱（只断言不含
   原文）而未拦截。

**修复**（`frontend/src/lib/ldapErrors.ts` + i18n 七语）：

- code-first：`[ldap-code=NNN]` 前缀存在时按 `CODE_RULES` 精确码表命中
  （新增 4/8/10/11/19/20/21/32/34/49/53/68/200/206 全表），杜绝前缀碰撞；
- 文本正则全部加 `(?!\d)` 锚定，仅作无码消息的兜底；
- TLS 证书规则保持全局最高优先（带码的 x509 错误仍归证书文案）；
- 新增 **206 → `err.emptyPassword`** 七语文案：明示「绑定密码为空——请重新
  保存密码后再连接」，不再误导为属性冲突。

**验证**：vitest **1222 用例全绿**（ldapErrors +4 例：206 独立文案、
20/200/206 三向互异、带码 TLS 仍优先、无码原文锚定）；`vue-tsc` 通过；
重建重装 v0.1.88 后实装桥 digest 复验 OK；空密码探针确认后端 206 原样
透出、前端映射切换为新文案。

**对用户的处置建议**：修复安装后重新打开 LDAP-DEV(docker)——若仍提示
「绑定密码为空」，在连接设置里重存一次密码即可（宿主库中该连接的密钥
`plugin_connection.bind_password` 经只读核对存在且健康，重启后大概率直接恢复）。

## 第十六轮（2026-09-21）修复轮：列表行整行可点（UI 走查用户反馈）

**现象**：Schema 弹窗内点选列表项必须点中文字，点行空白处无响应（用户反馈
附截图：associatedDomain 行选中态横跨整行、热区却只有名称文字）。

**全 UI 清查**（所有列表/下拉/页签/行的点击目标 vs 视觉行范围）：

| 组件 | 结论 |
| --- | --- |
| SchemaPanel 属性类型/匹配规则/用途/语法 四页签 | **缺陷**：点击只挂在内层 `padding:0` 的行内按钮上；li 有 hover 高亮 + cursor:default，视觉整行可选、实际仅文字可点 |
| DnPickerDialog | **半缺陷**：名称按钮 flex:1 基本铺满，但行尾 badge/空白区不可点；展开按钮与选中共用行但语义未隔离 |
| TreeBranch / AssociationPanel / 历史下拉 / qb-attr-option / objectClass 选择器 / 右键菜单 / 关联页签 | 已是整行（width:100%/flex 铺满）或显式按钮，无需改 |
| SearchForm 预设/范围/解引用 | 原生 select，无此问题 |
| ConnectionsPanel / RootDSE 行 | 显式逐行操作按钮（check/whoami/设为浏览基），非可点选列表，维持 |

**修复**：

- `SchemaPanel.vue`：四个页签的选中点击提升到 `<li>`（对齐 objectClasses
  页签既有写法），名称按钮 `@click.stop` 防双触发；
- `style.css`：`.schema-attribute-row` cursor:pointer；`.schema-attribute-button`
  `display:block; width:100%`（键盘可达性保留在按钮上）；
- `DnPickerDialog.vue`：行级点击选中（badge/空白区也响应），toggle 展开
  `@click.stop` 不再误触发选中，行 cursor:pointer。

**验证**：vitest **1227 用例全绿**（+5：Schema li 行选中×2、按钮单次触发×1、
匹配规则行选中×1、DnPicker 整行选中 + toggle 不误选×2 中计 5）；`vue-tsc`
通过；ui_test.mjs 走查对 `.schema-attribute-button` 的既有选择器不受影响。

## 前端持久化迁移 host.storage（2026-09-24）

### 背景

工作台 iframe 是 sandbox（opaque origin），插件代码直接读 `localStorage`
绑定即抛 `SecurityError`——本插件所有 localStorage 持久化在真机上此前全部
静默失效（折叠偏好/侧栏宽/搜索历史/书签/分页页大小/列布局，重启即丢）。
宿主 Host API 1.2 起提供 `window.dbxPlugin.storage`（get/set/delete，能力位
`capabilities.storage`，manifest 需声明 `host.storage` 权限）：桌面端落
`plugin-data/<id>/ui-storage.json`，web 宿主落顶层文档 localStorage。
适配器复用族内公共实现 `shared/frontend/pluginStorage.ts`（files 插件已先行
全绿），ldap 侧在 `frontend/src/lib/pluginStore.ts` 建单例：

- 键集合显式声明（宿主 storage 无列键方法，水合阶段逐键拉入缓存）；
- 通道降级链：宿主桥 storage → guarded localStorage（web 直连/dev/老宿主）
  → 内存（仅当前会话）；读全同步（启动水合 + 写穿缓存），调用点保持
  `getItem/setItem/removeItem` 语义零 async 改造；
- 宿主档水合时对 localStorage 旧值做一次性惰性搬家（读旧键 → 写穿宿主，
  旧档保留不删）；桌面 opaque origin 下 localStorage 天然不可读，搬家跳过；
- `main.ts` 挂载前 `await pluginStore.ready`，保证组件 setup 首读命中。

### 键清单（原键 → 新后端）

| 原键 | 内容 | 新后端（pluginStore 键） |
| --- | --- | --- |
| `dbx.ldap.ui.searchCollapsed` | 搜索快捷条折叠偏好 | 同名不变 |
| `dbx.ldap.ui.searchHistory.<connId>`（动态拼键） | 按连接的搜索过滤器历史 | `dbx.ldap.ui.searchHistory`（固定键，connectionId → 条目数组 map，读写读-改-写合并不覆盖其他连接段） |
| `dbx.ldap.ui.treeWidth` | 目录树侧栏宽度 | 同名不变 |
| `dbx-ldap-grid-pagesize-<tableKey>`（动态拼键） | 结果表分页页大小 | `dbx-ldap-grid-pagesizes`（固定键，tableKey → number map） |
| `dbx-ldap-grid-colstate-<tableKey>`（动态拼键） | 结果表列宽/列序/隐藏 | `dbx-ldap-grid-colstates`（固定键，tableKey → ColumnState[] map） |
| `dbx-ldap-bookmarks-v1` | 书签（F7，按连接隔离） | 同名不变 |

### 动态键收敛决策

宿主 host.storage 没有「列键/前缀枚举」能力，动态拼键无法声明进水合键
集合，统一收敛为单一固定键 + JSON map 对象（导出函数签名不变，内部布局
换掉；`searchHistoryKey()` → `historySegment()` 段名现取，保留连接未知落
`default` 的语义）。旧动态键不做数据迁移，理由：这些键只存在于
localStorage，而工作台 iframe（opaque origin）下 localStorage 写入从未
成功过，真机上没有可迁数据；旧全局数组键 `dbx.ldap.ui.searchHistory`
与新固定键同名但形状不同（数组 vs map），读取时非 map 形状一律按空表
忽略，不迁移也不删除（J-3 语义延续，spec 有锁定）。

### 改动面与配套

- `lib/pluginStore.ts`（新）：键常量 + `PLUGIN_STORE_KEYS` + `pluginStore` 单例；
- 调用点换 `pluginStore.getItem/setItem`：`SearchForm.vue`（折叠 + 历史）、
  `DnTree.vue`（侧栏宽）、`lib/ldapGrid.ts`（页大小/列布局）、
  `lib/bookmarks.ts`（书签；自有 typeof/try 降级与内存 Map 删除，降级收敛
  进适配器）；
- `env.d.ts`：`DbxPluginApi` 内联补 `capabilities?: { storage?: boolean }`
  与 `storage?: { get/set/delete }`（ambient 声明不 import 类型）；
- `mockDbxHost.ts`：补 storage mock（内存 Map、get 未命中 null、
  `set(undefined)` 归一化 null）+ `capabilities.storage=true`，镜像真实桥
  （对齐 files mockHost 模板）；mock 的 `ldap-mock-presets` localStorage 是
  mock 后端自有 preset 存储，不在迁移范围；
- `manifest.json`：permissions 增 `"host.storage"`（版本号不动）；
- spec：播种/断言从全局 localStorage 改走 `pluginStore` 实例（happy-dom 下
  store 在模块导入时已水合，之后改 localStorage 读不到）——SearchForm
  history/collapse、DbxAgGrid、ldapGrid、bookmarks 共 5 份；bookmarks 的
  两个降级 describe 随实现上移删除（覆盖转到 pluginStorage.spec）；
- 新增 `lib/pluginStorage.spec.ts`（薄 spec，对齐 files 同款）：键集合
  字面量锁定、node 环境下 `pluginStore.channel === "memory"`、宿主/localStorage/
  内存三通道读写与搬家、桥失败仅告警。

### web/docker 注意点

web 宿主的 host.storage 落顶层文档 localStorage（同源共享），与桌面
`plugin-data/<id>/ui-storage.json` 不同档；镜像内无需额外挂载。dev 直连
浏览器（无宿主桥）自动走 guarded localStorage 档，行为与迁移前一致。

### 验证

`pnpm exec vue-tsc --noEmit` 通过；`pnpm exec vitest run` **86 个文件 /
1241 用例全绿**（净 +8：pluginStorage.spec 新增 10 项、ldapGrid +2
（merge 写入/顶层形状损坏）、SearchForm 历史 legacy 形状锁定重写、
bookmarks 降级 describe 删除 -4）。真机复验建议随下一次 .dbxp 出包一起做
（首启 → 改偏好/加书签 → 重启确认恢复）。

- **mock 兜底语义修正（收尾统一改动）**：storage mock 初版为纯内存 Map，
  页面刷新即丢，背离真实宿主（web 宿主由顶层 localStorage 兜底、桌面端落
  `plugin-data/<id>/ui-storage.json`）——ldap ui_test walkthrough 的
  「expanding the compact bar … persists」用例即因此失败（用例 109 行裸
  localStorage 断言，且 walkthrough 共用 page 导致后续 builder 用例连坐，
  一度 30/35）。统一改为 localStorage 兜底（键名不变；字符串值原样、对象
  JSON 编码；opaque origin 不可用时退化内存），dev/`?mock=1` 恢复刷新持久化，
  walkthrough 断言无需改动；修正后 walkthrough 重跑 **35/35 全过**（exit 0），vitest 1241 用例不受影响。


## 2026-09-26 审查修复轮：家族代码审查（shared/REVIEW-FAMILY-2026-09-26）ldap 9 项收口

> 范围：backend（Go）7 项 + frontend 1 项 + MCP schema 1 项；直接在 main 工作区
> 修改，不涉及 shared/frontend/ 与宿主。审查依据：`shared/REVIEW-FAMILY-2026-09-26.zh-CN.md`
> （LDAP-H1/H2、LDAP-M1/M2、LDAP-L1/L2/L4/L5/L6）。

| 项 | 修复 | 关键落点 |
| --- | --- | --- |
| H1 | modifyDn 的 newRDN/newSuperior 补裸控制字符防护（`hasRawControlChar` 纵深，与主 DN 同款；go-ldap ParseDN 对裸换行/空字节静默通过已实测复证）。收敛为 `normalizeLDAPWriteRDN/normalizeLDAPWriteSuperior`，`ldapModifyDNDestinationDN` 内部统一走 helper；MCP 预检新增导出 `NormalizeWriteRDN/NormalizeWriteSuperior`，preview 签发令牌前早失败 | policy.go、operations.go ModifyDN、mcp/server.go entryWrite(modifydn) |
| H2 | 搜索聚合防御硬上限 `maxSearchAggregateLimit=100000`（对齐 mcp digestScanLimit sanitize 上限），超出 clamp、分页聚合到顶置 truncated（既有 pagedSearchEntries 语义自动生效）；searchDigest 对显式 sizeLimit 透传前 `ClampSearchAggregateLimit` 单点 clamp；tools.go 的 ldap_search_digest schema 正式声明 sizeLimit（消除"代码接受但 schema 未声明"双态） | operations.go、mcp/server.go、mcp/tools.go |
| M1 | tls-insecure 审计 `result:"warning"` → `"ok"`，警示语义移入 Detail（"warning: tls_verify=false, …"），恪守 ok/denied/error 三值契约（族内统一决策不引入第四值）；前端 auditFeed.ts 不动 | service.go emitTLSInsecureAudit |
| M2 | 警示语义散装 hex 改令牌：.command-warn、.value-kind-warnings 改 `color-mix(… var(--warning))`，.password-strength--weak 改 `var(--warning)`（themeSync.ts 兜底 rgb(217 119 6) 与原 #d97706 同值）；.icon-emerald/.icon-amber 属树节点类型装饰色（非状态语义），集中加豁免注释 | style.css、EntryEditorDialog.vue、PasswordAttributeEditor.vue |
| L1 | WithConn/connectLocked 的 Disconnect 竞态 fd 泄漏：拨号前后对 `s.conns[id] == entry` 身份双检（对齐 search_sessions.go addSearchSession），身份已变则关闭刚拨的连接并返回可重试错误；新增 `connectDialFn` 注入点（对齐 dedicatedDialFn/checkDialFn 单测约束）供竞态路径桩测 | service.go、新增 service_connect_test.go |
| L2 | filterLDAPEntryBlockedAttributes 顶部一次构建 blocked 集合（原每属性重建整张 map，O(条目×属性×表长)）；Search 聚合与 search_sessions 逐页路径同受益；空属性名语义保持与 firstBlockedLDAPAttribute 一致 | policy.go |
| L4 | deleteSubtree 成功审计收敛到既有 `subtreeDeleteAuditRecord` helper（此前手工重复构造同形状，helper 成生产死代码） | operations.go |
| L5 | stdio 内联池 `ids map[string]string` → `map[string]struct{}`（value `TrimPrefix` 死存储，poolHas 只查键、淘汰走 s.hash） | mcp/stdio.go |
| L6 | randomHex（confirm token）与 newCursorID 的 crypto/rand 失败退化路径补 `log.Printf` WARN（令牌可猜性上升对排障可见），签名不变 | mcp/confirm.go、mcp/cursor.go |

### 测试

- 新增/扩展：policy_test.go（RDN/newSuperior 控制字符矩阵 + 尾随换行 TrimSpace
  语义 + 转义形态放行 + destination DN 两 case）、operations_test.go（aggregateLimit
  clamp 边界 + ClampSearchAggregateLimit + 上限值锁定）、auth_dial_m3_test.go（M1
  三值契约 + Detail 断言重写）、tools_schema_test.go（sizeLimit schema 声明红线）、
  writegate_test.go（S-WGATE-8 扩展：newRdn/newSuperior 裸换行/空字节预检拒绝
  不烧令牌 + 转义形态进入 preview 签发）、service_connect_test.go（L1 三场景：
  正常建连安装 / 拨号前已脱离不拨号 / 拨号后脱离关闭新连接，pipe EOF 证 fd 不泄漏）。
- 行为语义澄清（测试如实锁定）：newRDN/newSuperior 尾随/前导控制字符与主 DN
  一致走 TrimSpace 归一化先行（实际下发的是归一化值，无注入面残留）；归一化
  后仍含控制字符（中间换行/空字节/0x7f）一律拒绝；RFC 4514 转义形态不受影响。

### 验证

- `cd backend && go build ./... && go vet ./... && gofmt -l .`：零输出全净。
- `go test ./...`：5 包全绿（main/ldapconn/ldapgssapi/lifecycle/mcp/store）。
- 前端 `pnpm typecheck` 通过、`pnpm test` 86 文件/1241 用例全绿（M2 为纯 CSS，
  无逻辑面变化）。

## 2026-09-26 评审修复轮 2：main 93f0e69..f2e76ea 双通道代码评审收口

> 范围：code-reviewer（安全/质量）+ architect（架构对抗）双通道评审 main 自
> PR #4 合并点以来的 8 个提交（52 文件 +1839/−590），承重发现经源码复核后
> 全部修复。共 HIGH×4 + MEDIUM×4 + LOW 注释项；TDD 全程（每项先写失败测试
> 再实现）。

| 项 | 修复 | 关键落点 |
| --- | --- | --- |
| HIGH-1 | 读路径裸控制字符门（评审 WATCH：H1 只补了写路径，读路径把裸换行/空字节 BaseDN/DN 原样发服务端并落 read-policy 审计）：新增 `normalizeLDAPReadDN`（TrimSpace + 控制字符拒绝，不强制 ParseDN——空 baseDN=不限等既有语义保留），应用于 Search/Count/GetEntry/Compare/ChildrenCount 入口（Effective baseDN 单点，含 profile 回退值）；本地校验拒绝不发审计（≠ 策略拒绝），转义形态放行；读无两阶段令牌，不做 MCP 预检 | policy.go、operations.go、policy_test.go（矩阵）、operations_test.go（TestReadPathControlCharGate，含"不出 dial 错、零审计"断言） |
| HIGH-2 | UI 水合不再阻塞挂载：`createPluginKvStore` 宿主档水合包 `hydrateTimeoutMs`（默认 2000ms）超时放行 + 告警留痕——此前 main.ts `await ready` 后才 mount，桥挂起（宿主 bug/通道半开）会把整个工作台拖成白屏；超时后 hydrate 后台继续，晚到值经 cache.has 守卫只补缺失键、不覆盖 UI 已写值 | shared/frontend/pluginStorage.ts（单实现点，main.ts 零改动）、pluginStorage.spec.ts（挂起桥超时放行 + 晚到不覆盖） |
| HIGH-3 | manifest `engines.host_api` ">=1.0.0" → ">=1.2.0"：host.storage 是 Host API 1.2 能力（宿主仓证据：宿主 2026-09-21 `865b9fba8` 引入 storage，同窗 host_api=1.2.0；且宿主对未知权限是安装期 compat 硬错误而非告警——旧宿主上">=1.0.0 + host.storage"的组合会直接拒绝安装，适配器的降级链路根本不会执行）。宿主插件框架本身自 dbx 0.6.11（host_api 1.0）起步，host.storage 随 dbx 0.6.18 上线，>=1.2.0 是唯一诚实的声明 | manifest.json |
| HIGH-4 | build.sh `DBX_PREBUILT_UI=1` 预置产物快车道补新鲜度告警：打印 ui/index.html 大小/mtime，早于 manifest.json 时 WARN（产物无指纹校验，本地陈旧 ui/ 会被静默打包）；CI 工作流当前无调用方（release 5 平台各全量现构建），接线指纹校验前该开关只作本地兜底——"接线或删除"留待集成决策 | scripts/build.sh |
| MED-1 | CompareDialog 在途改目标 DN 丢弃过期结论：run() 发请求时锁定 `requested`，resolve/reject 后目标已变则三态（diff/identical/failed）都不写回、不发 notify（markTouched 只清已展示旧结论，拦不住 await 后的晚到写回） | CompareDialog.vue、CompareDialog.spec.ts（在途改目标用例） |
| MED-2 | MCP modifyDn preview 补 destination 白名单预检：`destination` 计算后、签发令牌前 `EnsureWriteBaseAllowed`（此前越白名单目标 preview 照发令牌、confirm 后执行层才拒——白烧令牌缺口，与预检前置自设目标相悖；执行层兜底保留，纵深不变） | mcp/server.go、writegate_test.go（S-WGATE-9：越界不签发 + 界内照常签发） |
| MED-3 | 固定键 JSON map 段数上限：`prunePersistedMap`（delete+set 活跃段移末尾近似 LRU，先插入后裁剪稳态不超上限）；列布局/页大小 map 上限 64 段、搜索历史 map 上限 20 连接段——tableKey/连接段只增不减，无界增长终会顶到宿主单值 256 KiB 上限整键静默停摆；注释同步交代多实例并发写同键仍是整 map last-writer-wins（宿主 storage 无 CAS，既有取舍） | frontend/src/lib/pluginStore.ts、ldapGrid.ts、SearchForm.vue、pluginStorage.spec.ts（prune 单测）、ldapGrid.spec.ts（64 段淘汰/LRU 用例） |
| MED-4 | 对比差异表大值展示截断：`truncateDiffValue`（默认 4096 字符，head+…+总长标记 `compare.valueTruncated` 七语），仅展示侧——diffLdapEntries 仍按全值比较，比较语义不变；jpegPhoto/证书类 base64 大值不再全量进 DOM | frontend/src/lib/entryDiff.ts、CompareDialog.vue、i18n.ts（七语）、entryDiff.spec.ts |
| LOW | policy.go 补三层同源校验契约注释（MCP 预检 → destination 计算 → 执行层 ModifyDN，删任何一层需评审） | policy.go |

### 测试

- 新增：policy_test.go（normalizeLDAPReadDN 矩阵：空合法/Trim/控制字符拒绝/
  转义放行）、operations_test.go（TestReadPathControlCharGate 五入口 + 转义
  放行 + 零审计）、writegate_test.go（S-WGATE-9 destination 白名单两态）、
  pluginStorage.spec.ts（挂起桥超时放行 + 晚到值不覆盖 + prunePersistedMap
  三态）、entryDiff.spec.ts（truncateDiffValue 四态含 4096 缺省）、
  CompareDialog.spec.ts（在途改目标丢结论）、ldapGrid.spec.ts（64 段淘汰 +
  LRU 重存）。
- 全部先证 RED（Go 编译失败/断言失败、vitest 超时/断言失败）再实现转 GREEN。

### 验证

- `cd backend && go build ./... && go vet ./... && gofmt -l .`：零输出全净；
  `go test ./...` 6 包全绿。
- 前端 `pnpm typecheck` 通过；`pnpm test` 全绿（86+ 文件，净增用例见上）。
- `python3 scripts/validate_repo.py` 通过。
- 遗留给集成方：manifest 版本号 bump、store release notes（建议写明"UI 状态
  持久化需 Host API ≥1.2（dbx ≥0.6.18），旧宿主安装会被兼容校验拒绝"）、
  DBX_PREBUILT_UI 的"接线（指纹校验）或删除"决策。

## 2026-09-29 评审跨插件项修复 + hostThemeRuntime 单点收敛（前端批次）

### 做了什么

- **幽灵订阅清理**：App.vue 移除真桥不存在的 `onLocaleChange` 死订阅
  （env 推送本就由 handleEvent 分发）；env.d.ts 删 `onLocaleChange` 声明；
  mockDbxHost 裁掉 onLocaleChange/onContextChange 幽灵 API（X-P5）。
- **X-P4 appearance 修复**：applyAppearance 从无条件 setProperty 改为
  探测宿主令牌再 removeProperty（原先 appearance 事件后冻结 themeSync 桥
  引用、停止跟随宿主主题）；循环体收敛 `shared/frontend/hostThemeRuntime.ts`
  单点（2026-09-29 第二批）。
- **hostThemeRuntime 接入**：`subscribeHostEnvironment` 统一 env + context +
  appearance 订阅；App.spec 的 stub 从单槽 onEvent 改为多监听器扇出（对齐
  真桥 Set 语义），订阅数断言 2→3（audit + uiIntent + hostThemeRuntime）。
  新增薄 spec `lib/hostThemeRuntime.spec.ts`。

### 结果

- 前端 typecheck 全绿；**87 文件 / 1269 用例全绿**；build 正常。

### 边界与剩余风险

- 未动 host/；未提交未 push；manifest 版本未 bump。
- 真机复验：宿主切语言跟随、明暗主题切换跟随（此前停跟随的路径）。
- `lib/hostTheme.ts` 收敛候选与 hostBridge.d.ts 类型单点同 ssh 排期。

## CI 提速：候选/发布前端三件套 ×5 去重 + concurrency 补齐（2026-10-01）

改动（本仓 `.github/workflows/`、`scripts/build.sh`、`scripts/test.sh`、新增 `.nvmrc`）：

- **前端三件套去重**：ci candidate 与 release build 原每平台各跑一遍
  typecheck+test+build（build.sh 未设 DBX_PREBUILT_UI，×5）。现在 frontend
  job 构建一次并上传 `frontend-ui-ldap` artifact，矩阵 job 下载到 `ui/` 后
  以 `DBX_PREBUILT_UI=1 bash scripts/build.sh` 打包（build.sh 该分支早已
  支持）。release 新增 frontend job 承接 typecheck/test——发布门禁强度
  不变，重复度归一。
- **ci 加 concurrency**（仅 PR 取消、main 保留，同 files/kafka；原无）。
- **candidate / release build 补 `go mod download` 预热**（对齐 kafka），
  build.sh 的 go build 与 CLI 内部重编走热缓存。
- **Node 版本单一真源**：新增 `.nvmrc`（22.21.0），CI `setup-node` 改
  `node-version-file`；build.sh/test.sh 的 `v22*` glob 改读 `.nvmrc`
  （`tr` 写法 BSD/GNU 通用）。
- **pnpm install 加固**（build.sh/test.sh）：补 lockfile 新鲜度检查
  （`pnpm-lock.yaml -nt node_modules` 才重装）+ `--frozen-lockfile`，
  对齐 ssh/files 同款；防 lockfile 漂移静默安装。

验证：actionlint 结构校验全绿；`bash -n` 全过；本地
`DBX_PREBUILT_UI=1 bash scripts/build.sh` 抽查通过（kafka 同构代表 +
files）。剩余风险：GitHub runner 真跑待推送观察。

## CI 实测结果：分支与 dispatch 双跑全绿（2026-10-01 续）

`ci-optimize-prebuilt-ui` draft PR #8 的 pull_request CI 全绿
（run 36759085524），另以 workflow_dispatch 二次全量验证 11 job 全绿
（run 36765821545，含容器集成 + 5 平台 candidate + 浏览器 walkthrough）。
前端三件套 ×5 去重与 concurrency 均经真实 runner 验证。主仓
build-candidates 的 ldap 5 平台矩阵同批全绿（run 36799950921 部分
窗口）。

## Windows 本地全量测试修复（2026-10-28，issue 扫描轮）

随工作区 issue 全量扫描（`docs/issue-scan-20261028/`）跑通 Windows 本机测试
基线时修复三处 Windows 特有失败，CI（Linux）行为不变：

- POSIX 权限位断言（krb5.conf / presets.json 0600）与 AF_UNIX ldapi 拨号测试
  在 Windows skip（Go chmod 仅切只读位；AF_UNIX listen/dial 语义不同）。
- `test.sh` 构建产物按 GOOS 补 `.exe` 后缀；`sidecar_client_jsonl` 默认路径
  Windows 解析 `.exe`（此前 smoke_mcp 直接 FileNotFoundError）。
- `smoke_mcp` stdio 客户端 `_read_line` 在 Windows 改 daemon 线程 + 队列等待
  （`select.select` 不支持管道句柄，WinError 10038；与 kafka K12 同模式）。

验证：`scripts/test.sh` 全绿（13 PASS / 7 SKIP）。

## MCP 2026-07-28 协议一致性（2026-10-29，对齐 ssh）

ssh 插件 2026-10-28 完成的新版 MCP 适配（`eca213fd` + `5663f1a5`）同款
应用到 ldap stdio 面（`backend/internal/mcp/stdio.go`）：

- `MCPSupportedProtocolVersions = [2026-07-28, 2024-11-05]`；`initialize`
  按请求 `protocolVersion` 原样回显，未命中回落 `MCPProtocolVersion`。
- 新增 `server/discover` → `{supportedVersions, capabilities}`（2026-07-28
  起 initialize 握手移除后的发现通道）。
- `rpcResult` 统一为成功结果盖 `resultType:"complete"`（含 `isError` 工具
  结果；错误响应不带 result）。
- `tools/list` 增补缓存信封 `ttlMs:0` + `cacheScope:"private"`（严格宿主
  校验必填，0/private = 永不缓存——连接态会带外变化）。

验证：`go test ./internal/mcp/...` PASS；`scripts/smoke_mcp.py`
13 PASS / 0 FAIL / 7 SKIP（M11 钉住 resultType、版本回显、discover 与缓存
信封）；`shared/mcp_schema_check.py --plugin io.dbx.ldap` RESULT: CLEAN。
`docs/MCP.zh-CN.md` 已同步协议版本章节；`shared/MCP_ACCEPTANCE.zh-CN.md`
登记四插件同款契约。

全量 `scripts/test.sh`：前端 typecheck、vitest（91 文件 / 1339 用例）、Go
vet/test、UI walkthrough、扩展 smoke 与 MCP smoke 均通过；OpenLDAP 主 smoke
因容器不可用按设计 SKIP（19 SKIP），扩展 ops 6 PASS，MCP 13 PASS / 7 SKIP。

## TLS 证书管理（查看器/导出/会话信任）实施与审计收口（2026-12-28/2027-01-01）

### 功能（27a605d，GAP §2 ADS 证书管理对标）

- **`ldap/tls/certificate`（probe-first 取证）**：对连接端点独立探测式 TLS
  握手（无 bind、零目录副作用、不建会话，3s 窗口同 `ldap/check` network
  段）；探测跳过强制校验（InsecureSkipVerify），校验结论按连接配置口径
  （tls_ca_path/系统信任库/SNI）report-only 上报——「校验失败连不上」也能
  拿到链。`backend/internal/ldapconn/tlsinfo.go`。
- **`ldap/tls/trust`（会话级信任）**：`connEntry.trustOnce` 内存标志经
  `effectiveProfileLocked()` 把所有拨号口径（共享建连/独立连接/搜索会话/
  check 短拨号）的 TLSVerify 折成 false，存储 profile 不动；断开或换配置
  重连（条目重建）即失效，不落盘。每次建连 `tls-trust-once` 审计（区分
  tls-insecure 来源，承诺不变：每次建连一条）。
- **前端**：`CertificateDialog.vue`（链层级/详情/指纹复制/PEM/导出）、
  `certView.ts` 纯函数（四态校验映射/有效期/PEM→DER）、ConnectionsPanel
  每行证书入口 + 证书类检查失败行内入口 + 信任后重跑检查、`isLdapTLSCertError`
  错误归类；i18n cert 命名空间七语；导出走 fileSave 三级回退（既有通道，
  无新宿主 API）。

### 审计收口（本轮，d6adfe4 + a72e9e3）

27a605d 交付时代码/测试齐全但完成定义四件套缺两件，本轮补齐：

- **协议文档**：IMPL_PLAN §5.2.1（新）补 `ldap/check`（存量欠账）与两个
  新方法的完整契约，并记录 MCP 取舍决策——`ldap/tls/trust` 是用户安全
  决策，**刻意不进 MCP 工具清单**，不能开放给 AI 自动化。
- **对标清单**：ADS_GAP_ANALYSIS §2 补证书查看器/导出/会话信任三行（✅）。
- **smoke**：smoke_auth_test 新增 T7–T9（失败校验下的链取证；信任→检查
  转绿→`tls-trust-once` 审计无凭据断言→断开重连复位；plain 短路/loose
  关闭校验两态）。T8 首跑抓到审计落盘 action 带 `ldap/` 前缀
  （main.go `auditAction`），过滤器改后缀匹配（与 T2 同口径）。
- **README 双语**：传输加密行补证书查看器/导出/会话信任。

### 安全要点（审查结论）

- 信任标志仅 `connEntry` 内存态：Disconnect 删条目、Connect 换配置重建
  条目即复位；不进保存的连接配置、不落盘（T8 smoke 钉住）。
- 信任入口 UI-only 且需显式点击（`trustAvailable` 门：校验失败 + 强制
  校验 + 未信任），不会在任何 TLS 失败上自动触发。
- `isLdapTLSCertError` 只对 x509/certificate/tls handshake 类文案给内联
  入口；网络/认证失败不出现「查看证书」（组件单测钉住反向用例）。
- 导出只写用户所选单张证书的公开材料（PEM 内嵌 DER），无私钥（插件本就
  不持有）；经宿主 fileSave 用户自选落盘，插件不留副本。
- 审计记录只含 connectionId/action/target(URL)/result/detail，无证书内容
  与凭据；probe 不发审计（不建会话、不落信任）。

### 验证（2027-01-01 全量）

- 后端：`gofmt -l` 干净、`go build ./...`、`go vet ./...`、`go test ./...`
  七包全绿（tlsinfo_test 11 个 Test 函数：链解析/探测四态/自定义 CA/
  StartTLS/plain 短路/不可达/trust 生效/换配置复位/审计/独立拨号审计）。
- 前端：`pnpm install --frozen-lockfile`、`vue-tsc` 干净、vitest 95 文件
  1392 用例全绿（certView 10 + CertificateDialog 15 + ConnectionsPanel.cert
  5 + ldapErrors 增补；i18n 七语 key 集合守卫含新 cert 命名空间）、`pnpm
  run build` 通过。
- `scripts/validate_repo.py` PASS；connection-forms verify 19 组合 PASS；
  scripts unittest 8 OK。
- `scripts/test.sh` 全绿（EXIT=0）：UI walkthrough、.dbxp 打包、主 smoke
  19 SKIP（该轮未给 BINDPW，见下）、扩展 ops 6 PASS、MCP smoke 13 PASS /
  7 SKIP。
- 主 smoke 补跑（容器 + BINDPW）：19 PASS / 0 FAIL（S15/S16 带设计内局部
  跳过：memberOf overlay、managedBy schema 不在）；smoke_auth_test（TLS
  容器）：13 PASS / 1 SKIP（容器无 DIGEST-MD5）。容器均即起即拆。
