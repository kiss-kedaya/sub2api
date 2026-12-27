# 链上充值模式 3：CREATE2 无私钥自动归集实战手册

> [English Version](CRYPTO_MODE3_FORWARDER.md) | [合约源码与 ABI 参考](../contracts/evm-forwarder/README.md) | [支付系统总览](PAYMENT_CN.md)

模式 3（`create2_forwarder`）是 Sub2API 面向 EVM 链提供的**可选**链上充值与归集架构（默认关闭）。它用确定性部署的无私钥极简转发合约替代传统每用户 EOA 私钥地址，实现 **7×24 全自动归集**，提供 **v1 不可变极简版**、**v2 UUPS 可升级 + 48 小时时间锁版**，以及最新的 **v3「阅后即焚」EIP-6780 + UUPS 时间锁版**（每次归集同笔交易 `CREATE2 + SELFDESTRUCT`，用户充值地址归集前后**永久保持 `code=0x, nonce=0` 纯 EOA 外观**，彻底消除币安/OKX/主流钱包「合约地址高风险」弹窗，且跨未来逻辑升级与冷钱包轮换地址永久不变）——**即使生产服务器、PostgreSQL 数据库和 Operator 热钱包同时被攻破，攻击者也偷不走一分钱**。

---

## 目录

- [三种链上充值模式一句话对比](#三种链上充值模式一句话对比)
- [Mode 3 v3（阅后即焚 EIP-6780 + UUPS 时间锁，最新推荐）](#mode-3-v3阅后即焚-eip-6780--uups-时间锁最新推荐)
- [Mode 3 v2（UUPS 可升级 + 用户地址永久不变）](#mode-3-v2uups-可升级--用户地址永久不变)
  - [v1 不可变版 vs v2 UUPS 时间锁版对比](#v1-不可变版-vs-v2-uups-时间锁版对比)
  - [为什么 `KedayaDepositReceiverV2` 零构造参数能让用户地址永久不变](#为什么-kedayadepositreceiverv2-零构造参数能让用户地址永久不变)
  - [48 小时时间锁 + `onlyOwnerOrTreasury` 紧急取消如何防双端失守](#48-小时时间锁--onlyownerortreasury-紧急取消如何防双端失守)
  - [零停机迁移指南：Mode 1 + Mode 3 v1 → Mode 3 v2](#零停机迁移指南mode-1--mode-3-v1--mode-3-v2)
  - [冷钱包治理操作手册（金库轮换 / UUPS 升级 / 时间锁调整）](#冷钱包治理操作手册金库轮换--uups-升级--时间锁调整)
- [核心角色与资金流向](#核心角色与资金流向)
- [常见疑问直解（必读）](#常见疑问直解必读)
- [手把手从零部署教程（v1 基准流程）](#手把手从零部署教程v1-基准流程)
  - [Step 1：准备 3 个职责分离的钱包并检查 CREATE2 工厂](#step-1准备-3-个职责分离的钱包并检查-create2-工厂)
  - [Step 2：安装 Foundry、锁定 Git Tag 并通过编译与单测](#step-2安装-foundry锁定-git-tag-并通过编译与单测)
  - [Step 3：多链同址部署 KedayaDepositHub](#step-3多链同址部署-kedayadeposithub)
  - [Step 4：OWNER 链上最小化配置](#step-4owner-链上最小化配置)
  - [Step 5：配置后端环境变量（隔离私钥 + 进程级硬钉）](#step-5配置后端环境变量隔离私钥--进程级硬钉)
  - [Step 6：管理后台开启模式 3 与旧用户平滑切换](#step-6管理后台开启模式-3-与旧用户平滑切换)
  - [Step 7：独立 Smoke Salt 冒烟测试与 Sourcify 开源验证](#step-7独立-smoke-salt-冒烟测试与-sourcify-开源验证)
- [归集安全与扫描边界速查](#归集安全与扫描边界速查)

---

## 三种链上充值模式一句话对比

| 模式 | 一句话定位 | 充值体验 | 归集与托管安全 |
| --- | --- | --- | --- |
| **Mode 1（HD EOA 独享地址）** | 每用户一条 BIP-44 派生 EOA 地址 | 随时向专属地址转账即入账 | 需解锁 Shamir 2-of-3 分片（Share B）或热签归集，归集前还需先给子地址补 Gas |
| **Mode 2（共享地址订单制）** | 全站共享收款地址 + 唯一尾数金额订单匹配 | 需创建订单并在限时内按精确金额转账 | 资金直达共享收款地址，无需二次归集 |
| **Mode 3（CREATE2 极简转发合约）** | 每用户一个零私钥、零存储槽的确定性转发子合约 | 随时向专属地址转账即入账，多条 EVM 链共用同一地址 | **7×24 纯 Gas 自动归集**；无需给子地址打 Gas、无需解锁 Shamir，且**服务器被黑也偷不走资金** |

**兼容与共存边界：**

- **Solana 保持原路径**：模式 3 仅作用于 EVM 链（主力四链 `bsc` / `ethereum` / `polygon` / `plasma`，合约与后端同时兼容可选 L2 `arbitrum` / `base` / `xlayer`）。Solana 继续沿用原有 Vault / 多签路径，不受模式 3 开关影响。
- **旧 Mode 1 / v1 地址永久留存**：开启模式 3（或从 v1 升级到 v2）不会删除或停用任何历史地址。即便开启 `auto_rotate_legacy` 把老用户切换为新地址，旧 Mode 1 HD EOA 与旧 Mode 3 v1 转发地址都会以 `legacy`（旧址留存）状态永久保留在扫链与归集清单中，用户继续向旧地址转账仍会自动入账、不丢币。

---

## Mode 3 v3（阅后即焚 EIP-6780 + UUPS 时间锁，最新推荐）

v3 在完整继承 v2「无私钥、零 `delegatecall`、UUPS 可升级、48 小时时间锁、`onlyOwnerOrTreasury` 紧急取消、用户充值地址跨升级/换金库永久不变」全部能力的基础上，引入 **EIP-6780 同交易 `CREATE2 + SELFDESTRUCT` 阅后即焚子合约（`KedayaDepositReceiverV3`）+ `KedayaDepositHubV3`（`hubVersion() == 3`）**，彻底解决 v1/v2 首次归集后地址留存合约字节码导致币安 Web3 钱包/OKX 钱包弹出「高风险合约地址」提醒的体验痛点。

| 维度 | v1（不可变） | v2（UUPS 持久化子合约） | v3（阅后即焚 EIP-6780 + UUPS，推荐） |
| --- | --- | --- | --- |
| **归集后链上状态** | 永久留存合约代码（1,721 B） | 永久留存合约代码（1,857 B） | **永久 `code=0x, nonce=0`（纯 EOA 外观）** |
| **钱包/交易所「合约地址风险」弹窗** | 首次归集后触发 | 首次归集后触发 | **归集前后均不触发**（实测通过币安 Web3 钱包检测） |
| **21,000 gas 交易所原生币提现** | 需 2,300 gas 兼容 | 需 2,300 gas 兼容 | **天然原生支持严格 21,000 gas**（无合约代码） |
| **ERC-20 + 残留原生币协同归集** | 分两笔交易 | 分两笔交易 | **`sweepERC20` 同笔原子顺带归集原生币**并双发事件，后端零 DDL 幂等入账 |
| **UUPS 逻辑升级 + 48h 冷钱包轮换** | 不支持 | 支持（地址永久不变） | **支持（地址永久不变 + 4 队列时间锁联防）** |
| **管理端标识** | `v1 · 不可变` | `v2 UUPS · 可升级` | **`v3 阅后即焚 · UUPS`** |

### v3 核心安全机制

> **严禁原地 UUPS 升级 v2 Proxy**：`KedayaDepositHubV2` 与 `KedayaDepositHubV3` 使用不同的 ERC-7201 存储命名空间与子合约 `initCodeHash`。切勿将现网 v2 Proxy 通过 `scheduleUpgrade` 直接升级到 v3 实现合约；必须使用 `DeployV3.s.sol` 独立部署全新的 v3 Proxy，并将 v1 与 v2 一并保留在 `CRYPTO_FORWARDER_PIN_RETIRED_HUBS` 中无缝共存。

1. **零构造参数 + 一次性上下文回调（CEI）**：`KedayaDepositReceiverV3` 无构造参数、无存储槽、`initCodeHash` 永久恒定；构造中仅回调部署方 `KedayaDepositHubProxy.consumeSweepContext()` 获取 `(token, treasury)`，Hub 在返回前立刻清空三个瞬态槽并受 `nonReentrant` 保护，杜绝重入与越权调用。
2. **同笔交易批量重复 Salt 防爆 Gas**：`sweepERC20Batch` / `sweepNativeBatch` 自动识别同笔交易中已部署销毁过的重复 `salt`，直接隔离报错 `SameTxDuplicateSalt` 而不触发 EVM `CREATE2` 冲突耗尽 63/64 Gas，下一笔交易可立即再次归集同一永久地址。
3. **三代历史地址无缝共存（Mode 1 + 退役 v1 + 退役 v2 + 现役 v3）**：将旧 v1 与 v2 同时写入 `CRYPTO_FORWARDER_PIN_RETIRED_HUBS` 数组（`[v1, v2]`），主硬钉切向 v3 Proxy 与 v3 `initCodeHash`，配合 `auto_rotate_legacy: true` 即可零停机平滑切换，老地址充值永不丢币。

### v3 确定性多链部署命令（`DeployV3.s.sol`）

```bash
cd contracts/evm-forwarder
forge build --sizes && forge test -vvv

# Chain 1（先去掉 --broadcast 干跑模拟，再广播并记录 impl / proxy / receiverInitCodeHash）：
TREASURY_ADDRESS=0xYourColdTreasury... \
INITIAL_OWNER=0xYourColdOwner... \
INITIAL_GOVERNANCE_DELAY=172800 \
forge script script/DeployV3.s.sol:DeployKedayaDepositHubV3 \
  --rpc-url https://rpc.example.com --broadcast --keystore /path/to/disposable-deployer.json

# Chains 2..N（硬钉 EXPECTED_IMPL_ADDRESS 与 EXPECTED_HUB_ADDRESS，漂移即 fail-closed）：
TREASURY_ADDRESS=0xYourColdTreasury... \
INITIAL_OWNER=0xYourColdOwner... \
INITIAL_GOVERNANCE_DELAY=172800 \
EXPECTED_IMPL_ADDRESS=0xYourV3HubImpl... \
EXPECTED_HUB_ADDRESS=0xYourV3HubProxy... \
forge script script/DeployV3.s.sol:DeployKedayaDepositHubV3 \
  --rpc-url https://rpc.example.com --broadcast --keystore /path/to/disposable-deployer.json
```

---

## Mode 3 v2（UUPS 可升级 + 用户地址永久不变）

v2 在保留 v1「无私钥子合约、零 `delegatecall`、`~60 gas` `receive()`、纯 Gas `Operator` 24/7 归集」全部安全与兼容特性的前提下，通过 **`KedayaDepositHubProxy`（极简自包含 ERC-1967 代理）+ `KedayaDepositHubV2`（UUPS + ERC-7201 命名空间存储）+ `KedayaDepositReceiverV2`（零构造参数转发子合约）** 解决了生产环境最现实的长期演进痛点：**未来无论升级 Hub 逻辑还是轮换冷钱包金库，都无需再让用户更换充值地址**。

### v1 不可变版 vs v2 UUPS 时间锁版对比

| 维度 | Mode 3 v1（不可变极简版） | Mode 3 v2（UUPS 可升级 + 时间锁版） |
| --- | --- | --- |
| **总控合约架构** | 单合约 `KedayaDepositHub`（不可升级） | `KedayaDepositHubProxy`（极简 ERC-1967 代理，无外部依赖、无公开管理选择器）+ `KedayaDepositHubV2`（UUPS + ERC-7201 命名空间存储 + `__gap`） |
| **子合约构造参数** | `KedayaDepositReceiver(address treasury_)`（含 `immutable TREASURY`） | `KedayaDepositReceiverV2()`（**零构造参数**，仅固化 `immutable HUB = msg.sender`） |
| **更换冷钱包金库** | 无法修改；需部署新 Hub 并通过 `CRYPTO_FORWARDER_PIN_RETIRED_HUBS` 排空旧 Hub、轮换新用户地址 | **不换用户地址**：`OWNER` 发起 `scheduleTreasuryChange` → 等待 48h 时间锁 → `executeTreasuryChange`，已部署与未部署子合约自动转向新冷钱包 |
| **后续 Hub 逻辑升级** | 不支持 | **不换用户地址**：`OWNER` 发起 `scheduleUpgrade(newImpl, keccak256(initData))` → 等待 48h 时间锁 → `executeUpgrade(initData)` |
| **防 `OWNER` 被盗瞬时盗币** | 字节码无改金库接口（天然免疫） | **无无延迟修改接口**；金库切换、UUPS 升级、降延迟与两步所有权移交全部强制经过 `governanceDelay`（建议 `48h`，上限 30 天），期间 `OWNER` 或独立冷钱包 **`TREASURY`** 均可调用 `cancel*()` 立即取消（暂停态亦生效） |
| **子合约 `receive()` 与兼容性** | `~60 gas`，零 `delegatecall`，零存储槽，兼容 2,300 gas `.transfer()` | 完全一致：`~60 gas`，零 `delegatecall`，零存储槽，兼容 2,300 gas `.transfer()` 与无返回值 USDT（断言 `balanceOf(to)` 增量 > 0） |
| **后端与管理端兼容** | 完整支持；管理端标识 `v1 · 不可变` | 100% 保持 v1 ABI 兼容（含同域 `kedaya:deposit:v1:` salt）；管理端自动识别 `v2 UUPS`、展示实现合约地址与治理时间锁，待生效提案触发高危倒计时告警 |
| **适用场景** | 追求极致最小代码量、完全拒绝任何代理升级路径的部署 | **长期运营推荐**：希望用户 EVM 充值地址终身不变，同时具备冷钱包轮换、逻辑迭代与 48h 联防缓冲期 |

### 为什么 `KedayaDepositReceiverV2` 零构造参数能让用户地址永久不变

在 EVM 中，`CREATE2` 计算出的用户充值地址仅由三个输入唯一决定：

```text
address = keccak256(0xff || factory_hub_address || user_salt || initCodeHash)[12:]
```

- 在 **v1** 中，`KedayaDepositReceiver` 把 `TREASURY` 写进了构造函数参数，导致 `initCodeHash` 与特定冷钱包地址强绑定；只要想换冷钱包或升级 Hub 合约，`factory_hub_address` 或 `initCodeHash` 就会变化，从而改变用户充值地址。
- 在 **v2** 中：
  1. **`factory_hub_address` 永久固定**：始终指向 `KedayaDepositHubProxy` 的固定地址（所有启用 EVM 链同址部署）。未来升级只替换代理的 EIP-1967 实现槽位，代理地址永不改变。
  2. **`initCodeHash` 永久固定**：`KedayaDepositReceiverV2` **没有任何构造函数参数**（`initCodeHash = keccak256(type(KedayaDepositReceiverV2).creationCode)` 恒定不变），字节码内只把 `HUB = msg.sender`（即 `KedayaDepositHubProxy` 地址）固化为 `immutable`。
  3. **归集时动态向 Hub 取当前金库**：当 `HUB` 调用 `flushERC20(token)` 或 `flushNative()` 时，子合约实时读取 `address to = IKedayaTreasurySource(HUB).treasury()`，校验 `to != address(0) && to != address(this) && to != HUB` 后，将 100% 余额直转至 `to`（对 ETH 主网 USDT 等无返回值 ERC-20 兼容处理，并断言目标 `balanceOf(to)` 增量严格大于 0）。
  4. **零代理开销、零存储槽**：子合约本身仍然是纯直出合约（不是 EIP-1167 代理、无 `delegatecall`），因此 `receive()` 依旧仅耗 **~60 gas**，重复接收 2,300 gas 限额原生币转账永不 revert。

结论：**无论是尚未首次归集的预计算地址（Counterfactual），还是已经在链上部署过字节码的老地址，在未来的 UUPS 升级与冷钱包金库轮换后，地址保持 100% 不变，资金自动归集至最新金库。**

### 48 小时时间锁 + `onlyOwnerOrTreasury` 紧急取消如何防双端失守

v2 在设计上彻底堵死了两条最致命的攻击路径：

1. **生产服务器 + 数据库 + `Operator` 热钱包同时被攻破**：
   - `Operator` 权限严格隔离，链上只能调用 4 个 `sweep*` 方法，完全无权触碰 `treasury`、升级、时间锁、`owner` 或 `pause`；
   - 用户子合约零私钥，且全节点通过 `CRYPTO_FORWARDER_PIN_*` 环境变量硬钉 `Proxy` 地址、`Treasury` 与 `InitCodeHash`，数据库被篡改也无法把新用户指向假 Hub；
   - 极端情况下最大损失上限仍是 `Operator` 里的极少量主网 Gas 币。
2. **`OWNER` 管理员私钥泄露或遭遇恶意提权（防瞬时盗币）**：
   - 合约**不存在**任何无延迟的 `setTreasury()` 或 `upgradeToAndCall()` 接口；
   - `scheduleTreasuryChange(newTreasury)`、`scheduleUpgrade(newImpl, initCallHash)`、`scheduleGovernanceDelay(newDelay)` 以及带时间锁的两步移交 `transferOwnership(newOwner)` 全部必须等待完整 `governanceDelay`（生产建议 **48 小时 = `172800` 秒**，最大 30 天）后才能执行；
   - **防降延迟绕过**：调低 `governanceDelay` 本身也必须服从**当前** `governanceDelay`，攻击者无法先将延迟清零再秒切金库（仅调高延迟允许通过 `increaseGovernanceDelay` 立即单向棘轮生效，方便上线前将 `0 → 48h` 一步锁死）；
   - **初始化防接管**：裸实现合约构造时立即执行 `_disableInitializers()`，杜绝未初始化实现合约被外部抢注接管；`executeUpgrade(initData)` 还会复验 `keccak256(initData) == pendingUpgradeCallHash` 与 `proxiableUUID() == EIP1967_IMPLEMENTATION_SLOT`；
   - **双冷钱包联防 + 4 队列全覆盖高危告警**：只要链上 **任意一个** 时间锁队列激活（`pendingTreasury`、`pendingImplementation`、`governanceDelayPending` 或 `pendingOwner`），Sub2API 管理后台状态面板就会立即拉起**高危时间锁告警横幅**（显示目标地址或目标延迟、UTC/本地生效时间与实时倒计时；若检测到将 `governanceDelay` 降至 `0s` 或任意队列已到期，立即升级为红色极高危告警）；与 `OWNER` 物理隔离的冷钱包 **`TREASURY`** 无需等待任何延迟（即使处于暂停态），可直接调用 `cancelTreasuryChange()`、`cancelUpgrade()`、`cancelGovernanceDelay()` 或 `cancelOwnershipTransfer()`（`onlyOwnerOrTreasury`）瞬间作废恶意提案！

### 零停机迁移指南：Mode 1 + Mode 3 v1 → Mode 3 v2

> 全程**零数据库 DDL 迁移**、**零停机**、**零丢币**。以下命令中的 `0xYour...` 均为公开示例占位符，请替换为你的真实部署值，切勿将真实地址或私钥提交到仓库。

**Step 1：全启用 EVM 链同址部署 v2（实现合约 + ERC-1967 代理）**

使用临时一次性部署钱包在所有启用 EVM 链上执行 `contracts/evm-forwarder/script/DeployV2.s.sol`（确保所有链传入完全一致的 `TREASURY_ADDRESS`、`INITIAL_OWNER`、`INITIAL_GOVERNANCE_DELAY` 与盐值，得到全链同址的 `0xYourV2HubProxy...` 与完全一致的 `initCodeHash`）：

```bash
cd contracts/evm-forwarder
forge build && forge test -vvv

# Chain 1：先不带 --broadcast 干跑模拟，确认后加 --broadcast 广播，并记录输出的 implementation、hub（Proxy）与 receiverInitCodeHash
TREASURY_ADDRESS=0xYourColdTreasury... \
INITIAL_OWNER=0xYourColdOwner... \
INITIAL_GOVERNANCE_DELAY=172800 \
forge script script/DeployV2.s.sol:DeployKedayaDepositHubV2 \
  --rpc-url https://rpc.example.com \
  --broadcast \
  --keystore /path/to/disposable-deployer.json

# Chains 2..N：传入完全一致的 INITIAL_GOVERNANCE_DELAY，并硬钉 EXPECTED_IMPL_ADDRESS 与 EXPECTED_HUB_ADDRESS（任意漂移立即 fail-closed 中止）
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

部署完成后在每条链核验链上不变量：

```bash
cast call 0xYourV2HubProxy... "hubVersion()(uint256)" --rpc-url https://rpc.example.com         # == 2
cast call 0xYourV2HubProxy... "implementation()(address)" --rpc-url https://rpc.example.com     # == 0xYourV2HubImpl...
cast call 0xYourV2HubProxy... "treasury()(address)" --rpc-url https://rpc.example.com           # == 0xYourColdTreasury...
cast call 0xYourV2HubProxy... "owner()(address)" --rpc-url https://rpc.example.com              # == 0xYourColdOwner...
cast call 0xYourV2HubProxy... "governanceDelay()(uint64)" --rpc-url https://rpc.example.com     # == 172800 (48h)
cast call 0xYourV2HubProxy... "initCodeHash()(bytes32)" --rpc-url https://rpc.example.com       # 全链完全一致
```

**Step 2：冷钱包 `OWNER` 在每条链的 v2 Proxy 上授权 `Operator` 与代币白名单**

```bash
cast send 0xYourV2HubProxy... "setOperator(address,bool)" 0xYourOperatorRelayer... true \
  --rpc-url https://rpc.example.com --ledger
cast send 0xYourV2HubProxy... "setTokenAllowed(address,bool)" 0xYourChainUSDT... true \
  --rpc-url https://rpc.example.com --ledger
```

**Step 3：将旧 v1 Hub 移入 `CRYPTO_FORWARDER_PIN_RETIRED_HUBS`，主硬钉切向 v2 Proxy**

在**所有节点**（公网 API 网关 + 独立 crypto worker）更新环境变量并执行零断流滚动发布：

```bash
# 主激活锚点：指向全新 v2 Proxy 与 KedayaDepositReceiverV2 的 initCodeHash
CRYPTO_FORWARDER_PIN_TREASURY=0xYourColdTreasury...
CRYPTO_FORWARDER_PIN_HUB=0xYourV2HubProxy...
CRYPTO_FORWARDER_PIN_INIT_CODE_HASH=0xYourV2InitCodeHash...

# 保留已退役的 v1 Hub：存量 v1 地址继续自动扫描入账 + Operator 自动归集至原 v1 金库
CRYPTO_FORWARDER_PIN_RETIRED_HUBS='[{"treasury":"0xYourV1ColdTreasury...","hub_addresses":{"bsc":"0xYourV1RetiredHub...","ethereum":"0xYourV1RetiredHub...","polygon":"0xYourV1RetiredHub...","plasma":"0xYourV1RetiredHub..."},"init_code_hash":"0xYourV1InitCodeHash..."}]'
```

**Step 4：开启 `auto_rotate_legacy = true` 并核验三代地址共存状态**

1. 在管理后台 → 链上充值状态面板检查 **`GET /api/v1/admin/crypto/forwarder/status`**：
   - 每条启用链均显示 **`v2 UUPS · 可升级`** 徽标、正确的 `实现合约` 地址、治理时间锁（如 `48h`）且**无任何待生效时间锁告警**；
   - 顶部显示 `退位 Hub 排空中 · 1`。
2. 保持/开启 `evm_forwarder.enabled = true` 与 **`evm_forwarder.auto_rotate_legacy = true`**。
3. 核验三代地址并存行为（同一用户最多同时保留 3 条 EVM 记录，互不冲突）：
   - **用户充值页（`/api/v1/crypto/deposit-info` / `/api/v1/crypto/deposit-addresses`）**：严格只返回**唯一一条激活的 Mode 3 v2 地址**，前台绝不展示旧 Mode 1 或旧 Mode 3 v1 地址；老用户下次打开充值页时自动平滑分配 v2 地址，原 Mode 1 / v1 地址原子降级为 `legacy`（绝不设为 `disabled`）。
   - **旧 Mode 1 地址（`hd_eoa` · `legacy`）**：永久保留在扫链与入账清单中，老用户误充仍自动入账并按原 Mode 1 归集流程处理。
   - **旧 Mode 3 v1 地址（`create2_forwarder` · `legacy`）**：永久保留在扫链清单中，并由 crypto worker 自动匹配 `CRYPTO_FORWARDER_PIN_RETIRED_HUBS` 使用 `Operator` 7×24 自动归集（同样受 `$1.00` 硬下限、25% Gas 占比与每日上限保护，无需解锁 Shamir 分片）。
   - **管理后台「地址」列表**：清晰并列展示每条地址的**地址类型**（`HD EOA` vs `CREATE2 转发合约` 及所属 `Hub` 前缀）与**状态**（`旧址留存` vs `使用中`），并对无私钥的 `CREATE2 转发合约` 自动隐藏「导出私钥」按钮。

### 冷钱包治理操作手册（金库轮换 / UUPS 升级 / 时间锁调整）

> 以下所有写操作均需通过冷钱包 `OWNER`（硬件钱包 `--ledger` / `--trezor` 或 Safe 多签）在**每一条已启用 EVM 链**的 `0xYourV2HubProxy...` 上执行；紧急取消操作可由 `OWNER` **或**当前 `TREASURY` 任意一方执行。

#### 1. 随时查看链上时间锁状态（只读）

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

#### 2. 冷钱包金库轮换（`A → B`，用户充值地址保持不变）

```bash
# Step A（T+0）：OWNER 预约新金库 B（提交后管理后台会立即弹出 48h 倒计时告警横幅）
cast send 0xYourV2HubProxy... "scheduleTreasuryChange(address)" 0xYourNewColdTreasury... \
  --rpc-url https://rpc.example.com --ledger

# [若发现非预期提案，随时紧急取消 — OWNER 或当前 TREASURY 均可调用，暂停态亦生效]
cast send 0xYourV2HubProxy... "cancelTreasuryChange()" \
  --rpc-url https://rpc.example.com --ledger

# Step B（T + governanceDelay 后）：OWNER 在所有启用链正式生效新金库
cast send 0xYourV2HubProxy... "executeTreasuryChange()" \
  --rpc-url https://rpc.example.com --ledger
```

**生效后同步后端硬钉（极其重要——防止 `recent_replay` 误锁钱包！）**：

安全扫描器的 `recent_replay` 循环会持续回扫最近 **2,000 个区块**（BSC 约 1.5 小时 / Ethereum 约 7 小时）。若在把 `CRYPTO_FORWARDER_PIN_TREASURY` 从旧金库 `A`（`0xYourOldColdTreasury...`）切换为新金库 `B`（`0xYourNewColdTreasury...`）时未放行旧金库 `A`，仍处于 2,000 块回扫窗口内的轮换前归集记录（`userV2Addr -> A`）会被判定为未授权外转并触发 **`unauthorized_token_outflow`** 钱包安全锁定！

因此在更新 `CRYPTO_FORWARDER_PIN_TREASURY` 为新金库 `B` **之前或同时**，务必在所有节点把退位旧金库 `A` 加入 **`CRYPTO_FORWARDER_PIN_RETIRED_TREASURIES`**（多个地址逗号分隔；未启用环境变量硬钉时对应配置项 `evm_forwarder.retired_treasuries`）：

```bash
# 确认全链 treasury() 均已切为新金库 B 后，在所有节点（网关 + crypto worker）滚动生效：
CRYPTO_FORWARDER_PIN_TREASURY=0xYourNewColdTreasury...
CRYPTO_FORWARDER_PIN_RETIRED_TREASURIES=0xYourOldColdTreasury...
# CRYPTO_FORWARDER_PIN_HUB 与 CRYPTO_FORWARDER_PIN_INIT_CODE_HASH 保持完全不变，用户地址零变化！
```

`CRYPTO_FORWARDER_PIN_RETIRED_TREASURIES` **仅用于历史出账安全核验放行**，绝不会允许新归集把资金转回旧金库 `A`。请至少保留旧金库 `A` 覆盖所有启用链完整的 2,000 块 `recent_replay` 窗口（建议留存 ≥ 24 小时），再在后续滚动变更中移除。

#### 3. 同命名空间 UUPS 合约逻辑升级（如 v3 → v4，用户充值地址保持不变）

> **安全红线**：**严禁**对现网 v2 `KedayaDepositHubProxy` 原地执行 `scheduleUpgrade` / `executeUpgrade` 升级到 `KedayaDepositHubV3`！v2（`kedaya.storage.DepositHubV2`）与 v3（`kedaya.storage.DepositHubV3`）采用隔离的 ERC-7201 存储命名空间与不同的接收合约字节码，若以空 `initData` 跨命名空间原地升级，会导致 v3 存储槽 `initializedVersion == 0` 暴露给任意人调用 `initialize(...)` 接管合约。从 v2 切到 v3 **必须**使用 `DeployV3.s.sol` 部署全新的 v3 代理，并将 v1/v2 留在 `CRYPTO_FORWARDER_PIN_RETIRED_HUBS` 中排空；`scheduleUpgrade` / `executeUpgrade` 仅限同一存储命名空间与同一 `initCodeHash` 内的逻辑升级（如 `v2 → v2.x` 或 `v3 → v4`）。

```bash
# 无迁移初始化数据时，initData 为空字节，其 keccak256("") 恒为：
EMPTY_CALL_HASH=0xc5d2460186f7233c927e7db2dcc703c0e500b653ca82273b7bfad8045d85a470

# Step A（T+0）：先在各链部署并验证同命名空间的新实现合约 0xYourV4HubImpl...，再由 OWNER 预约升级
cast send 0xYourV3HubProxy... "scheduleUpgrade(address,bytes32)" \
  0xYourV4HubImpl... "$EMPTY_CALL_HASH" \
  --rpc-url https://rpc.example.com --ledger

# [若发现非预期升级，随时紧急取消 — OWNER 或当前 TREASURY 均可调用，暂停态亦生效]
cast send 0xYourV3HubProxy... "cancelUpgrade()" \
  --rpc-url https://rpc.example.com --ledger

# Step B（T + governanceDelay 后）：OWNER 提交与 initCallHash 严格匹配的 initData 执行升级
cast send 0xYourV3HubProxy... "executeUpgrade(bytes)" 0x \
  --rpc-url https://rpc.example.com --ledger
```

#### 4. 治理时间锁时长调整

```bash
# 单向调高延迟（例如冷启动 0 -> 48h）：立即生效，无需等待
cast send 0xYourV2HubProxy... "increaseGovernanceDelay(uint64)" 172800 \
  --rpc-url https://rpc.example.com --ledger

# 调低延迟（受当前时间锁约束，防绕过）：预约 -> 等待当前延迟 -> 执行
# 注意：预约降至 0s 会在管理后台触发红色极高危告警！
cast send 0xYourV2HubProxy... "scheduleGovernanceDelay(uint64)" 86400 --rpc-url https://rpc.example.com --ledger

# [若发现非预期降延迟，随时紧急取消 — OWNER 或当前 TREASURY 均可调用，暂停态亦生效]
cast send 0xYourV2HubProxy... "cancelGovernanceDelay()" --rpc-url https://rpc.example.com --ledger

# 等待当前 governanceDelay 到期后执行：
cast send 0xYourV2HubProxy... "executeGovernanceDelay()" --rpc-url https://rpc.example.com --ledger
```

#### 5. 带时间锁的合约所有权移交（两步确认 + `onlyOwnerOrTreasury` 紧急取消）

```bash
# Step A（T+0）：当前 OWNER 发起所有权移交（提交后管理后台立即拉起时间锁告警横幅）
cast send 0xYourV2HubProxy... "transferOwnership(address)" 0xYourNewColdOwner... \
  --rpc-url https://rpc.example.com --ledger

# [若发现非预期移交，随时紧急取消 — OWNER 或当前 TREASURY 均可调用，暂停态亦生效]
cast send 0xYourV2HubProxy... "cancelOwnershipTransfer()" \
  --rpc-url https://rpc.example.com --ledger

# Step B（T + governanceDelay 后）：待接任的新 OWNER 接受所有权
# （冷启动阶段若 governanceDelay == 0，可在同块立即执行 acceptOwnership()）
cast send 0xYourV2HubProxy... "acceptOwnership()" \
  --rpc-url https://rpc.example.com --ledger
```

---

## 核心角色与资金流向

```text
                       ┌───────────────────────────────────────────────────────┐
                       │  OWNER（管理员冷钱包，建议与 TREASURY 物理分离）          │
                       │  仅管：setOperator / setTokenAllowed / pause /         │
                       │       两步移交 / 应急救援（无法修改收款地址）            │
                       └──────────────────────────┬────────────────────────────┘
                                                  │ 最小链上治理（离线冷签）
                                                  ▼
┌──────────┐   充值    ┌─────────────────────────────────────┐
│   用户    ├─────────►│ 0x<USER_DEPOSIT_ADDRESS>            │
│  (充值)   │  USDT/   │ KedayaDepositReceiver（极简子合约）   │
└──────────┘  原生币    │ · 充值前链上未部署（0 Gas 预计算）     │
                       │ · 无私钥 / 无存储槽 / 无 delegatecall │
                       │ · 字节码写死 immutable HUB & TREASURY│
                       └───────────────▲─────────┬───────────┘
                                       │         │
                  ① 首次归集原地 CREATE2 │         │ ② 100% 余额直转
                    部署并调用 flush*()  │         │    （无收款人参数）
                                       │         ▼
┌──────────────────────┐  付 Gas 调用   ┌────────┴────────────────────────────┐     ┌──────────────────────────────┐
│ Operator（跑腿热钱包） ├─────────────►│ 0x<HUB_ADDRESS>                     │     │ 0x<TREASURY_ADDRESS>         │
│ CRYPTO_FORWARDER_    │ sweepERC20/  │ KedayaDepositHub（全 EVM 链同址）     │     │ TREASURY（冷钱包 / 多签金库）   │
│ OPERATOR_KEY         │ sweepNative  │ · 校验 onlyOperator / whenNotPaused  │     │ · 编译期 immutable 唯一终点    │
│ · 只放少量主网 Gas 币  │ (Value = 0)  │ · 校验 isTokenAllowed（默认开启）    │     │ · 拥有独立 onlyOwnerOrTreasury│
│ · 零资金控制权        │              │ · 0 余额直接跳过，不浪费部署 Gas      │────►│   co-rescue（暂停期也能自救）  │
└──────────────────────┘              └─────────────────────────────────────┘     └──────────────────────────────┘
                                                       ▲ 应急救援 rescue*() 同样 100% 只转给 TREASURY
```

| 角色 | 建议形态 | 权限边界与不可变安全属性 |
| --- | --- | --- |
| **`TREASURY`（冷钱包 / 多签金库）** | 硬件冷钱包或跨链同址 Safe 多签 | **唯一收款终点**，部署时以 `immutable` 永久写死在 `KedayaDepositHub` 与每个 `KedayaDepositReceiver` 字节码中，无任何修改接口。同时具备独立 `onlyOwnerOrTreasury` 应急救援权（即使 `OWNER` 丢失或误锁 `pause()`，仍可把资金救回自身，且不获得管理权限）。 |
| **`OWNER`（管理员冷钱包）** | 独立硬件钱包 / 多签（建议与 `TREASURY` 分离） | 仅控制 `setOperator`、`setTokenAllowed`、`setEnforceTokenAllowlist`、`pause`/`unpause`、两步移交（`transferOwnership` → `acceptOwnership`）与应急救援（`rescue*`）。**即便被盗也无法把资金改道到非 `TREASURY` 地址**。 |
| **`KedayaDepositHub`（总控枢纽合约）** | 不可升级合约，全启用 EVM 链同址部署 | 规则大脑 + `CREATE2` 工厂。验证代币白名单与 Operator 权限，在首次归集非零余额时原地部署用户子合约并触发转发；余额为 0 时直接返回 0、不触发部署。 |
| **`KedayaDepositReceiver`（用户充值子合约）** | 极简无状态子合约（每用户唯一 salt） | 充值前链上尚未部署（0 Gas 确定性预计算，启用 EVM 链同址）；无私钥、无存储槽、无 `delegatecall`、无 `selfdestruct`；`receive()` 仅耗约 **~60 gas**，兼容 `.transfer()` / `.send()`（2,300 gas 限额）；`flushERC20` / `flushNative` **没有收款地址参数**，只认 `HUB` 调用且 100% 打给 `TREASURY`。 |
| **`Operator`（纯 Gas 跑腿热钱包）** | 独立热 EOA（`CRYPTO_FORWARDER_OPERATOR_KEY`） | 仅存极少量主网币付归集 Gas，**禁止复用 Mode 1 热 Gas 钱包**。链上只能调用 4 个 `sweep*` 方法；后端 `OperatorSigner` 硬性限定 `Value == 0`、目标为白名单 Hub 且 4 字节选择器严格受限。 |

---

## 常见疑问直解（必读）

### 1. 为什么区块浏览器把 `Operator` 显示成用户收款地址的「创建者 / Creator」？

当你打开 BscScan / Etherscan / Polygonscan 查看某个已完成首次归集的用户充值地址 `0x<USER_DEPOSIT_ADDRESS>` 时，页面顶部的 `Contract Creator` 通常会显示 **`0x<OPERATOR_ADDRESS> at txn 0x...`**。这经常让人误以为是热钱包 `Operator` 部署并控制了子合约。

**真相如下：**

- 区块浏览器展示的「Creator」字段，默认显示的是**最外层交易的发起人 `tx.origin`**（也就是掏钱付 Gas 发起归集交易的 `Operator`）。
- 真正通过 `CREATE2` 创建该子合约、并将 `HUB = msg.sender` 和 `TREASURY` 写死进字节码的工厂合约是 **`KedayaDepositHub`（`0x<HUB_ADDRESS>`）**。打开该创建交易的 **Internal Transactions（内部交易）** 页签即可清楚看到 `CREATE2` 的调用来源是 `0x<HUB_ADDRESS>`。
- 在 `KedayaDepositReceiver` 字节码里，只认 `msg.sender == HUB` 且只往 `TREASURY` 转账；`Operator` 既不是 `HUB` 也不是 `TREASURY`，**对子合约零控制权，一分钱也转不走**。

### 2. v1 不可变版和 v2 可升级版怎么选？为什么子合约本身绝不做成代理？

**首先，无论 v1 还是 v2，用户充值子合约（`KedayaDepositReceiver` / `KedayaDepositReceiverV2`）本身都坚决不做成代理：**

- 传统 EIP-1167 最小代理依赖 `DELEGATECALL`；在 EIP-2929 之后，冷访问 `DELEGATECALL` 消耗 2,600 gas，会导致已部署地址再次收到通过 Solidity `.transfer()` / `.send()`（2,300 gas 限额）发送的原生币时直接 **revert**。
- 因此 v1 与 v2 的子合约均采用**无代理、无 `delegatecall`、零存储槽**的极简直出字节码，`receive()` 仅耗 **~60 gas**，100% 兼容 2,300 gas 限额转账。

**其次，总控 Hub 的两个版本对应不同的治理权衡：**

- **选择 v1（完全不可变 `KedayaDepositHub`）**：如果团队完全拒绝任何代理升级路径、希望单次审计结论永久冻结，使用 v1。以后若需更换冷钱包，无需升级合约，按以下 3 步实现零停机轮换：
  1. 使用新冷钱包 `0xYourNewColdTreasury...` 在所有启用 EVM 链上同址部署一套全新 Hub，记下新 `initCodeHash()`。
  2. 将老 Hub 信息加入环境变量 **`CRYPTO_FORWARDER_PIN_RETIRED_HUBS`**，把主 `CRYPTO_FORWARDER_PIN_*` 指向新 Hub 并滚动重启。
  3. 新地址走新 Hub，历史旧地址继续通过 `retired_hubs` 扫描入账并自动归集至旧冷钱包；尾款排空后撤销老 Hub 的 Operator 授权即可。
- **选择 v2（UUPS 时间锁代理 `KedayaDepositHubProxy` + `KedayaDepositHubV2`）**：如果希望**用户 EVM 充值地址永久不变**、且未来需要平滑更换冷钱包或迭代 Hub 逻辑，优先使用 v2。v2 通过**零无延迟接口 + 48 小时链上时间锁 + `TREASURY` 独立紧急取消权（`onlyOwnerOrTreasury`）+ 管理端高危倒计时告警**化解普通代理的单点提权风险；详看上文 [Mode 3 v2 章节](#mode-3-v2uups-可升级--用户地址永久不变)。

### 3. 为什么服务器和数据库被彻底攻破也动不了钱？

模式 3 构筑了 **5 道相互独立的纵深防线**：

1. **子合约零私钥**：用户的每个充值地址都是 `CREATE2` 派生合约，链下不存在任何对应私钥。黑客拿走整库和主机内存也导不出能签走充值地址资金的私钥。
2. **字节码级 `immutable TREASURY`**：无论是 Hub 还是每个用户子合约，唯一收款地址都在编译部署时固化在字节码里。`flushERC20` 和 `flushNative` 连收款人参数都没有，合约层面不存在把钱转给第三方的执行路径。
3. **`CRYPTO_FORWARDER_PIN_*` 进程级硬钉防 DB 篡改**：所有节点通过部署期只读环境变量锁定 `CRYPTO_FORWARDER_PIN_TREASURY`、`CRYPTO_FORWARDER_PIN_HUB`、`CRYPTO_FORWARDER_PIN_INIT_CODE_HASH`（及可选 `CRYPTO_FORWARDER_PIN_RETIRED_HUBS`）。只要配置了其中任意一个，前 3 项必须全部合法且 fail-closed；系统每次读取/轮询配置都会用环境变量强制覆盖 `settings.crypto.config`，且通过后台接口修改被锁定字段会直接返回 `409 Conflict (FORWARDER_ENV_PINNED)`。即便攻击者拿下 PostgreSQL 和超级管理员权限，也无法把新用户地址偷偷指向自建假 Hub。
4. **`Operator` 与公网网关隔离 + 代码级签名白名单**：`CRYPTO_FORWARDER_OPERATOR_KEY` 只配置在独立的链上任务进程/主机（公网 API 网关节点完全不放该私钥），且启动时强制校验不得与 Mode 1 热 Gas 钱包地址重叠。代码中的 `OperatorSigner` 进一步限定：只允许对当前白名单 Hub 签发 `Value == 0` 且 4 字节函数选择器严格属于 4 个归集方法的 EIP-1559 交易。哪怕连 crypto worker 主机都被彻底沦陷，最大损失上限也仅限于 Operator 钱包里预存的少量 Gas 币。
5. **防恶意烧 Gas 多重硬门禁**：即使攻击者向大量地址发送粉尘转账试图耗干 Operator 的 Gas，后端也内置全链路防烧护栏：
   - **硬下限 `$1.00`（`MinForwarderSweepUSD = 1.0`）**：即便后台把 `sweep_min_per_address` 调低到 `$1` 以下，不足 `$1.00` 的粉尘绝不触发归集；
   - **Gas 占比上限 `25%`（`MaxForwarderGasCostRatio = 0.25`）**：预估 Gas 折合美元超过本次归集金额 25% 时自动推迟，防止主网拥堵时亏本归集；
   - **单笔 Gas 预算硬天花板（`maxForwarderGasBudget`）与 Gas Limit 上下界（`120,000 ~ 1,500,000`）**：防止配置笔误或极端费率飙升烧穿主网币（如 ETH 封顶 `0.15 ETH`、BSC `0.05 BNB`、Polygon `10 POL`、Plasma `0.1 XPL`）；
   - **单地址指数退避冷却（5 分钟起，上限 6 小时）+ 每链 24 小时滚动广播上限（默认 200 笔/链）+ 单链在途并发上限（默认 8 笔）**，且配置重载时保留风控计数不重置。

---

## 手把手从零部署教程（v1 基准流程）

> 全程请始终使用**独立验证过的 RPC 节点**，不要在任何代码仓库、文档或聊天记录中粘贴真实私钥。下列命令中的 `0x<...>` 均为占位符，请替换为你自己的实际值。

### Step 1：准备 3 个职责分离的钱包并检查 CREATE2 工厂

1. **准备三个职责完全隔离的地址：**
   - **冷金库 `0x<TREASURY_ADDRESS>`**：硬件冷钱包或跨链同址 Safe 多签。**一经部署永久不可修改**，务必先在所有计划启用的 EVM 链上验证该地址可控且能正常转出资产。
   - **冷管理员 `0x<OWNER_ADDRESS>`**：另一把独立的硬件冷钱包或 Safe 多签，与 `TREASURY` 物理分离。
   - **纯 Gas 热钱包 `0x<OPERATOR_ADDRESS>`**：全新生成的独立 EOA，专用于 `CRYPTO_FORWARDER_OPERATOR_KEY`（**禁止复用 Mode 1 热 Gas 钱包**），每条启用链仅转入少量主网币付手续费，不存放金库资金。
   - **（推荐）临时一次性部署热钱包**：再准备一个仅充极少量部署 Gas 的临时 EOA，专门用来广播 `Deploy.s.sol`。因为 `CREATE2` 合约地址**与部署广播者地址及 nonce 无关**，这样冷钱包 `TREASURY` 和 `OWNER` 全程都无需触网签署部署交易。

2. **检查每条目标 EVM 链的 Arachnid CREATE2 Proxy 是否已部署：**

   在广播第一条链**之前**，务必对所有目标链（例如 BSC、Ethereum、Polygon、Plasma）逐一执行：

   ```bash
   cast code 0x4e59b44847b379578588920cA78FbF26c0B4956C --rpc-url <RPC_URL>
   ```

   每条链都必须返回非空字节码（不是 `0x`）。如果某条特殊链使用自定义 CREATE2 工厂，运行部署脚本时必须同时传入 `CREATE2_DEPLOYER=0x<FACTORY_ADDRESS>` 和 `--create2-deployer 0x<FACTORY_ADDRESS>`。

### Step 2：安装 Foundry、锁定 Git Tag 并通过编译与单测

1. 安装 Foundry（提供 `forge` 与 `cast`）：

   ```bash
   curl -L https://foundry.paradigm.xyz | bash
   foundryup
   ```

2. 切到固定发布 Git Tag（**极其重要**：所有链必须从同一个 Git Tag、同一套 Foundry 工具链和 LF 换行符签出构建；仓库 `.gitattributes` 已强制 `*.sol text eol=lf`）：

   ```bash
   git fetch --tags
   git checkout <RELEASE_TAG>
   cd contracts/evm-forwarder
   ```

3. 编译并运行全套合约单元测试（零外部子模块依赖，`foundry.toml` 已锁定 `solc 0.8.24`、`evm_version = "paris"`、`optimizer_runs = 200`、`via_ir = false`）：

   ```bash
   forge build
   forge test -vvv
   ```

   确认所有测试全部 PASS 后再进入部署。

### Step 3：多链同址部署 `KedayaDepositHub`

> 所有启用的 EVM 链必须传入**完全一致**的 `TREASURY_ADDRESS`、`INITIAL_OWNER` 与 `DEPLOY_SALT`（默认 `keccak256("kedaya:deposit-hub:v1")`），才能得到全链同址的 Hub 和用户充值地址。
> 切记部署阶段**不要设置** `INITIAL_OPERATOR` 和 `INITIAL_ALLOWED_TOKEN`，由临时部署钱包纯粹完成同址部署，后续再用冷钱包 `OWNER` 执行最小链上配置。

1. **先在 Chain 1 做只读模拟（Dry-run，不带 `--broadcast`）：**

   ```bash
   TREASURY_ADDRESS=0x<TREASURY_ADDRESS> \
   INITIAL_OWNER=0x<OWNER_ADDRESS> \
   forge script script/Deploy.s.sol:DeployKedayaDepositHub \
     --rpc-url <CHAIN1_RPC_URL>
   ```

2. **Chain 1 正式广播部署（使用临时部署钱包 keystore）：**

   ```bash
   TREASURY_ADDRESS=0x<TREASURY_ADDRESS> \
   INITIAL_OWNER=0x<OWNER_ADDRESS> \
   forge script script/Deploy.s.sol:DeployKedayaDepositHub \
     --rpc-url <CHAIN1_RPC_URL> \
     --broadcast \
     --keystore <DISPOSABLE_DEPLOYER_KEYSTORE>
   ```

   从输出日志中记录下两个核心值：
   - `hub`：`0x<HUB_ADDRESS>`
   - `receiverInitCodeHash`：`0x<INIT_CODE_HASH>`

3. **Chains 2..N 正式广播部署（务必传 `EXPECTED_HUB_ADDRESS` 防地址漂移）：**

   ```bash
   TREASURY_ADDRESS=0x<TREASURY_ADDRESS> \
   INITIAL_OWNER=0x<OWNER_ADDRESS> \
   EXPECTED_HUB_ADDRESS=0x<HUB_ADDRESS> \
   forge script script/Deploy.s.sol:DeployKedayaDepositHub \
     --rpc-url <CHAIN_N_RPC_URL> \
     --broadcast \
     --keystore <DISPOSABLE_DEPLOYER_KEYSTORE>
   ```

   如果任何一条链预测出的 Hub 地址与 `EXPECTED_HUB_ADDRESS` 不一致，脚本会在广播前 fail-closed 直接中止。

4. **全链部署后一致性核验（每条启用链逐一执行）：**

   ```bash
   cast call 0x<HUB_ADDRESS> "treasury()(address)" --rpc-url <RPC_URL>              # == 0x<TREASURY_ADDRESS>
   cast call 0x<HUB_ADDRESS> "factory()(address)" --rpc-url <RPC_URL>               # == 0x<HUB_ADDRESS>
   cast call 0x<HUB_ADDRESS> "owner()(address)" --rpc-url <RPC_URL>                 # == 0x<OWNER_ADDRESS>
   cast call 0x<HUB_ADDRESS> "enforceTokenAllowlist()(bool)" --rpc-url <RPC_URL>    # == true
   cast call 0x<HUB_ADDRESS> "initCodeHash()(bytes32)" --rpc-url <RPC_URL>          # 所有链完全一致
   cast call 0x<HUB_ADDRESS> "paused()(bool)" --rpc-url <RPC_URL>                   # == false
   ```

### Step 4：`OWNER` 链上最小化配置

使用冷钱包 **`0x<OWNER_ADDRESS>`**（硬件钱包 CLI `--ledger` / `--trezor` 或 Safe 多签交易构建器）在**每条启用链**上分别执行最小授权：

```bash
# 1. 授权纯 Gas Operator 地址
cast send 0x<HUB_ADDRESS> "setOperator(address,bool)" 0x<OPERATOR_ADDRESS> true \
  --rpc-url <RPC_URL> --ledger

# 2. 将该链支持的稳定币（USDT / USDC）加入白名单
cast send 0x<HUB_ADDRESS> "setTokenAllowed(address,bool)" 0x<USDT_ADDRESS> true \
  --rpc-url <RPC_URL> --ledger
# 如该链同时支持 USDC：
cast send 0x<HUB_ADDRESS> "setTokenAllowed(address,bool)" 0x<USDC_ADDRESS> true \
  --rpc-url <RPC_URL> --ledger
```

核验链上状态：

```bash
cast call 0x<HUB_ADDRESS> "isOperator(address)(bool)" 0x<OPERATOR_ADDRESS> --rpc-url <RPC_URL>  # == true
cast call 0x<HUB_ADDRESS> "isTokenAllowed(address)(bool)" 0x<USDT_ADDRESS> --rpc-url <RPC_URL>  # == true
```

### Step 5：配置后端环境变量（隔离私钥 + 进程级硬钉）

生产环境强烈建议把**公网 API 网关节点**和**链上扫链/归集 worker 节点**职责分离：

1. **所有节点（公网 API 网关 + 独立 crypto worker）统一配置进程级硬钉环境变量：**

   ```bash
   CRYPTO_FORWARDER_PIN_TREASURY=0x<TREASURY_ADDRESS>
   CRYPTO_FORWARDER_PIN_HUB=0x<HUB_ADDRESS>
   CRYPTO_FORWARDER_PIN_INIT_CODE_HASH=0x<INIT_CODE_HASH>
   ```

   > **硬钉机制说明**：一旦设置任意一个 `CRYPTO_FORWARDER_PIN_*` 环境变量，`TREASURY`、`HUB`、`INIT_CODE_HASH` 三个变量就全部必填且 fail-closed 强校验；系统每次加载或轮询配置都会用环境变量覆盖数据库中的 `evm_forwarder` 锚点字段，后台若尝试篡改会直接被拒绝（`409 FORWARDER_ENV_PINNED`）。

   未来迁移 Hub（如 v1 → v2 或更换 Hub）时追加已退役 Hub 数组（可保留多个历史 Hub 用于扫尾款）；执行 v2 原地冷金库轮换（`A → B`）时，需同步将旧金库 `A` 加入 `CRYPTO_FORWARDER_PIN_RETIRED_TREASURIES` 以覆盖 2,000 块 `recent_replay` 窗口：

   ```bash
   CRYPTO_FORWARDER_PIN_RETIRED_HUBS='[{"treasury":"0x<RETIRED_TREASURY_ADDRESS>","hub_addresses":{"bsc":"0x<RETIRED_HUB_ADDRESS>","ethereum":"0x<RETIRED_HUB_ADDRESS>","polygon":"0x<RETIRED_HUB_ADDRESS>","plasma":"0x<RETIRED_HUB_ADDRESS>"},"init_code_hash":"0x<RETIRED_INIT_CODE_HASH>"}]'
   # 可选（v2 原地金库轮换 A -> B）：逗号分隔退位金库地址，仅放行历史出账回扫校验
   CRYPTO_FORWARDER_PIN_RETIRED_TREASURIES=0x<RETIRED_TREASURY_ADDRESS>
   ```

2. **仅在独立 crypto worker 节点配置 Operator 私钥（公网 API 网关节点绝不配置）：**

   ```bash
   # 仅 crypto worker 节点：
   CRYPTO_INSTANCE_ENABLED=true
   CRYPTO_FORWARDER_OPERATOR_KEY=<64位十六进制私钥，可带0x前缀>

   # 公网 API 网关节点（不配置 CRYPTO_FORWARDER_OPERATOR_KEY）：
   CRYPTO_INSTANCE_ENABLED=false
   ```

   按零断流方式重启对应服务使环境变量生效。

### Step 6：管理后台开启模式 3 与旧用户平滑切换

1. 先调用或查看管理端状态接口 **`GET /api/v1/admin/crypto/forwarder/status`**（或管理后台对应状态面板），核对以下指标全部正常：
   - `env_pinned`: `true`
   - `treasury` / `init_code_hash` 与链上完全一致
   - 在 crypto worker 实例上：`is_crypto_worker: true`、`operator_configured: true`、`operator_address: "0x<OPERATOR_ADDRESS>"`
   - `chains[]` 中每条启用链均为 `status: "verified"`、`verified: true`、`paused: false`、`operator_authorized: true`
2. 在管理后台 → 链上充值配置中：
   - 开启 **`evm_forwarder.enabled = true`**（在开启 `CRYPTO_FORWARDER_PIN_*` 的情况下，仍可自由开关 `enabled`、调整 `allowed_tokens` 与 `auto_rotate_legacy`）；
   - 按需设置各链 **`sweep_min_per_address`**（默认 3 USDT；模式 3 无论如何配置都强制不低于 `$1.00` 硬下限）和自动归集开关 `sweep_auto`。
3. **旧 Mode 1 用户平滑切换策略（`auto_rotate_legacy`）：**
   - **关闭（默认）**：已有 Mode 1 用户继续沿用原 HD EOA 地址，仅新分配或管理员手动轮换的地址使用模式 3 CREATE2 地址。
   - **开启（`auto_rotate_legacy = true`）**：老 Mode 1 用户下次打开充值页获取地址时，系统自动为其分配新的模式 3 CREATE2 地址，并把原 Mode 1 HD EOA 标记为 `legacy`。旧地址会**永久保留在链上扫描清单中**，用户误充旧地址照常自动到账。

### Step 7：独立 Smoke Salt 冒烟测试与 Sourcify 开源验证

1. **用独立 Smoke Salt 做小额端到端冒烟（绝不占用用户连续索引）：**

   使用域隔离的专用探针 salt `keccak256("kedaya:deposit:smoke-test:v1")`（`0x057df9eaa017406ef9018813e3068dd4f77ae79190a1269eee3cb6911ebfb4ba`），既不碰保留的 `index = 0` 热钱包槽位，也不干扰 `1..N` 的用户派生序列：

   ```bash
   SMOKE_SALT=0x057df9eaa017406ef9018813e3068dd4f77ae79190a1269eee3cb6911ebfb4ba

   # 1. 预计算冒烟充值地址
   cast call 0x<HUB_ADDRESS> "predictDepositAddress(bytes32)(address)" "$SMOKE_SALT" \
     --rpc-url <RPC_URL>
   ```

   向输出的 `0x<USER_DEPOSIT_ADDRESS>` 转入极小额 USDT（例如 1–2 USDT）和极小额原生币，然后用 Operator 发起单笔归集测试：

   ```bash
   # 2. 冒烟归集 ERC-20（首次调用同时 CREATE2 部署子合约）
   cast send 0x<HUB_ADDRESS> "sweepERC20(bytes32,address)" "$SMOKE_SALT" 0x<USDT_ADDRESS> \
     --rpc-url <RPC_URL> --keystore <OPERATOR_KEYSTORE>

   # 3. 冒烟归集原生币
   cast send 0x<HUB_ADDRESS> "sweepNative(bytes32)" "$SMOKE_SALT" \
     --rpc-url <RPC_URL> --keystore <OPERATOR_KEYSTORE>
   ```

   确认 `0x<TREASURY_ADDRESS>` 收到 100% 净额，且区块浏览器中 `0x<USER_DEPOSIT_ADDRESS>` 已成为带字节码的 `KedayaDepositReceiver` 合约。

2. **立即在 Sourcify 开源验证合约源码（每条链执行一次）：**

   ```bash
   # 验证总控枢纽 KedayaDepositHub
   forge verify-contract \
     --chain-id <CHAIN_ID> \
     --verifier sourcify \
     --compiler-version 0.8.24 \
     --num-of-optimizations 200 \
     --evm-version paris \
     --constructor-args $(cast abi-encode "constructor(address,address)" 0x<TREASURY_ADDRESS> 0x<OWNER_ADDRESS>) \
     0x<HUB_ADDRESS> \
     src/KedayaDepositHub.sol:KedayaDepositHub

   # 验证首个已部署的子合约 KedayaDepositReceiver（其余全部子合约共享相同字节码，自动匹配）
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

## 归集安全与扫描边界速查

- **原生币扫描边界（Top-level `tx.To`）**：与模式 1 一致，ERC-20 充值通过标准 `Transfer` 事件日志自动入账，原生币充值通过顶层交易 `tx.To == 0x<USER_DEPOSIT_ADDRESS>` 自动入账。如果用户通过某些交易所热钱包或智能合约路由器以**内部转账（Internal Transaction）**方式转入原生币，资金依然会安全抵达 `0x<USER_DEPOSIT_ADDRESS>`（且部署后重复 2,300 gas 转账不会 revert），但不会自动触发入账，需要运维核对链上交易后归集/救援至 `TREASURY` 并人工补账。
- **错转代币救援**：用户向模式 3 地址误转白名单之外的 ERC-20 代币或直接误转到 `0x<HUB_ADDRESS>` 时，`OWNER` 或 `TREASURY` 均可调用 `rescueERC20` / `rescueNative` / `rescueHubERC20` / `rescueHubNative`（即使合约处于 `paused` 状态也生效），100% 资产将直接救回 `0x<TREASURY_ADDRESS>`。
- **更多底层 ABI、函数选择器、Topic0 与 Salt 测试向量**：见 [contracts/evm-forwarder/README.md](../contracts/evm-forwarder/README.md) 与合约源码 [KedayaDepositHub.sol](../contracts/evm-forwarder/src/KedayaDepositHub.sol)。
