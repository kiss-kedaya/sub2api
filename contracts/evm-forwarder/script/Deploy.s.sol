// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

import {KedayaDepositHub} from "../src/KedayaDepositHub.sol";

/// @notice Minimal Foundry VM cheatcode interface so scripts run without external submodules.
interface IVmScript {
    function startBroadcast() external;
    function stopBroadcast() external;
    function envAddress(string calldata name) external view returns (address value);
    function envOr(string calldata name, address defaultValue) external view returns (address value);
    function envOr(string calldata name, bytes32 defaultValue) external view returns (bytes32 value);
}

/// @title DeployKedayaDepositHub
/// @notice Deterministic CREATE2 multi-chain deployment helper for `KedayaDepositHub`.
/// @dev Required env vars:
///      - `TREASURY_ADDRESS`: Immutable cold/multisig treasury (MUST be identical across chains
///        if you want identical cross-chain deposit addresses).
///      - `INITIAL_OWNER`: Cold/multisig admin address (MUST be identical across chains to keep
///        the hub CREATE2 address identical across chains, even if `owner` is later transferred
///        on already-deployed chains).
///      Optional env vars:
///      - `DEPLOY_SALT`: 32-byte hex salt (defaults to `keccak256("kedaya:deposit-hub:v1")`).
///      - `CREATE2_DEPLOYER`: CREATE2 factory used to compute `expectedHub` (defaults to
///        Foundry's Arachnid proxy `0x4e59b44847b379578588920cA78FbF26c0B4956C`). If you
///        override `CREATE2_DEPLOYER`, you MUST also pass `--create2-deployer <ADDR>` to
///        `forge script` so `new KedayaDepositHub{salt: ...}` deploys via the same factory;
///        otherwise post-deploy verification fails closed with `hub address mismatch`.
///      - `EXPECTED_HUB_ADDRESS`: Optional deterministic hub address pin (default: `address(0)`,
///        skipped). When non-zero, the script fails closed BEFORE broadcasting if the predicted
///        hub address does not match `EXPECTED_HUB_ADDRESS` (recommended on chains 2..N).
///      - `INITIAL_OPERATOR`: Gas-only relayer address to authorize immediately if the broadcast
///        signer is the active owner (default: `address(0)`, skipped). Recommended: broadcast
///        deployment from a disposable gas-only hot EOA with `INITIAL_OPERATOR` /
///        `INITIAL_ALLOWED_TOKEN` unset, then sign `setOperator` / `setTokenAllowed` separately
///        from `INITIAL_OWNER`.
///      - `INITIAL_ALLOWED_TOKEN`: Chain-specific ERC-20 (e.g. USDT) to allowlist immediately if
///        the broadcast signer is the active owner (default: `address(0)`, skipped).
contract DeployKedayaDepositHub {
    IVmScript private constant vm =
        IVmScript(address(uint160(uint256(keccak256("hevm cheat code")))));

    /// @notice Foundry's default Arachnid Deterministic Deployment Proxy address.
    address public constant DEFAULT_CREATE2_DEPLOYER = 0x4e59b44847b379578588920cA78FbF26c0B4956C;

    bytes32 public constant DEFAULT_DEPLOY_SALT = keccak256("kedaya:deposit-hub:v1");

    error InvalidTreasuryAddress();
    error InvalidInitialOwnerAddress();
    error HubVerificationFailed(string reason);

    event HubDeployed(
        address indexed hub,
        address indexed treasury,
        address indexed initialOwner,
        bytes32 deploySalt,
        bytes32 receiverInitCodeHash
    );

    /// @notice Pre-computes the deterministic `KedayaDepositHub` address for a given CREATE2 deployer.
    function predictHubAddress(
        address treasury,
        address initialOwner,
        bytes32 deploySalt,
        address create2Deployer
    ) public pure returns (address) {
        bytes32 hubInitCodeHash = keccak256(
            abi.encodePacked(
                type(KedayaDepositHub).creationCode,
                abi.encode(treasury, initialOwner)
            )
        );
        bytes32 digest = keccak256(
            abi.encodePacked(bytes1(0xff), create2Deployer, deploySalt, hubInitCodeHash)
        );
        return address(uint160(uint256(digest)));
    }

    /// @notice Parameters for fail-closed post-deploy verification (`verifyDeployedHub`).
    struct VerifyParams {
        address hub;
        address expectedHub;
        address treasury;
        address initialOwner;
        address initialOperator;
        address initialAllowedToken;
        bool existedBefore;
    }

    /// @notice Fails closed before broadcasting when `EXPECTED_HUB_ADDRESS` is configured and differs.
    function checkExpectedHubAddress(address predictedHub, address expectedFromEnv) public pure {
        if (expectedFromEnv != address(0) && predictedHub != expectedFromEnv) {
            revert HubVerificationFailed("predicted hub does not match EXPECTED_HUB_ADDRESS");
        }
    }

    /// @notice Fail-closed post-deploy verification for fresh deployments and safe re-runs.
    /// @dev When `existedBefore` is false (fresh deploy), asserts `hub.owner() == initialOwner`
    ///      and `hub.enforceTokenAllowlist() == true`. When `existedBefore` is true (re-run
    ///      against an already-deployed hub whose ownership may already have been transferred),
    ///      asserts `hub.owner() != address(0)` instead of requiring `hub.owner() == initialOwner`.
    function verifyDeployedHub(
        VerifyParams memory params
    ) public view returns (bytes32 receiverInitCodeHash) {
        if (params.hub != params.expectedHub) revert HubVerificationFailed("hub address mismatch");
        if (params.hub.code.length == 0) revert HubVerificationFailed("empty bytecode");

        KedayaDepositHub hub = KedayaDepositHub(params.hub);
        if (hub.treasury() != params.treasury) revert HubVerificationFailed("treasury mismatch");
        if (hub.factory() != params.hub) revert HubVerificationFailed("factory mismatch");
        if (!params.existedBefore) {
            if (hub.owner() != params.initialOwner) revert HubVerificationFailed("owner mismatch");
            if (!hub.enforceTokenAllowlist()) {
                revert HubVerificationFailed("token allowlist not enforced");
            }
        } else {
            if (hub.owner() == address(0)) revert HubVerificationFailed("zero owner");
        }
        if (hub.paused()) revert HubVerificationFailed("hub paused");
        if (params.initialOperator != address(0) && !hub.isOperator(params.initialOperator)) {
            revert HubVerificationFailed("initial operator not enabled");
        }
        if (
            params.initialAllowedToken != address(0) &&
            !hub.isTokenAllowed(params.initialAllowedToken)
        ) {
            revert HubVerificationFailed("initial allowed token not enabled");
        }

        receiverInitCodeHash = hub.initCodeHash();
        if (receiverInitCodeHash == bytes32(0)) revert HubVerificationFailed("empty initCodeHash");
    }

    function _resolveExpectedHub(
        address treasury,
        address initialOwner,
        bytes32 deploySalt
    ) private view returns (address expectedHub) {
        address create2Deployer = vm.envOr("CREATE2_DEPLOYER", DEFAULT_CREATE2_DEPLOYER);
        address expectedFromEnv = vm.envOr("EXPECTED_HUB_ADDRESS", address(0));

        if (create2Deployer.code.length == 0) {
            revert HubVerificationFailed("create2 deployer has no bytecode on this chain");
        }

        expectedHub = predictHubAddress(treasury, initialOwner, deploySalt, create2Deployer);
        checkExpectedHubAddress(expectedHub, expectedFromEnv);
    }

    /// @notice Deploys (or verifies an already-deployed) `KedayaDepositHub` deterministically.
    /// @return hub Deployed `KedayaDepositHub` instance.
    /// @return receiverInitCodeHash On-chain `hub.initCodeHash()` to configure in backend.
    function run() external returns (KedayaDepositHub hub, bytes32 receiverInitCodeHash) {
        address treasury = vm.envAddress("TREASURY_ADDRESS");
        address initialOwner = vm.envAddress("INITIAL_OWNER");
        if (treasury == address(0)) revert InvalidTreasuryAddress();
        if (initialOwner == address(0)) revert InvalidInitialOwnerAddress();

        bytes32 deploySalt = vm.envOr("DEPLOY_SALT", DEFAULT_DEPLOY_SALT);
        VerifyParams memory params;
        params.treasury = treasury;
        params.initialOwner = initialOwner;
        params.initialOperator = vm.envOr("INITIAL_OPERATOR", address(0));
        params.initialAllowedToken = vm.envOr("INITIAL_ALLOWED_TOKEN", address(0));
        params.expectedHub = _resolveExpectedHub(treasury, initialOwner, deploySalt);
        params.existedBefore = params.expectedHub.code.length != 0;

        vm.startBroadcast();

        if (!params.existedBefore) {
            hub = new KedayaDepositHub{salt: deploySalt}(treasury, initialOwner);
        } else {
            hub = KedayaDepositHub(params.expectedHub);
        }
        params.hub = address(hub);

        // Optional post-deploy setup when the broadcaster itself is the active owner.
        // Recommended: broadcast from a disposable gas-only hot EOA with INITIAL_OPERATOR and
        // INITIAL_ALLOWED_TOKEN unset, then execute `setOperator` / `setTokenAllowed` from
        // `INITIAL_OWNER` (cold hardware wallet / Safe multisig).
        if (params.initialOperator != address(0) && !hub.isOperator(params.initialOperator)) {
            hub.setOperator(params.initialOperator, true);
        }
        if (
            params.initialAllowedToken != address(0) &&
            !hub.isTokenAllowed(params.initialAllowedToken)
        ) {
            hub.setTokenAllowed(params.initialAllowedToken, true);
        }

        vm.stopBroadcast();

        receiverInitCodeHash = verifyDeployedHub(params);

        emit HubDeployed(address(hub), treasury, initialOwner, deploySalt, receiverInitCodeHash);
    }
}
