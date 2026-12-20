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
///        the hub CREATE2 address identical across chains).
///      Optional env vars:
///      - `DEPLOY_SALT`: 32-byte hex salt (defaults to `keccak256("kedaya:deposit-hub:v1")`).
///      - `CREATE2_DEPLOYER`: CREATE2 factory used to compute `expectedHub` (defaults to
///        Foundry's Arachnid proxy `0x4e59b44847b379578588920cA78FbF26c0B4956C`). If you
///        override `CREATE2_DEPLOYER`, you MUST also pass `--create2-deployer <ADDR>` to
///        `forge script` so `new KedayaDepositHub{salt: ...}` deploys via the same factory;
///        otherwise post-deploy verification fails closed with `hub address mismatch`.
///      - `INITIAL_OPERATOR`: Gas-only relayer address to authorize immediately if the broadcast
///        signer equals `INITIAL_OWNER` (default: `address(0)`, skipped).
///      - `INITIAL_ALLOWED_TOKEN`: Chain-specific ERC-20 (e.g. USDT) to allowlist immediately if
///        the broadcast signer equals `INITIAL_OWNER` (default: `address(0)`, skipped).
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

    /// @notice Deploys (or verifies an already-deployed) `KedayaDepositHub` deterministically.
    /// @return hub Deployed `KedayaDepositHub` instance.
    /// @return receiverInitCodeHash On-chain `hub.initCodeHash()` to configure in backend.
    function run() external returns (KedayaDepositHub hub, bytes32 receiverInitCodeHash) {
        address treasury = vm.envAddress("TREASURY_ADDRESS");
        address initialOwner = vm.envAddress("INITIAL_OWNER");
        if (treasury == address(0)) revert InvalidTreasuryAddress();
        if (initialOwner == address(0)) revert InvalidInitialOwnerAddress();

        bytes32 deploySalt = vm.envOr("DEPLOY_SALT", DEFAULT_DEPLOY_SALT);
        address create2Deployer = vm.envOr("CREATE2_DEPLOYER", DEFAULT_CREATE2_DEPLOYER);
        address initialOperator = vm.envOr("INITIAL_OPERATOR", address(0));
        address initialAllowedToken = vm.envOr("INITIAL_ALLOWED_TOKEN", address(0));

        if (create2Deployer.code.length == 0) {
            revert HubVerificationFailed("create2 deployer has no bytecode on this chain");
        }

        address expectedHub = predictHubAddress(
            treasury,
            initialOwner,
            deploySalt,
            create2Deployer
        );

        vm.startBroadcast();

        if (expectedHub.code.length == 0) {
            hub = new KedayaDepositHub{salt: deploySalt}(treasury, initialOwner);
        } else {
            hub = KedayaDepositHub(expectedHub);
        }

        // Optional post-deploy setup when the broadcaster itself is the initial owner.
        // If `INITIAL_OWNER` is a Safe multisig, leave INITIAL_OPERATOR / INITIAL_ALLOWED_TOKEN
        // unset and execute `setOperator` / `setTokenAllowed` via the multisig UI instead.
        if (initialOperator != address(0) && !hub.isOperator(initialOperator)) {
            hub.setOperator(initialOperator, true);
        }
        if (initialAllowedToken != address(0) && !hub.isTokenAllowed(initialAllowedToken)) {
            hub.setTokenAllowed(initialAllowedToken, true);
        }

        vm.stopBroadcast();

        // Fail-closed post-deploy verification.
        if (address(hub) != expectedHub) revert HubVerificationFailed("hub address mismatch");
        if (address(hub).code.length == 0) revert HubVerificationFailed("empty bytecode");
        if (hub.treasury() != treasury) revert HubVerificationFailed("treasury mismatch");
        if (hub.factory() != address(hub)) revert HubVerificationFailed("factory mismatch");
        if (hub.owner() != initialOwner) revert HubVerificationFailed("owner mismatch");
        if (hub.paused()) revert HubVerificationFailed("hub paused");

        receiverInitCodeHash = hub.initCodeHash();
        if (receiverInitCodeHash == bytes32(0)) revert HubVerificationFailed("empty initCodeHash");

        emit HubDeployed(address(hub), treasury, initialOwner, deploySalt, receiverInitCodeHash);
    }
}
