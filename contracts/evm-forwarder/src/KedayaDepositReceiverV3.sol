// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

/// @notice Minimal one-shot sweep context interface exposed by `KedayaDepositHubV3`
///         strictly to the ephemeral `KedayaDepositReceiverV3` being deployed via CREATE2.
interface IKedayaSweepContextV3 {
    function consumeSweepContext() external returns (address token, address payable treasury);
    function reportNativeSwept(uint256 amount) external;
}

/// @title KedayaDepositReceiverV3
/// @notice Ephemeral "burn-after-reading" (EIP-6780 same-transaction CREATE2 + SELFDESTRUCT)
///         per-deposit receiver deployed by `KedayaDepositHubProxy` (Mode 3 v3).
/// @dev Security & permanence invariants:
///      1. ZERO constructor arguments and ZERO storage slots: `initCodeHash` equals
///         `keccak256(type(KedayaDepositReceiverV3).creationCode)` forever and never depends on
///         treasury, token, chain, or future Hub implementation upgrades.
///      2. Zero runtime bytecode: the constructor ALWAYS terminates with `selfdestruct(treasury)`
///         in the exact same transaction as `CREATE2`. Under both pre-Cancun EVM and post-Cancun
///         EIP-6780 (Ethereum, BSC, Polygon, Plasma, Arbitrum, Base, XLayer), same-tx
///         CREATE2 + SELFDESTRUCT destroys the account's code (`eth_getCode == 0x`) and resets
///         `nonce` to `0` at end of transaction.
///      3. Consequences for user UX & CEX compatibility:
///         - Every deposit address permanently looks like a clean EOA (`code = 0x, nonce = 0`)
///           before AND after every sweep, preventing wallet contract-address risk warnings.
///         - Repeat 21,000-gas native coin withdrawals from exchanges always succeed.
///         - The same permanent deposit address can be swept an unlimited number of times via
///           identical `CREATE2(hubProxy, salt, initCodeHash)` calls across separate transactions.
///         - Zero 200-gas/byte runtime code-deposit fee on every sweep.
///      4. Zero `delegatecall`: eliminates storage collision and implementation-hijack classes.
///      5. `consumeSweepContext()` is strictly one-shot and bound to `msg.sender` (the deploying
///         `KedayaDepositHubProxy`), clearing all context slots before returning (CEI).
///      6. Supports both void-return ERC-20 tokens (e.g., Ethereum mainnet USDT) and standard
///         boolean-return ERC-20 tokens; `selfdestruct(treasury)` also atomically sweeps any
///         native coin balance strictly to `treasury` (succeeding even for contract/Safe treasuries).
contract KedayaDepositReceiverV3 {
    error InvalidTreasury();
    error TokenNotContract(address token);
    error TokenBalanceFailed(address token);
    error TokenTransferFailed(address token);

    /// @dev Zero constructor arguments so `creationCode` is constant across all upgrades,
    ///      tokens, chains, and cold-wallet treasury rotations.
    constructor() {
        (address token, address payable treasury) =
            IKedayaSweepContextV3(msg.sender).consumeSweepContext();

        if (treasury == address(0) || treasury == address(this) || treasury == msg.sender) {
            revert InvalidTreasury();
        }

        if (token != address(0)) {
            if (token.code.length == 0) revert TokenNotContract(token);
            uint256 bal = _balanceOf(token, address(this));
            if (bal > 0) {
                _safeTransfer(token, treasury, bal);
            }
        }

        // Report the exact native balance held immediately prior to selfdestruct(treasury)
        // back to the deploying Hub via an authenticated one-shot callback so:
        // - native force-sent to this receiver during ERC-20 transfer() is captured, and
        // - unrelated direct transfers to treasury during transfer() are never attributed here.
        uint256 nativeBal = address(this).balance;
        if (nativeBal > 0) {
            IKedayaSweepContextV3(msg.sender).reportNativeSwept(nativeBal);
        }

        // EIP-6780 same-tx CREATE2 + SELFDESTRUCT:
        // Transfers 100% of native balance (if any) directly to `treasury` and deletes
        // code + nonce at end of transaction so this deposit address stays clean (`code=0x, nonce=0`).
        selfdestruct(treasury);
    }

    function _balanceOf(address token, address account) private view returns (uint256) {
        // bytes4(keccak256("balanceOf(address)")) == 0x70a08231
        (bool ok, bytes memory data) = token.staticcall(abi.encodeWithSelector(0x70a08231, account));
        if (!ok || data.length < 32) revert TokenBalanceFailed(token);
        return abi.decode(data, (uint256));
    }

    function _safeTransfer(address token, address to, uint256 value) private {
        // bytes4(keccak256("transfer(address,uint256)")) == 0xa9059cbb
        (bool ok, bytes memory data) = token.call(abi.encodeWithSelector(0xa9059cbb, to, value));
        if (!ok) revert TokenTransferFailed(token);
        if (data.length != 0) {
            if (data.length < 32 || !abi.decode(data, (bool))) {
                revert TokenTransferFailed(token);
            }
        }
    }
}
