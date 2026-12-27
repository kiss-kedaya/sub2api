# Crypto Deposit Mode 3: Keyless CREATE2 Auto-Sweep Guide

> [中文实战手册](CRYPTO_MODE3_FORWARDER_CN.md) | [Contract Spec & ABI Reference](../contracts/evm-forwarder/README.md) | [Payment Guide](PAYMENT.md)

Mode 3 (`create2_forwarder`) is Sub2API's **optional** EVM on-chain deposit and auto-sweep architecture (default OFF). It replaces per-user HD EOA private-key addresses with deterministic, keyless, zero-storage minimalist forwarder contracts — enabling **24/7 automated sweeping** across **v1 immutable**, **v2 UUPS upgradeable + 48h timelock**, and the latest **v3 Ephemeral "Burn-After-Reading" EIP-6780 + UUPS timelock** edition (same-tx `CREATE2 + SELFDESTRUCT` keeping every deposit address permanently at `code = 0x, nonce = 0` before and after every sweep so mobile/Web3 wallets never show contract-address warnings while keeping addresses permanent forever) so that **even a full server, database, and operator key compromise cannot steal funds**.

---

## Table of Contents

- [One-Line Comparison of the Three Modes](#one-line-comparison-of-the-three-modes)
- [Mode 3 v3 (Ephemeral EIP-6780 + UUPS Timelock — Recommended)](#mode-3-v3-ephemeral-eip-6780--uups-timelock--recommended)
- [Mode 3 v2 (UUPS Upgradeable + Permanent Addresses)](#mode-3-v2-uups-upgradeable--permanent-addresses)
  - [v1 Immutable vs v2 UUPS + Timelock Comparison](#v1-immutable-vs-v2-uups--timelock-comparison)
  - [Why Zero Constructor Args on `KedayaDepositReceiverV2` Keep User Addresses Permanent Forever](#why-zero-constructor-args-on-kedayadepositreceiverv2-keep-user-addresses-permanent-forever)
  - [How the 48h Timelock + `onlyOwnerOrTreasury` Cancel Prevents Both Server Compromise and Rogue-Owner Drain](#how-the-48h-timelock--onlyownerortreasury-cancel-prevents-both-server-compromise-and-rogue-owner-drain)
  - [Zero-Downtime Migration: Mode 1 + Mode 3 v1 -> Mode 3 v2](#zero-downtime-migration-mode-1--mode-3-v1---mode-3-v2)
  - [Cold-Wallet Operational Runbook (Treasury Rotation / UUPS Upgrades / Timelock)](#cold-wallet-operational-runbook-treasury-rotation--uups-upgrades--timelock)
- [Core Roles & Fund Flow](#core-roles--fund-flow)
- [Frequently Asked Questions (Must Read)](#frequently-asked-questions-must-read)
- [Step-by-Step Deployment Guide (v1 Baseline)](#step-by-step-deployment-guide-v1-baseline)
  - [Step 1: Prepare 3 Separated Wallets & Verify the CREATE2 Proxy](#step-1-prepare-3-separated-wallets--verify-the-create2-proxy)
  - [Step 2: Install Foundry, Lock a Git Tag, Build & Test](#step-2-install-foundry-lock-a-git-tag-build--test)
  - [Step 3: Multi-Chain Same-Address Deployment of KedayaDepositHub](#step-3-multi-chain-same-address-deployment-of-kedayadeposithub)
  - [Step 4: Minimal On-Chain Configuration by OWNER](#step-4-minimal-on-chain-configuration-by-owner)
  - [Step 5: Configure Backend Env Vars (Key Isolation + Process Pinning)](#step-5-configure-backend-env-vars-key-isolation--process-pinning)
  - [Step 6: Enable Mode 3 in Admin Settings & Legacy Rotation](#step-6-enable-mode-3-in-admin-settings--legacy-rotation)
  - [Step 7: Isolated Smoke-Salt Test & Sourcify Verification](#step-7-isolated-smoke-salt-test--sourcify-verification)
- [Operational & Scanning Boundaries](#operational--scanning-boundaries)

---

## One-Line Comparison of the Three Modes

| Mode | Summary | Deposit UX | Sweeping & Custody Security |
| --- | --- | --- | --- |
| **Mode 1 (HD EOA per-user)** | Dedicated BIP-44 EOA private-key address per user | Send any amount anytime to personal address | Requires hot signing or unlocking Shamir 2-of-3 shards (Share B) plus per-address gas top-ups |
| **Mode 2 (Shared-address orders)** | Shared collection address matched by unique amount + expiry | Create an order and transfer the exact quoted amount before expiry | Direct to collection address; no second-hop sweep |
| **Mode 3 (CREATE2 keyless forwarder)** | Deterministic stateless forwarder contract per user | Send any amount anytime; one shared EVM address across enabled chains | **24/7 gas-only auto-sweep**; zero per-address gas top-up, no Shamir unlock, and **funds cannot be redirected even if the server is hacked** |

**Coexistence & Backward Compatibility:**

- **Solana remains unchanged**: Mode 3 applies only to EVM chains (primary 4 chains: `bsc`, `ethereum`, `polygon`, `plasma`; contracts and backend also support optional L2s `arbitrum`, `base`, `xlayer`). Solana stays on its existing Vault / multisig path.
- **Legacy Mode 1 & v1 addresses stay creditable forever**: Turning on Mode 3 (or upgrading from v1 to v2) never deletes or disables historical addresses. Even when `auto_rotate_legacy` rotates existing users to new addresses, their prior Mode 1 HD EOA and Mode 3 v1 forwarder addresses stay permanently watched in `legacy` status so transfers to old addresses continue to auto-credit and auto-sweep with zero lost funds.

---

## Mode 3 v3 (Ephemeral EIP-6780 + UUPS Timelock — Recommended)

Mode 3 v3 retains every v2 guarantee (keyless receivers, zero `delegatecall`, UUPS upgrades, 48h timelock, `onlyOwnerOrTreasury` instant veto, permanent user deposit addresses across upgrades and treasury rotations) and replaces persistent child receivers with **`KedayaDepositReceiverV3`** (EIP-6780 same-tx `CREATE2 + SELFDESTRUCT`) managed by **`KedayaDepositHubV3`** (`hubVersion() == 3`).

| Dimension | v1 (Immutable) | v2 (UUPS Persistent Receiver) | v3 (Ephemeral EIP-6780 + UUPS — Recommended) |
| --- | --- | --- | --- |
| **Post-sweep on-chain state** | Permanent bytecode (1,721 B) | Permanent bytecode (1,857 B) | **Always `code = 0x, nonce = 0` (clean EOA appearance)** |
| **Wallet / CEX "contract address" warning** | Triggered after 1st sweep | Triggered after 1st sweep | **Never triggered** (verified on mainnet with Binance Web3 Wallet) |
| **Strict 21,000-gas native transfers** | Requires 2,300-gas receive | Requires 2,300-gas receive | **Natively supported (zero contract code)** |
| **ERC-20 + residual native co-sweep** | Two separate transactions | Two separate transactions | **Single atomic `sweepERC20` tx** emits both events; Go sweeper records idempotently (zero DDL) |
| **UUPS upgrades + 48h treasury rotation** | Not supported | Supported (permanent addresses) | **Supported (permanent addresses + 4-queue timelock defense)** |
| **Admin UI badge** | `v1 · Immutable` | `v2 UUPS · Upgradeable` | **`v3 Ephemeral · UUPS`** |

### Deploying Mode 3 v3 (`DeployV3.s.sol`) & Three-Generation Coexistence

> **CRITICAL — Do NOT in-place UUPS-upgrade a live v2 Proxy to v3**: `KedayaDepositHubV2` and `KedayaDepositHubV3` use distinct ERC-7201 storage namespaces and receiver `initCodeHash` values. Never call `scheduleUpgrade` on a live v2 Proxy targeting `KedayaDepositHubV3`; always deploy a fresh v3 Proxy via `DeployV3.s.sol` and retain v1 + v2 in `CRYPTO_FORWARDER_PIN_RETIRED_HUBS`.

```bash
cd contracts/evm-forwarder
forge build --sizes && forge test -vvv

# Chain 1 (dry-run without --broadcast first):
TREASURY_ADDRESS=0xYourColdTreasury... \
INITIAL_OWNER=0xYourColdOwner... \
INITIAL_GOVERNANCE_DELAY=172800 \
forge script script/DeployV3.s.sol:DeployKedayaDepositHubV3 \
  --rpc-url https://rpc.example.com --broadcast --keystore /path/to/disposable-deployer.json

# Chains 2..N (fail-closed address pins):
TREASURY_ADDRESS=0xYourColdTreasury... \
INITIAL_OWNER=0xYourColdOwner... \
INITIAL_GOVERNANCE_DELAY=172800 \
EXPECTED_IMPL_ADDRESS=0xYourV3HubImpl... \
EXPECTED_HUB_ADDRESS=0xYourV3HubProxy... \
forge script script/DeployV3.s.sol:DeployKedayaDepositHubV3 \
  --rpc-url https://rpc.example.com --broadcast --keystore /path/to/disposable-deployer.json
```

Place both retired v1 and retired v2 Hub specs in `CRYPTO_FORWARDER_PIN_RETIRED_HUBS` (`[v1Spec, v2Spec]`), pin `CRYPTO_FORWARDER_PIN_HUB` and `CRYPTO_FORWARDER_PIN_INIT_CODE_HASH` to v3, and keep `auto_rotate_legacy: true`. Mode 1 HD EOA, retired v1, retired v2, and active v3 addresses all auto-credit and auto-sweep concurrently with zero downtime and zero lost deposits.

---

## Mode 3 v2 (UUPS Upgradeable + Permanent Addresses)

Mode 3 v2 preserves every core safety and compatibility property of v1 (keyless child contracts, zero `delegatecall`, `~60 gas` `receive()`, gas-only 24/7 `Operator` sweeping) while solving long-term production evolution via **`KedayaDepositHubProxy` (minimal self-contained ERC-1967 proxy) + `KedayaDepositHubV2` (UUPS + ERC-7201 namespaced storage) + `KedayaDepositReceiverV2` (zero-constructor-arg child contract)**: **future Hub upgrades and cold-treasury wallet rotations never change user deposit addresses**.

### v1 Immutable vs v2 UUPS + Timelock Comparison

| Dimension | Mode 3 v1 (Immutable) | Mode 3 v2 (UUPS + Timelock) |
| --- | --- | --- |
| **Hub contract architecture** | Single immutable `KedayaDepositHub` | `KedayaDepositHubProxy` (minimal ERC-1967 proxy, zero external deps, no public admin selectors) + `KedayaDepositHubV2` (UUPS + ERC-7201 namespaced storage + `__gap`) |
| **Child receiver constructor** | `KedayaDepositReceiver(address treasury_)` (bakes `immutable TREASURY`) | `KedayaDepositReceiverV2()` (**zero constructor arguments**; only `immutable HUB = msg.sender`) |
| **Cold-treasury rotation** | Immutable; requires deploying a new Hub, draining the old Hub via `CRYPTO_FORWARDER_PIN_RETIRED_HUBS`, and rotating user addresses | **User addresses stay unchanged**: `OWNER` calls `scheduleTreasuryChange` -> waits 48h timelock -> `executeTreasuryChange`; both counterfactual and already-deployed receivers sweep to the new treasury |
| **Future Hub logic upgrades** | Not supported | **User addresses stay unchanged**: `OWNER` calls `scheduleUpgrade(newImpl, keccak256(initData))` -> waits 48h timelock -> `executeUpgrade(initData)` |
| **Protection against rogue `OWNER`** | No treasury-setter exists in bytecode | **Zero un-timelocked sensitive setters**: treasury change, UUPS upgrade, governance-delay reduction, and ownership transfer all wait `governanceDelay` (recommended `48h`, max 30 days), and either `OWNER` or the separate cold **`TREASURY`** can abort immediately via `cancel*()` (`onlyOwnerOrTreasury`, even while paused) |
| **Child `receive()` & token handling** | `~60 gas`, zero `delegatecall`, zero storage, 2,300-gas safe | Identical: `~60 gas`, zero `delegatecall`, zero storage, 2,300-gas safe, handles void-return ERC-20 (ETH USDT) and asserts `balanceOf(to)` delta > 0 |
| **Backend & Admin UI parity** | Full support; UI badge `v1 · Immutable` | 100% v1 ABI parity (same `"kedaya:deposit:v1:"` salt domain); Admin UI auto-detects `v2 UUPS`, displays implementation + delay, and raises a high-visibility Timelock Alert Banner whenever a change is queued |
| **Best fit** | Teams requiring strict zero-proxy immutability | **Recommended for long-lived deployments**: permanent EVM deposit addresses across cold-wallet rotations and logic upgrades with 48h dual-cold-wallet defense |

### Why Zero Constructor Args on `KedayaDepositReceiverV2` Keep User Addresses Permanent Forever

Under EVM `CREATE2`, every user deposit address is derived strictly from three inputs:

```text
address = keccak256(0xff || factory_hub_address || user_salt || initCodeHash)[12:]
```

- In **v1**, `KedayaDepositReceiver` takes `treasury_` as a constructor argument, which embeds `TREASURY` inside `initCodeHash`. Rotating to a new cold wallet or deploying a new Hub changes `factory_hub_address` or `initCodeHash`, producing new user addresses.
- In **v2**:
  1. **`factory_hub_address` is permanent**: it always points to `KedayaDepositHubProxy` (deployed at the exact same deterministic address across enabled EVM chains). Future upgrades only swap the EIP-1967 implementation slot behind the proxy.
  2. **`initCodeHash` is permanent**: `KedayaDepositReceiverV2` takes **zero constructor arguments** (`initCodeHash = keccak256(type(KedayaDepositReceiverV2).creationCode)` never changes) and binds only `address public immutable HUB = msg.sender;` (the permanent proxy address).
  3. **Dynamic treasury lookup on flush**: whenever `HUB` invokes `flushERC20(token)` or `flushNative()`, the receiver queries `address to = IKedayaTreasurySource(HUB).treasury()`, validates `to != address(0) && to != address(this) && to != HUB`, and transfers 100% strictly to `to` (handling void-return USDT and asserting `balanceOf(to)` delta > 0).
  4. **Direct receiver bytecode (no EIP-1167 proxy)**: the child receiver itself uses zero storage slots and zero `delegatecall`, so `receive()` stays at **~60 gas** and repeat 2,300-gas `.transfer()` / `.send()` deposits never revert.

Result: **both counterfactual (not yet deployed) and already-deployed user deposit addresses stay identical forever across unlimited Hub logic upgrades and cold-treasury rotations.**

### How the 48h Timelock + `onlyOwnerOrTreasury` Cancel Prevents Both Server Compromise and Rogue-Owner Drain

Mode 3 v2 closes both high-severity threat models independently:

1. **Full server + PostgreSQL + `Operator` key compromise**:
   - `Operator` is strictly restricted to the 4 `sweep*` selectors and cannot touch treasury, upgrades, timelock delay, ownership, or pause state.
   - Deposit receivers have zero private keys, and process-level `CRYPTO_FORWARDER_PIN_*` pinning overlays `settings.crypto.config` so DB/admin takeover cannot redirect user allocation to an attacker Hub.
   - Blast radius stays strictly capped to the tiny native gas balance on `Operator`.
2. **Compromised or rogue `OWNER` key (anti-instant-drain defense)**:
   - There is **no** un-timelocked `setTreasury()` or `upgradeToAndCall()` function anywhere in `KedayaDepositHubV2`.
   - `scheduleTreasuryChange`, `scheduleUpgrade`, `scheduleGovernanceDelay`, and timelocked two-step `transferOwnership` all enforce the full on-chain `governanceDelay` (recommended **48 hours = `172800` seconds**, capped at 30 days).
   - **No delay-drop bypass**: reducing `governanceDelay` itself obeys the **current** `governanceDelay` (only increasing the delay via `increaseGovernanceDelay` takes effect immediately as a one-way bootstrap ratchet, e.g. `0 -> 48h`).
   - **Anti-takeover & initData integrity**: the bare implementation constructor calls `_disableInitializers()`, preventing direct takeover; `executeUpgrade(initData)` enforces `keccak256(initData) == pendingUpgradeCallHash` and re-verifies `proxiableUUID() == EIP1967_IMPLEMENTATION_SLOT`.
   - **Dual cold-wallet veto + 4-queue Admin UI alerting**: the moment **any** of the four timelocked queues becomes active on-chain (`pendingTreasury`, `pendingImplementation`, `governanceDelayPending`, or `pendingOwner`), the Admin Crypto Forwarder panel raises a **high-visibility Timelock Alert Banner** (target address or target delay, UTC/local effective timestamp, live countdown — escalating critically to red if `governanceDelay` is being dropped to `0s` or if any ETA has elapsed). The physically separated **`TREASURY`** cold wallet can immediately call `cancelTreasuryChange()`, `cancelUpgrade()`, `cancelGovernanceDelay()`, or `cancelOwnershipTransfer()` (`onlyOwnerOrTreasury`, even while paused) at any time during the 48h window to abort an unexpected change!

### Zero-Downtime Migration: Mode 1 + Mode 3 v1 -> Mode 3 v2

> Requires **zero database DDL migrations**, **zero downtime**, and preserves **zero lost funds** across all three address generations. All `0xYour...` addresses below are neutral placeholders — never commit real production addresses or keys.

**Step 1: Deploy v2 identically across all enabled EVM chains (`KedayaDepositHubV2` + `KedayaDepositHubProxy`)**

Use a disposable deployer EOA with identical `TREASURY_ADDRESS`, `INITIAL_OWNER`, `INITIAL_GOVERNANCE_DELAY`, and salts on every chain via `contracts/evm-forwarder/script/DeployV2.s.sol`:

```bash
cd contracts/evm-forwarder
forge build && forge test -vvv

# Chain 1: dry-run first (omit --broadcast), then broadcast and record implementation, hub (proxy), and receiverInitCodeHash
TREASURY_ADDRESS=0xYourColdTreasury... \
INITIAL_OWNER=0xYourColdOwner... \
INITIAL_GOVERNANCE_DELAY=172800 \
forge script script/DeployV2.s.sol:DeployKedayaDepositHubV2 \
  --rpc-url https://rpc.example.com \
  --broadcast \
  --keystore /path/to/disposable-deployer.json

# Chains 2..N: pass the exact same INITIAL_GOVERNANCE_DELAY and pin EXPECTED_IMPL_ADDRESS + EXPECTED_HUB_ADDRESS (fails closed on any drift)
TREASURY_ADDRESS=0xYourColdTreasury... \
INITIAL_OWNER=0xYourColdOwner... \
INITIAL_GOVERNANCE_DELAY=172800 \
EXPECTED_IMPL_ADDRESS=0xYourV2HubImpl... \
EXPECTED_HUB_ADDRESS=0xYourV2HubProxy... \
forge script script/DeployV2.s.sol:DeployKedayaDepositHubV2 \
  --rpc-url https://rpc.example.com \
  --broadcast \
  --keystore /path/to/disposable-deployer.json
```

Verify on-chain invariants on every deployed chain:

```bash
cast call 0xYourV2HubProxy... "hubVersion()(uint256)" --rpc-url https://rpc.example.com         # == 2
cast call 0xYourV2HubProxy... "implementation()(address)" --rpc-url https://rpc.example.com     # == 0xYourV2HubImpl...
cast call 0xYourV2HubProxy... "treasury()(address)" --rpc-url https://rpc.example.com           # == 0xYourColdTreasury...
cast call 0xYourV2HubProxy... "owner()(address)" --rpc-url https://rpc.example.com              # == 0xYourColdOwner...
cast call 0xYourV2HubProxy... "governanceDelay()(uint64)" --rpc-url https://rpc.example.com     # == 172800 (48h)
cast call 0xYourV2HubProxy... "initCodeHash()(bytes32)" --rpc-url https://rpc.example.com       # identical on all chains
```

**Step 2: Authorize `Operator` and supported stablecoins on the v2 Proxy from cold `OWNER`**

```bash
cast send 0xYourV2HubProxy... "setOperator(address,bool)" 0xYourOperatorRelayer... true \
  --rpc-url https://rpc.example.com --ledger
cast send 0xYourV2HubProxy... "setTokenAllowed(address,bool)" 0xYourChainUSDT... true \
  --rpc-url https://rpc.example.com --ledger
```

**Step 3: Move the retired v1 Hub into `CRYPTO_FORWARDER_PIN_RETIRED_HUBS` and pin the v2 Proxy**

Update environment variables on **all nodes** (public API gateways + isolated crypto worker) and roll cleanly:

```bash
# Active Mode 3 v2 anchors: v2 Proxy + KedayaDepositReceiverV2 initCodeHash
CRYPTO_FORWARDER_PIN_TREASURY=0xYourColdTreasury...
CRYPTO_FORWARDER_PIN_HUB=0xYourV2HubProxy...
CRYPTO_FORWARDER_PIN_INIT_CODE_HASH=0xYourV2InitCodeHash...

# Retired Mode 3 v1 Hub: keeps historical v1 addresses auto-crediting and auto-sweeping to the v1 treasury
CRYPTO_FORWARDER_PIN_RETIRED_HUBS='[{"treasury":"0xYourV1ColdTreasury...","hub_addresses":{"bsc":"0xYourV1RetiredHub...","ethereum":"0xYourV1RetiredHub...","polygon":"0xYourV1RetiredHub...","plasma":"0xYourV1RetiredHub..."},"init_code_hash":"0xYourV1InitCodeHash..."}]'
```

**Step 4: Enable `auto_rotate_legacy = true` and verify tri-generation coexistence**

1. Check **`GET /api/v1/admin/crypto/forwarder/status`** (or the Admin Crypto Forwarder panel):
   - Every enabled EVM chain shows **`v2 UUPS · Upgradeable`**, the expected `Implementation` address, `Timelock: 48h`, and zero pending timelock alerts.
   - Header shows `Retired Hubs Draining · 1`.
2. Ensure `evm_forwarder.enabled = true` and **`evm_forwarder.auto_rotate_legacy = true`**.
3. Verify tri-generation coexistence for existing users:
   - **User Deposit Page (`/api/v1/crypto/deposit-info` & `/api/v1/crypto/deposit-addresses`)**: returns and renders **ONLY** the single active Mode 3 v2 EVM address (never surfaces legacy Mode 1 or Mode 3 v1 addresses). Existing Mode 1 and Mode 3 v1 users lazily receive a fresh v2 address on their next visit while prior rows atomically demote to `status = 'legacy'` (never `disabled`).
   - **Legacy Mode 1 (`hd_eoa`, `legacy`)**: permanently retained in the scanner for automatic deposit crediting and Mode 1 sweeping.
   - **Legacy Mode 3 v1 (`create2_forwarder` on retired Hub, `legacy`)**: permanently retained for automatic crediting AND 24/7 gas-only operator sweeping through `CRYPTO_FORWARDER_PIN_RETIRED_HUBS` (under the same `$1.00` dust floor, 25% gas ratio, and daily tx caps — no Shamir unlock required).
   - **Admin Deposit Addresses Table**: clearly labels each row's **Address Type** (`HD EOA` vs `CREATE2 Forwarder` with its Hub prefix) alongside **Status** (`Legacy (Crediting)` vs `Active`) and automatically hides the private-key export button on keyless `CREATE2 Forwarder` rows.

### Cold-Wallet Operational Runbook (Treasury Rotation / UUPS Upgrades / Timelock)

> Sign all write operations from the cold **`OWNER`** wallet (hardware wallet `--ledger` / `--trezor` or Safe Transaction Builder) against `0xYourV2HubProxy...` on **every enabled EVM chain**. Emergency `cancel*()` calls may be signed by either `OWNER` **or** the current `TREASURY`.

#### 1. Inspect On-Chain Timelock State (Read-Only)

```bash
cast call 0xYourV2HubProxy... "pendingTreasury()(address)" --rpc-url https://rpc.example.com
cast call 0xYourV2HubProxy... "treasuryEffectiveAt()(uint64)" --rpc-url https://rpc.example.com
cast call 0xYourV2HubProxy... "pendingImplementation()(address)" --rpc-url https://rpc.example.com
cast call 0xYourV2HubProxy... "upgradeEffectiveAt()(uint64)" --rpc-url https://rpc.example.com
cast call 0xYourV2HubProxy... "governanceDelay()(uint64)" --rpc-url https://rpc.example.com
cast call 0xYourV2HubProxy... "governanceDelayPending()(bool)" --rpc-url https://rpc.example.com
cast call 0xYourV2HubProxy... "pendingGovernanceDelay()(uint64)" --rpc-url https://rpc.example.com
cast call 0xYourV2HubProxy... "governanceDelayEffectiveAt()(uint64)" --rpc-url https://rpc.example.com
cast call 0xYourV2HubProxy... "pendingOwner()(address)" --rpc-url https://rpc.example.com
cast call 0xYourV2HubProxy... "ownershipEffectiveAt()(uint64)" --rpc-url https://rpc.example.com
```

#### 2. Cold-Treasury Rotation (`A -> B`, Zero User Address Changes)

```bash
# Step A (T+0): OWNER schedules new cold treasury B (triggers the Admin UI Timelock Alert Banner immediately)
cast send 0xYourV2HubProxy... "scheduleTreasuryChange(address)" 0xYourNewColdTreasury... \
  --rpc-url https://rpc.example.com --ledger

# [Emergency abort at any time before execution — callable by OWNER or current TREASURY, even while paused]
cast send 0xYourV2HubProxy... "cancelTreasuryChange()" \
  --rpc-url https://rpc.example.com --ledger

# Step B (after T + governanceDelay): OWNER executes the treasury change on every enabled chain
cast send 0xYourV2HubProxy... "executeTreasuryChange()" \
  --rpc-url https://rpc.example.com --ledger
```

**Post-execution backend update (CRITICAL — avoid `recent_replay` wallet lock!)**:

Because the security scanner's `recent_replay` loop continuously re-scans the most recent **2,000 blocks** (~1.5h on BSC / ~7h on Ethereum), pre-rotation sweeps (`userV2Addr -> 0xYourOldColdTreasury...`) still inside that 2,000-block window will fail outflow verification and lock the wallet (`unauthorized_token_outflow`) if you swap `CRYPTO_FORWARDER_PIN_TREASURY` from `A` to `B` without allowlisting outgoing treasury `A`!

Before or at the same time you update `CRYPTO_FORWARDER_PIN_TREASURY` to `0xYourNewColdTreasury...` on all nodes, add the outgoing treasury `0xYourOldColdTreasury...` to **`CRYPTO_FORWARDER_PIN_RETIRED_TREASURIES`** (comma-separated EVM addresses; or `evm_forwarder.retired_treasuries` when not env-pinned):

```bash
# Roll out on all nodes (gateways + crypto worker) once treasury() == 0xYourNewColdTreasury... on every chain:
CRYPTO_FORWARDER_PIN_TREASURY=0xYourNewColdTreasury...
CRYPTO_FORWARDER_PIN_RETIRED_TREASURIES=0xYourOldColdTreasury...
# CRYPTO_FORWARDER_PIN_HUB and CRYPTO_FORWARDER_PIN_INIT_CODE_HASH stay UNCHANGED — user addresses never move!
```

`CRYPTO_FORWARDER_PIN_RETIRED_TREASURIES` authorizes **historical outflow verification only** (new sweeps remain strictly bound to the active `CRYPTO_FORWARDER_PIN_TREASURY`). Keep `0xYourOldColdTreasury...` listed across at least the full 2,000-block `recent_replay` window on every enabled chain (recommended: >= 24 hours) before pruning it on a subsequent rollout.

#### 3. Same-Namespace UUPS Logic Upgrade (e.g., v3 -> v4, Zero User Address Changes)

> **Security Warning**: **NEVER** upgrade a live v2 `KedayaDepositHubProxy` in place to `KedayaDepositHubV3`! v2 (`kedaya.storage.DepositHubV2`) and v3 (`kedaya.storage.DepositHubV3`) use distinct ERC-7201 storage namespaces and different receiver bytecodes; executing `executeUpgrade(0x)` across incompatible namespaces would leave v3 storage uninitialized (`initializedVersion == 0`), allowing any caller to call `initialize(...)` and take over the hub. To migrate from v2 to v3, always deploy a **fresh v3 proxy** via `DeployV3.s.sol` and retain v1/v2 in `CRYPTO_FORWARDER_PIN_RETIRED_HUBS`. Only use `scheduleUpgrade` / `executeUpgrade` for same-namespace upgrades (e.g. `v2 -> v2.x` or `v3 -> v4`) that preserve the exact ERC-7201 storage slot and `initCodeHash`.

```bash
# For same-namespace upgrades with empty initData (0x), initCallHash is keccak256(""):
EMPTY_CALL_HASH=0xc5d2460186f7233c927e7db2dcc703c0e500b653ca82273b7bfad8045d85a470

# Step A (T+0): Deploy and audit new same-namespace implementation 0xYourV4HubImpl..., then OWNER schedules upgrade
cast send 0xYourV3HubProxy... "scheduleUpgrade(address,bytes32)" \
  0xYourV4HubImpl... "$EMPTY_CALL_HASH" \
  --rpc-url https://rpc.example.com --ledger

# [Emergency abort at any time before execution — callable by OWNER or current TREASURY, even while paused]
cast send 0xYourV3HubProxy... "cancelUpgrade()" \
  --rpc-url https://rpc.example.com --ledger

# Step B (after T + governanceDelay): OWNER executes with exact initData matching initCallHash
cast send 0xYourV3HubProxy... "executeUpgrade(bytes)" 0x \
  --rpc-url https://rpc.example.com --ledger
```

#### 4. Governance Delay Adjustments

```bash
# Increase delay immediately (one-way bootstrap ratchet, e.g. 0 -> 48h):
cast send 0xYourV2HubProxy... "increaseGovernanceDelay(uint64)" 172800 \
  --rpc-url https://rpc.example.com --ledger

# Reduce delay (subject to CURRENT governanceDelay): schedule -> wait -> execute
# Note: scheduling 0s triggers a CRITICAL red escalation alert in the Admin UI!
cast send 0xYourV2HubProxy... "scheduleGovernanceDelay(uint64)" 86400 --rpc-url https://rpc.example.com --ledger

# [Emergency abort at any time before execution — callable by OWNER or current TREASURY, even while paused]
cast send 0xYourV2HubProxy... "cancelGovernanceDelay()" --rpc-url https://rpc.example.com --ledger

# Execute after T + current governanceDelay:
cast send 0xYourV2HubProxy... "executeGovernanceDelay()" --rpc-url https://rpc.example.com --ledger
```

#### 5. Timelocked Ownership Transfer (Two-Step + `onlyOwnerOrTreasury` Cancel)

```bash
# Step A (T+0): Current OWNER initiates timelocked transfer (triggers the Admin UI Timelock Alert Banner immediately)
cast send 0xYourV2HubProxy... "transferOwnership(address)" 0xYourNewColdOwner... \
  --rpc-url https://rpc.example.com --ledger

# [Emergency abort at any time before acceptance — callable by OWNER or current TREASURY, even while paused]
cast send 0xYourV2HubProxy... "cancelOwnershipTransfer()" \
  --rpc-url https://rpc.example.com --ledger

# Step B (after T + governanceDelay): Pending new OWNER accepts ownership
# (During initial bootstrap when governanceDelay == 0, acceptOwnership() can execute immediately.)
cast send 0xYourV2HubProxy... "acceptOwnership()" \
  --rpc-url https://rpc.example.com --ledger
```

---

## Core Roles & Fund Flow

```text
                       ┌───────────────────────────────────────────────────────┐
                       │  OWNER (Cold Admin Wallet, separate from TREASURY)    │
                       │  Controls only: setOperator / setTokenAllowed / pause │
                       │  / two-step ownership / emergency rescue to TREASURY  │
                       └──────────────────────────┬────────────────────────────┘
                                                  │ Minimal cold-signed config
                                                  ▼
┌──────────┐  Deposit  ┌─────────────────────────────────────┐
│   User   ├──────────►│ 0x<USER_DEPOSIT_ADDRESS>            │
│          │  USDT /   │ KedayaDepositReceiver (Stateless)   │
└──────────┘  Native   │ · Counterfactual pre-sweep (0 gas)  │
                       │ · No private key / 0 storage slots  │
                       │ · No delegatecall; immutable HUB &  │
                       │   TREASURY baked into bytecode      │
                       └───────────────▲─────────┬───────────┘
                                       │         │
          (1) First sweep deploys via  │         │ (2) 100% balance forwarded
              CREATE2 & calls flush*() │         │     (no recipient parameter)
                                       │         ▼
┌──────────────────────┐  Gas-only tx  ┌─────────┴───────────────────────────┐     ┌──────────────────────────────┐
│ Operator (Hot EOA)   ├──────────────►│ 0x<HUB_ADDRESS>                     │     │ 0x<TREASURY_ADDRESS>         │
│ CRYPTO_FORWARDER_    │ sweepERC20/   │ KedayaDepositHub (Same addr on EVM) │     │ TREASURY (Cold / Safe Vault) │
│ OPERATOR_KEY         │ sweepNative   │ · Enforces onlyOperator & unpaused  │     │ · Compile-time immutable     │
│ · Tiny native gas    │ (Value = 0)   │ · Enforces token allowlist (default)│     │   sole payout destination    │
│   balance only       │               │ · Skips zero-balance without deploy │────►│ · Independent co-rescue via  │
│ · Zero fund control  │               │                                     │     │   onlyOwnerOrTreasury        │
└──────────────────────┘               └─────────────────────────────────────┘     └──────────────────────────────┘
                                                       ▲ Emergency rescue*() also routes 100% strictly to TREASURY
```

| Role | Recommended Setup | Authority Boundary & Immutable Guarantees |
| --- | --- | --- |
| **`TREASURY` (Cold / Multisig Vault)** | Hardware wallet or deterministic cross-chain Safe multisig | **Sole payout destination**, permanently burned as `immutable` into both `KedayaDepositHub` and every `KedayaDepositReceiver` bytecode with no setter or upgrade path. Also holds independent `onlyOwnerOrTreasury` co-rescue rights so a lost or compromised `OWNER` calling `pause()` can never freeze funds (while `TREASURY` gains zero admin control). |
| **`OWNER` (Cold Admin Wallet)** | Separate hardware wallet or Safe multisig (`OWNER != TREASURY`) | Controls only `setOperator`, `setTokenAllowed`, `setEnforceTokenAllowlist`, `pause`/`unpause`, two-step ownership transfer (`transferOwnership` -> `acceptOwnership`), and emergency rescues (`rescue*`). **Even if stolen, `OWNER` can never redirect a single wei away from `TREASURY`**. |
| **`KedayaDepositHub` (Controller & Factory)** | Non-upgradeable hub deployed at the exact same address across EVM chains | Policy gate + `CREATE2` factory. Enforces `onlyOperator`, `whenNotPaused`, and ERC-20 token allowlist (`enforceTokenAllowlist = true` by default). On the first non-zero sweep, deploys the user's `KedayaDepositReceiver` in place via `CREATE2` and flushes; zero-balance sweeps return `0` without wasting deployment gas. |
| **`KedayaDepositReceiver` (User Deposit Address)** | Stateless, zero-storage child contract (unique per-user salt) | Counterfactual before first sweep (0 gas to pre-compute, identical across all enabled EVM chains). Zero private key, zero storage slots, zero `delegatecall`, zero `selfdestruct`. Its `~60 gas` `receive() external payable {}` succeeds reliably under Solidity's 2,300-gas `.transfer()` / `.send()` stipend. `flushERC20` / `flushNative` **accept no recipient argument**, execute strictly for `msg.sender == HUB`, and forward 100% directly to `TREASURY`. |
| **`Operator` (Gas-Only Hot Relayer)** | Dedicated hot EOA (`CRYPTO_FORWARDER_OPERATOR_KEY`) | Holds only a small native gas balance to submit sweep transactions; **must never reuse the Mode 1 hot gas wallet** (backend fails closed if addresses collide). Can invoke only the 4 `sweep*` selectors on-chain, and backend `OperatorSigner` enforces `Value == 0`, allowlisted Hub targets, and exact 4-byte selector checks. |

---

## Frequently Asked Questions (Must Read)

### 1. Why does the block explorer show `Operator` as the "Contract Creator" of a user's deposit address?

When inspecting a swept user deposit address `0x<USER_DEPOSIT_ADDRESS>` on BscScan, Etherscan, or Polygonscan, the header typically labels `Contract Creator` as **`0x<OPERATOR_ADDRESS> at txn 0x...`**. This often leads operators or users to assume the hot `Operator` key created and owns the receiver contract.

**What actually happens on-chain:**

- Block explorers display the **outermost transaction originator (`tx.origin`)** — the gas-paying `Operator` — as the top-level creator label.
- The actual factory contract that executed `CREATE2` and bound `HUB = msg.sender` and `immutable TREASURY` into the child bytecode is **`KedayaDepositHub` (`0x<HUB_ADDRESS>`)**. Checking the creation transaction's **Internal Transactions** tab confirms `CREATE2` originated from `0x<HUB_ADDRESS>`.
- `KedayaDepositReceiver` checks `msg.sender == HUB` and transfers exclusively to `TREASURY`. `Operator` is neither `HUB` nor `TREASURY` — it has **zero custody or control over the receiver contract** and cannot move a cent to any other address.

### 2. How do we choose between v1 (Immutable) and v2 (UUPS + Timelock), and why are child receivers never proxies?

**First, user deposit receivers (`KedayaDepositReceiver` and `KedayaDepositReceiverV2`) are NEVER proxies in either version:**

- EIP-1167 minimal clones rely on `DELEGATECALL`. Post-EIP-2929, a cold `DELEGATECALL` costs 2,600 gas — causing repeat native deposits sent via Solidity `.transfer()` / `.send()` (2,300 gas stipend) to **revert** once deployed.
- Both v1 and v2 compile minimalist direct child receivers with **no proxy, no `delegatecall`, and zero storage slots**, keeping `receive()` at **~60 gas**.

**Second, pick the Hub edition that fits your governance preference:**

- **Choose v1 (`KedayaDepositHub`, immutable)**: if your policy forbids any Hub upgrade path so a single audit remains frozen forever. To rotate cold wallets on v1 without losing funds:
  1. Deploy a fresh `KedayaDepositHub` across all enabled EVM chains using `0xYourNewColdTreasury...` and record the new `initCodeHash()`.
  2. Move the previous Hub tuple into **`CRYPTO_FORWARDER_PIN_RETIRED_HUBS`**, update `CRYPTO_FORWARDER_PIN_*` to the new Hub, and perform a rolling restart.
  3. New allocations use the new Hub while historical v1 addresses keep crediting and sweeping cleanly through the retired Hub until drained.
- **Choose v2 (`KedayaDepositHubProxy` + `KedayaDepositHubV2`, UUPS + 48h timelock)**: recommended when you want **permanent user EVM deposit addresses** across cold-treasury rotations and future Hub logic upgrades. Mode 3 v2 neutralizes traditional proxy single-key takeover risk with **zero un-timelocked sensitive setters**, a **48h on-chain timelock**, independent **`onlyOwnerOrTreasury` emergency cancellation**, and live **Admin UI timelock alerting** — see [Mode 3 v2](#mode-3-v2-uups-upgradeable--permanent-addresses) above.

### 3. Why can't an attacker steal funds even after compromising the server and database?

Mode 3 enforces **5 independent layers of defense in depth**:

1. **Keyless child contracts**: Each user deposit address is a `CREATE2` contract address — no corresponding EOA private key exists anywhere in memory, disk, or the database vault.
2. **Bytecode-pinned `immutable TREASURY`**: Both `KedayaDepositHub` and every `KedayaDepositReceiver` permanently hardcode `TREASURY` in bytecode. `flushERC20` and `flushNative` take no recipient argument and have no upgrade or `delegatecall` escape hatch.
3. **Process-level `CRYPTO_FORWARDER_PIN_*` pinning against DB tampering**: Setting `CRYPTO_FORWARDER_PIN_TREASURY`, `CRYPTO_FORWARDER_PIN_HUB`, and `CRYPTO_FORWARDER_PIN_INIT_CODE_HASH` (plus optional `CRYPTO_FORWARDER_PIN_RETIRED_HUBS`) on every node enforces fail-closed validation and overlays `settings.crypto.config` on every config load/poll. Admin API attempts to alter pinned fields fail with `409 Conflict (FORWARDER_ENV_PINNED)`. Even full PostgreSQL + admin takeover cannot point new user addresses at an attacker-deployed Hub.
4. **Physical/process isolation of `Operator` + strict signer allowlist**: `CRYPTO_FORWARDER_OPERATOR_KEY` lives **only** on the isolated crypto worker process/host (never on public API gateway nodes) and fails closed if it matches the Mode 1 hot gas wallet. `OperatorSigner` refuses to sign anything unless `Value == 0`, target `To` is an allowlisted Hub, and the 4-byte selector matches one of the 4 sweep methods. Even full compromise of the crypto worker caps blast radius strictly to the tiny native gas balance held by `Operator`.
5. **Anti-gas-burn protection suite**: To stop attackers from draining operator gas via dust deposits, the sweeper enforces hard runtime guards:
   - **Hard `$1.00` floor (`MinForwarderSweepUSD = 1.0`)**: Sub-`$1.00` dust is never swept even if `sweep_min_per_address` is misconfigured lower.
   - **`25%` gas-to-value ceiling (`MaxForwarderGasCostRatio = 0.25`)**: Sweeps whose estimated USD gas fee exceeds 25% of the deposit value are automatically deferred during fee spikes.
   - **Per-tx gas budget caps (`maxForwarderGasBudget`) & bounded gas limits (`120,000..1,500,000`)**: Hard per-chain native ceilings (e.g., `0.15 ETH`, `0.05 BNB`, `10 POL`, `0.1 XPL`) prevent typos or spikes from burning unbounded gas.
   - **Per-address exponential cooldown (`5m` up to `6h`) + rolling 24h per-chain tx cap (default `200/chain/24h`) + max in-flight cap (default `8/chain`)**, preserved across config reloads.

---

## Step-by-Step Deployment Guide (v1 Baseline)

> Always use trusted RPC endpoints and never paste real private keys into repositories, docs, or chat logs. Replace every `0x<...>` placeholder below with your own values.

### Step 1: Prepare 3 Separated Wallets & Verify the CREATE2 Proxy

1. **Prepare three strictly separated wallets:**
   - **Cold Treasury `0x<TREASURY_ADDRESS>`**: Hardware wallet or deterministic cross-chain Safe multisig. **Immutable forever** — verify you control this address and can sign outbound transactions on every target EVM chain before deploying.
   - **Cold Admin `0x<OWNER_ADDRESS>`**: Separate hardware wallet or Safe multisig (`OWNER != TREASURY`).
   - **Gas-Only Operator `0x<OPERATOR_ADDRESS>`**: Fresh standalone EOA exclusively for `CRYPTO_FORWARDER_OPERATOR_KEY` (**never reuse the Mode 1 hot gas wallet**). Fund it with a small native gas balance only.
   - **(Recommended) Disposable deployer EOA**: A temporary hot wallet funded with minimal deployment gas to broadcast `Deploy.s.sol`. Because `CREATE2` hub addresses do not depend on the broadcaster's address or nonce, neither `TREASURY` nor `OWNER` ever needs to sign deployment transactions.

2. **Verify the Arachnid CREATE2 Deterministic Deployment Proxy on every target chain BEFORE deploying Chain 1:**

   ```bash
   cast code 0x4e59b44847b379578588920cA78FbF26c0B4956C --rpc-url <RPC_URL>
   ```

   Every target chain (e.g., BSC, Ethereum, Polygon, Plasma) must return non-empty bytecode (not `0x`). If a chain requires a custom CREATE2 factory, pass both `CREATE2_DEPLOYER=0x<FACTORY_ADDRESS>` and `--create2-deployer 0x<FACTORY_ADDRESS>` to `forge script`.

### Step 2: Install Foundry, Lock a Git Tag, Build & Test

1. Install Foundry (`forge` and `cast`):

   ```bash
   curl -L https://foundry.paradigm.xyz | bash
   foundryup
   ```

2. Check out a single immutable Git tag (**critical**: deploy every chain from the exact same tag, Foundry toolchain version, and LF line endings enforced by `.gitattributes` `*.sol text eol=lf` so CBOR metadata never drifts):

   ```bash
   git fetch --tags
   git checkout <RELEASE_TAG>
   cd contracts/evm-forwarder
   ```

3. Build and run the full unit test suite (zero external submodules required; `foundry.toml` pins `solc 0.8.24`, `evm_version = "paris"`, `optimizer_runs = 200`, `via_ir = false`):

   ```bash
   forge build
   forge test -vvv
   ```

### Step 3: Multi-Chain Same-Address Deployment of `KedayaDepositHub`

> Every enabled EVM chain MUST receive the **exact same** `TREASURY_ADDRESS`, `INITIAL_OWNER`, and `DEPLOY_SALT` (default `keccak256("kedaya:deposit-hub:v1")`) to produce identical Hub and user deposit addresses across chains.
> Leave `INITIAL_OPERATOR` and `INITIAL_ALLOWED_TOKEN` unset during deployment so a disposable deployer EOA can broadcast cleanly while `OWNER` signs only minimal post-deploy config calls.

1. **Dry-run on Chain 1 (no `--broadcast`):**

   ```bash
   TREASURY_ADDRESS=0x<TREASURY_ADDRESS> \
   INITIAL_OWNER=0x<OWNER_ADDRESS> \
   forge script script/Deploy.s.sol:DeployKedayaDepositHub \
     --rpc-url <CHAIN1_RPC_URL>
   ```

2. **Broadcast on Chain 1 using the disposable deployer keystore:**

   ```bash
   TREASURY_ADDRESS=0x<TREASURY_ADDRESS> \
   INITIAL_OWNER=0x<OWNER_ADDRESS> \
   forge script script/Deploy.s.sol:DeployKedayaDepositHub \
     --rpc-url <CHAIN1_RPC_URL> \
     --broadcast \
     --keystore <DISPOSABLE_DEPLOYER_KEYSTORE>
   ```

   Record the two output anchors:
   - `hub`: `0x<HUB_ADDRESS>`
   - `receiverInitCodeHash`: `0x<INIT_CODE_HASH>`

3. **Broadcast on Chains 2..N with `EXPECTED_HUB_ADDRESS` pinned (fails closed before broadcasting on any drift):**

   ```bash
   TREASURY_ADDRESS=0x<TREASURY_ADDRESS> \
   INITIAL_OWNER=0x<OWNER_ADDRESS> \
   EXPECTED_HUB_ADDRESS=0x<HUB_ADDRESS> \
   forge script script/Deploy.s.sol:DeployKedayaDepositHub \
     --rpc-url <CHAIN_N_RPC_URL> \
     --broadcast \
     --keystore <DISPOSABLE_DEPLOYER_KEYSTORE>
   ```

4. **Verify cross-chain parity on every deployed chain:**

   ```bash
   cast call 0x<HUB_ADDRESS> "treasury()(address)" --rpc-url <RPC_URL>              # == 0x<TREASURY_ADDRESS>
   cast call 0x<HUB_ADDRESS> "factory()(address)" --rpc-url <RPC_URL>               # == 0x<HUB_ADDRESS>
   cast call 0x<HUB_ADDRESS> "owner()(address)" --rpc-url <RPC_URL>                 # == 0x<OWNER_ADDRESS>
   cast call 0x<HUB_ADDRESS> "enforceTokenAllowlist()(bool)" --rpc-url <RPC_URL>    # == true
   cast call 0x<HUB_ADDRESS> "initCodeHash()(bytes32)" --rpc-url <RPC_URL>          # identical on all chains
   cast call 0x<HUB_ADDRESS> "paused()(bool)" --rpc-url <RPC_URL>                   # == false
   ```

### Step 4: Minimal On-Chain Configuration by `OWNER`

From the cold **`0x<OWNER_ADDRESS>`** wallet (hardware wallet `--ledger` / `--trezor` or Safe Transaction Builder), authorize the operator and supported stablecoins on each enabled chain:

```bash
# 1. Authorize the gas-only operator
cast send 0x<HUB_ADDRESS> "setOperator(address,bool)" 0x<OPERATOR_ADDRESS> true \
  --rpc-url <RPC_URL> --ledger

# 2. Allowlist chain USDT (and USDC if supported)
cast send 0x<HUB_ADDRESS> "setTokenAllowed(address,bool)" 0x<USDT_ADDRESS> true \
  --rpc-url <RPC_URL> --ledger
cast send 0x<HUB_ADDRESS> "setTokenAllowed(address,bool)" 0x<USDC_ADDRESS> true \
  --rpc-url <RPC_URL> --ledger
```

Verify both flags on-chain:

```bash
cast call 0x<HUB_ADDRESS> "isOperator(address)(bool)" 0x<OPERATOR_ADDRESS> --rpc-url <RPC_URL>  # == true
cast call 0x<HUB_ADDRESS> "isTokenAllowed(address)(bool)" 0x<USDT_ADDRESS> --rpc-url <RPC_URL>  # == true
```

### Step 5: Configure Backend Env Vars (Key Isolation + Process Pinning)

Separate **public API gateway nodes** from the **isolated crypto worker process/host**:

1. **Pin contract anchors on ALL nodes (public gateways + crypto worker):**

   ```bash
   CRYPTO_FORWARDER_PIN_TREASURY=0x<TREASURY_ADDRESS>
   CRYPTO_FORWARDER_PIN_HUB=0x<HUB_ADDRESS>
   CRYPTO_FORWARDER_PIN_INIT_CODE_HASH=0x<INIT_CODE_HASH>
   ```

   > **Fail-closed pinning rule**: Whenever ANY `CRYPTO_FORWARDER_PIN_*` variable is set, `TREASURY`, `HUB`, and `INIT_CODE_HASH` are all mandatory and strictly validated. They overlay `settings.crypto.config` on every load/poll, and admin API attempts to alter pinned fields return `409 Conflict (FORWARDER_ENV_PINNED)`.

   During a future Hub migration (v1 -> v2 or Hub replacement), append the previous Hub(s) as a JSON array; during an in-place v2 cold-treasury rotation (`A -> B`), also list the outgoing treasury `A` in `CRYPTO_FORWARDER_PIN_RETIRED_TREASURIES` across the 2,000-block `recent_replay` window:

   ```bash
   CRYPTO_FORWARDER_PIN_RETIRED_HUBS='[{"treasury":"0x<RETIRED_TREASURY_ADDRESS>","hub_addresses":{"bsc":"0x<RETIRED_HUB_ADDRESS>","ethereum":"0x<RETIRED_HUB_ADDRESS>","polygon":"0x<RETIRED_HUB_ADDRESS>","plasma":"0x<RETIRED_HUB_ADDRESS>"},"init_code_hash":"0x<RETIRED_INIT_CODE_HASH>"}]'
   # Optional (v2 in-place treasury rotation A -> B): comma-separated outgoing treasuries authorized for historical outflow replay only
   CRYPTO_FORWARDER_PIN_RETIRED_TREASURIES=0x<RETIRED_TREASURY_ADDRESS>
   ```

2. **Place `CRYPTO_FORWARDER_OPERATOR_KEY` ONLY on the isolated crypto worker (never on public gateways):**

   ```bash
   # Isolated crypto worker ONLY:
   CRYPTO_INSTANCE_ENABLED=true
   CRYPTO_FORWARDER_OPERATOR_KEY=<64-hex-char private key, optional 0x prefix>

   # Public API gateway nodes (omit CRYPTO_FORWARDER_OPERATOR_KEY):
   CRYPTO_INSTANCE_ENABLED=false
   ```

   Roll/restart services cleanly so the new environment variables take effect.

### Step 6: Enable Mode 3 in Admin Settings & Legacy Rotation

1. Inspect **`GET /api/v1/admin/crypto/forwarder/status`** (or the Admin Crypto Console status view) and confirm:
   - `env_pinned: true`
   - `treasury` and `init_code_hash` match on-chain values
   - On the crypto worker: `is_crypto_worker: true`, `operator_configured: true`, `operator_address: "0x<OPERATOR_ADDRESS>"`
   - Every enabled chain in `chains[]` reports `status: "verified"`, `verified: true`, `paused: false`, `operator_authorized: true`
2. In Admin Crypto Settings:
   - Set **`evm_forwarder.enabled = true`** (toggling `enabled`, `allowed_tokens`, and `auto_rotate_legacy` remains allowed even when `CRYPTO_FORWARDER_PIN_*` is active).
   - Review per-chain `sweep_min_per_address` (default `$3`; Mode 3 always enforces the `$1.00` hard floor) and `sweep_auto`.
3. **Optional `auto_rotate_legacy` migration for existing Mode 1 users:**
   - **OFF (default)**: Existing Mode 1 users keep their HD EOA addresses; only newly allocated or manually rotated addresses use Mode 3.
   - **ON (`auto_rotate_legacy = true`)**: The next time a Mode 1 user requests their deposit address, Sub2API lazily rotates them to a new Mode 3 CREATE2 address and marks their previous HD EOA as `legacy`. Legacy addresses **stay permanently watched and auto-credited**, so transfers sent to old addresses are never lost.

### Step 7: Isolated Smoke-Salt Test & Sourcify Verification

1. **End-to-end dust smoke test using a domain-separated smoke salt** (`keccak256("kedaya:deposit:smoke-test:v1")` = `0x057df9eaa017406ef9018813e3068dd4f77ae79190a1269eee3cb6911ebfb4ba`, keeping operational probes separate from reserved `index = 0` and sequential user indices `1..N`):

   ```bash
   SMOKE_SALT=0x057df9eaa017406ef9018813e3068dd4f77ae79190a1269eee3cb6911ebfb4ba

   # 1. Compute counterfactual smoke deposit address
   cast call 0x<HUB_ADDRESS> "predictDepositAddress(bytes32)(address)" "$SMOKE_SALT" \
     --rpc-url <RPC_URL>
   ```

   Send a tiny amount of USDT (e.g. 1–2 USDT) and dust native gas to `0x<USER_DEPOSIT_ADDRESS>`, then sweep from `Operator`:

   ```bash
   # 2. Sweep ERC-20 (deploys KedayaDepositReceiver via CREATE2 on first call)
   cast send 0x<HUB_ADDRESS> "sweepERC20(bytes32,address)" "$SMOKE_SALT" 0x<USDT_ADDRESS> \
     --rpc-url <RPC_URL> --keystore <OPERATOR_KEYSTORE>

   # 3. Sweep native coin
   cast send 0x<HUB_ADDRESS> "sweepNative(bytes32)" "$SMOKE_SALT" \
     --rpc-url <RPC_URL> --keystore <OPERATOR_KEYSTORE>
   ```

   Confirm 100% of both amounts arrive at `0x<TREASURY_ADDRESS>` and the smoke address now shows deployed bytecode on-chain.

2. **Verify source code on Sourcify immediately on each chain:**

   ```bash
   # Verify KedayaDepositHub
   forge verify-contract \
     --chain-id <CHAIN_ID> \
     --verifier sourcify \
     --compiler-version 0.8.24 \
     --num-of-optimizations 200 \
     --evm-version paris \
     --constructor-args $(cast abi-encode "constructor(address,address)" 0x<TREASURY_ADDRESS> 0x<OWNER_ADDRESS>) \
     0x<HUB_ADDRESS> \
     src/KedayaDepositHub.sol:KedayaDepositHub

   # Verify one deployed KedayaDepositReceiver (all others share identical bytecode and auto-match)
   forge verify-contract \
     --chain-id <CHAIN_ID> \
     --verifier sourcify \
     --compiler-version 0.8.24 \
     --num-of-optimizations 200 \
     --evm-version paris \
     --constructor-args $(cast abi-encode "constructor(address)" 0x<TREASURY_ADDRESS>) \
     0x<USER_DEPOSIT_ADDRESS> \
     src/KedayaDepositHub.sol:KedayaDepositReceiver
   ```

---

## Operational & Scanning Boundaries

- **Native coin scanning boundary (top-level `tx.To`)**: Just like Mode 1, ERC-20 deposits auto-credit via standard `Transfer` logs while native coin deposits auto-credit via top-level transactions (`tx.To == 0x<USER_DEPOSIT_ADDRESS>`). Native transfers sent via **internal contract calls** (e.g., certain CEX router wallets) still land safely on-chain and succeed under 2,300-gas stipends, but require manual operator verification, sweep/rescue to `TREASURY`, and manual balance crediting.
- **Unlisted/mistaken token rescue**: If a user sends an unlisted ERC-20 to a Mode 3 deposit address or sends funds directly to `0x<HUB_ADDRESS>`, either `OWNER` or `TREASURY` can call `rescueERC20`, `rescueNative`, `rescueHubERC20`, or `rescueHubNative` (even while `paused == true`) to forward 100% straight to `0x<TREASURY_ADDRESS>`.
- **Low-level ABI, selectors, Topic0 signatures & salt vectors**: See [contracts/evm-forwarder/README.md](../contracts/evm-forwarder/README.md) and [KedayaDepositHub.sol](../contracts/evm-forwarder/src/KedayaDepositHub.sol).
