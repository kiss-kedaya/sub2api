# Crypto Deposit Mode 3: Keyless CREATE2 Auto-Sweep Guide

> [中文实战手册](CRYPTO_MODE3_FORWARDER_CN.md) | [Contract Spec & ABI Reference](../contracts/evm-forwarder/README.md) | [Payment Guide](PAYMENT.md)

Mode 3 (`create2_forwarder`) is Sub2API's **optional** EVM on-chain deposit and auto-sweep architecture (default OFF). It replaces per-user HD EOA private-key addresses with deterministic, keyless, zero-storage minimalist forwarder contracts — enabling **24/7 automated sweeping** while hardcoding the sole payout destination (`immutable TREASURY`) into bytecode so that **even a full server, database, and operator key compromise cannot steal funds**.

---

## Table of Contents

- [One-Line Comparison of the Three Modes](#one-line-comparison-of-the-three-modes)
- [Core Roles & Fund Flow](#core-roles--fund-flow)
- [Frequently Asked Questions (Must Read)](#frequently-asked-questions-must-read)
- [Step-by-Step Deployment Guide](#step-by-step-deployment-guide)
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
- **Legacy Mode 1 addresses stay creditable forever**: Turning on Mode 3 never deletes or disables historical Mode 1 HD EOA addresses. Even if you enable `auto_rotate_legacy` to migrate existing users to new Mode 3 addresses, their old HD EOA addresses remain watched in `legacy` status and continue to auto-credit deposits indefinitely.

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

### 2. Why is it NOT an upgradeable proxy? How do we retire or rotate the cold treasury later?

**Why non-upgradeable by design:**

- Any proxy pattern (Transparent, UUPS, or Beacon) turns the upgrade admin into a single point of catastrophic failure: a compromised upgrade key can swap the implementation and drain all future deposits to an attacker.
- In addition, EIP-1167 minimal clones rely on `DELEGATECALL`. Post-EIP-2929, a cold `DELEGATECALL` costs 2,600 gas — causing repeat native deposits sent via Solidity `.transfer()` / `.send()` (2,300 gas stipend) to **revert** once deployed.
- Mode 3 compiles a tiny direct contract with **no proxy, no `delegatecall`, zero storage slots, and `immutable TREASURY`**. One audit holds permanently, and `receive()` costs only ~60 gas.

**How to rotate to a new cold treasury or retire an old Hub with zero lost funds:**

1. Deploy a fresh `KedayaDepositHub` (`0x<NEW_HUB_ADDRESS>`) across all enabled EVM chains using `0x<NEW_TREASURY_ADDRESS>` (and `0x<OWNER_ADDRESS>`), and record the new `initCodeHash()`.
2. Move the previous Hub tuple (`treasury`, `hub_addresses`, `init_code_hash`) into **`CRYPTO_FORWARDER_PIN_RETIRED_HUBS`** (JSON array), update `CRYPTO_FORWARDER_PIN_TREASURY`, `CRYPTO_FORWARDER_PIN_HUB`, and `CRYPTO_FORWARDER_PIN_INIT_CODE_HASH` to the new Hub across all nodes, and perform a rolling restart.
3. After cutover:
   - **All newly allocated user addresses** strictly use the new Hub and sweep to the new cold treasury.
   - **All previously issued Mode 3 addresses** remain monitored and continue sweeping cleanly through the retired Hub to the old cold treasury with zero downtime or lost funds. Once tail deposits stop arriving, revoke the old Hub's operator permission from `OWNER`.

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

## Step-by-Step Deployment Guide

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

   During a future cold-treasury or Hub rotation, append the previous Hub(s) as a JSON array:

   ```bash
   CRYPTO_FORWARDER_PIN_RETIRED_HUBS='[{"treasury":"0x<RETIRED_TREASURY_ADDRESS>","hub_addresses":{"bsc":"0x<RETIRED_HUB_ADDRESS>","ethereum":"0x<RETIRED_HUB_ADDRESS>","polygon":"0x<RETIRED_HUB_ADDRESS>","plasma":"0x<RETIRED_HUB_ADDRESS>"},"init_code_hash":"0x<RETIRED_INIT_CODE_HASH>"}]'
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
