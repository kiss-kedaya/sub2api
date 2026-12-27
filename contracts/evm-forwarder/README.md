# Kedaya EVM CREATE2 Deposit Forwarder (`contracts/evm-forwarder`)

> **Deployment & Operations Handbook**: [中文手把手教程 (`docs/CRYPTO_MODE3_FORWARDER_CN.md`)](../../docs/CRYPTO_MODE3_FORWARDER_CN.md) | [English Deployment & Operations Guide (`docs/CRYPTO_MODE3_FORWARDER.md`)](../../docs/CRYPTO_MODE3_FORWARDER.md)

Minimal, non-upgradeable CREATE2 counterfactual deposit forwarder hub (**Mode 3**, opt-in, default OFF — does NOT replace Mode 1 HD EOA or Mode 2 Shared Address). Live chain alignment: **BSC, Ethereum, Polygon, Plasma** deploy the Hub contract; **Solana** stays on its existing Vault/multisig path (Arbitrum, Base, XLayer remain optionally supported in contract/backend compatibility).

## Why This Architecture

- **24/7 gas-only sweeps without Shamir Share B unlocks**: An isolated hot `operator` key pays only transaction gas to invoke `sweepERC20` / `sweepNative` (and batch variants) on `KedayaDepositHub`. Even if the `operator` key is compromised, it **cannot redirect a single wei or token unit** away from `immutable TREASURY`.
- **Zero per-address gas top-up**: The `operator` executes a single transaction against `KedayaDepositHub`, which counterfactually deploys the user's `KedayaDepositReceiver` via `CREATE2` (on first non-zero sweep only) and forwards 100% of the balance directly to `TREASURY`.
- **Zero `delegatecall` / zero storage collision / 2,300-gas safe**:
  - Compared with EIP-1167 minimal clones (`DELEGATECALL` to an implementation), a direct stateless `KedayaDepositReceiver` contract has **zero `delegatecall`** and **zero storage slots** (only `immutable HUB` and `immutable TREASURY` in bytecode).
  - Crucially, after EIP-2929, a cold `DELEGATECALL` inside an EIP-1167 clone costs 2,600 gas, causing repeat native coin deposits from contracts using Solidity `.transfer()` / `.send()` (2,300 gas stipend) to **revert** once deployed. A direct `KedayaDepositReceiver` has a ~60-gas `receive() external payable {}` that succeeds reliably under the 2,300 gas stipend.
- **Universal EVM compatibility**: Compiled with `solc 0.8.24`, `evm_version = "paris"`, optimizer enabled (`runs = 200`, `via_ir = false`) — avoids Shanghai `PUSH0` (`0x5f`) so the exact same bytecode deploys cleanly across the live EVM chains (`bsc`, `ethereum`, `polygon`, `plasma`) as well as optional L2s (`arbitrum`, `base`, `xlayer`).
- **Mode 3 coexistence & backward compatibility**: Mode 1 (`HD EOA` per-user addresses), Mode 2 (`shared_address` order checkout), and Solana remain untouched; enabling Mode 3 only routes newly allocated EVM deposit addresses through this forwarder contract.

## Security Invariants

1. `TREASURY` is `immutable` in both `KedayaDepositHub` and every `KedayaDepositReceiver` (validated non-zero in constructor). No setter, no proxy upgradeability, no `delegatecall`, no `selfdestruct`.
2. Every transfer function (`sweepERC20`, `sweepERC20Batch`, `sweepNative`, `sweepNativeBatch`, `rescueERC20`, `rescueNative`, `rescueHubERC20`, `rescueHubNative`) forwards strictly to `TREASURY`.
3. `KedayaDepositReceiver.flushERC20` verifies `token.code.length > 0`, supports non-standard void-return tokens (e.g., Ethereum mainnet USDT) as well as standard boolean ERC-20s, and checks the actual `TREASURY` balance increase (`treasuryAfter > treasuryBefore`).
4. `KedayaDepositReceiver.flushNative` uses `.call{value: swept}("")` so multisig / Safe treasuries receive native coins without hitting a 2,300 gas limit.
5. `owner` uses two-step ownership handoff (`transferOwnership` -> `acceptOwnership`, rejecting `address(0)`) and controls only operator authorization, token allowlist policy, pause/unpause, and emergency rescues to `TREASURY`.
6. **Co-rescue without privilege escalation (`onlyOwnerOrTreasury`)**: Both `owner` and immutable `TREASURY` can call the 4 emergency rescue functions (`rescueERC20`, `rescueNative`, `rescueHubERC20`, `rescueHubNative`), even while paused, with 100% of funds still routed strictly to `TREASURY`. When `owner != TREASURY`, a compromised or lost `owner` calling `pause()` cannot lock funds, while `TREASURY` gains no admin control (`setOperator`, `setTokenAllowed`, `pause`, `transferOwnership` remain strictly `onlyOwner`).

### Native Coin Deposit Scanning Boundary (Top-Level `tx.To`)

Consistent with Mode 1 (`hd_eoa`), the EVM scanner auto-credits native coin deposits by inspecting **top-level transactions (`tx.To == depositAddress`)** and credits ERC-20 deposits via standard `Transfer` logs:

- Native coin withdrawals sent via **internal contract transfers** (for example, certain CEX hot wallets or smart-contract routers where top-level `tx.To` is an intermediate router contract rather than the user's deposit address) still arrive safely on-chain at the user's `depositAddress` (and repeat `.transfer()` / 2,300-gas deposits succeed even after deployment), **but do not auto-credit via top-level `tx.To` scanning**.
- Such internal native transfers require manual operator verification, sweep/rescue to `TREASURY`, and manual balance crediting.

## ABI, Selectors, Salt & CREATE2 Determinism

### Salt Derivation (`computeSalt(uint64 index)`)

```text
salt = keccak256("kedaya:deposit:v1:" || big_endian_uint64(index))
```

Go equivalent (`github.com/ethereum/go-ethereum/crypto`):

```go
var buf [8]byte
binary.BigEndian.PutUint64(buf[:], index)
salt := crypto.Keccak256Hash([]byte("kedaya:deposit:v1:"), buf[:])
```

Verified test vectors:

| `index` | `salt` (`bytes32`) |
| --- | --- |
| `0` | `0x5a72258768d4080f11fc611e6c4da5094a4648249450d2ac26f825ad28d70148` |
| `1` | `0x03cc62326e253eda6299ec5d47745834c180faf36ddc047679535b73d656109e` |
| `42` | `0xb226b80218a67e8c4bec98ab3ebb55d0bcbb1dbddd0267854d3d0ed3123fb9c6` |
| `5566` | `0x08b8cf88c2b3d6db5abb311899a401c0ab5480358dfc0adb7ccfd407ed931ba2` |

### Deposit Address Prediction

```text
initCode     = KedayaDepositReceiver.creationCode || abi.encode(TREASURY)
initCodeHash = keccak256(initCode)   // read from compiled artifact & verified via hub.initCodeHash()
depositAddr  = keccak256(0xff || hub || salt || initCodeHash)[12:]
```

Go equivalent: `crypto.CreateAddress2(hub, salt, initCodeHash.Bytes())`.

> **Important**: Never hardcode or guess `initCodeHash` before compiling. Always derive it from the reproducible `forge build` / `solc` artifact and cross-check it against on-chain `hub.initCodeHash()`.

### Function Selectors

| Function | 4-Byte Selector | Access |
| --- | --- | --- |
| `sweepERC20(bytes32,address)` | `0xc17be753` | `onlyOperator` (allowlisted in `OperatorSigner`) |
| `sweepERC20Batch(bytes32[],address[])` | `0xf392478b` | `onlyOperator` (allowlisted in `OperatorSigner`) |
| `sweepNative(bytes32)` | `0xd77b2658` | `onlyOperator` (allowlisted in `OperatorSigner`) |
| `sweepNativeBatch(bytes32[])` | `0xdeeaa152` | `onlyOperator` (allowlisted in `OperatorSigner`) |
| `treasury()` | `0x61d027b3` | `view` |
| `TREASURY()` | `0x2d2c5565` | `view` |
| `factory()` | `0xc45a0155` | `view` |
| `owner()` | `0x8da5cb5b` | `view` |
| `pendingOwner()` | `0xe30c3978` | `view` |
| `paused()` | `0x5c975abb` | `view` |
| `isOperator(address)` | `0x6d70f7ae` | `view` |
| `isTokenAllowed(address)` | `0xf9eaee0d` | `view` |
| `enforceTokenAllowlist()` | `0xb6ab6aa8` | `view` |
| `initCodeHash()` | `0xdb4c545e` | `view` |
| `predictDepositAddress(bytes32)` | `0xea87fb47` | `view` |
| `computeSalt(uint64)` | `0x2cfaf71d` | `pure` |
| `setOperator(address,bool)` | `0x558a7297` | `onlyOwner` |
| `setTokenAllowed(address,bool)` | `0x15f69012` | `onlyOwner` |
| `setEnforceTokenAllowlist(bool)` | `0xa3cd009b` | `onlyOwner` |
| `pause()` | `0x8456cb59` | `onlyOwner` |
| `unpause()` | `0x3f4ba83a` | `onlyOwner` |
| `transferOwnership(address)` | `0xf2fde38b` | `onlyOwner` |
| `acceptOwnership()` | `0x79ba5097` | `pendingOwner` |
| `rescueERC20(bytes32,address)` | `0xf68e84eb` | `onlyOwnerOrTreasury` (works while paused) |
| `rescueNative(bytes32)` | `0x77abb54b` | `onlyOwnerOrTreasury` (works while paused) |
| `rescueHubERC20(address)` | `0xa9a51eff` | `onlyOwnerOrTreasury` (works while paused) |
| `rescueHubNative()` | `0x1d465fd6` | `onlyOwnerOrTreasury` (works while paused) |

### Key Event Signatures (Topic0)

| Event | Topic0 |
| --- | --- |
| `DepositSweptERC20(bytes32,address,address,address,uint256)` | `0xc90f329ab6fdf8d6ab927a85dd491fd874517042738ffb7aacd6dd4bb1b6aa4d` |
| `DepositSweptNative(bytes32,address,address,uint256)` | `0x35ba31ebe4cb23feddfa05be1bbcb4348241be996b2d42b03aa500f321d3e533` |
| `BatchSweepFailed(bytes32,address,bytes)` | `0x177d903da8a3798f89a12eb5a1f000494cbf781d91f3b3ef6f35c9b07e43c086` |
| `Rescued(bytes32,address,address,address,uint256)` | `0x4ec41d63efe3a59848bc3edfca3d5614c3189ef0e471a0a565fbeaee873e3919` |
| `Transfer(address,address,uint256)` (ERC-20) | `0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef` |

## Reproducible Build & Test

No external submodules (`forge-std`, OpenZeppelin) are required.

### Option A: Foundry (`forge`)

```bash
cd contracts/evm-forwarder
forge build
forge test -vvv
```

### Option B: Standalone `solc` (0.8.24)

```bash
cd contracts/evm-forwarder
solc --evm-version paris --optimize --optimize-runs 200 \
  --combined-json abi,bin,bin-runtime,metadata \
  src/KedayaDepositHub.sol > out/combined.json
```

> **Metadata & CREATE2 Caveat**: `foundry.toml` keeps `bytecode_hash = "ipfs"` and `cbor_metadata = true` for reproducible Sourcify verification. Because the appended CBOR metadata hash depends on compiler input paths, remappings, file contents/line endings (`.gitattributes` enforces `*.sol text eol=lf`), and standard-JSON settings, standalone `solc` can emit a **different CBOR metadata suffix** — and therefore a **different `creationCode` and different CREATE2 hub/receiver address** — than `forge build`. Always deploy all chains from the same locked git tag using the same pinned `forge` toolchain, and pass `EXPECTED_HUB_ADDRESS` on chains 2..N so `Deploy.s.sol` fails closed before broadcasting if bytecode drifts.

## Cross-Chain Address Determinism Notes

Because users share a single EVM deposit address across the 4 live EVM chains (**BSC, Ethereum, Polygon, Plasma**) — plus any optionally enabled L2s (**Arbitrum, Base, XLayer**) — the deployed `KedayaDepositHub` **must have the exact same address on every enabled chain**:

1. **Lock a git tag before multi-chain deployment**: Commit and tag the exact contract revision (with LF line endings enforced by `.gitattributes` `*.sol text eol=lf`) before broadcasting on Chain 1, and deploy every chain from that exact tag and toolchain version.
2. Use the **exact same `TREASURY_ADDRESS`** (cold hardware wallet or deterministic Safe multisig deployed at the same address across chains) and **exact same `INITIAL_OWNER`** in constructor arguments on every chain. If `owner` is later transferred on Chain 1, subsequent chain deployments and script re-runs must still pass the original `INITIAL_OWNER` (constructor arg) so the CREATE2 hub address stays identical; `Deploy.s.sol` allows `hub.owner() != INITIAL_OWNER` when re-running against an already-deployed hub.
3. Use the **exact same `DEPLOY_SALT`** (default `keccak256("kedaya:deposit-hub:v1")`) and the **exact same compiled bytecode** (`solc 0.8.24`, `paris`, `optimizer_runs = 200`, `via_ir = false`). On Chains 2..N, set `EXPECTED_HUB_ADDRESS=<CHAIN1_HUB_ADDRESS>` so `Deploy.s.sol` aborts before broadcasting on any mismatch.
4. Confirm the Arachnid Deterministic Deployment Proxy (`0x4e59b44847b379578588920cA78FbF26c0B4956C`) has bytecode on **all target live chains (`bsc`, `ethereum`, `polygon`, `plasma`)** before broadcasting on the first chain (`cast code 0x4e59b44847b379578588920cA78FbF26c0B4956C --rpc-url <RPC_URL>`). If a chain requires a custom CREATE2 factory via `CREATE2_DEPLOYER=<ADDR>`, you **must** also pass `--create2-deployer <ADDR>` to `forge script` (otherwise `Deploy.s.sol` fails closed with `hub address mismatch`).
5. **Broadcast from a disposable gas-only hot EOA**: `predictHubAddress` does not depend on the deployer/broadcaster address or nonce. Never expose the cold `TREASURY` or `INITIAL_OWNER` wallet to sign deployment transactions; broadcast `Deploy.s.sol` from a disposable gas-only hot EOA (leaving `INITIAL_OPERATOR` and `INITIAL_ALLOWED_TOKEN` unset), then execute only minimal `setOperator` / `setTokenAllowed` calls from `INITIAL_OWNER` after deployment.
6. Post-deploy configuration (`setOperator`, `setTokenAllowed`) happens via state-mutating calls after deployment and therefore does **not** affect the hub or deposit addresses.

## Sourcify Verification

Verify `KedayaDepositHub` on Sourcify immediately after deploying on each chain:

```bash
forge verify-contract \
  --chain-id <CHAIN_ID> \
  --verifier sourcify \
  --compiler-version 0.8.24 \
  --num-of-optimizations 200 \
  --evm-version paris \
  --constructor-args $(cast abi-encode "constructor(address,address)" <TREASURY_ADDRESS> <INITIAL_OWNER>) \
  <HUB_ADDRESS> \
  src/KedayaDepositHub.sol:KedayaDepositHub
```

Optionally verify one deployed `KedayaDepositReceiver` instance on Sourcify (all other deposit receivers share identical bytecode and will auto-match):

```bash
forge verify-contract \
  --chain-id <CHAIN_ID> \
  --verifier sourcify \
  --compiler-version 0.8.24 \
  --num-of-optimizations 200 \
  --evm-version paris \
  --constructor-args $(cast abi-encode "constructor(address)" <TREASURY_ADDRESS>) \
  <FIRST_DEPLOYED_RECEIVER_ADDRESS> \
  src/KedayaDepositHub.sol:KedayaDepositReceiver
```

## Mainnet Deploy Checklist

1. **Lock git tag & check CREATE2 factory parity across all 4 live chains**:
   - Tag the exact commit before deploying Chain 1 and confirm clean LF checkout (`*.sol text eol=lf`).
   - Run `cast code 0x4e59b44847b379578588920cA78FbF26c0B4956C --rpc-url <RPC_URL>` on **all 4 live EVM chains (`bsc`, `ethereum`, `polygon`, `plasma`)** (plus any optional L2s `arbitrum`, `base`, `xlayer` you intend to enable) BEFORE broadcasting on Chain 1.
2. **Verify `TREASURY_ADDRESS` custody**: Confirm it is a hardware cold wallet or audited multisig that you control on **all 4 live EVM chains (`bsc`, `ethereum`, `polygon`, `plasma`)** — plus any optional L2s (`arbitrum`, `base`, `xlayer`) you plan to enable later (send a small test transaction out of it on a testnet/mainnet first; `TREASURY` is immutable forever).
3. **Verify `INITIAL_OWNER` custody**: Use a dedicated cold hardware wallet or Safe multisig separate from `TREASURY` (never the hot server's operator key). Even if `owner` is lost or compromised and pauses sweeps, `TREASURY` retains independent `onlyOwnerOrTreasury` co-rescue capability.
4. **Create a dedicated gas-only `operator` key & isolate secret placement**:
   - Generate a fresh EOA exclusively for `CRYPTO_FORWARDER_OPERATOR_KEY` (never reuse the Mode 1 hot gas wallet).
   - Keep `CRYPTO_FORWARDER_OPERATOR_KEY` **strictly on the isolated crypto worker process/host** — never place it on public API gateway nodes.
   - Fund it only with minimal gas balance (e.g. small BNB/ETH/POL/XPL) and confirm it holds zero treasury funds.
5. **Dry-run deployment** on each chain (leaving `INITIAL_OPERATOR` and `INITIAL_ALLOWED_TOKEN` unset):
   ```bash
   TREASURY_ADDRESS=0x... \
   INITIAL_OWNER=0x... \
   forge script script/Deploy.s.sol:DeployKedayaDepositHub --rpc-url <RPC_URL>
   ```
6. **Broadcast deployment from a disposable gas-only hot EOA** (cold `TREASURY` and `INITIAL_OWNER` never sign the deploy transaction; pass `EXPECTED_HUB_ADDRESS` on chains 2..N to fail closed on any address drift):
   ```bash
   # Chain 1:
   TREASURY_ADDRESS=0x... \
   INITIAL_OWNER=0x... \
   forge script script/Deploy.s.sol:DeployKedayaDepositHub \
     --rpc-url <RPC_URL> --broadcast --keystore <DISPOSABLE_DEPLOYER_KEYSTORE>

   # Chains 2..N (pin to Chain 1's deployed hub address):
   TREASURY_ADDRESS=0x... \
   INITIAL_OWNER=0x... \
   EXPECTED_HUB_ADDRESS=<CHAIN1_HUB_ADDRESS> \
   forge script script/Deploy.s.sol:DeployKedayaDepositHub \
     --rpc-url <RPC_URL> --broadcast --keystore <DISPOSABLE_DEPLOYER_KEYSTORE>
   ```
7. **Confirm cross-chain parity**: Check on every deployed chain that:
   - `hub` address is identical across all chains.
   - `cast call <HUB> "treasury()(address)"` == `<TREASURY_ADDRESS>`.
   - `cast call <HUB> "factory()(address)"` == `<HUB>`.
   - `cast call <HUB> "owner()(address)"` == `<INITIAL_OWNER>`.
   - `cast call <HUB> "enforceTokenAllowlist()(bool)"` == `true`.
   - `cast call <HUB> "initCodeHash()(bytes32)"` is identical across all chains.
   - `cast call <HUB> "paused()(bool)"` == `false`.
8. **Configure per-chain allowlist & operator** (minimal post-deploy transactions signed by `INITIAL_OWNER` only):
   - Call `setOperator(<OPERATOR_ADDRESS>, true)`.
   - Call `setTokenAllowed(<CHAIN_USDT_ADDRESS>, true)` (and USDC if supported).
9. **Smoke-test with dust amount using an independent smoke salt**:
   - Use a dedicated domain-separated smoke salt — e.g. `salt = keccak256("kedaya:deposit:smoke-test:v1")` (`0x057df9eaa017406ef9018813e3068dd4f77ae79190a1269eee3cb6911ebfb4ba`) — and compute `dep = predictDepositAddress(salt)`. (Note: `computeSalt(0)` / `index = 0` is reserved for the hot-wallet index and never allocated to users, while a dedicated smoke salt keeps operational probes completely separate from sequential user derivation indices.)
   - Send a tiny amount of USDT and native gas to `dep`.
   - Trigger `sweepERC20(salt, usdt)` and `sweepNative(salt)` from `operator` and confirm 100% arrives at `TREASURY_ADDRESS`.
10. **Verify contracts on Sourcify** before enabling `EVMForwarderConfig` in production backend settings.

---

## Mode 3 v2: Full Upgradeable Edition (Permanent Deposit Addresses)

> **v1 (`src/KedayaDepositHub.sol`) is frozen and live in production — NEVER modify v1.** Mode 3 v2 lives in dedicated files alongside v1:
> - `src/KedayaDepositReceiverV2.sol` — zero-storage, zero-`delegatecall`, **zero-constructor-arg** receiver (`HUB = msg.sender` bound to the permanent proxy; dynamically reads `IKedayaTreasurySource(HUB).treasury()` on every flush).
> - `src/KedayaDepositHubProxy.sol` — minimal self-contained EIP-1967 proxy (185 B runtime, zero public admin functions, zero external deps).
> - `src/KedayaDepositHubV2.sol` — hardened UUPS implementation using ERC-7201 namespaced storage (`kedaya.storage.DepositHubV2`, `uint256[40] __gap`), constructor `_disableInitializers()`, full v1 sweep/view/event/salt ABI parity, and strict two-step timelocked governance.
> - `script/DeployV2.s.sol` — deterministic CREATE2 multi-chain deployment + fail-closed post-deploy verifier (`DeployKedayaDepositHubV2` + `HubV2DeployVerifier`).

### Why Deposit Addresses Are Permanent Forever in v2

```text
initCode     = KedayaDepositReceiverV2.creationCode        // ZERO constructor args!
initCodeHash = keccak256(initCode)                         // constant across all upgrades & treasuries
depositAddr  = keccak256(0xff || hubProxy || salt || initCodeHash)[12:]
```

Because `initCodeHash` does not depend on `treasury` and `hubProxy` is the permanent `KedayaDepositHubProxy` address, user deposit addresses (both counterfactual and already-deployed) **never change** across unlimited same-namespace UUPS logic upgrades (`v2 -> v2.x` keeping `DepositHubV2` + `ReceiverV2`, or `v3 -> v4 -> ...` keeping `DepositHubV3` + `ReceiverV3`) or cold-wallet treasury rotations. **Do NOT** UUPS-upgrade a live v2 proxy in place to `KedayaDepositHubV3` (deploy a fresh v3 proxy via `DeployV3.s.sol` and retain v2 in `CRYPTO_FORWARDER_PIN_RETIRED_HUBS`).

### v2 Governance & Security Invariants

1. **Zero un-timelocked sensitive setters**: No `upgradeToAndCall` or `setTreasury` exists. Treasury rotations (`scheduleTreasuryChange` -> `executeTreasuryChange`), UUPS upgrades pinned by `keccak256(initData)` (`scheduleUpgrade` -> `executeUpgrade`), governance delay changes (`scheduleGovernanceDelay` -> `executeGovernanceDelay`), and two-step ownership transfers (`transferOwnership` -> `acceptOwnership`, rejecting `address(0)` and the current `owner`) all enforce the full `governanceDelay()` timelock (`<= 30 days`, default `48 hours`). During initial bootstrap with `governanceDelay() == 0`, `ownershipEffectiveAt()` equals `block.timestamp`, so `transferOwnership` -> `acceptOwnership` still works in the same block before ratcheting up the delay.
2. **One-way bootstrap ratchet**: `increaseGovernanceDelay(newDelay)` raises `governanceDelay` immediately (`newDelay > currentDelay && newDelay <= 30 days`) and clears any stale pending delay reduction.
3. **Cold-treasury emergency veto**: Active `treasury` (in addition to `owner`) can immediately call `cancelTreasuryChange()`, `cancelUpgrade()`, `cancelGovernanceDelay()`, and `cancelOwnershipTransfer()` — as well as all 4 `rescue*` functions — even while the hub is paused, without gaining any `onlyOwner` or `onlyOperator` privilege.
4. **Storage isolation**:
   - EIP-1967 implementation slot: `0x360894a13ba1a3210667c828492db98dca3e2076cc3735a920a3ca505d382bbc`
   - ERC-7201 V2 storage root (`kedaya.storage.DepositHubV2`): `0x8724ca3c3f506297f6b5ad45d92eb1506100d960834ba1bce4b27b69cd3e5600`
5. **Same-namespace UUPS upgrade hook `nonReentrant` rule**: `executeUpgrade(bytes)` holds `nonReentrant` across `delegatecall(initData)`. Future same-namespace `reinitializer(2)` (and later) migration hooks MUST NOT apply `nonReentrant`, or `executeUpgrade` will revert with `Reentrancy()`.

### Additional v2 View & Governance Selectors

| Function | 4-Byte Selector | Access |
| --- | --- | --- |
| `hubVersion()` | `0x22bc6087` | `pure` (`2`) |
| `implementation()` | `0x5c60da1b` | `view` |
| `governanceDelay()` | `0xbba32939` | `view` |
| `ownershipEffectiveAt()` | `0x41cd87cf` | `view` |
| `pendingTreasury()` | `0x2ed6b75d` | `view` |
| `treasuryEffectiveAt()` | `0x4a1fbd12` | `view` |
| `pendingImplementation()` | `0x396f7b23` | `view` |
| `pendingUpgradeCallHash()` | `0xd7086fbc` | `view` |
| `upgradeEffectiveAt()` | `0xfd4728af` | `view` |
| `pendingGovernanceDelay()` | `0x371f4fb6` | `view` |
| `governanceDelayPending()` | `0x3a1cd85d` | `view` |
| `governanceDelayEffectiveAt()` | `0xd80329b2` | `view` |
| `proxiableUUID()` | `0x52d1902d` | `view` (`onlyNotDelegated`) |
| `cancelOwnershipTransfer()` | `0x23452b9c` | `onlyOwnerOrTreasury` (works while paused) |
| `scheduleTreasuryChange(address)` | `0xaff2e442` | `onlyOwner` |
| `cancelTreasuryChange()` | `0xb3165ed2` | `onlyOwnerOrTreasury` |
| `executeTreasuryChange()` | `0x9e5a5906` | `onlyOwner` (`nonReentrant`) |
| `scheduleUpgrade(address,bytes32)` | `0x506cd1a5` | `onlyOwner` (`onlyProxy`) |
| `cancelUpgrade()` | `0x55f29166` | `onlyOwnerOrTreasury` (`onlyProxy`) |
| `executeUpgrade(bytes)` | `0xb9ff0a39` | `onlyOwner` (`onlyProxy`, `nonReentrant`) |
| `scheduleGovernanceDelay(uint64)` | `0xe9ab944e` | `onlyOwner` |
| `cancelGovernanceDelay()` | `0x899e9c4c` | `onlyOwnerOrTreasury` |
| `executeGovernanceDelay()` | `0x920ddc96` | `onlyOwner` (`nonReentrant`) |
| `increaseGovernanceDelay(uint64)` | `0x0cd3ecbc` | `onlyOwner` |

### Deploying Mode 3 v2 Deterministically

```bash
cd contracts/evm-forwarder

# Chain 1 (dry-run without --broadcast first):
TREASURY_ADDRESS=0xYourColdTreasuryAddress \
INITIAL_OWNER=0xYourColdOwnerAddress \
INITIAL_GOVERNANCE_DELAY=172800 \
forge script script/DeployV2.s.sol:DeployKedayaDepositHubV2 \
  --rpc-url <RPC_URL> --broadcast --keystore <DISPOSABLE_DEPLOYER_KEYSTORE>

# Chains 2..N (pin both impl and proxy addresses to Chain 1):
TREASURY_ADDRESS=0xYourColdTreasuryAddress \
INITIAL_OWNER=0xYourColdOwnerAddress \
INITIAL_GOVERNANCE_DELAY=172800 \
EXPECTED_IMPL_ADDRESS=<CHAIN1_IMPL_ADDRESS> \
EXPECTED_HUB_ADDRESS=<CHAIN1_PROXY_ADDRESS> \
forge script script/DeployV2.s.sol:DeployKedayaDepositHubV2 \
  --rpc-url <RPC_URL> --broadcast --keystore <DISPOSABLE_DEPLOYER_KEYSTORE>
```

---

## Mode 3 v3: Ephemeral "Burn-After-Reading" Edition (EIP-6780, Permanently Clean EOA Addresses)

> **v1 (`src/KedayaDepositHub.sol`) and v2 (`src/KedayaDepositHubV2.sol`, `src/KedayaDepositReceiverV2.sol`, `src/KedayaDepositHubProxy.sol`, `script/DeployV2.s.sol`) are frozen and live — NEVER modify them.**
> **CRITICAL DEPLOYMENT RULE**: **NEVER** in-place UUPS-upgrade a live v2 `KedayaDepositHubProxy` to `KedayaDepositHubV3` (v2 and v3 use distinct ERC-7201 storage namespaces and receiver `initCodeHash` values). Always deploy a fresh v3 Proxy via `DeployV3.s.sol` and retain retired v1 + v2 Hubs in `CRYPTO_FORWARDER_PIN_RETIRED_HUBS`.
> Mode 3 v3 lives in dedicated files alongside v1/v2 (reusing the audited minimal `KedayaDepositHubProxy`):
> - `src/KedayaDepositReceiverV3.sol` — zero-constructor-arg, zero-storage, zero-`delegatecall` ephemeral receiver (63 B runtime, 1,072 B initcode). In a single constructor transaction it consumes a one-shot sweep instruction from `KedayaDepositHubProxy`, transfers 100% of the target ERC-20 (standard or void-return USDT) to active `treasury()`, and terminates with `selfdestruct(treasury)`.
> - `src/KedayaDepositHubV3.sol` — hardened UUPS implementation (`hubVersion() == 3`) using ERC-7201 namespaced storage (`kedaya.storage.DepositHubV3`, `uint256[37] __gap`), full v1/v2 sweep/view/event/salt ABI parity, same-tx batch duplicate-salt gas guard (`SameTxDuplicateSalt`), and all 4 timelocked governance queues (`onlyOwnerOrTreasury` instant veto).
> - `script/DeployV3.s.sol` — deterministic CREATE2 multi-chain deployment + fail-closed post-deploy verifier (`DeployKedayaDepositHubV3` + `HubV3DeployVerifier`).

### Why v3 Eliminates Wallet "Contract Address" Warnings Permanently

Under Cancun EIP-6780 (live on Ethereum, BSC, Polygon, Plasma, Arbitrum, Base, XLayer), executing `SELFDESTRUCT` in the **exact same transaction** as `CREATE2` deletes the account's runtime bytecode (`eth_getCode == 0x`) and resets `nonce = 0` at end of transaction:

1. **Permanently clean EOA appearance (`code = 0x, nonce = 0`)**: Before AND after every sweep, every user deposit address has zero bytecode and zero nonce — mainstream mobile/Web3 wallets (Binance Web3 Wallet, OKX Wallet, MetaMask, Trust Wallet) and CEX withdrawal pipelines never flag it as a "high-risk contract address".
2. **Unlimited reuse of the exact same permanent address**: Because `nonce` returns to `0` at end of transaction, future deposits (including strict 21,000-gas native transfers from exchanges) succeed reliably and are swept again via the exact same `CREATE2(hubProxy, salt, initCodeHash)` call in subsequent transactions.
3. **Atomic ERC-20 + incidental native co-sweep**: `selfdestruct(treasury)` forcibly delivers any residual native coin balance straight to `treasury` (even for non-payable smart-contract or Gnosis Safe treasuries), and `KedayaDepositHubV3` emits BOTH `DepositSweptERC20` and `DepositSweptNative` (or `Rescued`) on the same receipt. The Go sweeper records verified incidental native sweeps idempotently in `sweep_records` (zero DDL) and deduplicates shared `sweep_tx_hash` in rolling 24h daily-cap hydration.
4. **Zero-arg permanent `initCodeHash`**: `keccak256(type(KedayaDepositReceiverV3).creationCode)` never depends on `treasury`, token, chain, or future UUPS Hub upgrades (`v3 -> v4 -> ...`).

### v3 Storage Isolation & Additional Selector

- EIP-1967 implementation slot: `0x360894a13ba1a3210667c828492db98dca3e2076cc3735a920a3ca505d382bbc`
- ERC-7201 V3 storage root (`kedaya.storage.DepositHubV3`): `0x69edf181a52c5cf95f30cc3b048f05424f359e04730db72547131a00f8db1200`
- One-shot receiver context callback: `consumeSweepContext()` (strictly restricted to `msg.sender == pendingSweepDeposit`, clears all 3 transient context slots before returning in CEI order).
- `hubVersion()` returns `3`; all v1/v2 sweep, rescue, view, and governance selectors and events remain 100% compatible.

### Deploying Mode 3 v3 Deterministically & Coexisting With v1 + v2

```bash
cd contracts/evm-forwarder
forge build --sizes && forge test -vvv

# Chain 1 (dry-run without --broadcast first):
TREASURY_ADDRESS=0xYourColdTreasuryAddress \
INITIAL_OWNER=0xYourColdOwnerAddress \
INITIAL_GOVERNANCE_DELAY=172800 \
forge script script/DeployV3.s.sol:DeployKedayaDepositHubV3 \
  --rpc-url <RPC_URL> --broadcast --keystore <DISPOSABLE_DEPLOYER_KEYSTORE>

# Chains 2..N (pin both impl and proxy addresses to Chain 1):
TREASURY_ADDRESS=0xYourColdTreasuryAddress \
INITIAL_OWNER=0xYourColdOwnerAddress \
INITIAL_GOVERNANCE_DELAY=172800 \
EXPECTED_IMPL_ADDRESS=<CHAIN1_IMPL_ADDRESS> \
EXPECTED_HUB_ADDRESS=<CHAIN1_PROXY_ADDRESS> \
forge script script/DeployV3.s.sol:DeployKedayaDepositHubV3 \
  --rpc-url <RPC_URL> --broadcast --keystore <DISPOSABLE_DEPLOYER_KEYSTORE>
```

Keep both retired v1 and retired v2 Hubs in `CRYPTO_FORWARDER_PIN_RETIRED_HUBS` (JSON array `[v1Spec, v2Spec]`) while pinning `CRYPTO_FORWARDER_PIN_HUB` and `CRYPTO_FORWARDER_PIN_INIT_CODE_HASH` to v3 — Mode 1 HD EOA, retired v1, retired v2, and active v3 addresses all auto-credit and auto-sweep concurrently with zero downtime.
