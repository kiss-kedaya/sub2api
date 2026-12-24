// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

/// @title KedayaDepositReceiver
/// @notice Minimal, stateless, zero-storage per-deposit receiver deployed via CREATE2 by
///         `KedayaDepositHub`.
/// @dev Security invariants:
///      1. Zero `delegatecall` and zero storage slots: eliminates storage collision and
///         implementation-context hijack classes completely.
///      2. `HUB` and `TREASURY` are immutable bytecode constants set in constructor; neither
///         can ever be modified after deployment.
///      3. `flushERC20` and `flushNative` accept NO recipient argument and can ONLY transfer
///         funds to `TREASURY`, callable strictly by `HUB`.
///      4. `receive()` performs no external calls or storage writes (~60 gas), so repeat
///         native deposits using Solidity `.transfer()` / `.send()` (2,300 gas stipend)
///         succeed after deployment (unlike EIP-1167 proxies which exceed 2,300 gas due to
///         EIP-2929 cold `DELEGATECALL` access cost).
contract KedayaDepositReceiver {
    /// @notice Immutable Hub contract authorized to trigger sweeps.
    address public immutable HUB;

    /// @notice Immutable cold/multisig treasury that receives 100% of swept funds.
    address public immutable TREASURY;

    error OnlyHub();
    error ZeroAddress();
    error TokenNotContract(address token);
    error TokenBalanceFailed(address token);
    error TokenTransferFailed(address token);
    error NativeTransferFailed();

    /// @param treasury_ Immutable cold/multisig recipient address.
    /// @dev `HUB` is bound to `msg.sender` (the deploying `KedayaDepositHub`).
    constructor(address treasury_) {
        if (treasury_ == address(0)) revert ZeroAddress();
        HUB = msg.sender;
        TREASURY = treasury_;
    }

    /// @notice Accept native coin deposits before or after CREATE2 deployment.
    receive() external payable {}

    /// @notice Sweep the entire balance of `token` strictly to `TREASURY`.
    /// @dev Handles non-standard void-return tokens (such as Ethereum mainnet USDT) as well
    ///      as standard boolean-return ERC-20 tokens, and verifies `TREASURY`'s actual
    ///      received balance delta.
    /// @param token ERC-20 contract address to sweep.
    /// @return swept Actual token amount received by `TREASURY`.
    function flushERC20(address token) external returns (uint256 swept) {
        if (msg.sender != HUB) revert OnlyHub();
        if (token == address(0)) revert ZeroAddress();
        if (token.code.length == 0) revert TokenNotContract(token);

        uint256 bal = _balanceOf(token, address(this));
        if (bal == 0) return 0;

        uint256 treasuryBefore = _balanceOf(token, TREASURY);
        _safeTransfer(token, TREASURY, bal);
        uint256 treasuryAfter = _balanceOf(token, TREASURY);
        if (treasuryAfter <= treasuryBefore) revert TokenTransferFailed(token);

        swept = treasuryAfter - treasuryBefore;
    }

    /// @notice Sweep the entire native coin balance strictly to `TREASURY`.
    /// @dev Uses low-level `.call{value}` so smart-contract / multisig treasuries succeed.
    /// @return swept Native coin amount (wei) transferred to `TREASURY`.
    function flushNative() external returns (uint256 swept) {
        if (msg.sender != HUB) revert OnlyHub();
        swept = address(this).balance;
        if (swept == 0) return 0;

        (bool ok, ) = TREASURY.call{value: swept}("");
        if (!ok) revert NativeTransferFailed();
    }

    function _balanceOf(address token, address account) private view returns (uint256) {
        // bytes4(keccak256("balanceOf(address)")) == 0x70a08231
        (bool ok, bytes memory data) = token.staticcall(
            abi.encodeWithSelector(0x70a08231, account)
        );
        if (!ok || data.length < 32) revert TokenBalanceFailed(token);
        return abi.decode(data, (uint256));
    }

    function _safeTransfer(address token, address to, uint256 value) private {
        // bytes4(keccak256("transfer(address,uint256)")) == 0xa9059cbb
        (bool ok, bytes memory data) = token.call(
            abi.encodeWithSelector(0xa9059cbb, to, value)
        );
        if (!ok) revert TokenTransferFailed(token);
        if (data.length != 0) {
            if (data.length < 32 || !abi.decode(data, (bool))) {
                revert TokenTransferFailed(token);
            }
        }
    }
}

/// @title KedayaDepositHub
/// @notice Non-upgradeable CREATE2 counterfactual deposit forwarder hub.
/// @dev Security invariants:
///      1. `TREASURY` is `immutable` and validated non-zero in constructor. No setter, no
///         upgradeability, no `delegatecall`, no `selfdestruct`.
///      2. Neither `owner`, nor `operator`, nor any external caller can ever transfer ERC-20
///         or native coins to any destination other than `TREASURY`.
///      3. `operator` (gas-only hot relayer key) can ONLY trigger sweeps strictly to `TREASURY`
///         while unpaused, gated by an optional token allowlist (enabled by default).
///      4. `owner` (cold/multisig admin, two-step transfer) controls ONLY operator membership,
///         token allowlist configuration, emergency pause/unpause, and emergency rescues.
///         Both `owner` and immutable `TREASURY` may trigger emergency rescues (even while
///         paused), and 100% of rescued funds still forward strictly to `TREASURY`.
///      5. Constructor takes only chain-invariant arguments (`treasury_`, `initialOwner_`) so
///         deterministic CREATE2 deployment yields identical hub and deposit addresses across
///         all target EVM chains.
contract KedayaDepositHub {
    /// @notice Immutable cold/multisig treasury that receives 100% of swept and rescued funds.
    address public immutable TREASURY;

    bytes32 private immutable _INIT_CODE_HASH;

    uint256 private constant _NOT_ENTERED = 1;
    uint256 private constant _ENTERED = 2;
    string private constant _SALT_DOMAIN = "kedaya:deposit:v1:";

    /// @notice Current owner controlling operator/token allowlist, pause, and rescue to TREASURY.
    address public owner;

    /// @notice Pending owner for two-step ownership handoff.
    address public pendingOwner;

    bool private _paused;
    bool private _enforceTokenAllowlist;
    uint256 private _reentrancyStatus;

    mapping(address => bool) private _operators;
    mapping(address => bool) private _allowedTokens;

    error ZeroAddress();
    error InvalidTreasury();
    error OnlyOwner();
    error OnlyOwnerOrTreasury();
    error NotPendingOwner();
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
    event OwnershipTransferStarted(address indexed previousOwner, address indexed newOwner);
    event OwnershipTransferred(address indexed previousOwner, address indexed newOwner);

    modifier onlyOwner() {
        if (msg.sender != owner) revert OnlyOwner();
        _;
    }

    modifier onlyOwnerOrTreasury() {
        if (msg.sender != owner && msg.sender != TREASURY) revert OnlyOwnerOrTreasury();
        _;
    }

    modifier onlyOperator() {
        if (!_operators[msg.sender]) revert OnlyOperator();
        _;
    }

    modifier whenNotPaused() {
        if (_paused) revert ContractPaused();
        _;
    }

    modifier nonReentrant() {
        if (_reentrancyStatus == _ENTERED) revert Reentrancy();
        _reentrancyStatus = _ENTERED;
        _;
        _reentrancyStatus = _NOT_ENTERED;
    }

    /// @param treasury_ Immutable cold/multisig wallet that receives all swept/rescued funds.
    /// @param initialOwner_ Initial admin address for operator/allowlist/pause/rescue controls.
    constructor(address treasury_, address initialOwner_) {
        if (treasury_ == address(0) || initialOwner_ == address(0)) revert ZeroAddress();
        if (treasury_ == address(this)) revert InvalidTreasury();

        TREASURY = treasury_;
        owner = initialOwner_;
        _enforceTokenAllowlist = true;
        _reentrancyStatus = _NOT_ENTERED;
        _INIT_CODE_HASH = keccak256(
            abi.encodePacked(type(KedayaDepositReceiver).creationCode, abi.encode(treasury_))
        );

        emit OwnershipTransferred(address(0), initialOwner_);
    }

    // -------------------------------------------------------------------------
    // View & Pure Helpers
    // -------------------------------------------------------------------------

    /// @notice Returns the immutable treasury address (alias of `TREASURY`).
    function treasury() external view returns (address) {
        return TREASURY;
    }

    /// @notice Returns the CREATE2 deployer/factory address (this hub).
    function factory() external view returns (address) {
        return address(this);
    }

    /// @notice Returns true if operator sweeps are currently paused.
    function paused() external view returns (bool) {
        return _paused;
    }

    /// @notice Returns true if `account` is an authorized sweep operator.
    function isOperator(address account) external view returns (bool) {
        return _operators[account];
    }

    /// @notice Returns true if `token` is explicitly on the ERC-20 sweep allowlist.
    function isTokenAllowed(address token) external view returns (bool) {
        return _allowedTokens[token];
    }

    /// @notice Returns true if `sweepERC20` / `sweepERC20Batch` enforce the token allowlist.
    function enforceTokenAllowlist() external view returns (bool) {
        return _enforceTokenAllowlist;
    }

    /// @notice Returns the exact `keccak256(initCode)` used for CREATE2 deposit prediction.
    function initCodeHash() external view returns (bytes32) {
        return _INIT_CODE_HASH;
    }

    /// @notice Canonical salt derivation for a sequential deposit index.
    /// @dev Matches Go: `crypto.Keccak256Hash([]byte("kedaya:deposit:v1:"), bigEndianUint64(index))`.
    function computeSalt(uint64 index) public pure returns (bytes32) {
        return keccak256(abi.encodePacked(_SALT_DOMAIN, index));
    }

    /// @notice Computes the counterfactual CREATE2 deposit address for `salt`.
    /// @dev Matches Go: `crypto.CreateAddress2(hub, salt, initCodeHash.Bytes())`.
    function predictDepositAddress(bytes32 salt) public view returns (address) {
        bytes32 digest = keccak256(
            abi.encodePacked(bytes1(0xff), address(this), salt, _INIT_CODE_HASH)
        );
        return address(uint160(uint256(digest)));
    }

    // -------------------------------------------------------------------------
    // Operator Sweeps (Allowlisted Selectors Only, Strictly to TREASURY)
    // -------------------------------------------------------------------------

    /// @notice Counterfactually deploy (if needed) and sweep full `token` balance to `TREASURY`.
    /// @dev Idempotent: returns `0` without deploying when deposit address balance is `0`.
    function sweepERC20(
        bytes32 salt,
        address token
    ) external onlyOperator whenNotPaused nonReentrant returns (uint256 swept) {
        return _sweepERC20(salt, token, false);
    }

    /// @notice Batch-sweep ERC-20 deposits strictly to `TREASURY` with per-item fault isolation.
    /// @dev Zero-balance items return `0` cleanly without deploying. Reverting items emit
    ///      `BatchSweepFailed` and return `0` without reverting the remaining batch items.
    function sweepERC20Batch(
        bytes32[] calldata salts,
        address[] calldata tokens
    ) external onlyOperator whenNotPaused nonReentrant returns (uint256[] memory sweptAmounts) {
        uint256 len = salts.length;
        if (len != tokens.length) revert ArrayLengthMismatch();

        sweptAmounts = new uint256[](len);
        for (uint256 i = 0; i < len; ) {
            try this._execSweepERC20(salts[i], tokens[i]) returns (uint256 amt) {
                sweptAmounts[i] = amt;
            } catch (bytes memory reason) {
                sweptAmounts[i] = 0;
                emit BatchSweepFailed(salts[i], tokens[i], reason);
            }
            unchecked {
                ++i;
            }
        }
    }

    /// @notice Counterfactually deploy (if needed) and sweep full native balance to `TREASURY`.
    /// @dev Idempotent: returns `0` without deploying when deposit address balance is `0`.
    function sweepNative(
        bytes32 salt
    ) external onlyOperator whenNotPaused nonReentrant returns (uint256 swept) {
        return _sweepNative(salt, false);
    }

    /// @notice Batch-sweep native coin deposits strictly to `TREASURY` with per-item isolation.
    /// @dev Zero-balance items return `0` cleanly without deploying. Reverting items emit
    ///      `BatchSweepFailed` (with `token = address(0)`) without reverting the batch.
    function sweepNativeBatch(
        bytes32[] calldata salts
    ) external onlyOperator whenNotPaused nonReentrant returns (uint256[] memory sweptAmounts) {
        uint256 len = salts.length;
        sweptAmounts = new uint256[](len);
        for (uint256 i = 0; i < len; ) {
            try this._execSweepNative(salts[i]) returns (uint256 amt) {
                sweptAmounts[i] = amt;
            } catch (bytes memory reason) {
                sweptAmounts[i] = 0;
                emit BatchSweepFailed(salts[i], address(0), reason);
            }
            unchecked {
                ++i;
            }
        }
    }

    /// @dev Self-call wrapper enabling per-item `try/catch` isolation inside `sweepERC20Batch`.
    ///      Outer `sweepERC20Batch` holds `onlyOperator`, `whenNotPaused`, and `nonReentrant`.
    function _execSweepERC20(bytes32 salt, address token) external returns (uint256) {
        if (msg.sender != address(this)) revert OnlySelf();
        return _sweepERC20(salt, token, false);
    }

    /// @dev Self-call wrapper enabling per-item `try/catch` isolation inside `sweepNativeBatch`.
    ///      Outer `sweepNativeBatch` holds `onlyOperator`, `whenNotPaused`, and `nonReentrant`.
    function _execSweepNative(bytes32 salt) external returns (uint256) {
        if (msg.sender != address(this)) revert OnlySelf();
        return _sweepNative(salt, false);
    }

    // -------------------------------------------------------------------------
    // Owner Controls & Emergency Rescues (Strictly to Immutable TREASURY)
    // -------------------------------------------------------------------------

    /// @notice Authorize or revoke a gas-only sweep operator.
    function setOperator(address account, bool allowed) external onlyOwner {
        if (account == address(0)) revert ZeroAddress();
        _operators[account] = allowed;
        emit OperatorUpdated(account, allowed);
    }

    /// @notice Add or remove an ERC-20 token from the operator sweep allowlist.
    function setTokenAllowed(address token, bool allowed) external onlyOwner {
        if (token == address(0)) revert ZeroAddress();
        _allowedTokens[token] = allowed;
        emit TokenAllowedUpdated(token, allowed);
    }

    /// @notice Toggle whether operator ERC-20 sweeps require the token allowlist.
    function setEnforceTokenAllowlist(bool enabled) external onlyOwner {
        _enforceTokenAllowlist = enabled;
        emit TokenAllowlistEnforcedUpdated(enabled);
    }

    /// @notice Pause operator sweeps. Does not block `owner` or `TREASURY` emergency rescues to `TREASURY`.
    function pause() external onlyOwner {
        if (_paused) revert AlreadyPaused();
        _paused = true;
        emit Paused(msg.sender);
    }

    /// @notice Resume operator sweeps.
    function unpause() external onlyOwner {
        if (!_paused) revert NotPaused();
        _paused = false;
        emit Unpaused(msg.sender);
    }

    /// @notice Start two-step ownership transfer. Cannot target `address(0)`.
    function transferOwnership(address newOwner) external onlyOwner {
        if (newOwner == address(0)) revert ZeroAddress();
        pendingOwner = newOwner;
        emit OwnershipTransferStarted(owner, newOwner);
    }

    /// @notice Complete two-step ownership transfer as `pendingOwner`.
    function acceptOwnership() external {
        if (msg.sender != pendingOwner) revert NotPendingOwner();
        address previousOwner = owner;
        owner = msg.sender;
        pendingOwner = address(0);
        emit OwnershipTransferred(previousOwner, msg.sender);
    }

    /// @notice Rescue any ERC-20 (including unlisted/wrong tokens) from a deposit address
    ///         strictly to immutable `TREASURY`. Callable by `owner` or `TREASURY`, even while paused.
    function rescueERC20(
        bytes32 salt,
        address token
    ) external onlyOwnerOrTreasury nonReentrant returns (uint256 rescued) {
        return _sweepERC20(salt, token, true);
    }

    /// @notice Rescue native coins from a deposit address strictly to immutable `TREASURY`.
    ///         Callable by `owner` or `TREASURY`, even while paused.
    function rescueNative(
        bytes32 salt
    ) external onlyOwnerOrTreasury nonReentrant returns (uint256 rescued) {
        return _sweepNative(salt, true);
    }

    /// @notice Rescue any ERC-20 accidentally sent directly to this Hub strictly to `TREASURY`.
    ///         Callable by `owner` or `TREASURY`, even while paused.
    function rescueHubERC20(
        address token
    ) external onlyOwnerOrTreasury nonReentrant returns (uint256 rescued) {
        if (token == address(0)) revert ZeroAddress();
        if (token.code.length == 0) revert TokenNotContract(token);

        uint256 bal = _erc20BalanceOf(token, address(this));
        if (bal == 0) return 0;

        uint256 treasuryBefore = _erc20BalanceOf(token, TREASURY);
        _safeTransfer(token, TREASURY, bal);
        uint256 treasuryAfter = _erc20BalanceOf(token, TREASURY);
        if (treasuryAfter <= treasuryBefore) revert TokenTransferFailed(token);

        rescued = treasuryAfter - treasuryBefore;
        emit Rescued(bytes32(0), address(this), token, TREASURY, rescued);
    }

    /// @notice Rescue native coins forced onto this Hub (e.g., via selfdestruct) strictly to `TREASURY`.
    ///         Callable by `owner` or `TREASURY`, even while paused.
    function rescueHubNative() external onlyOwnerOrTreasury nonReentrant returns (uint256 rescued) {
        rescued = address(this).balance;
        if (rescued == 0) return 0;

        (bool ok, ) = TREASURY.call{value: rescued}("");
        if (!ok) revert NativeTransferFailed();
        emit Rescued(bytes32(0), address(this), address(0), TREASURY, rescued);
    }

    // -------------------------------------------------------------------------
    // Internal Helpers
    // -------------------------------------------------------------------------

    function _sweepERC20(
        bytes32 salt,
        address token,
        bool isRescue
    ) private returns (uint256 swept) {
        if (token == address(0)) revert ZeroAddress();
        if (!isRescue && _enforceTokenAllowlist && !_allowedTokens[token]) {
            revert TokenNotAllowed(token);
        }
        if (token.code.length == 0) revert TokenNotContract(token);

        address depositAddress = predictDepositAddress(salt);
        uint256 bal = _erc20BalanceOf(token, depositAddress);
        if (bal == 0) return 0;

        _ensureDeployed(salt, depositAddress);
        swept = KedayaDepositReceiver(payable(depositAddress)).flushERC20(token);
        if (swept > 0) {
            if (isRescue) {
                emit Rescued(salt, depositAddress, token, TREASURY, swept);
            } else {
                emit DepositSweptERC20(salt, depositAddress, token, TREASURY, swept);
            }
        }
    }

    function _sweepNative(bytes32 salt, bool isRescue) private returns (uint256 swept) {
        address depositAddress = predictDepositAddress(salt);
        if (depositAddress.balance == 0) return 0;

        _ensureDeployed(salt, depositAddress);
        swept = KedayaDepositReceiver(payable(depositAddress)).flushNative();
        if (swept > 0) {
            if (isRescue) {
                emit Rescued(salt, depositAddress, address(0), TREASURY, swept);
            } else {
                emit DepositSweptNative(salt, depositAddress, TREASURY, swept);
            }
        }
    }

    function _ensureDeployed(bytes32 salt, address expected) private {
        if (expected.code.length == 0) {
            KedayaDepositReceiver deployed = new KedayaDepositReceiver{salt: salt}(TREASURY);
            if (address(deployed) != expected) {
                revert DeploymentMismatch(expected, address(deployed));
            }
        }
    }

    function _erc20BalanceOf(address token, address account) private view returns (uint256) {
        // bytes4(keccak256("balanceOf(address)")) == 0x70a08231
        (bool ok, bytes memory data) = token.staticcall(
            abi.encodeWithSelector(0x70a08231, account)
        );
        if (!ok || data.length < 32) revert TokenBalanceFailed(token);
        return abi.decode(data, (uint256));
    }

    function _safeTransfer(address token, address to, uint256 value) private {
        // bytes4(keccak256("transfer(address,uint256)")) == 0xa9059cbb
        (bool ok, bytes memory data) = token.call(
            abi.encodeWithSelector(0xa9059cbb, to, value)
        );
        if (!ok) revert TokenTransferFailed(token);
        if (data.length != 0) {
            if (data.length < 32 || !abi.decode(data, (bool))) {
                revert TokenTransferFailed(token);
            }
        }
    }
}
