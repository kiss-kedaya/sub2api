// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

/// @notice Minimal ERC-1822 / UUPS proxiable interface verified before installing an implementation.
interface IKedayaUUPS {
    function proxiableUUID() external view returns (bytes32);
}

/// @title KedayaDepositHubProxy
/// @notice Minimal, self-contained ERC-1967 proxy with zero external dependencies and zero
///         public admin functions (pure UUPS delegation).
/// @dev Security invariants:
///      1. Implementation address lives exclusively at the standard EIP-1967 implementation slot
///         `bytes32(uint256(keccak256("eip1967.proxy.implementation")) - 1)`.
///      2. Zero public functions on the proxy contract eliminates transparent-proxy selector
///         clashing completely; all upgrade logic is timelocked inside the UUPS implementation.
///      3. Constructor requires a deployed UUPS contract whose `proxiableUUID()` equals the
///         EIP-1967 slot and requires non-empty `initData_` executed atomically via `delegatecall`,
///         preventing deployment of an uninitialized or non-upgradeable hub proxy.
///      4. Deterministic CREATE2 deployment with chain-invariant `(implementation_, initData_)`
///         produces an identical permanent proxy address across all target EVM chains.
contract KedayaDepositHubProxy {
    /// @dev EIP-1967 implementation storage slot:
    ///      `bytes32(uint256(keccak256("eip1967.proxy.implementation")) - 1)`.
    bytes32 internal constant _IMPLEMENTATION_SLOT =
        0x360894a13ba1a3210667c828492db98dca3e2076cc3735a920a3ca505d382bbc;

    /// @dev Standard EIP-1967 upgrade event emitted on initial installation.
    event Upgraded(address indexed implementation);

    error InvalidImplementation(address implementation);
    error UnsupportedProxiableUUID(bytes32 slot);
    error EmptyInitData();
    error InitializationFailed();

    /// @param implementation_ Deployed UUPS Hub implementation (`KedayaDepositHubV2`).
    /// @param initData_ ABI-encoded `initialize(...)` calldata executed atomically via `delegatecall`.
    constructor(address implementation_, bytes memory initData_) {
        if (implementation_.code.length == 0) revert InvalidImplementation(implementation_);
        if (initData_.length == 0) revert EmptyInitData();

        try IKedayaUUPS(implementation_).proxiableUUID() returns (bytes32 uuid) {
            if (uuid != _IMPLEMENTATION_SLOT) revert UnsupportedProxiableUUID(uuid);
        } catch {
            revert InvalidImplementation(implementation_);
        }

        assembly {
            sstore(_IMPLEMENTATION_SLOT, implementation_)
        }
        emit Upgraded(implementation_);

        (bool ok, bytes memory returndata) = implementation_.delegatecall(initData_);
        if (!ok) {
            if (returndata.length > 0) {
                assembly {
                    revert(add(returndata, 32), mload(returndata))
                }
            }
            revert InitializationFailed();
        }
    }

    /// @notice Delegates all calls to the current EIP-1967 implementation.
    fallback() external payable {
        _delegate(_implementation());
    }

    /// @notice Delegates empty-calldata native transfers to the current implementation.
    /// @dev Because `KedayaDepositHubV2` intentionally has no `receive()` or `fallback()`,
    ///      accidental direct native coin sends to the proxy revert cleanly (matching v1).
    receive() external payable {
        _delegate(_implementation());
    }

    function _implementation() internal view returns (address impl) {
        assembly {
            impl := sload(_IMPLEMENTATION_SLOT)
        }
    }

    function _delegate(address impl) internal {
        assembly {
            calldatacopy(0, 0, calldatasize())
            let result := delegatecall(gas(), impl, 0, calldatasize(), 0, 0)
            returndatacopy(0, 0, returndatasize())
            switch result
            case 0 {
                revert(0, returndatasize())
            }
            default {
                return(0, returndatasize())
            }
        }
    }
}
