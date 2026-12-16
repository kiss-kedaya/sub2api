# Sub2API Deployment Files

This directory contains files for deploying Sub2API on Linux servers and Apple-silicon Macs.

## Deployment Methods

| Method | Best For | Setup Wizard |
|--------|----------|--------------|
| **Docker Compose** | Quick setup, all-in-one | Not needed (auto-setup) |
| **Apple container** | Native local stack on macOS 26 | Not needed (auto-setup) |
| **Binary Install** | Production servers, systemd | Web-based wizard |

## Files

| File | Description |
|------|-------------|
| `docker-compose.yml` | Docker Compose configuration (named volumes) |
| `docker-compose.local.yml` | Docker Compose configuration (local directories, easy migration) |
| `docker-deploy.sh` | **One-click Docker deployment script (recommended)** |
| `apple-container.sh` | Native Apple `container` lifecycle script |
| `APPLE_CONTAINER.md` | Apple `container` deployment and operations guide |
| `.env.example` | Container environment variables template |
| `DOCKER.md` | Docker Hub documentation |
| `install.sh` | One-click binary installation script |
| `install-datamanagementd.sh` | datamanagementd 一键安装脚本 |
| `sub2api.service` | Systemd service unit file |
| `sub2api-datamanagementd.service` | datamanagementd systemd service unit file |
| `DATAMANAGEMENTD_CN.md` | datamanagementd 部署与联动说明（中文） |
| `config.example.yaml` | Example configuration file |
| `EDGE_SECURITY.md` | Reverse proxy, CDN/WAF, trusted proxy, and ingress hardening guide |
| `spa/` | SPA bundle contract check used by CI and `make verify-spa` |

## 内置充值钱包部署

加密货币充值的钱包管理、地址派生和交易签名均在主 `sub2api` 进程内运行。标准 Docker 环境只需一个 `sub2api` 应用服务及其 PostgreSQL、Redis 依赖；使用外部数据库和缓存时，`docker-compose.standalone.yml` 只启动 `sub2api`。

- 不再构建、打包或启动独立 signer；无需额外签名容器、socket、policy 文件或 SQLite state，也不再配置 `signer_socket`。保留 `hot_index` 字段，但配置校验只接受 `0`。
- 钱包密文保存在主 PostgreSQL 的 `settings` 表，键名 `crypto.signer.vault` 仅为兼容已有数据。钱包审计继续写入历史表 `crypto_signer_audit`；263 迁移原文及其 schema 保持不变，不能为改名重写迁移或破坏 checksum。
- 钱包种子使用持久安装密钥派生的独立 AES-256-GCM 密钥加密。首次导入两份不同的 BIP39 助记词并通过新的 2FA 即可，无需钱包口令或手动解锁；重启后自动加载。已有密文禁止通过初始化覆盖。
- 通过钱包管理导入、分段导出助记词或更换 Gas 种子，所有风险操作逐次校验后端 2FA。Gas 更换在无未完成归集时立即生效。手动解锁和旧加密文件备份入口已删除。
- 支付开启和钱包初始化前必须先绑定并验证 2FA。`TOTP_ENCRYPTION_KEY` 是权威安装密钥，应从部署环境或 secret 注入；数据库 `security_secrets` 里的同名行只在 env 缺失时作为过渡回退，启动会 WARN。两边都没有且已有密文时启动失败，不会生成新密钥覆盖。已有部署不要轮换该值，迁移步骤见 `deploy/TOTP_KEY_MIGRATION.md`。
- `CRYPTO_ADMIN_USER_IDS`（逗号分隔的现有管理员用户 ID）是支付操作员权限名单。名单为空或包含非法 ID 时，支付管理接口拒绝访问；新增/提权的普通后台管理员不自动获得钱包权限。名单仅在进程启动时读取，网页设置及机器管理密钥不能改写；变更后须重启该实例。
- `crypto-test-release.yml` 只打包一个 Linux amd64、`CGO_ENABLED=0`、带 `embed` 前端的 `sub2api` 二进制，以及版本和构建元数据；保留 `checksums.txt` 校验及隔离 prerelease 流程，不执行部署。

数据库恢复必须保留原持久安装密钥；显式配置的密钥同时保留部署配置，两份助记词可独立离线备份。旧口令加密钱包须先从旧版本导出后受控迁移，不会被自动覆盖。派生路径、管理员 2FA 关闭和服务器一次性授权码见 [支付文档](../docs/PAYMENT_CN.md#内置充值钱包部署与恢复)。

---

## Apple container Deployment

Apple-silicon Macs running macOS 26 can run the complete Sub2API, PostgreSQL, and Redis stack with Apple `container` 1.1.0 or newer:

```bash
./apple-container.sh init
./apple-container.sh up
./apple-container.sh status
./apple-container.sh logs app -f
```

The script uses Apple named volumes, starts dependencies in order, and performs live readiness checks. The application container supervises the Sub2API process so the Web UI's update-and-restart flow can relaunch an updated binary. It does not provide host-level automatic startup; run `./apple-container.sh up` after a host reboot. Docker Compose remains the recommended production deployment path.

See [APPLE_CONTAINER.md](./APPLE_CONTAINER.md) for configuration, upgrades, persistence, networking behavior, and limitations.

---

## Frontend

The frontend is a single Vite SPA bundle embedded into the Go binary with
`-tags=embed`, using Vue and `@nuxt/ui` components. There is no Node/Nitro
runtime: the Go service can serve both the API and the complete static UI.

If Nginx serves a separate UI directory, it must receive the matching complete
frontend artifact too. Verify its `frontend-build.json`, stage a new immutable
directory, and atomically switch the live pointer. Keep the previous directory
and old hashed assets for open browser tabs and rollback. A new backend version
does not prove that a disk-served UI was updated. The embedded UI in the same
release binary remains the fallback source of static assets.

```
browser -> reverse proxy -> Go (127.0.0.1:8080)
                              /api/**  -> API handlers
                              /v1/**   -> gateway (SSE, WebSocket stay here)
                              /assets/ -> hashed static files
                              anything else -> index.html (SPA fallback)
```

The reverse proxy must send API and gateway prefixes straight to Go and only
fall back to `index.html` for everything else. Order matters: a `location /`
that captures `/api/` turns every API call into HTML. Copy
[nginx/sub2api-backend-locations.conf](./nginx/sub2api-backend-locations.conf)
and [nginx/sub2api-spa.conf](./nginx/sub2api-spa.conf); a complete reference
server block is in [nginx/sub2api-spa-server.conf](./nginx/sub2api-spa-server.conf).

Build and verify:

```bash
make build-frontend          # pnpm run build -> backend/internal/web/dist
make verify-spa              # asserts index.html, assets, and no SSR leftovers
make build-backend           # go build -tags=embed
curl -fsS -o /dev/null -w '%{http_code} %{content_type}\n' http://127.0.0.1:8080/
# Expected: 200 text/html (optionally with charset)
```

`deploy/spa/verify-spa-bundle.mjs` fails the build when the bundle has no
`index.html`, references an asset it does not contain, or still carries retired
SSR output — the three ways a static deploy turns into a blank page instead of a
visible error.


## Docker Deployment (Recommended)

### Method 1: One-Click Deployment (Recommended)

Use the automated preparation script for the easiest setup:

```bash
# Download and run the preparation script
curl -sSL https://raw.githubusercontent.com/kiss-kedaya/sub2api/main/deploy/docker-deploy.sh | bash

# Or download first, then run
curl -sSL https://raw.githubusercontent.com/kiss-kedaya/sub2api/main/deploy/docker-deploy.sh -o docker-deploy.sh
chmod +x docker-deploy.sh
./docker-deploy.sh
```

**What the script does:**
- Downloads `docker-compose.local.yml` and `.env.example`
- Automatically generates secure secrets (JWT_SECRET, TOTP_ENCRYPTION_KEY, POSTGRES_PASSWORD)
- Creates `.env` file with generated secrets
- Creates necessary data directories (data/, postgres_data/, redis_data/)
- **Displays generated credentials** (POSTGRES_PASSWORD, JWT_SECRET, etc.)

**After running the script:**
```bash
# Start services
docker compose -f docker-compose.local.yml up -d

# View logs
docker compose -f docker-compose.local.yml logs -f sub2api

# If admin password was auto-generated, find it in logs:
docker compose -f docker-compose.local.yml logs sub2api | grep "admin password"

# Access Web UI
# http://localhost:8080
```

### Method 2: Manual Deployment

If you prefer manual control:

```bash
# Clone repository
git clone https://github.com/kiss-kedaya/sub2api.git
cd sub2api/deploy

# Configure environment
cp .env.example .env
chmod 600 .env
nano .env  # Set POSTGRES_PASSWORD and other required variables

# Generate secure secrets (recommended)
JWT_SECRET=$(openssl rand -hex 32)
TOTP_ENCRYPTION_KEY=$(openssl rand -hex 32)
echo "JWT_SECRET=${JWT_SECRET}" >> .env
echo "TOTP_ENCRYPTION_KEY=${TOTP_ENCRYPTION_KEY}" >> .env

# Create data directories
mkdir -p data postgres_data redis_data

# Start all services using local directory version
docker compose -f docker-compose.local.yml up -d

# View logs (check for auto-generated admin password)
docker compose -f docker-compose.local.yml logs -f sub2api

# Access Web UI
# http://localhost:8080
```

### Deployment Version Comparison

| Version | Data Storage | Migration | Best For |
|---------|-------------|-----------|----------|
| **docker-compose.local.yml** | Local directories (./data, ./postgres_data, ./redis_data) | ✅ Easy (tar entire directory) | Production, need frequent backups/migration |
| **docker-compose.yml** | Named volumes (/var/lib/docker/volumes/) | ⚠️ Requires docker commands | Simple setup, don't need migration |

**Recommendation:** Use `docker-compose.local.yml` (deployed by `docker-deploy.sh`) for easier data management and migration.

### How Auto-Setup Works

When using Docker Compose with `AUTO_SETUP=true`:

1. On first run, the system automatically:
   - Connects to PostgreSQL and Redis
   - Applies database migrations (SQL files in `backend/migrations/*.sql`) and records them in `schema_migrations`
   - Generates JWT secret (if not provided)
   - Creates admin account (password auto-generated if not provided)
   - Writes config.yaml

2. No manual Setup Wizard needed - just configure `.env` and start

3. If `ADMIN_PASSWORD` is not set, check logs for the generated password:
   ```bash
   docker compose logs sub2api | grep "admin password"
   ```

### Startup and Database Recovery

Sub2API applies database migrations during application startup. PostgreSQL can
remain in its recovery/startup phase briefly after a host or Docker daemon
restart. The application retries transient PostgreSQL startup and connection
errors with bounded exponential backoff, then starts automatically when the
database becomes ready. Authentication errors, migration checksum mismatches,
SQL errors, and other permanent configuration or data errors fail immediately.

The Compose example also uses a PostgreSQL health check that verifies both
server readiness and a simple SQL query. `depends_on: condition: service_healthy`
controls dependency ordering for a fresh Compose start, but it is not a
replacement for application-level retries when Docker restores existing
containers after a host restart.

For systemd deployments, keep `Restart=always` and `RestartSec` configured in
`sub2api.service`; the application retry covers transient database startup,
while systemd remains the supervisor for permanent process exits. For
Kubernetes, use a PostgreSQL readiness probe and retain the Sub2API startup
retry behavior; configure the application liveness probe separately so a
database recovery period is not treated as a permanent process failure.

### Database Migration Notes (PostgreSQL)

- Migrations are applied in lexicographic order (e.g. `001_...sql`, `002_...sql`).
- `schema_migrations` tracks applied migrations (filename + checksum).
- Migrations are forward-only; rollback requires a DB backup restore or a manual compensating SQL script.
- Before any upgrade, take a full database backup. Never let a migration containing `DROP` run through the default auto-apply path (`DATABASE_MIGRATION_MODE=apply`); apply destructive migrations deliberately, out of band.

#### Online Updates in `DATABASE_MIGRATION_MODE=validate`

When `DATABASE_MIGRATION_MODE=validate` is active and you trigger an in-place
binary update (`UPDATE_STRATEGY=binary` / `runtime`) from the admin UI:

1. **Checksum & config consistency checks**: The updater requires `checksums.txt`
   and verifies the downloaded release archive before running the target binary.
   It also reloads the current on-disk/environment database configuration via an
   isolated config reader and aborts if database settings changed since startup
   (asking you to restart first so backup and migration always target the same
   database).
2. **Pre-migration check & full local backup**: The updater invokes the target
   binary with `-check-migrations`. If no migrations are pending, backup and
   migration steps are skipped. If migrations are pending, it writes a **full**
   PostgreSQL snapshot (`pg_dump --clean --if-exists --lock-wait-timeout=30s`,
   ignoring `backup.exclude_table_data`) under `DATA_DIR/update-backups/`
   (`/app/data/update-backups/` in Docker) before running `-migrate-only` and a
   final `-check-migrations` verification. This requires `pg_dump` (included in
   the release image).
3. **Backup retention & `backup.max_archive_bytes` semantics**:
   - **Retention**: After each successful pre-migration backup, the updater
     retains the latest **5** managed backups (`sub2api-before-update-*.sql.gz`
     or `.sql.gz.age`) in `DATA_DIR/update-backups/` and best-effort prunes older
     managed files (cleanup warnings never abort an upgrade; operator-placed
     files and symlinks are left untouched). On tight disks, archive or remove
     old backups proactively.
   - **Size cap (`backup.max_archive_bytes`) & encryption (`backup.age_recipients`)**:
     Pre-migration backups reuse `backup.age_recipients` and
     `backup.max_archive_bytes` (`0` = unlimited). Because an upgrade backup
     always dumps **all** tables (even if scheduled backups use
     `backup.exclude_table_data` for smaller critical-only snapshots), a small
     positive `backup.max_archive_bytes` sized for critical snapshots can reject
     the full pre-migration dump and halt the update before any migration runs.
     Raise `backup.max_archive_bytes` or set it to `0` if your full database
     archive exceeds the scheduled snapshot cap.
4. **Failure recovery & timeout protection**: Download, backup, and migration
   stages use bounded sub-budgets and verify sufficient remaining timeout budget
   before starting `-migrate-only` so migrations are not `SIGKILL`ed mid-flight.
   Any failed check, backup, or migration prevents binary replacement. Because
   an earlier SQL migration can commit before a later one fails, the saved
   backup is always preserved on migration failure for manual PostgreSQL
   restore.
5. **Single-instance boundary vs. zero-downtime blue-green rollouts**:
   - **Not zero-downtime**: In-place `UPDATE_STRATEGY=binary` updates a single
     running process. While migrations run before swapping the binary (avoiding
     crash-loop 503s and corruption), activating the new binary still requires
     restarting that process, which interrupts active connections briefly.
     Moreover, because the old version keeps serving during `-migrate-only`,
     this path is only safe for **forward-compatible** (expand-only) migrations;
     releases requiring schema downtime still need an offline maintenance window.
   - **For true zero-downtime (blue-green / multi-node)**: Keep
     `UPDATE_STRATEGY=disabled` and run an external reverse-proxy + systemd
     blue-green rollout (backup → new binary `-migrate-only` → start new version
     on standby port → verify `/health` and `/` → shift upstream traffic → drain
     old connections → stop old instance), or use `UPDATE_STRATEGY=orchestrated`
     backed by a host-side rolling/blue-green orchestrator script.

**Verify `users.allowed_groups` → `user_allowed_groups` backfill**

During the incremental GORM→Ent migration, `users.allowed_groups` (legacy `BIGINT[]`) is being replaced by a normalized join table `user_allowed_groups(user_id, group_id)`.

Run this query to compare the legacy data vs the join table:

```sql
WITH old_pairs AS (
  SELECT DISTINCT u.id AS user_id, x.group_id
  FROM users u
  CROSS JOIN LATERAL unnest(u.allowed_groups) AS x(group_id)
  WHERE u.allowed_groups IS NOT NULL
)
SELECT
  (SELECT COUNT(*) FROM old_pairs)           AS old_pair_count,
  (SELECT COUNT(*) FROM user_allowed_groups) AS new_pair_count;
```

### datamanagementd（数据管理）联动

如需启用管理后台“数据管理”功能，请额外部署宿主机 `datamanagementd`：

- 主进程固定探测 `/tmp/sub2api-datamanagement.sock`
- Docker 场景下需把宿主机 Socket 挂载到容器内同路径
- 详细步骤见：`deploy/DATAMANAGEMENTD_CN.md`

### Commands

For **local directory version** (docker-compose.local.yml):

```bash
# Start services
docker compose -f docker-compose.local.yml up -d

# Stop services
docker compose -f docker-compose.local.yml down

# View logs
docker compose -f docker-compose.local.yml logs -f sub2api

# Restart Sub2API only
docker compose -f docker-compose.local.yml restart sub2api

# Update to latest version
docker compose -f docker-compose.local.yml pull
docker compose -f docker-compose.local.yml up -d

# Remove all data (caution!)
docker compose -f docker-compose.local.yml down
rm -rf data/ postgres_data/ redis_data/
```

For **named volumes version** (docker-compose.yml):

```bash
# Start services
docker compose up -d

# Stop services
docker compose down

# View logs
docker compose logs -f sub2api

# Restart Sub2API only
docker compose restart sub2api

# Update to latest version
docker compose pull
docker compose up -d

# Remove all data (caution!)
docker compose down -v
```

### Environment Variables

| Variable | Required | Default | Description |
|----------|----------|---------|-------------|
| `POSTGRES_PASSWORD` | **Yes** | - | PostgreSQL password |
| `JWT_SECRET` | **Recommended** | *(auto-generated)* | JWT secret (fixed for persistent sessions) |
| `TOTP_ENCRYPTION_KEY` | **Yes** | *(transitional DB fallback)* | TOTP/payment installation key (64 hex chars, fixed; env is authoritative) |
| `SERVER_PORT` | No | `8080` | Server port |
| `ADMIN_EMAIL` | No | `admin@sub2api.local` | Admin email |
| `ADMIN_PASSWORD` | No | *(auto-generated)* | Admin password |
| `TZ` | No | `Asia/Shanghai` | Timezone |
| `UPDATE_GITHUB_TOKEN` | No | *(empty)* | Token for `api.github.com` release checks only; asset downloads remain anonymous. |
| `GEMINI_OAUTH_CLIENT_ID` | No | *(builtin)* | Google OAuth client ID (Gemini OAuth). Leave empty to use the built-in Gemini CLI client. |
| `GEMINI_OAUTH_CLIENT_SECRET` | No | *(builtin)* | Google OAuth client secret (Gemini OAuth). Leave empty to use the built-in Gemini CLI client. |
| `GEMINI_OAUTH_SCOPES` | No | *(default)* | OAuth scopes (Gemini OAuth) |
| `GEMINI_QUOTA_POLICY` | No | *(empty)* | JSON overrides for Gemini local quota simulation (Code Assist only). |

See `.env.example` for all available options.

> **Note:** The `docker-deploy.sh` script automatically generates `JWT_SECRET`, `TOTP_ENCRYPTION_KEY`, and `POSTGRES_PASSWORD` for you.

### Easy Migration (Local Directory Version)

When using `docker-compose.local.yml`, all data is stored in local directories, making migration simple:

```bash
# On source server: Stop services and create archive
cd /path/to/deployment
docker compose -f docker-compose.local.yml down
cd ..
tar czf sub2api-complete.tar.gz deployment/

# Transfer to new server
scp sub2api-complete.tar.gz user@new-server:/path/to/destination/

# On new server: Extract and start
tar xzf sub2api-complete.tar.gz
cd deployment/
docker compose -f docker-compose.local.yml up -d
```

Your entire deployment (configuration + data) is migrated!

---

## Gemini OAuth Configuration

Sub2API supports three methods to connect to Gemini:

### Method 1: Code Assist OAuth (Recommended for GCP Users)

**No configuration needed** - always uses the built-in Gemini CLI OAuth client (public).

1. Leave `GEMINI_OAUTH_CLIENT_ID` and `GEMINI_OAUTH_CLIENT_SECRET` empty
2. In the Admin UI, create a Gemini OAuth account and select **"Code Assist"** type
3. Complete the OAuth flow in your browser

> Note: Even if you configure `GEMINI_OAUTH_CLIENT_ID` / `GEMINI_OAUTH_CLIENT_SECRET` for AI Studio OAuth,
> Code Assist OAuth will still use the built-in Gemini CLI client.

**Requirements:**
- Google account with access to Google Cloud Platform
- A GCP project (auto-detected or manually specified)

**How to get Project ID (if auto-detection fails):**
1. Go to [Google Cloud Console](https://console.cloud.google.com/)
2. Click the project dropdown at the top of the page
3. Copy the Project ID (not the project name) from the list
4. Common formats: `my-project-123456` or `cloud-ai-companion-xxxxx`

### Method 2: AI Studio OAuth (For Regular Google Accounts)

Requires your own OAuth client credentials.

**Step 1: Create OAuth Client in Google Cloud Console**

1. Go to [Google Cloud Console - Credentials](https://console.cloud.google.com/apis/credentials)
2. Create a new project or select an existing one
3. **Enable the Generative Language API:**
   - Go to "APIs & Services" → "Library"
   - Search for "Generative Language API"
   - Click "Enable"
4. **Configure OAuth Consent Screen** (if not done):
   - Go to "APIs & Services" → "OAuth consent screen"
   - Choose "External" user type
   - Fill in app name, user support email, developer contact
   - Add scopes: `https://www.googleapis.com/auth/generative-language.retriever` (and optionally `https://www.googleapis.com/auth/cloud-platform`)
   - Add test users (your Google account email)
5. **Create OAuth 2.0 credentials:**
   - Go to "APIs & Services" → "Credentials"
   - Click "Create Credentials" → "OAuth client ID"
   - Application type: **Web application** (or **Desktop app**)
   - Name: e.g., "Sub2API Gemini"
   - Authorized redirect URIs: Add `http://localhost:1455/auth/callback`
6. Copy the **Client ID** and **Client Secret**
7. **⚠️ Publish to Production (IMPORTANT):**
   - Go to "APIs & Services" → "OAuth consent screen"
   - Click "PUBLISH APP" to move from Testing to Production
   - **Testing mode limitations:**
     - Only manually added test users can authenticate (max 100 users)
     - Refresh tokens expire after 7 days
     - Users must be re-added periodically
   - **Production mode:** Any Google user can authenticate, tokens don't expire
   - Note: For sensitive scopes, Google may require verification (demo video, privacy policy)

**Step 2: Configure Environment Variables**

```bash
GEMINI_OAUTH_CLIENT_ID=your-client-id.apps.googleusercontent.com
GEMINI_OAUTH_CLIENT_SECRET=GOCSPX-your-client-secret

# 可选：如需使用 Gemini CLI 内置 OAuth Client（Code Assist / Google One）
# 安全说明：本仓库不会内置该 client_secret，请在运行环境通过环境变量注入。
# GEMINI_CLI_OAUTH_CLIENT_SECRET=GOCSPX-your-built-in-secret
```

**Step 3: Create Account in Admin UI**

1. Create a Gemini OAuth account and select **"AI Studio"** type
2. Complete the OAuth flow
   - After consent, your browser will be redirected to `http://localhost:1455/auth/callback?code=...&state=...`
   - Copy the full callback URL (recommended) or just the `code` and paste it back into the Admin UI

### Method 3: API Key (Simplest)

1. Go to [Google AI Studio](https://aistudio.google.com/app/apikey)
2. Click "Create API key"
3. In Admin UI, create a Gemini **API Key** account
4. Paste your API key (starts with `AIza...`)

### Comparison Table

| Feature | Code Assist OAuth | AI Studio OAuth | API Key |
|---------|-------------------|-----------------|---------|
| Setup Complexity | Easy (no config) | Medium (OAuth client) | Easy |
| GCP Project Required | Yes | No | No |
| Custom OAuth Client | No (built-in) | Yes (required) | N/A |
| Rate Limits | GCP quota | Standard | Standard |
| Best For | GCP developers | Regular users needing OAuth | Quick testing |

---

## Binary Installation

For production servers using systemd.

### One-Line Installation

```bash
curl -sSL https://raw.githubusercontent.com/kiss-kedaya/sub2api/main/deploy/install.sh | sudo bash
```

### Manual Installation

1. Download the latest release from [GitHub Releases](https://github.com/Wei-Shaw/sub2api/releases)
2. Extract and copy the binary to `/opt/sub2api/`
3. Copy `sub2api.service` to `/etc/systemd/system/`
4. Run:
   ```bash
   sudo systemctl daemon-reload
   sudo systemctl enable sub2api
   sudo systemctl start sub2api
   ```
5. Open the Setup Wizard in your browser to complete configuration

### Commands

```bash
# Install
sudo ./install.sh

# Upgrade
sudo ./install.sh upgrade

# Uninstall
sudo ./install.sh uninstall
```

### Service Management

```bash
# Start the service
sudo systemctl start sub2api

# Stop the service
sudo systemctl stop sub2api

# Restart the service
sudo systemctl restart sub2api

# Check status
sudo systemctl status sub2api

# View logs
sudo journalctl -u sub2api -f

# Enable auto-start on boot
sudo systemctl enable sub2api
```

### Configuration

#### Server Address and Port

During installation, you will be prompted to configure the server listen address and port. These settings are stored in the systemd service file as environment variables.

To change after installation:

1. Edit the systemd service:
   ```bash
   sudo systemctl edit sub2api
   ```

2. Add or modify:
   ```ini
   [Service]
   Environment=SERVER_HOST=0.0.0.0
   Environment=SERVER_PORT=3000
   ```

3. Reload and restart:
   ```bash
   sudo systemctl daemon-reload
   sudo systemctl restart sub2api
   ```

#### Gemini OAuth Configuration

If you need to use AI Studio OAuth for Gemini accounts, add the OAuth client credentials to the systemd service file:

1. Edit the service file:
   ```bash
   sudo nano /etc/systemd/system/sub2api.service
   ```

2. Add your OAuth credentials in the `[Service]` section (after the existing `Environment=` lines):
   ```ini
   Environment=GEMINI_OAUTH_CLIENT_ID=your-client-id.apps.googleusercontent.com
   Environment=GEMINI_OAUTH_CLIENT_SECRET=GOCSPX-your-client-secret
   ```

   如需使用“内置 Gemini CLI OAuth Client”（Code Assist / Google One），还需要注入：
   ```ini
   Environment=GEMINI_CLI_OAUTH_CLIENT_SECRET=GOCSPX-your-built-in-secret
   ```

3. Reload and restart:
   ```bash
   sudo systemctl daemon-reload
   sudo systemctl restart sub2api
   ```

> **Note:** Code Assist OAuth does not require any configuration - it uses the built-in Gemini CLI client.
> See the [Gemini OAuth Configuration](#gemini-oauth-configuration) section above for detailed setup instructions.

#### Application Configuration

The main config file is at `/etc/sub2api/config.yaml` (created by Setup Wizard).

### Prerequisites

- Linux server (Ubuntu 20.04+, Debian 11+, CentOS 8+, etc.)
- PostgreSQL 14+
- Redis 6+
- systemd

### Directory Structure

```
/opt/sub2api/
├── sub2api              # Main binary
├── sub2api.backup       # Backup (after upgrade)
└── data/                # Runtime data

/etc/sub2api/
└── config.yaml          # Configuration file
```

---

## Troubleshooting

### Docker

For **local directory version**:

```bash
# Check container status
docker compose -f docker-compose.local.yml ps

# View detailed logs
docker compose -f docker-compose.local.yml logs --tail=100 sub2api

# Check database connection
docker compose -f docker-compose.local.yml exec postgres pg_isready

# Check Redis connection
docker compose -f docker-compose.local.yml exec redis redis-cli ping

# Restart all services
docker compose -f docker-compose.local.yml restart

# Check data directories
ls -la data/ postgres_data/ redis_data/
```

For **named volumes version**:

```bash
# Check container status
docker compose ps

# View detailed logs
docker compose logs --tail=100 sub2api

# Check database connection
docker compose exec postgres pg_isready

# Check Redis connection
docker compose exec redis redis-cli ping

# Restart all services
docker compose restart
```

### Binary Install

```bash
# Check service status
sudo systemctl status sub2api

# View recent logs
sudo journalctl -u sub2api -n 50

# Check config file
sudo cat /etc/sub2api/config.yaml

# Check PostgreSQL
sudo systemctl status postgresql

# Check Redis
sudo systemctl status redis
```

### Common Issues

1. **Port already in use**: Change `SERVER_PORT` in `.env` or systemd config
2. **Database connection failed**: Check PostgreSQL is running and credentials are correct
3. **Redis connection failed**: Check Redis is running and password is correct
4. **Permission denied**: Ensure proper file ownership for binary install

---

## TLS Fingerprint Configuration

Sub2API supports TLS fingerprint simulation to make requests appear as if they come from the official Claude CLI (Node.js client).

> **💡 Tip:** Visit **[tls.sub2api.org](https://tls.sub2api.org/)** to get TLS fingerprint information for different devices and browsers.

### Default Behavior

- Built-in `claude_cli_v2` profile simulates Node.js 20.x + OpenSSL 3.x
- JA3 Hash: `1a28e69016765d92e3b381168d68922c`
- JA4: `t13d5911h1_a33745022dd6_1f22a2ca17c4`
- Profile selection: `accountID % profileCount`

### Configuration

```yaml
gateway:
  tls_fingerprint:
    enabled: true  # Global switch
    profiles:
      # Simple profile (uses default cipher suites)
      profile_1:
        name: "Profile 1"

      # Profile with custom cipher suites (use compact array format)
      profile_2:
        name: "Profile 2"
        cipher_suites: [4866, 4867, 4865, 49199, 49195, 49200, 49196]
        curves: [29, 23, 24]
        point_formats: 0

      # Another custom profile
      profile_3:
        name: "Profile 3"
        cipher_suites: [4865, 4866, 4867, 49199, 49200]
        curves: [29, 23, 24, 25]
```

### Shared-database test instance

The optional Windows helpers under `backend/` resolve executables relative to
their script directory. Local state defaults to `%LOCALAPPDATA%\sub2api-dev`;
set `SUB2API_DEV_STATE_DIR` to reuse an existing development state directory and
`SUB2API_DEV_POSTGRES_BIN` to select a portable PostgreSQL `bin` directory.
The helpers use the administrator credentials already configured by the local
installation and do not create or print a default password.

`CRYPTO_ADMIN_TEST_MODE=true` retains a separate instance JWT key, requires
`DATABASE_MIGRATION_MODE=validate` and a persistent installation encryption key
(loaded from the database, or explicitly supplied for an isolated instance), suppresses
startup data backfills, and disables proactive background jobs. By default it
also restricts routes and wallet operations to read-only review.

An operator may explicitly set `CRYPTO_ADMIN_TEST_WRITE_ENABLED=true` to restore
normal application routes and payment administration writes. Existing login,
administrator permissions, payment operator allowlist, HTTPS/loopback requirement
and per-operation backend TOTP verification still apply. Wallets stay locked at
startup; only an explicit authenticated, 2FA-verified action can initialize seeds. Persisted managed seeds load automatically.
Automatic scans, sweeps and other shared workers remain disabled. Malformed gate
values never enable writes. This switch cannot grant database privileges: use a
dedicated non-superuser login with the intended application DML privileges.

These writes affect the shared production data. To restore read-only operation,
remove the write opt-in, restore the read-only database login and restart only
the independent test service. Keep the test listener on loopback behind an SSH
tunnel, with independent Redis and JWT credentials.

### Profile Fields

| Field | Type | Description |
|-------|------|-------------|
| `name` | string | Display name (required) |
| `cipher_suites` | []uint16 | Cipher suites in decimal. Empty = default |
| `curves` | []uint16 | Elliptic curves in decimal. Empty = default |
| `point_formats` | []uint8 | EC point formats. Empty = default |

### Common Values Reference

**Cipher Suites (TLS 1.3):** `4865` (AES_128_GCM), `4866` (AES_256_GCM), `4867` (CHACHA20)

**Cipher Suites (TLS 1.2):** `49195`, `49196`, `49199`, `49200` (ECDHE variants)

**Curves:** `29` (X25519), `23` (P-256), `24` (P-384), `25` (P-521)
