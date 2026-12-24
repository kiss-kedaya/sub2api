// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

import {KedayaDepositHubProxy, IKedayaUUPS} from "../src/KedayaDepositHubProxy.sol";
import {KedayaDepositHubV2} from "../src/KedayaDepositHubV2.sol";

/// @notice Minimal Foundry VM cheatcode interface so scripts run with zero external submodules.
interface IVmScriptV2 {
    function startBroadcast() external;
    function stopBroadcast() external;
    function envAddress(string calldata name) external view returns (address value);
    function envOr(string calldata name, address defaultValue) external view returns (address value);
    function envOr(string calldata name, bytes32 defaultValue) external view returns (bytes32 value);
    function envOr(string calldata name, uint256 defaultValue) external view returns (uint256 value);
}

/// @title HubV2DeployVerifier
/// @notice Pure CREATE2 prediction and fail-closed post-deploy verifier for Mode 3 v2.
/// @dev Kept separate from `DeployKedayaDepositHubV2` so neither contract embeds excess
///      runtime bytecode and both stay comfortably under EIP-170 (24,576 bytes).
contract HubV2DeployVerifier {
    error HubV2VerificationFailed(bytes32 reason);

    /// @notice Parameters for fail-closed post-deploy verification (`verifyDeployedHubV2`).
    struct VerifyParamsV2 {
        address proxy;
        address expectedProxy;
        address implementation;
        address expectedImplementation;
        address treasury;
        address initialOwner;
        uint64 initialDelay;
        address initialOperator;
        address initialAllowedToken;
        bool proxyExistedBefore;
    }

    /// @notice Computes CREATE2 address from `(create2Deployer, salt, initCodeHash)`.
    function computeCreate2Address(address create2Deployer, bytes32 salt, bytes32 initCodeHash_)
        public
        pure
        returns (address)
    {
        return address(
            uint160(
                uint256(
                    keccak256(abi.encodePacked(bytes1(0xff), create2Deployer, salt, initCodeHash_))
                )
            )
        );
    }

    /// @notice Encodes the chain-invariant `initialize(...)` calldata passed to `KedayaDepositHubProxy`.
    function buildInitData(address treasury, address initialOwner, uint64 initialDelay)
        public
        pure
        returns (bytes memory)
    {
        return abi.encodeCall(KedayaDepositHubV2.initialize, (treasury, initialOwner, initialDelay));
    }

    /// @notice Pre-computes the deterministic `KedayaDepositHubProxy` address.
    function predictProxyAddress(
        address implementation_,
        address treasury,
        address initialOwner,
        uint64 initialDelay,
        bytes32 proxySalt,
        address create2Deployer
    ) public pure returns (address) {
        bytes memory initData = buildInitData(treasury, initialOwner, initialDelay);
        bytes32 proxyInitCodeHash = keccak256(
            abi.encodePacked(
                type(KedayaDepositHubProxy).creationCode, abi.encode(implementation_, initData)
            )
        );
        return computeCreate2Address(create2Deployer, proxySalt, proxyInitCodeHash);
    }

    /// @notice Fails closed before broadcasting when an optional expected address pin mismatches.
    function checkExpectedAddress(address predicted, address expectedFromEnv, bytes32 reason)
        public
        pure
    {
        _check(expectedFromEnv == address(0) || predicted == expectedFromEnv, reason);
    }

    /// @notice Fail-closed post-deploy verification for fresh deployments and safe re-runs.
    function verifyDeployedHubV2(VerifyParamsV2 memory params)
        public
        view
        returns (bytes32 receiverInitCodeHash, address deposit0)
    {
        _check(params.proxy == params.expectedProxy, "proxy address mismatch");
        _check(params.proxy.code.length > 0, "empty proxy bytecode");
        _check(params.implementation == params.expectedImplementation, "impl address mismatch");
        _check(params.implementation.code.length > 0, "empty impl bytecode");

        KedayaDepositHubV2 hub = KedayaDepositHubV2(params.proxy);
        KedayaDepositHubV2 implContract = KedayaDepositHubV2(params.implementation);
        _check(
            IKedayaUUPS(params.implementation).proxiableUUID() == hub.IMPLEMENTATION_SLOT(),
            "invalid proxiableUUID"
        );
        _check(hub.factory() == params.proxy, "factory mismatch");

        if (!params.proxyExistedBefore) {
            _check(hub.hubVersion() == 2, "hubVersion mismatch");
            _check(hub.implementation() == params.implementation, "active impl mismatch");
            _check(hub.treasury() == params.treasury, "treasury mismatch");
            _check(hub.owner() == params.initialOwner, "owner mismatch");
            _check(hub.governanceDelay() == params.initialDelay, "governance delay mismatch");
            _check(hub.enforceTokenAllowlist(), "token allowlist not enforced");
            _check(hub.pendingTreasury() == address(0), "unexpected pending treasury");
            _check(hub.pendingImplementation() == address(0), "unexpected pending impl");
            _check(!hub.governanceDelayPending(), "unexpected pending delay");
        } else {
            _check(hub.hubVersion() >= 2, "hubVersion < 2");
            address liveImpl = hub.implementation();
            _check(liveImpl != address(0) && liveImpl.code.length > 0, "invalid live impl");
            address liveTreasury = hub.treasury();
            _check(liveTreasury != address(0) && liveTreasury != params.proxy, "invalid treasury");
            _check(hub.owner() != address(0), "zero owner");
        }

        _check(!hub.paused(), "hub paused");
        _check(
            params.initialOperator == address(0) || hub.isOperator(params.initialOperator),
            "initial operator not enabled"
        );
        _check(
            params.initialAllowedToken == address(0)
                || hub.isTokenAllowed(params.initialAllowedToken),
            "initial token not enabled"
        );

        receiverInitCodeHash = hub.initCodeHash();
        _check(
            receiverInitCodeHash != bytes32(0)
                && receiverInitCodeHash == implContract.initCodeHash(),
            "receiver initCodeHash mismatch"
        );

        bytes32 salt0 = hub.computeSalt(0);
        deposit0 = hub.predictDepositAddress(salt0);
        address manualDeposit0 = computeCreate2Address(params.proxy, salt0, receiverInitCodeHash);
        _check(deposit0 != address(0) && deposit0 == manualDeposit0, "deposit0 mismatch");
    }

    function _check(bool condition, bytes32 reason) internal pure {
        if (!condition) revert HubV2VerificationFailed(reason);
    }
}

/// @title DeployKedayaDepositHubV2
/// @notice Deterministic CREATE2 multi-chain deployment script for Mode 3 v2
///         (`KedayaDepositHubV2` implementation + `KedayaDepositHubProxy`).
/// @dev Required env vars (zero hardcoded real addresses or private keys):
///      - `TREASURY_ADDRESS`: Cold/multisig treasury (identical across chains at initial deploy).
///      - `INITIAL_OWNER`: Cold/multisig admin address (identical across chains at initial deploy).
///      Optional env vars:
///      - `INITIAL_GOVERNANCE_DELAY`: Initial timelock seconds (default `48 hours`, `<= 30 days`).
///      - `DEPLOY_IMPL_SALT`: Default `keccak256("kedaya:deposit-hub-impl:v2")`.
///      - `DEPLOY_PROXY_SALT`: Default `keccak256("kedaya:deposit-hub-proxy:v2")`.
///      - `CREATE2_DEPLOYER`: Default Arachnid `0x4e59b44847b379578588920cA78FbF26c0B4956C`.
///      - `EXPECTED_IMPL_ADDRESS` / `EXPECTED_HUB_ADDRESS`: Optional fail-closed pins.
///      - `INITIAL_OPERATOR` / `INITIAL_ALLOWED_TOKEN`: Optional post-deploy setup if broadcaster is owner.
contract DeployKedayaDepositHubV2 {
    IVmScriptV2 private constant vm =
        IVmScriptV2(address(uint160(uint256(keccak256("hevm cheat code")))));

    address private constant _DEFAULT_CREATE2_DEPLOYER = 0x4e59b44847b379578588920cA78FbF26c0B4956C;
    bytes32 private constant _DEFAULT_IMPL_SALT = keccak256("kedaya:deposit-hub-impl:v2");
    bytes32 private constant _DEFAULT_PROXY_SALT = keccak256("kedaya:deposit-hub-proxy:v2");
    uint64 private constant _DEFAULT_GOVERNANCE_DELAY = 48 hours;

    error HubV2VerificationFailed(bytes32 reason);

    event HubV2Deployed(
        address indexed proxy,
        address indexed implementation,
        address indexed treasury,
        address initialOwner,
        uint64 initialDelay,
        bytes32 receiverInitCodeHash,
        address deposit0
    );

    struct _DeployCfg {
        address treasury;
        address initialOwner;
        uint64 initialDelay;
        bytes32 implSalt;
        bytes32 proxySalt;
        address expectedImpl;
        address expectedProxy;
        bool proxyExisted;
        bytes initData;
    }

    /// @notice Deterministically deploys and verifies Mode 3 v2 implementation + UUPS proxy.
    function run()
        external
        returns (
            KedayaDepositHubV2 hub,
            KedayaDepositHubV2 impl,
            bytes32 receiverInitCodeHash,
            address deposit0
        )
    {
        _DeployCfg memory cfg = _loadConfig();

        vm.startBroadcast();
        impl = cfg.expectedImpl.code.length == 0
            ? new KedayaDepositHubV2{salt: cfg.implSalt}()
            : KedayaDepositHubV2(cfg.expectedImpl);

        hub = !cfg.proxyExisted
            ? KedayaDepositHubV2(
                address(new KedayaDepositHubProxy{salt: cfg.proxySalt}(address(impl), cfg.initData))
            )
            : KedayaDepositHubV2(cfg.expectedProxy);

        _optionalPostSetup(hub);
        vm.stopBroadcast();

        (receiverInitCodeHash, deposit0) = _verifyPostDeploy(hub, impl, cfg);

        emit HubV2Deployed(
            address(hub),
            address(impl),
            cfg.treasury,
            cfg.initialOwner,
            cfg.initialDelay,
            receiverInitCodeHash,
            deposit0
        );
    }

    function _loadConfig() private view returns (_DeployCfg memory cfg) {
        cfg.treasury = vm.envAddress("TREASURY_ADDRESS");
        cfg.initialOwner = vm.envAddress("INITIAL_OWNER");
        uint256 rawDelay = vm.envOr("INITIAL_GOVERNANCE_DELAY", uint256(_DEFAULT_GOVERNANCE_DELAY));
        _req(
            cfg.treasury != address(0) && cfg.initialOwner != address(0) && rawDelay <= 30 days,
            "invalid deploy params"
        );
        cfg.initialDelay = uint64(rawDelay);

        address deployer = vm.envOr("CREATE2_DEPLOYER", _DEFAULT_CREATE2_DEPLOYER);
        _req(deployer.code.length > 0, "create2 deployer has no code");

        cfg.implSalt = vm.envOr("DEPLOY_IMPL_SALT", _DEFAULT_IMPL_SALT);
        cfg.proxySalt = vm.envOr("DEPLOY_PROXY_SALT", _DEFAULT_PROXY_SALT);

        cfg.expectedImpl =
            _create2(deployer, cfg.implSalt, keccak256(type(KedayaDepositHubV2).creationCode));
        address pinnedImpl = _envAddr("EXPECTED_IMPL_ADDRESS");
        _req(pinnedImpl == address(0) || cfg.expectedImpl == pinnedImpl, "expected impl");

        cfg.initData = abi.encodeCall(
            KedayaDepositHubV2.initialize, (cfg.treasury, cfg.initialOwner, cfg.initialDelay)
        );
        cfg.expectedProxy = _create2(
            deployer,
            cfg.proxySalt,
            keccak256(
                abi.encodePacked(
                    type(KedayaDepositHubProxy).creationCode,
                    abi.encode(cfg.expectedImpl, cfg.initData)
                )
            )
        );
        address pinnedProxy = _envAddr("EXPECTED_HUB_ADDRESS");
        _req(pinnedProxy == address(0) || cfg.expectedProxy == pinnedProxy, "expected proxy");

        cfg.proxyExisted = cfg.expectedProxy.code.length != 0;
    }

    function _optionalPostSetup(KedayaDepositHubV2 hub) private {
        address op = _envAddr("INITIAL_OPERATOR");
        if (op != address(0) && !hub.isOperator(op)) {
            hub.setOperator(op, true);
        }
        address tok = _envAddr("INITIAL_ALLOWED_TOKEN");
        if (tok != address(0) && !hub.isTokenAllowed(tok)) {
            hub.setTokenAllowed(tok, true);
        }
    }

    function _envAddr(string memory key) private view returns (address) {
        return vm.envOr(key, address(0));
    }

    function _verifyPostDeploy(
        KedayaDepositHubV2 hub,
        KedayaDepositHubV2 impl,
        _DeployCfg memory cfg
    ) private view returns (bytes32 receiverInitCodeHash, address deposit0) {
        _req(
            address(hub) == cfg.expectedProxy && address(hub).code.length > 0
                && address(impl) == cfg.expectedImpl && address(impl).code.length > 0
                && hub.factory() == address(hub) && !hub.paused(),
            "address/factory/paused"
        );

        uint256 ver = hub.hubVersion();
        address liveImpl = hub.implementation();
        address liveTreasury = hub.treasury();
        address liveOwner = hub.owner();

        if (!cfg.proxyExisted) {
            _req(
                ver == 2 && liveImpl == address(impl) && liveTreasury == cfg.treasury
                    && liveOwner == cfg.initialOwner && hub.governanceDelay() == cfg.initialDelay
                    && hub.enforceTokenAllowlist(),
                "fresh deploy state"
            );
        } else {
            _req(
                ver >= 2 && liveOwner != address(0) && liveTreasury != address(0)
                    && liveImpl.code.length > 0,
                "rerun live state"
            );
        }

        receiverInitCodeHash = hub.initCodeHash();
        bytes32 salt0 = hub.computeSalt(0);
        deposit0 = hub.predictDepositAddress(salt0);
        _req(
            receiverInitCodeHash != bytes32(0) && receiverInitCodeHash == impl.initCodeHash()
                && deposit0 != address(0)
                && deposit0 == _create2(address(hub), salt0, receiverInitCodeHash),
            "initCodeHash/deposit0"
        );
    }

    function _create2(address deployer, bytes32 salt, bytes32 initCodeHash_)
        private
        pure
        returns (address predicted)
    {
        assembly {
            let ptr := mload(0x40)
            mstore(
                ptr,
                or(
                    shl(248, 0xff),
                    shl(88, and(deployer, 0xffffffffffffffffffffffffffffffffffffffff))
                )
            )
            mstore(add(ptr, 21), salt)
            mstore(add(ptr, 53), initCodeHash_)
            predicted := and(keccak256(ptr, 85), 0xffffffffffffffffffffffffffffffffffffffff)
        }
    }

    function _req(bool ok, bytes32 reason) private pure {
        if (!ok) revert HubV2VerificationFailed(reason);
    }
}
