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
