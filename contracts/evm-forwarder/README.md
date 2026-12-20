# Kedaya EVM CREATE2 Deposit Forwarder (`contracts/evm-forwarder`)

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
| `rescueERC20(bytes32,address)` | `0xf68e84eb` | `onlyOwner` |
| `rescueNative(bytes32)` | `0x77abb54b` | `onlyOwner` |
| `rescueHubERC20(address)` | `0xa9a51eff` | `onlyOwner` |
| `rescueHubNative()` | `0x1d465fd6` | `onlyOwner` |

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

## Cross-Chain Address Determinism Notes

Because users share a single EVM deposit address across BSC, Ethereum, Polygon, Plasma, Arbitrum, Base, and XLayer, the deployed `KedayaDepositHub` **must have the exact same address on every enabled chain**:

1. Use the **exact same `TREASURY_ADDRESS`** (cold hardware wallet or deterministic Safe multisig deployed at the same address across chains) and **exact same `INITIAL_OWNER`** in constructor arguments on every chain.
2. Use the **exact same `DEPLOY_SALT`** (default `keccak256("kedaya:deposit-hub:v1")`) and the **exact same compiled bytecode** (`solc 0.8.24`, `paris`, `optimizer_runs = 200`, `via_ir = false`).
3. Confirm the Arachnid Deterministic Deployment Proxy (`0x4e59b44847b379578588920cA78FbF26c0B4956C`) has bytecode on each target chain before broadcasting (`cast code 0x4e59b44847b379578588920cA78FbF26c0B4956C --rpc-url <RPC_URL>`). If a chain requires a custom CREATE2 factory via `CREATE2_DEPLOYER=<ADDR>`, you **must** also pass `--create2-deployer <ADDR>` to `forge script` (otherwise `Deploy.s.sol` fails closed with `hub address mismatch`).
4. Post-deploy configuration (`setOperator`, `setTokenAllowed`) happens via state-mutating calls after deployment and therefore does **not** affect the hub or deposit addresses.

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

1. **Verify `TREASURY_ADDRESS` custody**: Confirm it is a hardware cold wallet or audited multisig that you control on **all 7 EVM chains** (send a small test transaction out of it on a testnet/mainnet first; `TREASURY` is immutable forever).
2. **Verify `INITIAL_OWNER` custody**: Use a cold wallet or multisig (never the hot server's operator key).
3. **Create a dedicated gas-only `operator` key**: Generate a fresh EOA exclusively for `CRYPTO_FORWARDER_OPERATOR_KEY`, fund it only with minimal gas balance (e.g. small BNB/ETH/POL), and confirm it holds zero treasury funds.
4. **Dry-run deployment** on each chain:
   ```bash
   TREASURY_ADDRESS=0x... \
   INITIAL_OWNER=0x... \
   forge script script/Deploy.s.sol:DeployKedayaDepositHub --rpc-url <RPC_URL>
   ```
5. **Broadcast deployment** with hardware signer (`--ledger` / `--trezor` / keystore — avoid raw private keys in shell history):
   ```bash
   TREASURY_ADDRESS=0x... \
   INITIAL_OWNER=0x... \
   forge script script/Deploy.s.sol:DeployKedayaDepositHub --rpc-url <RPC_URL> --broadcast --ledger
   ```
6. **Confirm cross-chain parity**: Check on every deployed chain that:
   - `hub` address is identical across all chains.
   - `cast call <HUB> "treasury()(address)"` == `<TREASURY_ADDRESS>`.
   - `cast call <HUB> "factory()(address)"` == `<HUB>`.
   - `cast call <HUB> "initCodeHash()(bytes32)"` is identical across all chains.
   - `cast call <HUB> "paused()(bool)"` == `false`.
7. **Configure per-chain allowlist & operator** (from `INITIAL_OWNER`):
   - Call `setOperator(<OPERATOR_ADDRESS>, true)`.
   - Call `setTokenAllowed(<CHAIN_USDT_ADDRESS>, true)` (and USDC if supported).
8. **Smoke-test with dust amount**:
   - Compute `salt = computeSalt(0)` and `dep = predictDepositAddress(salt)`.
   - Send a tiny amount of USDT and native gas to `dep`.
   - Trigger `sweepERC20(salt, usdt)` and `sweepNative(salt)` from `operator` and confirm 100% arrives at `TREASURY_ADDRESS`.
9. **Verify contracts on Sourcify** before enabling `EVMForwarderConfig` in production backend settings.
