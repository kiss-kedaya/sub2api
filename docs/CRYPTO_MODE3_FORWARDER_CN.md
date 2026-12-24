# 链上充值模式 3：CREATE2 无私钥自动归集实战手册

> [English Version](CRYPTO_MODE3_FORWARDER.md) | [合约源码与 ABI 参考](../contracts/evm-forwarder/README.md) | [支付系统总览](PAYMENT_CN.md)

模式 3（`create2_forwarder`）是 Sub2API 面向 EVM 链提供的**可选**链上充值与归集架构（默认关闭）。它用确定性部署的无私钥极简转发合约替代传统每用户 EOA 私钥地址，实现 **7×24 全自动归集**，同时把收款终点在字节码层永久锁死到离线冷钱包/多签金库（`immutable TREASURY`）——**即使生产服务器、PostgreSQL 数据库和 Operator 热钱包同时被攻破，攻击者也偷不走一分钱**。

---

## 目录

- [三种链上充值模式一句话对比](#三种链上充值模式一句话对比)
- [核心角色与资金流向](#核心角色与资金流向)
- [常见疑问直解（必读）](#常见疑问直解必读)
- [手把手从零部署教程](#手把手从零部署教程)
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
- **旧 Mode 1 地址永久留存**：开启模式 3 不会删除或停用任何历史 Mode 1 HD EOA 地址。即便开启 `auto_rotate_legacy` 把老用户切换为模式 3 新地址，旧 HD EOA 也会以 `legacy` 状态永久保留在扫链监听列表中，用户继续向旧地址转账仍会自动入账、不丢币。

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

### 2. 为什么不做成可升级代理（Proxy）？以后想弃用或更换冷钱包怎么办？

**为什么拒绝可升级代理：**

- 任何代理模式（Transparent / UUPS / Beacon Proxy）都必须引入「升级管理员」权限。一旦升级密钥泄露、被社工或遭恶意替换，攻击者就能把实现合约升级为把所有用户充值转入自己地址的恶意代码。
- 同时，传统 EIP-1167 最小代理依赖 `DELEGATECALL`；在 EIP-2929 之后，冷访问 `DELEGATECALL` 消耗 2,600 gas，会导致已部署地址再次收到通过 Solidity `.transfer()` / `.send()`（2,300 gas 限额）发送的原生币时直接 **revert**。
- 模式 3 采用**不可升级 + 无 `delegatecall` + 无存储槽 + `immutable TREASURY`** 的极简直出合约：一次审计结论永久有效，彻底消除「提权改道」攻击面，且 `receive()` 仅 ~60 gas，完美兼容 2,300 gas 限额转账。

**如果以后要更换冷钱包（或弃用旧 Hub）怎么办？**

无需升级合约，按以下 3 步即可实现**零停机、零丢币**平滑轮换：

1. 使用新冷钱包 `0x<NEW_TREASURY_ADDRESS>` 在所有启用 EVM 链上同址部署一套全新 `KedayaDepositHub`（`0x<NEW_HUB_ADDRESS>`），记下新合约的 `initCodeHash()`。
2. 将老 Hub 信息加入环境变量 **`CRYPTO_FORWARDER_PIN_RETIRED_HUBS`**（JSON 数组，含旧 `treasury`、`hub_addresses`、`init_code_hash`），同时把主环境变量 `CRYPTO_FORWARDER_PIN_TREASURY`、`CRYPTO_FORWARDER_PIN_HUB`、`CRYPTO_FORWARDER_PIN_INIT_CODE_HASH` 更新为新 Hub 套装并滚动重启。
3. 切换完成后：
   - **所有新分配的用户充值地址**严格只走新 Hub，资金归集至新冷钱包；
   - **所有历史已分配的旧模式 3 地址**依然保持扫描入账，并按老 Hub 元数据自动归集到旧冷钱包，不会丢币；待旧地址不再有尾款入账后，再用 `OWNER` 撤销老 Hub 的 Operator 授权即可。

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

## 手把手从零部署教程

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

   未来更换冷钱包或轮换 Hub 时，再追加已退役 Hub 数组（可保留多个历史 Hub 用于扫尾款）：

   ```bash
   CRYPTO_FORWARDER_PIN_RETIRED_HUBS='[{"treasury":"0x<RETIRED_TREASURY_ADDRESS>","hub_addresses":{"bsc":"0x<RETIRED_HUB_ADDRESS>","ethereum":"0x<RETIRED_HUB_ADDRESS>","polygon":"0x<RETIRED_HUB_ADDRESS>","plasma":"0x<RETIRED_HUB_ADDRESS>"},"init_code_hash":"0x<RETIRED_INIT_CODE_HASH>"}]'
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
