<div align="center">

<img src="assets/logo.svg" alt="Sub2API" width="128" />

# Sub2API

[![Go](https://img.shields.io/badge/Go-1.27.5-00ADD8.svg)](https://go.dev/)
[![Nuxt UI](https://img.shields.io/badge/Nuxt_UI-4-00DC82.svg)](https://ui.nuxt.com/)
[![Vue](https://img.shields.io/badge/Vue-3.5+-4FC08D.svg)](https://vuejs.org/)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-15+-336791.svg)](https://www.postgresql.org/)
[![Redis](https://img.shields.io/badge/Redis-7+-DC382D.svg)](https://redis.io/)
[![License](https://img.shields.io/badge/License-LGPL--3.0-blue.svg)](LICENSE)

**Self-hosted AI API gateway for Claude Code, Codex, Gemini CLI, Grok, and DeepSeek.**

This repository is [kiss-kedaya/sub2api](https://github.com/kiss-kedaya/sub2api), a maintained fork of [Wei-Shaw/sub2api](https://github.com/Wei-Shaw/sub2api).

[English](README.md) | [中文](README_CN.md) | [Dev Guide](DEV_GUIDE.md) | [Glossary](GLOSSARY.md)

</div>

## What this fork adds

Compared with upstream, this tree is maintained around production gateway, billing, payment, and security workflows:

- **Smart multi-group routing** — one API key can bind multiple groups; the router ranks eligible groups by composite health, cache hit rate, TTFT, rate multiplier, and group order with 1-hour sticky group binding, skipping incompatible protocols instead of forcing cross-protocol failover.
- **Built-in payments, invoicing & on-chain crypto wallet** — supports EasyPay (including relative `payurl`/`qrcode`), Alipay Direct, WeChat Pay Direct (APIv3), Stripe, Airwallex, EPUSDT, electronic invoicing, multi-partial refund/rebate atomicity, and a built-in on-chain crypto deposit & sweep wallet (Mode 1 HD EOA with AES-256-GCM vault and optional SLIP-39 / Shamir 2-of-3 signer shards, Mode 2 shared-address checkout, and optional **Mode 3 keyless EVM CREATE2 forwarder auto-sweep** — available in both **v1 immutable** and **v2 UUPS upgradeable + 48h timelock** editions so user deposit addresses stay permanent forever across Hub upgrades and cold-treasury rotations). See [docs/PAYMENT.md](docs/PAYMENT.md), [Mode 3 Guide](docs/CRYPTO_MODE3_FORWARDER.md) ([中文](docs/CRYPTO_MODE3_FORWARDER_CN.md)), and [contracts/evm-forwarder/](contracts/evm-forwarder/).
- **Multi-tenant white-label subsites & teams** — custom CNAME domains with zero-trace white-label isolation, self-operated accounts/groups, per-subsite pricing and custom group sort order, bonus wallets, subsite invoicing, USDT/Alipay owner withdrawals, and shared team wallets/API keys.
- **Multi-provider billing & Model Plaza** — supports Anthropic (OAuth / Setup Token / API Key), OpenAI (API Key / OAuth, Fast/UltraFast tier multipliers, long-context pricing), Gemini, Antigravity, Grok, and DeepSeek (including `/v1/tools/{search,fetch,ocr,asr,tts}` per-call tool billing and independent tool multipliers), plus per-call/per-second video pricing, zero-output upstream billing diagnostics with configurable per-account cancel policies (`bill_after_accepted` / `waive_always` / `bill_always`), and a Model Plaza price catalog.
- **Security & access control** — TOTP and Passkey (WebAuthn) 2FA, 5-minute 2FA grants, step-up verification for sensitive admin actions, scoped admin API keys (`adm_sc_`, [docs/admin-api-keys.md](docs/admin-api-keys.md)), personal API keys (`uak_`), at-rest AES-256-GCM credential sealing, automatic upstream vendor-promo error redaction, configurable API key creation verification and browser-side secret sealing, 14-day sliding refresh sessions, audit logging, IP risk controls, and `GET /v1/sub2api/account` self-service balance/usage lookup.
- **Usage dashboard, monitoring & workspace** — 30-day usage analytics with hourly rollups, persistent server-side async usage exports (CSV/XLSX), Channel Monitor V2 (passive minute-rollup and quality events), support tickets with image attachments, multi-SMTP + Cloudflare Email Sending relay pool, and an Infinite Canvas workspace (`/canvas`).
- **Operator controls & backups** — connection timelines, scoped payload capture, cache tests, traffic reports, notifications, channel drilldowns, managed proxies, and encrypted database backups to S3/R2 or private GitHub Releases (`age` offline public key, full or key-table-only snapshots). See the [operator capability guide](docs/operator-capabilities.md).
- **Gateway reliability & hot-path performance** — pure Go parameterized PostgreSQL `database/sql` data layer (Ent/Atlas ORM, `go-zero`, and `gorilla/websocket` fully removed), single-pass pure Go JSON & SSE handling (`CGO_ENABLED=0`), pointer-based scheduler snapshots, sharded TTL caches, account error-rate circuit breaking with automatic recovery, WebSocket (`coder/websocket`) client-close isolation, oversized passthrough HTTP fallback, and immediate session-slot release on forward failure.
- **Base URL tolerance** — an Anthropic-style bare host or an OpenAI-style `/v1` base both work; duplicated prefixes (`/v1/v1/messages`) and missing prefixes (`/messages`) are folded/expanded by the server, with auth, rate limits, billing and logs identical to the canonical path. Per-client setup table: [docs/gateway-base-url.md](docs/gateway-base-url.md).
- **Nuxt UI frontend** — Vue 3 pages use `@nuxt/ui` inside a Vite SPA. The complete UI is embedded in the Go binary; no Node, Nitro or BFF service is required.
- **Ops-safe upgrades** — production `DATABASE_MIGRATION_MODE=validate` on the live process; schema changes are applied out of band. Version is a single file: `backend/cmd/server/VERSION`. GitHub Releases fire only on semantic `v*` tags.

Balance preauthorization stays **off** in this deployment (`BILLING_BALANCE_PREAUTHORIZATION_ENABLED=false`). Do not turn it on without a dedicated review.

Balance charges are settled per request by default. The optional durable merge settlement (`BILLING_BALANCE_MERGE_SETTLEMENT_ENABLED=false`) commits each completed balance charge to `billing_balance_settlements` and lets the settlement worker coalesce every pending charge of the same user into a single `users.balance` update, removing the row-lock queue under one user's concurrency. Amounts, final balance and failure semantics are unchanged; rollback is the env flag set back to `false` plus a restart (queued charges keep draining). While it is on, a backlog guard watches the queue: if more than `BILLING_BALANCE_MERGE_SETTLEMENT_MAX_BACKLOG` charges (default 20000) are pending, or the oldest one has waited longer than `BILLING_BALANCE_MERGE_SETTLEMENT_MAX_AGE_SECONDS` (default 30), new charges on that process go back to the per-request path until the backlog falls below half of the limit (charges already queued keep being settled). Queue depth, oldest age and the fallback state are reported in `balance_settlement` of `GET /api/v1/admin/ops/live-balance-outbox/health`.

## Features

- Multi-account upstreams: Anthropic OAuth / Setup Token / API Key, OpenAI API Key / OAuth, Gemini, Grok, Antigravity, DeepSeek
- API keys, multi-group smart routing, sticky sessions, concurrency and rate limits
- Token-level, long-context, service-tier, tool-call, video, and zero-output diagnostics usage & billing
- Built-in fiat payments (EasyPay, Alipay Direct, WeChat Pay Direct, Stripe, Airwallex, EPUSDT), electronic invoicing, and built-in on-chain crypto deposit & sweep wallet
- Multi-tenant white-label subsites (custom domains, self-operated accounts/groups, bonus wallets, withdrawals) and shared team workspaces
- Admin and user dashboards, async CSV/XLSX usage exports, Model Plaza, Channel Monitor V2, support tickets, and Infinite Canvas
- Composite groups for multi-provider model routing ([docs/COMPOSITE_GROUPS.md](docs/COMPOSITE_GROUPS.md))
- TOTP + Passkey 2FA, step-up authentication, scoped admin API keys, and audit logs
- Codex / Claude Code / Gemini CLI / Grok CLI configuration from the key page

## Stack

| Layer | Tech |
|-------|------|
| Backend | Go 1.27.5, Gin, `database/sql` (`lib/pq`), Wire |
| Frontend | Vue 3, @nuxt/ui 4, Vite SPA, TailwindCSS, pnpm |
| UI packaging | Complete SPA embedded in the Go binary (`-tags=embed`) |
| Database | PostgreSQL 15+ |
| Cache | Redis 7+ |

## Repository layout

```
sub2api/
├── backend/                 # Go service
│   ├── cmd/server/          # entry + VERSION
│   ├── internal/            # handlers, services, repositories
│   ├── internal/web/dist/   # complete SPA build output and file manifest
│   ├── migrations/          # numbered SQL
│   └── Makefile
├── frontend/                # Vite SPA with Nuxt UI components
│   ├── src/                 # Vue views, stores, router and API clients
│   └── scripts/             # frontend manifest and verification tools
├── contracts/evm-forwarder/ # EVM Mode 3 CREATE2 keyless forwarder contracts, deploy scripts & tests
├── deploy/                  # systemd, Docker, install and SPA proxy templates
└── docs/                    # payment, composite groups, operators, release notes
```

## Build from source

Prerequisites: Go 1.27+, Node.js 24.15+ (CI uses 24.22), pnpm 9, PostgreSQL, Redis.

```bash
git clone https://github.com/kiss-kedaya/sub2api.git
cd sub2api
pnpm --dir frontend install --frozen-lockfile
```

The supported frontend is one SPA bundle. Nuxt UI is the component library; it does not require running a Nuxt server.

### Embedded SPA

```bash
pnpm --dir frontend run build        # writes backend/internal/web/dist
pnpm --dir frontend run verify:embed # manifest must match this checkout

cd backend
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags embed -o sub2api ./cmd/server
```

`make build` at the repo root runs the SPA build and the backend build. This binary serves the API and UI on one port.

### Co-packaged release

```bash
make release-spa   # build SPA + Go, verify the manifest and static bundle
```

`frontend-build.json` records the source commit, build mode and every file hash. `make verify-embed` checks its provenance; `make verify-spa` checks the entry, hashed assets and absence of retired SSR output. See [deploy/README.md](deploy/README.md#frontend).

Version string comes from `backend/cmd/server/VERSION` (or the `v*` tag when building a tagged checkout). Do not scatter version files elsewhere.

Run without embedding UI only for local backend work:

```bash
cd backend
go run ./cmd/server
```

Frontend dev server:

```bash
pnpm --dir frontend dev
```

Copy `deploy/config.example.yaml` to `backend/config.yaml` for binary deploys. First boot without a config file opens the setup wizard at `http://<host>:8080`.

## Releases and install

GitHub Actions [release.yml](.github/workflows/release.yml) publishes assets when a semantic `v*` tag is pushed. A branch push only runs CI.

Release archives contain the Go binary with the complete SPA embedded, together with `checksums.txt`. Use the official GitHub Actions artifacts and verify the archive checksum before deployment. The matching workflow run also uploads a `frontend-dist` Actions artifact for deployments that serve assets from disk; Actions artifacts have limited retention. The embedded UI remains part of the permanent release binary.

When a reverse proxy serves a disk-based UI, deploy the complete matching static directory as well as the backend. Stage a new directory and atomically switch its pointer. Preserve the previous directory and old hashed assets until existing browser sessions and rollback no longer need them; replacing only `index.html` or the binary can leave clients loading incompatible assets.

Linux install from a release:

```bash
curl -sSL https://raw.githubusercontent.com/kiss-kedaya/sub2api/main/deploy/install.sh | sudo bash
sudo systemctl enable --now sub2api
```

Docker:

```bash
mkdir -p sub2api-deploy && cd sub2api-deploy
curl -sSL https://raw.githubusercontent.com/kiss-kedaya/sub2api/main/deploy/docker-deploy.sh | bash
docker compose up -d
```

Details: [deploy/README.md](deploy/README.md), [deploy/DOCKER.md](deploy/DOCKER.md).

## Deployment topology

Production layout:

```
browser ──► reverse proxy ──► Go service
                              /api/**       API handlers
                              /v1/**        gateway, SSE and WebSocket
                              /assets/**    complete hashed SPA assets
                              page routes   SPA index.html
```

- SPA pages call the Go API on the same origin; there is no BFF session layer.
- API and gateway routes must be matched before the SPA fallback, so JSON requests never receive `index.html`.
- A proxy may serve the static SPA directory directly. Its assets must match the deployed release and remain available across cutover.

Templates: [SPA server](deploy/nginx/sub2api-spa-server.conf), [API locations](deploy/nginx/sub2api-backend-locations.conf), [static SPA locations](deploy/nginx/sub2api-spa.conf).

## Production notes

- Keep the Go process on `127.0.0.1:8080` and put Nginx (or another reverse proxy) in front. Enable `underscores_in_headers on;` so sticky-session headers survive.
- Node.js and pnpm are build tools only; production serves the compiled SPA through Go or the reverse proxy.
- Live traffic process: `DATABASE_MIGRATION_MODE=validate`. Do not let the primary 8080 process apply migrations.
- Before any upgrade, take a full database backup. Never let a migration containing `DROP` run through the default auto-apply path (`DATABASE_MIGRATION_MODE=apply`); apply destructive migrations deliberately, out of band.
- Canary a new binary on another port (for example 8081), then switch Nginx. Never kill the primary while it still serves traffic.
- WebSocket / SSE: if an egress proxy breaks OpenAI WS, `GATEWAY_OPENAI_WS_FORCE_HTTP=true` forces upstream HTTP/SSE without changing the client protocol.
- Logs, metrics, and error pages must not contain upstream credentials, internal hostnames, or full provider endpoints.

## Nginx

```nginx
underscores_in_headers on;
```

Without this, Nginx drops headers such as `session_id` and sticky routing breaks.

## Simple mode

`RUN_MODE=simple` hides SaaS billing UI. In production also set `SIMPLE_MODE_CONFIRM=true`.

## Crypto Deposit Mode 3 (Keyless CREATE2 Auto-Sweep — v1 Immutable & v2 UUPS)

An optional EVM deposit & sweep architecture (default OFF; leaves Mode 1 HD EOA, Mode 2 shared-address checkout, and Solana intact). Each user receives a keyless, zero-storage deterministic `CREATE2` minimalist forwarder contract (identical address across enabled EVM chains) swept 24/7 by a gas-only `Operator` — **even a full server and database compromise cannot steal user funds**.

- **Two contract generations**:
  - **v1 (Immutable)**: `KedayaDepositHub` + `KedayaDepositReceiver` permanently hardcode `immutable TREASURY` in bytecode with zero upgrade path. Rotating cold wallets requires deploying a new Hub and draining the old Hub via `CRYPTO_FORWARDER_PIN_RETIRED_HUBS`.
  - **v2 (UUPS Upgradeable + Permanent Addresses)**: `KedayaDepositHubProxy` (minimal self-contained ERC-1967 proxy) + `KedayaDepositHubV2` (UUPS + ERC-7201 storage) + `KedayaDepositReceiverV2` (**zero constructor arguments**; dynamically reads `HUB.treasury()`). User deposit addresses stay **permanent forever** across future Hub upgrades and cold-treasury rotations, while a mandatory **48h on-chain timelock** (`scheduleTreasuryChange` / `scheduleUpgrade` / `scheduleGovernanceDelay` / `transferOwnership`) + **`onlyOwnerOrTreasury` emergency cancel** (`cancelTreasuryChange` / `cancelUpgrade` / `cancelGovernanceDelay` / `cancelOwnershipTransfer`) prevents both server compromise and rogue-owner instant drain.
- **Core roles & separation of duties**:
  - **`TREASURY` (Cold / Multisig Vault)**: Sole payout destination with independent `onlyOwnerOrTreasury` co-rescue (even while paused) and v2 emergency timelock cancel authority.
  - **`OWNER` (Cold Admin Wallet, separate from `TREASURY`)**: Controls operator allowlist, token allowlist, pause, two-step ownership transfer, emergency rescues, and (on v2) timelocked governance scheduling — cannot instantly redirect funds.
  - **`KedayaDepositHub` / `KedayaDepositHubProxy` (Controller & Factory)**: Deployed at the exact same address across enabled EVM chains; counterfactually deploys `KedayaDepositReceiver` / `KedayaDepositReceiverV2` via `CREATE2` on first non-zero sweep (zero `delegatecall`, `~60 gas` `receive()`, no recipient argument in `flush*`).
  - **`Operator` (Gas-Only Hot EOA via `CRYPTO_FORWARDER_OPERATOR_KEY`)**: Isolated on the crypto worker process with minimal native gas balance only and zero custody over deposits or governance.
- **Defense in depth & zero-downtime migration**: Keyless child contracts + process-level `CRYPTO_FORWARDER_PIN_*` pinning against DB tampering + `$1.00` hard dust floor and gas-ratio / daily-tx circuit breakers + Admin UI v2 UUPS & timelock countdown alerting. Migrating from Mode 1 + Mode 3 v1 -> Mode 3 v2 via `CRYPTO_FORWARDER_PIN_RETIRED_HUBS` and `auto_rotate_legacy=true` retains both Mode 1 and v1 addresses in `legacy` status for auto-credit and auto-sweep while exposing only the active v2 address to users.
- **Quick deploy flow**: Prepare cold `TREASURY` / cold `OWNER` / hot `Operator` -> `forge build && forge test -vvv` -> deploy `script/DeployV2.s.sol` (recommended v2) or `script/Deploy.s.sol` (v1) identically across chains -> run `setOperator` & `setTokenAllowed` from `OWNER` -> set `CRYPTO_FORWARDER_PIN_*` on all nodes and `CRYPTO_FORWARDER_OPERATOR_KEY` on the crypto worker -> enable Mode 3, run an isolated smoke-salt test, and verify on Sourcify.

Full handbook (including v1 vs v2 comparison, tri-generation migration, cold-wallet timelock runbook, and security FAQ) and contract reference:
- English Guide: [docs/CRYPTO_MODE3_FORWARDER.md](docs/CRYPTO_MODE3_FORWARDER.md)
- 中文实战手册: [docs/CRYPTO_MODE3_FORWARDER_CN.md](docs/CRYPTO_MODE3_FORWARDER_CN.md)
- Contracts & ABI: [contracts/evm-forwarder/](contracts/evm-forwarder/) ([contracts/evm-forwarder/README.md](contracts/evm-forwarder/README.md))

## License

[GNU Lesser General Public License v3.0](LICENSE) (or later).

Upstream copyright remains with the original Sub2API authors. This fork does not grant extra commercial rights.
