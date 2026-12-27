// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

import {KedayaDepositReceiverV3, IKedayaSweepContextV3} from "./KedayaDepositReceiverV3.sol";
import {IKedayaUUPS} from "./KedayaDepositHubProxy.sol";

/// @title KedayaDepositHubV3
/// @notice Hardened UUPS-upgradeable EIP-6780 "burn-after-reading" CREATE2 deposit forwarder hub (Mode 3 v3).
/// @dev Security & upgradeability invariants:
///      1. Permanent, permanently-clean deposit addresses (`code = 0x, nonce = 0` before & after every sweep):
///         `KedayaDepositReceiverV3` takes ZERO constructor arguments, holds ZERO storage, consumes a
///         one-shot sweep context strictly from `KedayaDepositHubProxy`, transfers 100% of the target
///         ERC-20 (if any) to active `treasury()`, and terminates in the SAME transaction via
///         `selfdestruct(payable(treasury))` (EIP-6780 compliant on Ethereum, BSC, Polygon, Plasma,
///         Arbitrum, Base, XLayer).
///      2. `initCodeHash` equals `keccak256(type(KedayaDepositReceiverV3).creationCode)` forever and
///         NEVER changes across future UUPS Hub upgrades or cold-wallet treasury rotations.
///      3. ERC-7201 namespaced storage (`kedaya.storage.DepositHubV3`) with `uint256[37] __gap`
///         prevents proxy/implementation storage collisions across future UUPS upgrades.
///         CRITICAL: NEVER upgrade an existing live Mode 3 v2 `KedayaDepositHubProxy` to
///         `KedayaDepositHubV3` in place (v2 uses `kedaya.storage.DepositHubV2` and persistent
///         ReceiverV2 `initCodeHash`). Always deploy a fresh v3 Proxy via `DeployV3.s.sol` and keep
///         retired v1/v2 hubs in `CRYPTO_FORWARDER_PIN_RETIRED_HUBS`.
///      4. One-shot sweep context (`pendingSweepDeposit`, `pendingSweepToken`, `pendingSweepTreasury`)
///         is cleared inside `consumeSweepContext()` BEFORE returning to the receiver constructor (CEI),
///         guarded by `nonReentrant` on all sweep/rescue entrypoints, and asserted zero after deployment.
///      5. Implementation constructor invokes `_disableInitializers()` (`initializedVersion = max`),
///         so the bare implementation can NEVER be initialized or taken over.
///      6. Strict two-step timelocked governance: NO un-timelocked `upgradeToAndCall` or `setTreasury`
///         exists. Treasury rotations, UUPS upgrades (pinned by `keccak256(initData)`), governance-delay
///         updates, and two-step ownership transfers MUST wait the full `governanceDelay` window and can
///         be vetoed immediately by EITHER `owner` OR active `treasury` (`onlyOwnerOrTreasury`), even
///         while paused.
///      7. Full v1/v2 ABI parity for sweeps, rescues, views, events, and salt domain (`"kedaya:deposit:v1:"`).
///         Additionally, if an ERC-20 sweep atomically sweeps residual native coins via `selfdestruct(treasury)`,
///         Hub verifies the exact native balance delta received by `treasury` and emits `DepositSweptNative`
///         (or `Rescued` for rescue) for complete on-chain & off-chain ledger auditability.
contract KedayaDepositHubV3 is IKedayaUUPS, IKedayaSweepContextV3 {
    /// @notice Standard EIP-1967 implementation storage slot:
    ///         `bytes32(uint256(keccak256("eip1967.proxy.implementation")) - 1)`.
    bytes32 public constant IMPLEMENTATION_SLOT =
        0x360894a13ba1a3210667c828492db98dca3e2076cc3735a920a3ca505d382bbc;

    /// @notice ERC-7201 namespaced storage root:
    ///         `keccak256(abi.encode(uint256(keccak256("kedaya.storage.DepositHubV3")) - 1)) & ~bytes32(uint256(0xff))`.
    bytes32 public constant STORAGE_SLOT =
        0x69edf181a52c5cf95f30cc3b048f05424f359e04730db72547131a00f8db1200;

    /// @notice Convenience hash of empty bytes `keccak256("")` for upgrades with no `initData`.
    bytes32 public constant EMPTY_INIT_CALL_HASH =
        0xc5d2460186f7233c927e7db2dcc703c0e500b653ca82273b7bfad8045d85a470;

    /// @notice Hard upper bound on `governanceDelay` to prevent accidental permanent governance lock.
    uint64 public constant MAX_GOVERNANCE_DELAY = 30 days;

    uint256 private constant _NOT_ENTERED = 1;
    uint256 private constant _ENTERED = 2;
    string private constant _SALT_DOMAIN = "kedaya:deposit:v1:";

    /// @dev Address of the deployed implementation contract itself, used for proxy/delegate guards.
    address private immutable _SELF;

    /// @dev Constant `keccak256(type(KedayaDepositReceiverV3).creationCode)` (zero constructor args).
    bytes32 private immutable _INIT_CODE_HASH;

    /// @custom:storage-location erc7201:kedaya.storage.DepositHubV3
    struct HubStorage {
        uint64 initializedVersion;
        bool initializing;
        bool paused;
        bool enforceTokenAllowlist;
        uint64 governanceDelay;
        address treasury;
        address owner;
        address pendingOwner;
        uint64 ownershipEffectiveAt;
        address pendingTreasury;
        uint64 treasuryEffectiveAt;
        address pendingImplementation;
        uint64 upgradeEffectiveAt;
        bytes32 pendingUpgradeCallHash;
        uint64 pendingGovernanceDelay;
        bool governanceDelayPending;
        uint64 governanceDelayEffectiveAt;
        uint256 reentrancyStatus;
        address pendingSweepDeposit;
        address pendingSweepToken;
        address pendingSweepTreasury;
        address pendingSweepReportDeposit;
        uint256 pendingSweepNativeReported;
        mapping(address => bool) operators;
        mapping(address => bool) allowedTokens;
        uint256[35] __gap;
    }

    // -------------------------------------------------------------------------
    // Errors
    // -------------------------------------------------------------------------

    error ZeroAddress();
    error InvalidTreasury();
    error OnlyOwner();
    error OnlyOwnerOrTreasury();
    error NotPendingOwner();
    error NoPendingOwnershipTransfer();
    error SameOwner();
    error OnlyOperator();
    error OnlySelf();
    error ContractPaused();
    error AlreadyPaused();
    error NotPaused();
    error Reentrancy();
    error TokenNotAllowed(address token);
    error TokenNotContract(address token);
    error TokenBalanceFailed(address token);
    error TokenTransferFailed(address token);
    error NativeTransferFailed();
    error ArrayLengthMismatch();
    error DeploymentMismatch(address expected, address actual);
    error UnexpectedReceiverCode(address depositAddress);
    error SameTxDuplicateSalt(bytes32 salt);
    error UnauthorizedSweepContext();
    error SweepContextNotConsumed();
    error InvalidInitialization();
    error MustNotBeCalledThroughDelegatecall();
    error UnauthorizedUpgradeContext();
    error InvalidImplementation(address implementation);
    error SameImplementation();
    error UnsupportedProxiableUUID(bytes32 slot);
    error NoPendingTreasuryChange();
    error NoPendingUpgrade();
    error NoPendingGovernanceDelay();
    error TimelockNotExpired(uint64 effectiveAt, uint256 currentTimestamp);
    error UpgradeCallHashMismatch(bytes32 expectedHash, bytes32 actualHash);
    error UpgradeCallFailed();
    error GovernanceDelayTooLong(uint64 requested, uint64 maximum);
    error SameGovernanceDelay();
    error GovernanceDelayMustIncrease(uint64 requested, uint64 current);
    error TimestampOverflow();

    // -------------------------------------------------------------------------
    // Events (v1/v2 Parity + Governance & UUPS)
    // -------------------------------------------------------------------------

    event Initialized(uint64 version);
    event Upgraded(address indexed implementation);

    event DepositSweptERC20(
        bytes32 indexed salt,
        address indexed depositAddress,
        address indexed token,
        address treasury,
        uint256 amount
    );
    event DepositSweptNative(
        bytes32 indexed salt,
        address indexed depositAddress,
        address indexed treasury,
        uint256 amount
    );
    event BatchSweepFailed(bytes32 indexed salt, address indexed token, bytes reason);
    event OperatorUpdated(address indexed operator, bool allowed);
    event TokenAllowedUpdated(address indexed token, bool allowed);
    event TokenAllowlistEnforcedUpdated(bool enforced);
    event Paused(address indexed account);
    event Unpaused(address indexed account);
    event Rescued(
        bytes32 indexed salt,
        address indexed from,
        address indexed token,
        address treasury,
        uint256 amount
    );
    event OwnershipTransferStarted(
        address indexed previousOwner, address indexed newOwner, uint64 effectiveAt
    );
    event OwnershipTransferred(address indexed previousOwner, address indexed newOwner);
    event OwnershipTransferCancelled(
        address indexed cancelledPendingOwner, address indexed cancelledBy
    );

    event TreasuryChangeScheduled(address indexed newTreasury, uint64 effectiveAt);
    event TreasuryChangeCancelled(address indexed cancelledTreasury, address indexed cancelledBy);
    event TreasuryUpdated(address indexed previousTreasury, address indexed newTreasury);

    event UpgradeScheduled(
        address indexed newImplementation, bytes32 indexed initCallHash, uint64 effectiveAt
    );
    event UpgradeCancelled(address indexed cancelledImplementation, address indexed cancelledBy);

    event GovernanceDelayScheduled(uint64 newDelay, uint64 effectiveAt);
    event GovernanceDelayCancelled(uint64 cancelledDelay, address indexed cancelledBy);
    event GovernanceDelayUpdated(uint64 previousDelay, uint64 newDelay);

    // -------------------------------------------------------------------------
    // Modifiers
    // -------------------------------------------------------------------------

    modifier onlyNotDelegated() {
        _checkNotDelegated();
        _;
    }

    modifier onlyProxy() {
        _checkProxy();
        _;
    }

    modifier reinitializer(uint64 version) {
        _reinitializerBefore(version);
        _;
        _reinitializerAfter(version);
    }

    modifier onlyOwner() {
        _checkOwner();
        _;
    }

    modifier onlyOwnerOrTreasury() {
        _checkOwnerOrTreasury();
        _;
    }

    modifier onlyOperator() {
        _checkOperator();
        _;
    }

    modifier whenNotPaused() {
        _checkNotPaused();
        _;
    }

    modifier nonReentrant() {
        _nonReentrantBefore();
        _;
        _nonReentrantAfter();
    }

    // -------------------------------------------------------------------------
    // Constructor & Initializer
    // -------------------------------------------------------------------------

    /// @dev Locks the bare implementation contract so it can never be initialized directly.
    constructor() {
        _SELF = address(this);
        _INIT_CODE_HASH = keccak256(type(KedayaDepositReceiverV3).creationCode);
        _disableInitializers();
    }

    /// @notice Single-use initializer executed atomically via `KedayaDepositHubProxy` constructor.
    /// @param treasury_ Initial cold/multisig treasury address.
    /// @param initialOwner_ Initial admin address (cold wallet / Safe multisig).
    /// @param governanceDelay_ Initial timelock duration in seconds (`<= MAX_GOVERNANCE_DELAY`).
    function initialize(address treasury_, address initialOwner_, uint64 governanceDelay_)
        external
        reinitializer(1)
    {
        if (treasury_ == address(0) || initialOwner_ == address(0)) revert ZeroAddress();
        if (treasury_ == address(this) || treasury_ == _SELF) revert InvalidTreasury();
        if (governanceDelay_ > MAX_GOVERNANCE_DELAY) {
            revert GovernanceDelayTooLong(governanceDelay_, MAX_GOVERNANCE_DELAY);
        }

        HubStorage storage $ = _getStorage();
        $.treasury = treasury_;
        $.owner = initialOwner_;
        $.enforceTokenAllowlist = true;
        $.reentrancyStatus = _NOT_ENTERED;
        $.governanceDelay = governanceDelay_;

        emit OwnershipTransferred(address(0), initialOwner_);
        emit TreasuryUpdated(address(0), treasury_);
        emit GovernanceDelayUpdated(0, governanceDelay_);
    }

    // -------------------------------------------------------------------------
    // ERC-1822 / UUPS Proxiable Interface
    // -------------------------------------------------------------------------

    /// @notice Returns the EIP-1967 implementation slot when called directly on the implementation.
    /// @dev Reverts when invoked through `delegatecall` (proxy) per ERC-1822 safety rules.
    function proxiableUUID() external view virtual override onlyNotDelegated returns (bytes32) {
        return IMPLEMENTATION_SLOT;
    }

    // -------------------------------------------------------------------------
    // One-Shot Ephemeral Receiver Context Callback
    // -------------------------------------------------------------------------

    /// @notice Consumes and immediately clears the active one-shot sweep instruction.
    /// @dev Strictly callable ONLY by the exact `depositAddress` currently being created via CREATE2.
    ///      Clears all 3 transient context slots BEFORE returning (strict CEI) so reentrant token hooks
    ///      or external callers can never replay or read sweep context.
    function consumeSweepContext()
        external
        override
        returns (address token, address payable treasuryAddr)
    {
        HubStorage storage $ = _getStorage();
        address expectedDeposit = $.pendingSweepDeposit;
        if (expectedDeposit == address(0) || msg.sender != expectedDeposit) {
            revert UnauthorizedSweepContext();
        }

        token = $.pendingSweepToken;
        treasuryAddr = payable($.pendingSweepTreasury);

        $.pendingSweepDeposit = address(0);
        $.pendingSweepToken = address(0);
        $.pendingSweepTreasury = address(0);
    }

    /// @notice Records the exact native coin balance held by the ephemeral receiver immediately
    ///         before `selfdestruct(treasury)`.
    /// @dev Strictly one-shot and callable ONLY by the exact `depositAddress` currently being
    ///      created via CREATE2. Prevents attributing unrelated direct treasury transfers during
    ///      an ERC-20 `transfer()` hook to `depositAddress`, while accurately capturing any native
    ///      value force-sent to `depositAddress` during `transfer()`.
    function reportNativeSwept(uint256 amount) external override {
        HubStorage storage $ = _getStorage();
        address expectedDeposit = $.pendingSweepReportDeposit;
        if (expectedDeposit == address(0) || msg.sender != expectedDeposit) {
            revert UnauthorizedSweepContext();
        }
        $.pendingSweepReportDeposit = address(0);
        $.pendingSweepNativeReported = amount;
    }

    // -------------------------------------------------------------------------
    // View & Pure Helpers (Full v1/v2 ABI Parity)
    // -------------------------------------------------------------------------

    /// @notice Returns the active cold/multisig treasury address.
    function treasury() external view returns (address) {
        return _getStorage().treasury;
    }

    /// @notice Returns the CREATE2 deployer/factory address (this proxy hub).
    function factory() external view returns (address) {
        return address(this);
    }

    /// @notice Returns the current owner controlling admin and timelock scheduling.
    function owner() external view returns (address) {
        return _getStorage().owner;
    }

    /// @notice Returns the pending owner for two-step timelocked ownership handoff (`address(0)` if none).
    function pendingOwner() external view returns (address) {
        return _getStorage().pendingOwner;
    }

    /// @notice Returns the UNIX timestamp when `pendingOwner` may accept ownership (`0` if none).
    function ownershipEffectiveAt() external view returns (uint64) {
        return _getStorage().ownershipEffectiveAt;
    }

    /// @notice Returns true if operator sweeps are currently paused.
    function paused() external view returns (bool) {
        return _getStorage().paused;
    }

    /// @notice Returns true if `account` is an authorized sweep operator.
    function isOperator(address account) external view returns (bool) {
        return _getStorage().operators[account];
    }

    /// @notice Returns true if `token` is explicitly on the ERC-20 sweep allowlist.
    function isTokenAllowed(address token) external view returns (bool) {
        return _getStorage().allowedTokens[token];
    }

    /// @notice Returns true if `sweepERC20` / `sweepERC20Batch` enforce the token allowlist.
    function enforceTokenAllowlist() external view returns (bool) {
        return _getStorage().enforceTokenAllowlist;
    }

    /// @notice Returns the exact `keccak256(type(KedayaDepositReceiverV3).creationCode)`.
    function initCodeHash() external view returns (bytes32) {
        return _INIT_CODE_HASH;
    }

    /// @notice Canonical salt derivation for a sequential deposit index (matches v1, v2 & Go).
    /// @dev Matches Go: `crypto.Keccak256Hash([]byte("kedaya:deposit:v1:"), bigEndianUint64(index))`.
    function computeSalt(uint64 index) public pure returns (bytes32) {
        return keccak256(abi.encodePacked(_SALT_DOMAIN, index));
    }

    /// @notice Computes the permanent counterfactual CREATE2 deposit address for `salt`.
    /// @dev Matches Go: `crypto.CreateAddress2(hubProxy, salt, initCodeHash.Bytes())`.
    function predictDepositAddress(bytes32 salt) public view returns (address) {
        bytes32 digest =
            keccak256(abi.encodePacked(bytes1(0xff), address(this), salt, _INIT_CODE_HASH));
        return address(uint160(uint256(digest)));
    }

    /// @notice Returns the Hub logic version (`3` for Mode 3 v3 Ephemeral EIP-6780 UUPS).
    function hubVersion() external pure virtual returns (uint256) {
        return 3;
    }

    /// @notice Returns the current EIP-1967 implementation address stored on this proxy.
    function implementation() external view returns (address) {
        return _getImplementation();
    }

    /// @notice Returns the active governance timelock delay in seconds.
    function governanceDelay() external view returns (uint64) {
        return _getStorage().governanceDelay;
    }

    /// @notice Returns the scheduled next treasury address (`address(0)` if none pending).
    function pendingTreasury() external view returns (address) {
        return _getStorage().pendingTreasury;
    }

    /// @notice Returns the UNIX timestamp when `pendingTreasury` becomes executable (`0` if none).
    function treasuryEffectiveAt() external view returns (uint64) {
        return _getStorage().treasuryEffectiveAt;
    }

    /// @notice Returns the scheduled next UUPS implementation address (`address(0)` if none).
    function pendingImplementation() external view returns (address) {
        return _getStorage().pendingImplementation;
    }

    /// @notice Returns the committed `keccak256(initData)` for the pending UUPS upgrade.
    function pendingUpgradeCallHash() external view returns (bytes32) {
        return _getStorage().pendingUpgradeCallHash;
    }

    /// @notice Returns the UNIX timestamp when `pendingImplementation` becomes executable (`0` if none).
    function upgradeEffectiveAt() external view returns (uint64) {
        return _getStorage().upgradeEffectiveAt;
    }

    /// @notice Returns the scheduled next governance delay in seconds (meaningful when `governanceDelayPending()` is true).
    function pendingGovernanceDelay() external view returns (uint64) {
        return _getStorage().pendingGovernanceDelay;
    }

    /// @notice Returns true if a timelocked governance delay update is currently scheduled.
    function governanceDelayPending() external view returns (bool) {
        return _getStorage().governanceDelayPending;
    }

    /// @notice Returns the UNIX timestamp when `pendingGovernanceDelay` becomes executable (`0` if none).
    function governanceDelayEffectiveAt() external view returns (uint64) {
        return _getStorage().governanceDelayEffectiveAt;
    }

    // -------------------------------------------------------------------------
    // Operator Sweeps (Allowlisted Selectors Only, Strictly to Active Treasury)
    // -------------------------------------------------------------------------

    /// @notice Ephemerally deploy, sweep full `token` balance (+ any incidental native balance) to
    ///         `treasury()`, and self-destruct within the same transaction (`code = 0x, nonce = 0`).
    /// @dev Idempotent: returns `0` without deploying when deposit address token balance is `0`.
    function sweepERC20(bytes32 salt, address token)
        external
        nonReentrant
        onlyOperator
        whenNotPaused
        returns (uint256 swept)
    {
        return _sweepERC20(salt, token, false);
    }

    /// @notice Batch-sweep ERC-20 deposits strictly to `treasury()` with per-item fault isolation.
    /// @dev Under EIP-6780, deploying the exact same `salt` twice within a single transaction reverts
    ///      on the second item; per-item `try/catch` isolates that item into `BatchSweepFailed`
    ///      without reverting earlier items so it can be swept cleanly in the next transaction.
    function sweepERC20Batch(bytes32[] calldata salts, address[] calldata tokens)
        external
        nonReentrant
        onlyOperator
        whenNotPaused
        returns (uint256[] memory sweptAmounts)
    {
        uint256 len = salts.length;
        if (len != tokens.length) revert ArrayLengthMismatch();

        sweptAmounts = new uint256[](len);
        bool[] memory deployed = new bool[](len);
        for (uint256 i = 0; i < len;) {
            bytes32 salt = salts[i];
            if (_wasDeployedEarlierInBatch(salts, deployed, i, salt)) {
                sweptAmounts[i] = 0;
                emit BatchSweepFailed(
                    salt, tokens[i], abi.encodeWithSelector(SameTxDuplicateSalt.selector, salt)
                );
                unchecked {
                    ++i;
                }
                continue;
            }
            try this._execSweepERC20(salt, tokens[i]) returns (uint256 amt) {
                sweptAmounts[i] = amt;
                if (amt > 0) deployed[i] = true;
            } catch (bytes memory reason) {
                sweptAmounts[i] = 0;
                emit BatchSweepFailed(salt, tokens[i], reason);
            }
            unchecked {
                ++i;
            }
        }
    }

    /// @notice Ephemerally deploy, sweep full native balance to `treasury()`, and self-destruct
    ///         within the same transaction (`code = 0x, nonce = 0`).
    /// @dev Idempotent: returns `0` without deploying when deposit address native balance is `0`.
    function sweepNative(bytes32 salt)
        external
        nonReentrant
        onlyOperator
        whenNotPaused
        returns (uint256 swept)
    {
        return _sweepNative(salt, false);
    }

    /// @notice Batch-sweep native coin deposits strictly to `treasury()` with per-item isolation.
    function sweepNativeBatch(bytes32[] calldata salts)
        external
        nonReentrant
        onlyOperator
        whenNotPaused
        returns (uint256[] memory sweptAmounts)
    {
        uint256 len = salts.length;
        sweptAmounts = new uint256[](len);
        bool[] memory deployed = new bool[](len);
        for (uint256 i = 0; i < len;) {
            bytes32 salt = salts[i];
            if (_wasDeployedEarlierInBatch(salts, deployed, i, salt)) {
                sweptAmounts[i] = 0;
                emit BatchSweepFailed(
                    salt, address(0), abi.encodeWithSelector(SameTxDuplicateSalt.selector, salt)
                );
                unchecked {
                    ++i;
                }
                continue;
            }
            try this._execSweepNative(salt) returns (uint256 amt) {
                sweptAmounts[i] = amt;
                if (amt > 0) deployed[i] = true;
            } catch (bytes memory reason) {
                sweptAmounts[i] = 0;
                emit BatchSweepFailed(salt, address(0), reason);
            }
            unchecked {
                ++i;
            }
        }
    }

    /// @dev Self-call wrapper enabling per-item `try/catch` isolation inside `sweepERC20Batch`.
    function _execSweepERC20(bytes32 salt, address token) external returns (uint256) {
        if (msg.sender != address(this)) revert OnlySelf();
        return _sweepERC20(salt, token, false);
    }

    /// @dev Self-call wrapper enabling per-item `try/catch` isolation inside `sweepNativeBatch`.
    function _execSweepNative(bytes32 salt) external returns (uint256) {
        if (msg.sender != address(this)) revert OnlySelf();
        return _sweepNative(salt, false);
    }

    // -------------------------------------------------------------------------
    // Owner Controls & Emergency Rescues (Strictly to Active Treasury)
    // -------------------------------------------------------------------------

    /// @notice Authorize or revoke a gas-only sweep operator.
    function setOperator(address account, bool allowed) external onlyOwner {
        if (account == address(0)) revert ZeroAddress();
        _getStorage().operators[account] = allowed;
        emit OperatorUpdated(account, allowed);
    }

    /// @notice Add or remove an ERC-20 token from the operator sweep allowlist.
    function setTokenAllowed(address token, bool allowed) external onlyOwner {
        if (token == address(0)) revert ZeroAddress();
        _getStorage().allowedTokens[token] = allowed;
        emit TokenAllowedUpdated(token, allowed);
    }

    /// @notice Toggle whether operator ERC-20 sweeps require the token allowlist.
    function setEnforceTokenAllowlist(bool enabled) external onlyOwner {
        _getStorage().enforceTokenAllowlist = enabled;
        emit TokenAllowlistEnforcedUpdated(enabled);
    }

    /// @notice Pause operator sweeps. Does not block `owner` or `treasury` rescues or vetoes.
    function pause() external onlyOwner {
        HubStorage storage $ = _getStorage();
        if ($.paused) revert AlreadyPaused();
        $.paused = true;
        emit Paused(msg.sender);
    }

    /// @notice Resume operator sweeps.
    function unpause() external onlyOwner {
        HubStorage storage $ = _getStorage();
        if (!$.paused) revert NotPaused();
        $.paused = false;
        emit Unpaused(msg.sender);
    }

    /// @notice Start two-step timelocked ownership transfer subject to `governanceDelay()`.
    function transferOwnership(address newOwner) external onlyOwner {
        if (newOwner == address(0)) revert ZeroAddress();
        HubStorage storage $ = _getStorage();
        address currentOwner = $.owner;
        if (newOwner == currentOwner) revert SameOwner();

        uint64 effectiveAt = _computeEffectiveAt($.governanceDelay);
        $.pendingOwner = newOwner;
        $.ownershipEffectiveAt = effectiveAt;

        emit OwnershipTransferStarted(currentOwner, newOwner, effectiveAt);
    }

    /// @notice Complete a matured two-step ownership transfer as `pendingOwner`.
    function acceptOwnership() external {
        HubStorage storage $ = _getStorage();
        address newOwner = $.pendingOwner;
        if (newOwner == address(0) || msg.sender != newOwner) revert NotPendingOwner();

        uint64 effectiveAt = $.ownershipEffectiveAt;
        if (block.timestamp < effectiveAt) {
            revert TimelockNotExpired(effectiveAt, block.timestamp);
        }

        address previousOwner = $.owner;
        $.owner = newOwner;
        $.pendingOwner = address(0);
        $.ownershipEffectiveAt = 0;

        emit OwnershipTransferred(previousOwner, newOwner);
    }

    /// @notice Immediately veto an in-flight two-step ownership transfer.
    ///         Callable by `owner` or active `treasury`, even while paused.
    function cancelOwnershipTransfer() external onlyOwnerOrTreasury {
        HubStorage storage $ = _getStorage();
        address cancelled = $.pendingOwner;
        if (cancelled == address(0)) revert NoPendingOwnershipTransfer();

        $.pendingOwner = address(0);
        $.ownershipEffectiveAt = 0;

        emit OwnershipTransferCancelled(cancelled, msg.sender);
    }

    /// @notice Rescue any ERC-20 from a deposit address strictly to `treasury()`.
    ///         Callable by `owner` or active `treasury`, even while paused.
    function rescueERC20(bytes32 salt, address token)
        external
        nonReentrant
        onlyOwnerOrTreasury
        returns (uint256 rescued)
    {
        return _sweepERC20(salt, token, true);
    }

    /// @notice Rescue native coins from a deposit address strictly to `treasury()`.
    ///         Callable by `owner` or active `treasury`, even while paused.
    function rescueNative(bytes32 salt)
        external
        nonReentrant
        onlyOwnerOrTreasury
        returns (uint256 rescued)
    {
        return _sweepNative(salt, true);
    }

    /// @notice Rescue any ERC-20 accidentally sent directly to this Hub strictly to `treasury()`.
    ///         Callable by `owner` or active `treasury`, even while paused.
    function rescueHubERC20(address token)
        external
        nonReentrant
        onlyOwnerOrTreasury
        returns (uint256 rescued)
    {
        if (token == address(0)) revert ZeroAddress();
        if (token.code.length == 0) revert TokenNotContract(token);

        address treasuryAddr = _activeTreasury();
        uint256 bal = _erc20BalanceOf(token, address(this));
        if (bal == 0) return 0;

        uint256 treasuryBefore = _erc20BalanceOf(token, treasuryAddr);
        _safeTransfer(token, treasuryAddr, bal);
        uint256 treasuryAfter = _erc20BalanceOf(token, treasuryAddr);
        if (treasuryAfter <= treasuryBefore) revert TokenTransferFailed(token);

        rescued = treasuryAfter - treasuryBefore;
        emit Rescued(bytes32(0), address(this), token, treasuryAddr, rescued);
    }

    /// @notice Rescue native coins forced onto this Hub (e.g., via selfdestruct) strictly to `treasury()`.
    ///         Callable by `owner` or active `treasury`, even while paused.
    function rescueHubNative() external nonReentrant onlyOwnerOrTreasury returns (uint256 rescued) {
        address treasuryAddr = _activeTreasury();
        rescued = address(this).balance;
        if (rescued == 0) return 0;

        (bool ok,) = treasuryAddr.call{value: rescued}("");
        if (!ok) revert NativeTransferFailed();
        emit Rescued(bytes32(0), address(this), address(0), treasuryAddr, rescued);
    }

    // -------------------------------------------------------------------------
    // Two-Step Timelocked Governance (Treasury, UUPS Upgrade, Governance Delay)
    // -------------------------------------------------------------------------

    /// @notice Schedule a cold-wallet treasury rotation subject to `governanceDelay()`.
    function scheduleTreasuryChange(address newTreasury) external onlyOwner {
        if (newTreasury == address(0)) revert ZeroAddress();
        HubStorage storage $ = _getStorage();
        if (newTreasury == address(this) || newTreasury == _SELF || newTreasury == $.treasury) {
            revert InvalidTreasury();
        }

        uint64 effectiveAt = _computeEffectiveAt($.governanceDelay);
        $.pendingTreasury = newTreasury;
        $.treasuryEffectiveAt = effectiveAt;

        emit TreasuryChangeScheduled(newTreasury, effectiveAt);
    }

    /// @notice Immediately veto a scheduled treasury rotation. Callable by `owner` or active `treasury`.
    function cancelTreasuryChange() external onlyOwnerOrTreasury {
        HubStorage storage $ = _getStorage();
        address cancelled = $.pendingTreasury;
        if (cancelled == address(0)) revert NoPendingTreasuryChange();

        $.pendingTreasury = address(0);
        $.treasuryEffectiveAt = 0;

        emit TreasuryChangeCancelled(cancelled, msg.sender);
    }

    /// @notice Execute a matured treasury rotation (CEI order, `nonReentrant`).
    function executeTreasuryChange() external nonReentrant onlyOwner {
        HubStorage storage $ = _getStorage();
        address newTreasury = $.pendingTreasury;
        if (newTreasury == address(0)) revert NoPendingTreasuryChange();

        uint64 effectiveAt = $.treasuryEffectiveAt;
        if (block.timestamp < effectiveAt) {
            revert TimelockNotExpired(effectiveAt, block.timestamp);
        }
        if (newTreasury == address(this) || newTreasury == _SELF) {
            revert InvalidTreasury();
        }

        address previousTreasury = $.treasury;
        $.pendingTreasury = address(0);
        $.treasuryEffectiveAt = 0;
        $.treasury = newTreasury;

        emit TreasuryUpdated(previousTreasury, newTreasury);
    }

    /// @notice Schedule a UUPS implementation upgrade subject to `governanceDelay()`.
    function scheduleUpgrade(address newImplementation, bytes32 initCallHash)
        external
        onlyOwner
        onlyProxy
    {
        if (newImplementation == address(0)) revert ZeroAddress();
        if (newImplementation.code.length == 0) revert InvalidImplementation(newImplementation);
        if (newImplementation == _getImplementation()) revert SameImplementation();
        _checkProxiableUUID(newImplementation);

        HubStorage storage $ = _getStorage();
        uint64 effectiveAt = _computeEffectiveAt($.governanceDelay);
        $.pendingImplementation = newImplementation;
        $.pendingUpgradeCallHash = initCallHash;
        $.upgradeEffectiveAt = effectiveAt;

        emit UpgradeScheduled(newImplementation, initCallHash, effectiveAt);
    }

    /// @notice Immediately veto a scheduled UUPS upgrade. Callable by `owner` or active `treasury`.
    function cancelUpgrade() external onlyOwnerOrTreasury onlyProxy {
        HubStorage storage $ = _getStorage();
        address cancelled = $.pendingImplementation;
        if (cancelled == address(0)) revert NoPendingUpgrade();

        $.pendingImplementation = address(0);
        $.pendingUpgradeCallHash = bytes32(0);
        $.upgradeEffectiveAt = 0;

        emit UpgradeCancelled(cancelled, msg.sender);
    }

    /// @notice Execute a matured UUPS upgrade after verifying `keccak256(initData)` and `proxiableUUID()`.
    /// @dev IMPORTANT (V4+ upgrade hooks): `executeUpgrade` holds `nonReentrant` across
    ///      `delegatecall(initData)`, so future `reinitializer(2)` hooks MUST NOT use `nonReentrant`.
    function executeUpgrade(bytes calldata initData) external nonReentrant onlyOwner onlyProxy {
        HubStorage storage $ = _getStorage();
        address newImplementation = $.pendingImplementation;
        if (newImplementation == address(0)) revert NoPendingUpgrade();

        uint64 effectiveAt = $.upgradeEffectiveAt;
        if (block.timestamp < effectiveAt) {
            revert TimelockNotExpired(effectiveAt, block.timestamp);
        }

        bytes32 expectedHash = $.pendingUpgradeCallHash;
        bytes32 actualHash = keccak256(initData);
        if (actualHash != expectedHash) {
            revert UpgradeCallHashMismatch(expectedHash, actualHash);
        }

        if (newImplementation.code.length == 0) revert InvalidImplementation(newImplementation);
        if (newImplementation == _getImplementation()) revert SameImplementation();
        _checkProxiableUUID(newImplementation);

        $.pendingImplementation = address(0);
        $.pendingUpgradeCallHash = bytes32(0);
        $.upgradeEffectiveAt = 0;

        _setImplementation(newImplementation);
        emit Upgraded(newImplementation);

        if (initData.length > 0) {
            (bool ok, bytes memory returndata) = newImplementation.delegatecall(initData);
            if (!ok) {
                if (returndata.length > 0) {
                    assembly {
                        revert(add(returndata, 32), mload(returndata))
                    }
                }
                revert UpgradeCallFailed();
            }
        }
    }

    /// @notice Schedule a change to `governanceDelay` subject to the CURRENT `governanceDelay`.
    function scheduleGovernanceDelay(uint64 newDelay) external onlyOwner {
        if (newDelay > MAX_GOVERNANCE_DELAY) {
            revert GovernanceDelayTooLong(newDelay, MAX_GOVERNANCE_DELAY);
        }
        HubStorage storage $ = _getStorage();
        if (newDelay == $.governanceDelay) revert SameGovernanceDelay();

        uint64 effectiveAt = _computeEffectiveAt($.governanceDelay);
        $.pendingGovernanceDelay = newDelay;
        $.governanceDelayPending = true;
        $.governanceDelayEffectiveAt = effectiveAt;

        emit GovernanceDelayScheduled(newDelay, effectiveAt);
    }

    /// @notice Immediately veto a scheduled governance delay update. Callable by `owner` or `treasury`.
    function cancelGovernanceDelay() external onlyOwnerOrTreasury {
        HubStorage storage $ = _getStorage();
        if (!$.governanceDelayPending) revert NoPendingGovernanceDelay();

        uint64 cancelled = $.pendingGovernanceDelay;
        $.pendingGovernanceDelay = 0;
        $.governanceDelayPending = false;
        $.governanceDelayEffectiveAt = 0;

        emit GovernanceDelayCancelled(cancelled, msg.sender);
    }

    /// @notice Execute a matured governance delay update (CEI order, `nonReentrant`).
    function executeGovernanceDelay() external nonReentrant onlyOwner {
        HubStorage storage $ = _getStorage();
        if (!$.governanceDelayPending) revert NoPendingGovernanceDelay();

        uint64 effectiveAt = $.governanceDelayEffectiveAt;
        if (block.timestamp < effectiveAt) {
            revert TimelockNotExpired(effectiveAt, block.timestamp);
        }

        uint64 newDelay = $.pendingGovernanceDelay;
        if (newDelay > MAX_GOVERNANCE_DELAY) {
            revert GovernanceDelayTooLong(newDelay, MAX_GOVERNANCE_DELAY);
        }

        uint64 previousDelay = $.governanceDelay;
        $.pendingGovernanceDelay = 0;
        $.governanceDelayPending = false;
        $.governanceDelayEffectiveAt = 0;
        $.governanceDelay = newDelay;

        emit GovernanceDelayUpdated(previousDelay, newDelay);
    }

    /// @notice One-way security ratchet allowing `owner` to increase `governanceDelay` immediately.
    function increaseGovernanceDelay(uint64 newDelay) external onlyOwner {
        HubStorage storage $ = _getStorage();
        uint64 previousDelay = $.governanceDelay;
        if (newDelay <= previousDelay) {
            revert GovernanceDelayMustIncrease(newDelay, previousDelay);
        }
        if (newDelay > MAX_GOVERNANCE_DELAY) {
            revert GovernanceDelayTooLong(newDelay, MAX_GOVERNANCE_DELAY);
        }

        if ($.governanceDelayPending) {
            uint64 cancelled = $.pendingGovernanceDelay;
            $.pendingGovernanceDelay = 0;
            $.governanceDelayPending = false;
            $.governanceDelayEffectiveAt = 0;
            emit GovernanceDelayCancelled(cancelled, msg.sender);
        }

        $.governanceDelay = newDelay;
        emit GovernanceDelayUpdated(previousDelay, newDelay);
    }

    // -------------------------------------------------------------------------
    // Internal Helpers
    // -------------------------------------------------------------------------

    function _checkNotDelegated() internal view {
        if (address(this) != _SELF) revert MustNotBeCalledThroughDelegatecall();
    }

    function _checkProxy() internal view {
        if (address(this) == _SELF || _getImplementation() != _SELF) {
            revert UnauthorizedUpgradeContext();
        }
    }

    function _reinitializerBefore(uint64 version) internal {
        HubStorage storage $ = _getStorage();
        if ($.initializing || $.initializedVersion >= version) {
            revert InvalidInitialization();
        }
        $.initializedVersion = version;
        $.initializing = true;
    }

    function _reinitializerAfter(uint64 version) internal {
        _getStorage().initializing = false;
        emit Initialized(version);
    }

    function _checkOwner() internal view {
        if (msg.sender != _getStorage().owner) revert OnlyOwner();
    }

    function _checkOwnerOrTreasury() internal view {
        HubStorage storage $ = _getStorage();
        if (msg.sender != $.owner && msg.sender != $.treasury) revert OnlyOwnerOrTreasury();
    }

    function _checkOperator() internal view {
        if (!_getStorage().operators[msg.sender]) revert OnlyOperator();
    }

    function _checkNotPaused() internal view {
        if (_getStorage().paused) revert ContractPaused();
    }

    function _nonReentrantBefore() internal {
        HubStorage storage $ = _getStorage();
        if ($.reentrancyStatus == _ENTERED) revert Reentrancy();
        $.reentrancyStatus = _ENTERED;
    }

    function _nonReentrantAfter() internal {
        _getStorage().reentrancyStatus = _NOT_ENTERED;
    }

    function _getStorage() internal pure returns (HubStorage storage $) {
        assembly {
            $.slot := STORAGE_SLOT
        }
    }

    function _getImplementation() internal view returns (address impl) {
        assembly {
            impl := sload(IMPLEMENTATION_SLOT)
        }
    }

    function _setImplementation(address newImplementation) internal {
        assembly {
            sstore(IMPLEMENTATION_SLOT, newImplementation)
        }
    }

    function _disableInitializers() internal {
        HubStorage storage $ = _getStorage();
        if ($.initializing) revert InvalidInitialization();
        if ($.initializedVersion != type(uint64).max) {
            $.initializedVersion = type(uint64).max;
            emit Initialized(type(uint64).max);
        }
    }

    function _activeTreasury() internal view returns (address treasuryAddr) {
        treasuryAddr = _getStorage().treasury;
        if (treasuryAddr == address(0) || treasuryAddr == address(this)) {
            revert InvalidTreasury();
        }
    }

    function _computeEffectiveAt(uint64 delay) internal view returns (uint64) {
        uint256 effective = block.timestamp + uint256(delay);
        if (effective > type(uint64).max) revert TimestampOverflow();
        return uint64(effective);
    }

    function _checkProxiableUUID(address impl) internal view {
        try IKedayaUUPS(impl).proxiableUUID() returns (bytes32 uuid) {
            if (uuid != IMPLEMENTATION_SLOT) {
                revert UnsupportedProxiableUUID(uuid);
            }
        } catch {
            revert InvalidImplementation(impl);
        }
    }

    function _sweepERC20(bytes32 salt, address token, bool isRescue)
        internal
        returns (uint256 swept)
    {
        if (token == address(0)) revert ZeroAddress();
        HubStorage storage $ = _getStorage();
        if (!isRescue && $.enforceTokenAllowlist && !$.allowedTokens[token]) {
            revert TokenNotAllowed(token);
        }
        if (token.code.length == 0) revert TokenNotContract(token);

        address treasuryAddr = _activeTreasury();
        address depositAddress = predictDepositAddress(salt);
        uint256 bal = _erc20BalanceOf(token, depositAddress);
        if (bal == 0) return 0;

        uint256 treasuryTokenBefore = _erc20BalanceOf(token, treasuryAddr);
        uint256 nativeBalBefore = depositAddress.balance;
        uint256 treasuryNativeBefore = treasuryAddr.balance;

        uint256 nativeSwept = _deployAndBurn(salt, depositAddress, token, treasuryAddr);

        uint256 treasuryTokenAfter = _erc20BalanceOf(token, treasuryAddr);
        if (treasuryTokenAfter <= treasuryTokenBefore) revert TokenTransferFailed(token);

        swept = treasuryTokenAfter - treasuryTokenBefore;
        if (isRescue) {
            emit Rescued(salt, depositAddress, token, treasuryAddr, swept);
        } else {
            emit DepositSweptERC20(salt, depositAddress, token, treasuryAddr, swept);
        }

        if (nativeBalBefore > 0 || nativeSwept > 0) {
            uint256 treasuryNativeAfter = treasuryAddr.balance;
            if (
                depositAddress.balance != 0
                    || nativeSwept < nativeBalBefore
                    || treasuryNativeAfter < treasuryNativeBefore + nativeSwept
            ) {
                revert NativeTransferFailed();
            }
            if (isRescue) {
                emit Rescued(salt, depositAddress, address(0), treasuryAddr, nativeSwept);
            } else {
                emit DepositSweptNative(salt, depositAddress, treasuryAddr, nativeSwept);
            }
        }
    }

    function _sweepNative(bytes32 salt, bool isRescue) internal returns (uint256 swept) {
        address treasuryAddr = _activeTreasury();
        address depositAddress = predictDepositAddress(salt);
        uint256 nativeBalBefore = depositAddress.balance;
        if (nativeBalBefore == 0) return 0;

        uint256 treasuryNativeBefore = treasuryAddr.balance;
        uint256 nativeSwept = _deployAndBurn(salt, depositAddress, address(0), treasuryAddr);

        uint256 treasuryNativeAfter = treasuryAddr.balance;
        if (
            depositAddress.balance != 0
                || nativeSwept < nativeBalBefore
                || treasuryNativeAfter < treasuryNativeBefore + nativeSwept
        ) {
            revert NativeTransferFailed();
        }

        swept = nativeSwept;
        if (isRescue) {
            emit Rescued(salt, depositAddress, address(0), treasuryAddr, swept);
        } else {
            emit DepositSweptNative(salt, depositAddress, treasuryAddr, swept);
        }
    }

    function _wasDeployedEarlierInBatch(
        bytes32[] calldata salts,
        bool[] memory deployed,
        uint256 limit,
        bytes32 salt
    ) internal pure returns (bool) {
        for (uint256 j = 0; j < limit;) {
            if (deployed[j] && salts[j] == salt) return true;
            unchecked {
                ++j;
            }
        }
        return false;
    }

    function _deployAndBurn(
        bytes32 salt,
        address depositAddress,
        address token,
        address treasuryAddr
    ) internal returns (uint256 nativeReported) {
        if (depositAddress.code.length != 0) revert UnexpectedReceiverCode(depositAddress);
        if (treasuryAddr == depositAddress) revert InvalidTreasury();

        HubStorage storage $ = _getStorage();
        $.pendingSweepDeposit = depositAddress;
        $.pendingSweepReportDeposit = depositAddress;
        $.pendingSweepToken = token;
        $.pendingSweepTreasury = treasuryAddr;
        $.pendingSweepNativeReported = 0;

        KedayaDepositReceiverV3 deployed = new KedayaDepositReceiverV3{salt: salt}();
        if (address(deployed) != depositAddress) {
            revert DeploymentMismatch(depositAddress, address(deployed));
        }
        if ($.pendingSweepDeposit != address(0)) {
            revert SweepContextNotConsumed();
        }

        nativeReported = $.pendingSweepNativeReported;
        $.pendingSweepReportDeposit = address(0);
        $.pendingSweepNativeReported = 0;
    }

    function _erc20BalanceOf(address token, address account) internal view returns (uint256) {
        // bytes4(keccak256("balanceOf(address)")) == 0x70a08231
        (bool ok, bytes memory data) = token.staticcall(abi.encodeWithSelector(0x70a08231, account));
        if (!ok || data.length < 32) revert TokenBalanceFailed(token);
        return abi.decode(data, (uint256));
    }

    function _safeTransfer(address token, address to, uint256 value) internal {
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
