// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

/// @notice Minimal view interface implemented by `KedayaDepositHubProxy` / `KedayaDepositHubV2`
///         to supply the active cold/multisig treasury address dynamically on every flush.
interface IKedayaTreasurySource {
    function treasury() external view returns (address);
}

/// @title KedayaDepositReceiverV2
/// @notice Minimal, stateless, zero-storage, zero-constructor-argument per-deposit receiver
///         deployed via CREATE2 by `KedayaDepositHubProxy` (Mode 3 v2).
/// @dev Security & permanence invariants:
///      1. ZERO constructor arguments and ZERO storage slots: `initCodeHash` equals
///         `keccak256(type(KedayaDepositReceiverV2).creationCode)` forever and never depends on
///         treasury or hub implementation upgrades.
///      2. `HUB` is an immutable bytecode constant bound to `msg.sender` (the permanent
///         `KedayaDepositHubProxy` address) at CREATE2 deployment time.
///      3. Zero `delegatecall`: eliminates storage collision and implementation-hijack classes.
///      4. `flushERC20` and `flushNative` are callable strictly by `HUB`, dynamically query
///         `IKedayaTreasurySource(HUB).treasury()`, validate the destination is non-zero and
///         neither `address(this)` nor `HUB`, and forward 100% of the balance strictly there.
///      5. `receive()` performs no external calls or storage writes (~60 gas), so repeat
///         native coin deposits using Solidity `.transfer()` / `.send()` (2,300 gas stipend)
///         succeed after deployment.
contract KedayaDepositReceiverV2 {
    /// @notice Immutable Hub Proxy address authorized to trigger sweeps and supply `treasury()`.
    address public immutable HUB;

    error OnlyHub();
    error ZeroAddress();
    error InvalidTreasury();
    error TokenNotContract(address token);
    error TokenBalanceFailed(address token);
    error TokenTransferFailed(address token);
    error NativeTransferFailed();

    /// @dev Zero constructor arguments so `creationCode` is constant across all upgrades & treasuries.
    ///      `HUB` is permanently bound to `msg.sender` (the deploying `KedayaDepositHubProxy`).
    constructor() {
        HUB = msg.sender;
    }

    /// @notice Accept native coin deposits before or after CREATE2 deployment (~60 gas).
    receive() external payable {}

    /// @notice Sweep the entire balance of `token` strictly to `HUB.treasury()`.
    /// @dev Supports void-return ERC-20 tokens (e.g., Ethereum mainnet USDT) as well as standard
    ///      boolean-return ERC-20 tokens, and asserts positive actual received balance delta.
    /// @param token ERC-20 contract address to sweep.
    /// @return swept Actual token amount received by the current treasury.
    function flushERC20(address token) external returns (uint256 swept) {
        if (msg.sender != HUB) revert OnlyHub();
        if (token == address(0)) revert ZeroAddress();
        if (token.code.length == 0) revert TokenNotContract(token);

        address to = _resolveTreasury();

        uint256 bal = _balanceOf(token, address(this));
        if (bal == 0) return 0;

        uint256 treasuryBefore = _balanceOf(token, to);
        _safeTransfer(token, to, bal);
        uint256 treasuryAfter = _balanceOf(token, to);
        if (treasuryAfter <= treasuryBefore) revert TokenTransferFailed(token);

        swept = treasuryAfter - treasuryBefore;
    }

    /// @notice Sweep the entire native coin balance strictly to `HUB.treasury()`.
    /// @dev Uses low-level `.call{value}` so smart-contract / Safe multisig treasuries succeed.
    /// @return swept Native coin amount (wei) transferred to the current treasury.
    function flushNative() external returns (uint256 swept) {
        if (msg.sender != HUB) revert OnlyHub();

        address to = _resolveTreasury();

        swept = address(this).balance;
        if (swept == 0) return 0;

        (bool ok,) = to.call{value: swept}("");
        if (!ok) revert NativeTransferFailed();
    }

    function _resolveTreasury() private view returns (address to) {
        to = IKedayaTreasurySource(HUB).treasury();
        if (to == address(0) || to == address(this) || to == HUB) {
            revert InvalidTreasury();
        }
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
