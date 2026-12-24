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
    function getCode(string calldata artifactPath)
        external
        view
        returns (bytes memory creationBytecode);
}

/// @title HubV2DeployVerifier
/// @notice Pure CREATE2 prediction and fail-closed post-deploy verifier for Mode 3 v2.
/// @dev Shared base for `DeployKedayaDepositHubV2` and standalone unit tests so verification
///      logic is never duplicated and every contract stays comfortably under EIP-170 (24,576 B).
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
            _check(hub.pendingOwner() == address(0), "unexpected pending owner");
            _check(hub.ownershipEffectiveAt() == 0, "unexpected ownership effective");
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
///      Inherits `HubV2DeployVerifier` and loads `KedayaDepositHubV2` creation bytecode via
///      `vm.getCode(...)` to avoid embedding the ~18 KB implementation bytecode inside the script
///      and keep every contract comfortably below the EIP-170 24,576-byte runtime limit.
contract DeployKedayaDepositHubV2 is HubV2DeployVerifier {
    IVmScriptV2 private constant vm =
        IVmScriptV2(address(uint160(uint256(keccak256("hevm cheat code")))));

    address private constant _DEFAULT_CREATE2_DEPLOYER = 0x4e59b44847b379578588920cA78FbF26c0B4956C;
    bytes32 private constant _DEFAULT_IMPL_SALT = keccak256("kedaya:deposit-hub-impl:v2");
    bytes32 private constant _DEFAULT_PROXY_SALT = keccak256("kedaya:deposit-hub-proxy:v2");
    uint64 private constant _DEFAULT_GOVERNANCE_DELAY = 48 hours;
    string private constant _HUB_V2_ARTIFACT = "KedayaDepositHubV2.sol:KedayaDepositHubV2";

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
        address initialOperator;
        address initialAllowedToken;
        bytes32 implSalt;
        bytes32 proxySalt;
        address expectedImpl;
        address expectedProxy;
        bool proxyExisted;
        bytes implInitCode;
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
            ? KedayaDepositHubV2(_deployCreate2(cfg.implInitCode, cfg.implSalt))
            : KedayaDepositHubV2(cfg.expectedImpl);

        hub = !cfg.proxyExisted
            ? KedayaDepositHubV2(
                address(new KedayaDepositHubProxy{salt: cfg.proxySalt}(address(impl), cfg.initData))
            )
            : KedayaDepositHubV2(cfg.expectedProxy);

        _optionalPostSetup(hub, cfg.initialOperator, cfg.initialAllowedToken);
        vm.stopBroadcast();

        (receiverInitCodeHash, deposit0) = verifyDeployedHubV2(
            VerifyParamsV2({
                proxy: address(hub),
                expectedProxy: cfg.expectedProxy,
                implementation: address(impl),
                expectedImplementation: cfg.expectedImpl,
                treasury: cfg.treasury,
                initialOwner: cfg.initialOwner,
                initialDelay: cfg.initialDelay,
                initialOperator: cfg.initialOperator,
                initialAllowedToken: cfg.initialAllowedToken,
                proxyExistedBefore: cfg.proxyExisted
            })
        );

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
        _check(
            cfg.treasury != address(0) && cfg.initialOwner != address(0) && rawDelay <= 30 days,
            "invalid deploy params"
        );
        cfg.initialDelay = uint64(rawDelay);
        cfg.initialOperator = vm.envOr("INITIAL_OPERATOR", address(0));
        cfg.initialAllowedToken = vm.envOr("INITIAL_ALLOWED_TOKEN", address(0));

        address deployer = vm.envOr("CREATE2_DEPLOYER", _DEFAULT_CREATE2_DEPLOYER);
        _check(deployer.code.length > 0, "create2 deployer has no code");

        cfg.implSalt = vm.envOr("DEPLOY_IMPL_SALT", _DEFAULT_IMPL_SALT);
        cfg.proxySalt = vm.envOr("DEPLOY_PROXY_SALT", _DEFAULT_PROXY_SALT);

        cfg.implInitCode = vm.getCode(_HUB_V2_ARTIFACT);
        _check(cfg.implInitCode.length > 0, "empty impl artifact");

        cfg.expectedImpl =
            computeCreate2Address(deployer, cfg.implSalt, keccak256(cfg.implInitCode));
        checkExpectedAddress(
            cfg.expectedImpl, vm.envOr("EXPECTED_IMPL_ADDRESS", address(0)), "expected impl"
        );

        cfg.initData = buildInitData(cfg.treasury, cfg.initialOwner, cfg.initialDelay);
        cfg.expectedProxy = predictProxyAddress(
            cfg.expectedImpl,
            cfg.treasury,
            cfg.initialOwner,
            cfg.initialDelay,
            cfg.proxySalt,
            deployer
        );
        checkExpectedAddress(
            cfg.expectedProxy, vm.envOr("EXPECTED_HUB_ADDRESS", address(0)), "expected proxy"
        );

        cfg.proxyExisted = cfg.expectedProxy.code.length != 0;
    }

    function _deployCreate2(bytes memory initCode, bytes32 salt)
        private
        returns (address deployed)
    {
        assembly {
            deployed := create2(0, add(initCode, 32), mload(initCode), salt)
        }
        _check(deployed != address(0), "create2 deploy failed");
    }

    function _optionalPostSetup(KedayaDepositHubV2 hub, address op, address tok) private {
        if (op != address(0) && !hub.isOperator(op)) {
            hub.setOperator(op, true);
        }
        if (tok != address(0) && !hub.isTokenAllowed(tok)) {
            hub.setTokenAllowed(tok, true);
        }
    }
}
