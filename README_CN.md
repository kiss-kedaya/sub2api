<div align="center">

<img src="assets/logo.svg" alt="Sub2API" width="128" />

# Sub2API

[![Go](https://img.shields.io/badge/Go-1.27.5-00ADD8.svg)](https://go.dev/)
[![Nuxt UI](https://img.shields.io/badge/Nuxt_UI-4-00DC82.svg)](https://ui.nuxt.com/)
[![Vue](https://img.shields.io/badge/Vue-3.5+-4FC08D.svg)](https://vuejs.org/)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-15+-336791.svg)](https://www.postgresql.org/)
[![Redis](https://img.shields.io/badge/Redis-7+-DC382D.svg)](https://redis.io/)
[![License](https://img.shields.io/badge/License-LGPL--3.0-blue.svg)](LICENSE)

**自建 AI API 网关，对接 Claude Code、Codex、Gemini CLI、Grok 与 DeepSeek。**

本仓库是 [kiss-kedaya/sub2api](https://github.com/kiss-kedaya/sub2api)，基于 [Wei-Shaw/sub2api](https://github.com/Wei-Shaw/sub2api) 的维护分支。

[English](README.md) | 中文 | [开发手册](DEV_GUIDE.md) | [术语表](GLOSSARY.md)

</div>

## 这个分支多了什么

相对上游，这里围绕生产级网关调度、计费、支付与安全能力持续维护：

- **API Key 智能路由**：一把钥匙可绑定多个分组，按可用率、缓存命中、首字延迟、倍率与分组顺序综合评分选组并 1 小时粘性绑定；协议不匹配的账号自动跳过，不跨协议硬打。
- **内置法币支付、电子发票与链上充值钱包**：支持 EasyPay（含相对 `payurl`/`qrcode`）、支付宝官方、微信支付官方（APIv3）、Stripe、Airwallex、EPUSDT、电子发票与多笔部分退款/返利原子回冲，以及主进程内置的链上加密货币充值与归集钱包（Mode 1 HD EOA + AES-256-GCM 密文 Vault / 可选 SLIP-39 Shamir 2-of-3 分片、Mode 2 共享地址订单制，以及可选的 **Mode 3 EVM CREATE2 无私钥自动归集合约**——提供 **v1 不可变极简版** 与 **v2 UUPS 可升级 + 48 小时时间锁版**，纯 Gas 7×24 自动归集，v2 支持跨未来逻辑升级与冷钱包轮换而用户充值地址永久不变）。见 [docs/PAYMENT_CN.md](docs/PAYMENT_CN.md)、[Mode 3 实战手册](docs/CRYPTO_MODE3_FORWARDER_CN.md) 与 [contracts/evm-forwarder/](contracts/evm-forwarder/)。
- **多租户白标分站与团队协作**：支持自定义域名 CNAME 接入与零痕迹白标隔离、分站自营账号/分组、独立定价与分组自定义排序、赠金钱包、分站发票及站长提现（USDT / 支付宝），并支持团队共享钱包与团队 API Key。
- **多平台计费与模型广场**：覆盖 Anthropic（OAuth / Setup Token / API Key）、OpenAI（API Key / OAuth、Fast/UltraFast 档位倍率与长上下文阶梯价）、Gemini、Antigravity、Grok、DeepSeek（含 `/v1/tools/{search,fetch,ocr,asr,tts}` 按次工具计费与独立工具倍率），支持按次/按秒视频定价、零输出上游计费诊断与按账号可配撤单策略（`bill_after_accepted` / `waive_always` / `bill_always`），以及模型广场比价展示。
- **安全与权限体系**：支持 TOTP 与 Passkey（WebAuthn）双因素认证、5 分钟 2FA 授权、敏感管理路由 step-up 二次验证、受限管理员密钥（`adm_sc_`，见 [docs/admin-api-keys.md](docs/admin-api-keys.md)）、个人 API 密钥（`uak_`）、凭据静态落库 AES-256-GCM 加密、上游报错推广/联系方式零分配自动脱敏、用户可配的创建 Key 身份验证开关与浏览器端密文封存、14 天滑动续期会话、操作审计日志、IP 风控，以及 `GET /v1/sub2api/account` Key 查余额与当日用量接口。
- **用量看板、监控与工作台**：近 30 天用量与小时级 rollup 汇总、服务端持久化异步用量导出（CSV/XLSX）、渠道监控 V2（被动分钟级聚合与质量事件）、带图片附件的工单系统、多 SMTP + Cloudflare Email Sending 故障转移发信池，以及无限画布工作台（`/canvas`）。
- **诊断、运维与备份**：连接时间线、限时请求采集、缓存测试、流量统计、账号通知、渠道下钻、独立代理管理，以及支持 S3/R2 或私有 GitHub Releases（`age` 离线公钥加密，全库或仅关键表快照）的定时备份。见 [运维能力与配置边界](docs/operator-capabilities.md)。
- **网关可靠性与热路径性能**：纯 Go 参数化原生 PostgreSQL SQL 数据层（已彻底移除 Ent/Atlas ORM、`go-zero` 与 `gorilla/websocket`），保持 `CGO_ENABLED=0` 单遍大请求体 JSON 与零正则 SSE 扫描、指针化调度快照、分片 TTL 缓存、账号失败率自动熔断与自愈、客户端正常关 WS（`coder/websocket`）不计账号故障、过大透传降级 HTTP bridge、转发失败立即释放会话槽。
- **Base URL 容错**：Anthropic 系填裸域名、OpenAI 系填 `/v1` 都可以；重复写多个 `/v1`（如 `/v1/v1/messages`）或完全不带 `/v1`（如 `/messages`）会被服务端自动折叠/补齐，鉴权、限流、计费与日志和规范路径一致。各客户端填法见 [docs/gateway-base-url.md](docs/gateway-base-url.md)。
- **Nuxt UI 前端**：Vue 3 页面使用 `@nuxt/ui` 组件，运行方式为 Vite SPA。完整前端嵌入 Go 二进制，无需启动 Node、Nitro 或 BFF 服务。
- **升级纪律**：线上主进程 `DATABASE_MIGRATION_MODE=validate`，迁移单独做。版本号只写在 `backend/cmd/server/VERSION`。GitHub Release 只在推语义化 `v*` 标签时触发。

本部署默认关闭余额预扣（`BILLING_BALANCE_PREAUTHORIZATION_ENABLED=false`）。没有单独评审不要打开。

余额扣费默认逐请求同步结算。可选的持久化合并结算（`BILLING_BALANCE_MERGE_SETTLEMENT_ENABLED=false`）把每笔扣费先写入 `billing_balance_settlements`，再由结算 worker 把同一用户的待结算扣费合并成一次 `users.balance` 更新，消除单用户高并发下的行锁排队。金额、最终余额、失败语义都不变；回滚只需把开关置回 `false` 并重启，队列里的扣费仍会继续结算。开启后还有积压保护：待结算扣费超过 `BILLING_BALANCE_MERGE_SETTLEMENT_MAX_BACKLOG` 笔（默认 20000），或最老一笔等待超过 `BILLING_BALANCE_MERGE_SETTLEMENT_MAX_AGE_SECONDS` 秒（默认 30），本进程的新扣费就退回逐请求同步结算，直到积压回落到阈值的一半以下（已在队列里的扣费继续结算）；队列深度、最老等待时间和是否已退回见 `GET /api/v1/admin/ops/live-balance-outbox/health` 的 `balance_settlement`。

## 功能

- 上游账号：Anthropic OAuth / Setup Token / API Key、OpenAI API Key / OAuth、Gemini、Grok、Antigravity、DeepSeek
- API Key、多分组智能路由、粘性会话、并发与限流
- Token 级、长上下文、服务档位、按次工具、按次/按秒视频与零输出诊断用量与计费
- 内置法币支付（EasyPay、支付宝官方、微信支付官方、Stripe、Airwallex、EPUSDT）、电子发票与内置链上加密货币充值/归集钱包
- 多租户白标分站（自定义域名、自营账号/分组、赠金钱包、提现）与团队共享工作区
- 管理端 / 用户端后台、异步 CSV/XLSX 用量导出、模型广场、渠道监控 V2、工单系统与无限画布
- 复合分组多厂商路由（[docs/COMPOSITE_GROUPS.md](docs/COMPOSITE_GROUPS.md)）
- TOTP + Passkey 双因素认证、step-up 二次验证、受限管理员密钥与审计日志
- 用户页可直接生成 Codex / Claude Code / Gemini CLI / Grok CLI 配置

## 技术栈

| 层 | 技术 |
|----|------|
| 后端 | Go 1.27.5、Gin、`database/sql`（`lib/pq`）、Wire |
| 前端 | Vue 3、@nuxt/ui 4、Vite SPA、TailwindCSS、pnpm |
| UI 打包 | 完整 SPA 嵌入 Go 二进制（`-tags=embed`） |
| 数据库 | PostgreSQL 15+ |
| 缓存 | Redis 7+ |

## 目录

```
sub2api/
├── backend/                 # Go 服务
│   ├── cmd/server/          # 入口和 VERSION
│   ├── internal/            # handler / service / repository
│   ├── internal/web/dist/   # 完整 SPA 构建产物与文件清单
│   ├── migrations/          # 编号 SQL
│   └── Makefile
├── frontend/                # 使用 Nuxt UI 组件的 Vite SPA
│   ├── src/                 # Vue 视图、store、路由与 API 客户端
│   └── scripts/             # 前端清单与产物校验工具
├── contracts/evm-forwarder/ # EVM 模式 3 CREATE2 无私钥归集合约、部署脚本与单测
├── deploy/                  # systemd、Docker、安装与 SPA 反代模板
└── docs/                    # 支付、复合分组、运维、发版说明
```

## 从源码编译

需要 Go 1.27+、Node.js 24.15+（CI 用 24.22）、pnpm 9、PostgreSQL、Redis。

```bash
git clone https://github.com/kiss-kedaya/sub2api.git
cd sub2api
pnpm --dir frontend install --frozen-lockfile
```

当前只支持一套 SPA 产物。Nuxt UI 是组件库，不需要运行 Nuxt 服务。

### 嵌进 Go 二进制的 SPA

```bash
pnpm --dir frontend run build        # 输出到 backend/internal/web/dist
pnpm --dir frontend run verify:embed # 清单必须来自当前 checkout

cd backend
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags embed -o sub2api ./cmd/server
```

仓库根目录的 `make build` 会跑 SPA 构建加后端构建。这个二进制在一个端口上同时提供 API 和页面。

### 合成一个发布

```bash
make release-spa   # 构建 SPA + Go，校验清单与静态产物
```

`frontend-build.json` 记录源码提交、构建模式和每个文件的哈希。`make verify-embed` 校验来源，`make verify-spa` 检查入口、哈希资源及是否混入停用的 SSR 产物。见 [部署文档](deploy/README.md#frontend)。

版本字符串来自 `backend/cmd/server/VERSION`（打了 `v*` 标签的检出则以标签为准）。不要在别处再放一份 VERSION。

本地只跑后端、不嵌入前端：

```bash
cd backend
go run ./cmd/server
```

前端开发服务器：

```bash
pnpm --dir frontend dev
```

二进制部署把 `deploy/config.example.yaml` 拷到 `backend/config.yaml`。没有配置文件时，第一次访问 `http://<host>:8080` 会进安装向导。

## 发版与安装

GitHub Actions [release.yml](.github/workflows/release.yml) 只在推送语义化 `v*` 标签时出 Release。普通分支推送只跑 CI。

Release 压缩包包含内嵌完整 SPA 的 Go 二进制，并提供 `checksums.txt`。生产使用 GitHub Actions 的正式制品，部署前校验压缩包哈希。同一次发布工作流也会上传 `frontend-dist` Actions 产物，供反向代理从磁盘提供页面；Actions 产物有保留期限，完整内嵌 UI 则一直保存在正式发布二进制中。

反向代理直接提供磁盘 UI 时，后端和完整静态目录都要更新。先解压到新目录，校验后原子切换目录指针；旧目录和旧哈希资源保留到既有浏览器会话与回退均不再依赖。只换二进制或只换 `index.html`，可能让客户端加载到不兼容的资源。

Linux 用 Release 安装：

```bash
curl -sSL https://raw.githubusercontent.com/kiss-kedaya/sub2api/main/deploy/install.sh | sudo bash
sudo systemctl enable --now sub2api
```

Docker：

```bash
mkdir -p sub2api-deploy && cd sub2api-deploy
curl -sSL https://raw.githubusercontent.com/kiss-kedaya/sub2api/main/deploy/docker-deploy.sh | bash
docker compose up -d
```

细节见 [deploy/README.md](deploy/README.md)、[deploy/DOCKER.md](deploy/DOCKER.md)。

## 部署拓扑

生产布局：

```
浏览器 ──► 反向代理 ──► Go 服务
                         /api/**       API 接口
                         /v1/**        网关、SSE 与 WebSocket
                         /assets/**    完整的 SPA 哈希资源
                         页面路由      SPA index.html
```

- SPA 页面同源调用 Go API，不经过 BFF 会话层。
- API 和网关路由必须排在 SPA 页面兜底之前，JSON 请求不能拿到 `index.html`。
- 反向代理也可直接提供静态 SPA 目录；资源必须与发布版本对应，并在切换期间保持可读。

模板：[SPA 服务](deploy/nginx/sub2api-spa-server.conf)、[API 路由](deploy/nginx/sub2api-backend-locations.conf)、[静态 SPA 路由](deploy/nginx/sub2api-spa.conf)。

## 生产注意

- Go 进程绑 `127.0.0.1:8080`，前面用 Nginx（或其它反代）。必须打开 `underscores_in_headers on;`，否则粘性会话头会被丢掉。
- Node.js 与 pnpm 只用于构建，生产由 Go 或反向代理提供编译后的 SPA。
- 承接流量的进程用 `DATABASE_MIGRATION_MODE=validate`，不要让 8080 主进程自己 apply 迁移。
- 升级前必须先做完整数据库备份；禁止让含 `DROP` 的迁移走默认自动 apply 路径（`DATABASE_MIGRATION_MODE=apply`），破坏性迁移必须离线单独执行。
- 新二进制先挂 canary 端口（例如 8081），Nginx 切流量；主进程还在接流量时不要杀它。
- 出口代理把 OpenAI WS 搞坏时，可设 `GATEWAY_OPENAI_WS_FORCE_HTTP=true`，上游改 HTTP/SSE，客户端协议不变。
- 日志、指标和错误页不得出现上游凭据、内部主机名或完整供应商地址。

## Nginx

```nginx
underscores_in_headers on;
```

## 简单模式

`RUN_MODE=simple` 会藏掉 SaaS 计费界面。生产环境还要设 `SIMPLE_MODE_CONFIRM=true`。

## 链上充值模式 3（CREATE2 无私钥自动归集 · v1 不可变 / v2 UUPS 可升级）

面向 EVM 链的可选归集架构（默认关闭，不替代 Mode 1 HD EOA、Mode 2 共享地址或 Solana 路径）：每个用户获得一个无私钥、零存储槽的确定性 `CREATE2` 极简转发子合约（全启用 EVM 链同址），由纯 Gas `Operator` 7×24 自动归集，**即使服务器与数据库同时被攻破也偷不走资金**。

- **两代合约形态**：
  - **v1（完全不可变极简版）**：`KedayaDepositHub` 与 `KedayaDepositReceiver` 在字节码层永久写死 `immutable TREASURY`，无任何升级入口；后续更换冷钱包需部署新 Hub 并通过 `CRYPTO_FORWARDER_PIN_RETIRED_HUBS` 平滑排空旧 Hub。
  - **v2（UUPS 可升级 + 用户地址永久不变版）**：`KedayaDepositHubProxy`（零外部依赖极简 ERC-1967 代理）+ `KedayaDepositHubV2`（UUPS + ERC-7201 命名空间存储）+ `KedayaDepositReceiverV2`（**零构造参数**，归集时动态读取 `HUB.treasury()`）。未来无论如何升级 Hub 逻辑或轮换冷钱包金库，**用户充值地址均永久不变**；所有高敏治理操作强制经过 **48 小时链上时间锁**（`scheduleTreasuryChange` / `scheduleUpgrade` / `scheduleGovernanceDelay` / `transferOwnership`），且 `OWNER` 与独立冷钱包 `TREASURY` 均拥有 **`onlyOwnerOrTreasury` 即时取消权**（`cancelTreasuryChange` / `cancelUpgrade` / `cancelGovernanceDelay` / `cancelOwnershipTransfer`），同时防服务器失守与管理员私钥被盗瞬时盗币。
- **核心角色与权限隔离**：
  - **`TREASURY`（冷钱包 / 多签金库）**：唯一收款终点，保有独立暂停期自救权（`onlyOwnerOrTreasury`）及 v2 时间锁紧急取消权。
  - **`OWNER`（管理员冷钱包，建议与 `TREASURY` 物理分离）**：控制 Operator 授权、代币白名单、暂停、两步移交、应急救援以及 v2 时间锁提案，无法绕过时间锁瞬时改道资金。
  - **`KedayaDepositHub` / `KedayaDepositHubProxy`（总控枢纽合约）**：全 EVM 链同址部署，首次非零归集原地 `CREATE2` 部署 `KedayaDepositReceiver` / `KedayaDepositReceiverV2`（无 `delegatecall`、`~60 gas` `receive()`、`flush*` 无收款人参数）。
  - **`Operator`（纯 Gas 跑腿热钱包 `CRYPTO_FORWARDER_OPERATOR_KEY`）**：仅放独立 crypto worker 进程并只存少量主网 Gas 币，零资金与治理控制权。
- **纵深防线与三代地址零停机迁移**：无私钥子合约 + 全节点环境变量硬钉 `CRYPTO_FORWARDER_PIN_*`（防 DB 篡改）+ `$1.00` 归集硬下限与 Gas 占比/每日笔数熔断 + 管理端 v2 UUPS 与时间锁倒计时高危告警。通过 `CRYPTO_FORWARDER_PIN_RETIRED_HUBS` 与 `auto_rotate_legacy=true` 可从 Mode 1 + Mode 3 v1 零停机迁移至 Mode 3 v2，完整保留 Mode 1 与 v1 `legacy` 旧址自动入账与归集，前台仅展示唯一激活的 v2 地址。
- **快速部署流程**：准备冷 `TREASURY` / 冷 `OWNER` / 热 `Operator` → `forge build && forge test -vvv` → 多链同址部署 `script/DeployV2.s.sol`（推荐 v2）或 `script/Deploy.s.sol`（v1）→ `OWNER` 执行 `setOperator` & `setTokenAllowed` → 写入 `CRYPTO_FORWARDER_PIN_*` 与 worker 专属 `CRYPTO_FORWARDER_OPERATOR_KEY` → 后台开启 Mode 3 并做独立 smoke salt 冒烟与 Sourcify 开源验证。

完整实战手册（含 v1/v2 对比、三代零停机迁移、冷钱包时间锁操作手册与安全 FAQ）与源码参考：
- 中文实战手册：[docs/CRYPTO_MODE3_FORWARDER_CN.md](docs/CRYPTO_MODE3_FORWARDER_CN.md)
- English Guide：[docs/CRYPTO_MODE3_FORWARDER.md](docs/CRYPTO_MODE3_FORWARDER.md)
- 合约源码与 ABI：[contracts/evm-forwarder/](contracts/evm-forwarder/)（[contracts/evm-forwarder/README.md](contracts/evm-forwarder/README.md)）

## 许可证

[GNU Lesser General Public License v3.0](LICENSE)（或更新版本）。

上游版权仍属于原 Sub2API 作者。本分支不额外授予商业授权。
