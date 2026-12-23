// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

import {KedayaDepositHub, KedayaDepositReceiver} from "../src/KedayaDepositHub.sol";
import {DeployKedayaDepositHub} from "../script/Deploy.s.sol";

/// @notice Minimal Foundry VM cheatcode interface so `forge test` runs with zero external deps.
interface IVm {
    function prank(address msgSender) external;
    function startPrank(address msgSender) external;
    function stopPrank() external;
    function deal(address account, uint256 newBalance) external;
    function expectRevert(bytes4 revertData) external;
    function expectRevert(bytes calldata revertData) external;
    function expectEmit(
        bool checkTopic1,
        bool checkTopic2,
        bool checkTopic3,
        bool checkData,
        address emitter
    ) external;
}

/// @dev Standard ERC-20 returning `bool`.
contract MockStandardERC20 {
    mapping(address => uint256) public balanceOf;
    event Transfer(address indexed from, address indexed to, uint256 value);

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
        emit Transfer(address(0), to, amount);
    }

    function transfer(address to, uint256 amount) external returns (bool) {
        require(balanceOf[msg.sender] >= amount, "insufficient");
        balanceOf[msg.sender] -= amount;
        balanceOf[to] += amount;
        emit Transfer(msg.sender, to, amount);
        return true;
    }
}

/// @dev Non-standard void-return ERC-20 modeled on Ethereum mainnet USDT.
contract MockVoidReturnUSDT {
    mapping(address => uint256) public balanceOf;
    event Transfer(address indexed from, address indexed to, uint256 value);

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
        emit Transfer(address(0), to, amount);
    }

    function transfer(address to, uint256 amount) external {
        require(balanceOf[msg.sender] >= amount, "insufficient");
        balanceOf[msg.sender] -= amount;
        balanceOf[to] += amount;
        emit Transfer(msg.sender, to, amount);
    }
}

/// @dev Token that returns `false` without reverting.
contract MockFalseReturnERC20 {
    mapping(address => uint256) public balanceOf;

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
    }

    function transfer(address, uint256) external pure returns (bool) {
        return false;
    }
}

/// @dev Broken/malicious token that returns `true` without moving balances.
contract MockNoOpERC20 {
    mapping(address => uint256) public balanceOf;

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
    }

    function transfer(address, uint256) external pure returns (bool) {
        return true;
    }
}

/// @dev Token that always reverts on `transfer`.
contract MockRevertingERC20 {
    mapping(address => uint256) public balanceOf;

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
    }

    function transfer(address, uint256) external pure returns (bool) {
        revert("transfer blocked");
    }
}

/// @dev Fee-on-transfer token (1% burned on transfer).
contract MockFeeERC20 {
    mapping(address => uint256) public balanceOf;
    event Transfer(address indexed from, address indexed to, uint256 value);

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
    }

    function transfer(address to, uint256 amount) external returns (bool) {
        require(balanceOf[msg.sender] >= amount, "insufficient");
        uint256 fee = amount / 100;
        uint256 net = amount - fee;
        balanceOf[msg.sender] -= amount;
        balanceOf[to] += net;
        emit Transfer(msg.sender, to, net);
        return true;
    }
}

/// @dev Malicious ERC-20 that attempts to re-enter `KedayaDepositHub.sweepERC20` during `transfer`.
contract MockReentrantERC20 {
    mapping(address => uint256) public balanceOf;
    KedayaDepositHub public hub;
    bytes32 public targetSalt;
    bool public attempted;
    bool public reenterSucceeded;
    bytes public reenterReturnData;

    function configure(KedayaDepositHub hub_, bytes32 salt_) external {
        hub = hub_;
        targetSalt = salt_;
    }

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
    }

    function transfer(address to, uint256 amount) external returns (bool) {
        require(balanceOf[msg.sender] >= amount, "insufficient");
        balanceOf[msg.sender] -= amount;
        balanceOf[to] += amount;

        if (!attempted) {
            attempted = true;
            (reenterSucceeded, reenterReturnData) = address(hub).call(
                abi.encodeWithSelector(
                    KedayaDepositHub.sweepERC20.selector,
                    targetSalt,
                    address(this)
                )
            );
        }
        return true;
    }
}

/// @dev Smart-contract treasury simulating a Safe multisig (uses SSTORE > 2,300 gas in `receive`)
///      and optionally attempting reentrancy or toggling rejection for batch-isolation tests.
contract MockContractTreasury {
    uint256 public receivedCount;
    uint256 public totalReceived;
    bool public rejectNext;
    address public rejectSender;

    KedayaDepositHub public reenterHub;
    bytes32 public reenterSalt;
    bool public tryReenter;
    bool public reenterSucceeded;
    bytes public reenterReturnData;

    /// @dev Stateless across reverted subcalls: rejects native sweeps originating from `sender`.
    function setRejectSender(address sender) external {
        rejectSender = sender;
    }

    function setRejectAll(bool reject_) external {
        rejectNext = reject_;
    }

    function configureReentrancy(KedayaDepositHub hub_, bytes32 salt_) external {
        reenterHub = hub_;
        reenterSalt = salt_;
        tryReenter = true;
    }

    receive() external payable {
        if (rejectNext || (rejectSender != address(0) && msg.sender == rejectSender)) {
            revert("treasury rejected");
        }
        receivedCount += 1;
        totalReceived += msg.value;

        if (tryReenter) {
            tryReenter = false;
            (reenterSucceeded, reenterReturnData) = address(reenterHub).call(
                abi.encodeWithSelector(KedayaDepositHub.sweepNative.selector, reenterSalt)
            );
        }
    }
}

/// @dev Simulates a legacy exchange/contract wallet that sends native coins with `.transfer()` (2,300 gas).
contract StipendSender {
    function sendWith2300Gas(address payable to) external payable {
        to.transfer(msg.value);
    }
}

/// @dev Minimal CREATE2 factory used to verify `DeployKedayaDepositHub.predictHubAddress`
///      against real EVM `CREATE2` execution inside `forge test`.
contract MockCreate2Factory {
    function deployHub(
        bytes32 deploySalt,
        address treasury_,
        address initialOwner_
    ) external returns (KedayaDepositHub) {
        return new KedayaDepositHub{salt: deploySalt}(treasury_, initialOwner_);
    }
}

/// @dev Mock hub returning `owner() == address(0)` to test `verifyDeployedHub` zero-owner guard.
contract MockZeroOwnerHub {
    address private immutable _treasury;

    constructor(address treasury_) {
        _treasury = treasury_;
    }

    function treasury() external view returns (address) {
        return _treasury;
    }

    function factory() external view returns (address) {
        return address(this);
    }

    function owner() external pure returns (address) {
        return address(0);
    }

    function paused() external pure returns (bool) {
        return false;
    }

    function initCodeHash() external pure returns (bytes32) {
        return bytes32(uint256(1));
    }
}

contract KedayaDepositHubTest {
    IVm private constant vm = IVm(address(uint160(uint256(keccak256("hevm cheat code")))));

    address private constant OWNER = address(0x1001);
    address private constant NEW_OWNER = address(0x1002);
    address private constant OPERATOR = address(0x2001);
    address private constant ATTACKER = address(0x9999);
    address private constant TREASURY = address(0xC01D);

    KedayaDepositHub private hub;
    MockStandardERC20 private usdc;
    MockVoidReturnUSDT private usdt;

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
    event Rescued(
        bytes32 indexed salt,
        address indexed from,
        address indexed token,
        address treasury,
        uint256 amount
    );

    function setUp() public {
        hub = new KedayaDepositHub(TREASURY, OWNER);
        usdc = new MockStandardERC20();
        usdt = new MockVoidReturnUSDT();

        vm.startPrank(OWNER);
        hub.setOperator(OPERATOR, true);
        hub.setTokenAllowed(address(usdc), true);
        hub.setTokenAllowed(address(usdt), true);
        vm.stopPrank();
    }

    // -------------------------------------------------------------------------
    // Minimal Self-Contained Assertions
    // -------------------------------------------------------------------------

    function assertEq(address a, address b) internal pure {
        require(a == b, "assertEq(address) failed");
    }

    function assertEq(uint256 a, uint256 b) internal pure {
        require(a == b, "assertEq(uint256) failed");
    }

    function assertEq(bytes32 a, bytes32 b) internal pure {
        require(a == b, "assertEq(bytes32) failed");
    }

    function assertEqBytes4(bytes4 a, bytes4 b) internal pure {
        require(a == b, "assertEqBytes4 failed");
    }

    function assertTrue(bool cond) internal pure {
        require(cond, "assertTrue failed");
    }

    function assertFalse(bool cond) internal pure {
        require(!cond, "assertFalse failed");
    }

    // -------------------------------------------------------------------------
    // 1. Constructor & Salt / CREATE2 Determinism (Matches Go CreateAddress2)
    // -------------------------------------------------------------------------

    function test_ConstructorRejectsZeroAddresses() public {
        vm.expectRevert(KedayaDepositHub.ZeroAddress.selector);
        new KedayaDepositHub(address(0), OWNER);

        vm.expectRevert(KedayaDepositHub.ZeroAddress.selector);
        new KedayaDepositHub(TREASURY, address(0));
    }

    function test_ViewGettersAndRejectDirectNativeToHub() public {
        assertEq(hub.TREASURY(), TREASURY);
        assertEq(hub.treasury(), TREASURY);
        assertEq(hub.factory(), address(hub));
        assertEq(hub.owner(), OWNER);
        assertFalse(hub.paused());
        assertTrue(hub.isOperator(OPERATOR));
        assertFalse(hub.isOperator(ATTACKER));
        assertTrue(hub.enforceTokenAllowlist());
        assertTrue(hub.initCodeHash() != bytes32(0));

        // Accidental direct native transfer to Hub must revert (no receive/fallback).
        vm.deal(ATTACKER, 1 ether);
        vm.prank(ATTACKER);
        (bool ok, ) = address(hub).call{value: 1 ether}("");
        assertFalse(ok);
    }

    function test_SaltDeterminismMatchesGoVectors() public view {
        // Vectors cross-checked with Go `crypto.Keccak256Hash([]byte("kedaya:deposit:v1:"), uint64_be)`.
        assertEq(
            hub.computeSalt(0),
            bytes32(0x5a72258768d4080f11fc611e6c4da5094a4648249450d2ac26f825ad28d70148)
        );
        assertEq(
            hub.computeSalt(1),
            bytes32(0x03cc62326e253eda6299ec5d47745834c180faf36ddc047679535b73d656109e)
        );
        assertEq(
            hub.computeSalt(42),
            bytes32(0xb226b80218a67e8c4bec98ab3ebb55d0bcbb1dbddd0267854d3d0ed3123fb9c6)
        );
        assertEq(
            hub.computeSalt(5566),
            bytes32(0x08b8cf88c2b3d6db5abb311899a401c0ab5480358dfc0adb7ccfd407ed931ba2)
        );
    }

    function test_CreateAddress2DeterminismMatchesDeployedReceiver() public {
        bytes32 salt = hub.computeSalt(42);
        address predicted = hub.predictDepositAddress(salt);

        // Formula identical to Go `crypto.CreateAddress2(hub, salt, initCodeHash.Bytes())`.
        bytes32 manualDigest = keccak256(
            abi.encodePacked(bytes1(0xff), address(hub), salt, hub.initCodeHash())
        );
        address manual = address(uint160(uint256(manualDigest)));
        assertEq(predicted, manual);
        assertEq(predicted.code.length, 0);

        usdc.mint(predicted, 500e6);
        vm.prank(OPERATOR);
        uint256 swept = hub.sweepERC20(salt, address(usdc));
        assertEq(swept, 500e6);
        assertTrue(predicted.code.length > 0);

        KedayaDepositReceiver receiver = KedayaDepositReceiver(payable(predicted));
        assertEq(receiver.HUB(), address(hub));
        assertEq(receiver.TREASURY(), TREASURY);
    }

    // -------------------------------------------------------------------------
    // 2. Counterfactual Deploy-and-Sweep, Void-Return USDT, Repeat & Zero Idempotency
    // -------------------------------------------------------------------------

    function test_VoidReturnUSDT_CounterfactualSweepAndRepeatDeposit() public {
        bytes32 salt = hub.computeSalt(1);
        address dep = hub.predictDepositAddress(salt);
        assertEq(dep.code.length, 0);

        // Zero-balance sweep must be a cheap no-op and MUST NOT deploy proxy.
        vm.prank(OPERATOR);
        uint256 zeroSwept = hub.sweepERC20(salt, address(usdt));
        assertEq(zeroSwept, 0);
        assertEq(dep.code.length, 0);

        // 1st deposit before deployment.
        usdt.mint(dep, 1_250e6);
        vm.expectEmit(true, true, true, true, address(hub));
        emit DepositSweptERC20(salt, dep, address(usdt), TREASURY, 1_250e6);
        vm.prank(OPERATOR);
        uint256 swept1 = hub.sweepERC20(salt, address(usdt));

        assertEq(swept1, 1_250e6);
        assertEq(usdt.balanceOf(dep), 0);
        assertEq(usdt.balanceOf(TREASURY), 1_250e6);
        assertTrue(dep.code.length > 0);

        // 2nd deposit after deployment reuses existing receiver cleanly.
        usdt.mint(dep, 750e6);
        vm.prank(OPERATOR);
        uint256 swept2 = hub.sweepERC20(salt, address(usdt));
        assertEq(swept2, 750e6);
        assertEq(usdt.balanceOf(dep), 0);
        assertEq(usdt.balanceOf(TREASURY), 2_000e6);

        // 3rd sweep on empty deployed receiver is idempotent no-op.
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(salt, address(usdt)), 0);
    }

    function test_ERC20EdgeCases_FalseNoOpFeeAndEOA() public {
        MockFalseReturnERC20 falseTok = new MockFalseReturnERC20();
        MockNoOpERC20 noopTok = new MockNoOpERC20();
        MockFeeERC20 feeTok = new MockFeeERC20();

        vm.startPrank(OWNER);
        hub.setTokenAllowed(address(falseTok), true);
        hub.setTokenAllowed(address(noopTok), true);
        hub.setTokenAllowed(address(feeTok), true);
        hub.setTokenAllowed(address(0xDEAD), true);
        vm.stopPrank();

        bytes32 salt = hub.computeSalt(7);
        address dep = hub.predictDepositAddress(salt);

        // EOA token rejected.
        vm.prank(OPERATOR);
        vm.expectRevert(
            abi.encodeWithSelector(KedayaDepositHub.TokenNotContract.selector, address(0xDEAD))
        );
        hub.sweepERC20(salt, address(0xDEAD));

        // Token returning false reverts.
        falseTok.mint(dep, 100);
        vm.prank(OPERATOR);
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositReceiver.TokenTransferFailed.selector,
                address(falseTok)
            )
        );
        hub.sweepERC20(salt, address(falseTok));

        // Token returning true without moving balances reverts.
        noopTok.mint(dep, 100);
        vm.prank(OPERATOR);
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositReceiver.TokenTransferFailed.selector,
                address(noopTok)
            )
        );
        hub.sweepERC20(salt, address(noopTok));

        // Fee-on-transfer reports exact received amount at TREASURY.
        feeTok.mint(dep, 1_000);
        vm.prank(OPERATOR);
        uint256 received = hub.sweepERC20(salt, address(feeTok));
        assertEq(received, 990);
        assertEq(feeTok.balanceOf(TREASURY), 990);
    }

    function test_NativeCounterfactualSweep_ContractTreasuryAnd2300GasRepeatDeposit() public {
        MockContractTreasury safeTreasury = new MockContractTreasury();
        KedayaDepositHub safeHub = new KedayaDepositHub(address(safeTreasury), OWNER);
        vm.prank(OWNER);
        safeHub.setOperator(OPERATOR, true);

        bytes32 salt = safeHub.computeSalt(9);
        address dep = safeHub.predictDepositAddress(salt);

        // Zero balance: no deploy.
        vm.prank(OPERATOR);
        assertEq(safeHub.sweepNative(salt), 0);
        assertEq(dep.code.length, 0);

        // 1st native deposit to counterfactual address.
        vm.deal(dep, 1.5 ether);
        vm.expectEmit(true, true, true, true, address(safeHub));
        emit DepositSweptNative(salt, dep, address(safeTreasury), 1.5 ether);
        vm.prank(OPERATOR);
        uint256 swept1 = safeHub.sweepNative(salt);

        assertEq(swept1, 1.5 ether);
        assertEq(dep.balance, 0);
        assertEq(address(safeTreasury).balance, 1.5 ether);
        assertEq(safeTreasury.receivedCount(), 1);
        assertTrue(dep.code.length > 0);

        // 2nd native deposit using 2,300-gas `.transfer()` to ALREADY-DEPLOYED receiver MUST succeed.
        StipendSender sender = new StipendSender();
        vm.deal(address(this), 0.5 ether);
        sender.sendWith2300Gas{value: 0.5 ether}(payable(dep));
        assertEq(dep.balance, 0.5 ether);

        vm.prank(OPERATOR);
        uint256 swept2 = safeHub.sweepNative(salt);
        assertEq(swept2, 0.5 ether);
        assertEq(address(safeTreasury).balance, 2.0 ether);
        assertEq(safeTreasury.receivedCount(), 2);
    }

    // -------------------------------------------------------------------------
    // 3. Access Control, Two-Step Ownership, Pause/Unpause, Cannot Redirect Funds
    // -------------------------------------------------------------------------

    function test_AccessControlAndDirectReceiverGuard() public {
        bytes32 salt = hub.computeSalt(10);
        address dep = hub.predictDepositAddress(salt);
        usdc.mint(dep, 100e6);

        // Non-operator (including attacker AND owner) cannot call sweep functions.
        vm.prank(ATTACKER);
        vm.expectRevert(KedayaDepositHub.OnlyOperator.selector);
        hub.sweepERC20(salt, address(usdc));

        vm.prank(OWNER);
        vm.expectRevert(KedayaDepositHub.OnlyOperator.selector);
        hub.sweepERC20(salt, address(usdc));

        vm.prank(ATTACKER);
        vm.expectRevert(KedayaDepositHub.OnlyOperator.selector);
        hub.sweepNative(salt);

        // Non-owner (including operator) cannot call admin or rescue functions.
        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositHub.OnlyOwner.selector);
        hub.setOperator(ATTACKER, true);

        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositHub.OnlyOwner.selector);
        hub.pause();

        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositHub.OnlyOwnerOrTreasury.selector);
        hub.rescueERC20(salt, address(usdc));

        // Direct self-call helpers cannot be called externally.
        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositHub.OnlySelf.selector);
        hub._execSweepERC20(salt, address(usdc));

        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositHub.OnlySelf.selector);
        hub._execSweepNative(salt);

        // Deploy receiver via valid sweep, then verify nobody can call receiver directly.
        vm.prank(OPERATOR);
        hub.sweepERC20(salt, address(usdc));

        KedayaDepositReceiver receiver = KedayaDepositReceiver(payable(dep));
        vm.prank(ATTACKER);
        vm.expectRevert(KedayaDepositReceiver.OnlyHub.selector);
        receiver.flushERC20(address(usdc));

        vm.prank(OWNER);
        vm.expectRevert(KedayaDepositReceiver.OnlyHub.selector);
        receiver.flushNative();

        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositReceiver.OnlyHub.selector);
        receiver.flushNative();
    }

    function test_TwoStepOwnershipTransferAndTreasuryImmutability() public {
        vm.prank(OWNER);
        vm.expectRevert(KedayaDepositHub.ZeroAddress.selector);
        hub.transferOwnership(address(0));

        vm.prank(OWNER);
        hub.transferOwnership(NEW_OWNER);
        assertEq(hub.owner(), OWNER);
        assertEq(hub.pendingOwner(), NEW_OWNER);

        vm.prank(ATTACKER);
        vm.expectRevert(KedayaDepositHub.NotPendingOwner.selector);
        hub.acceptOwnership();

        vm.prank(NEW_OWNER);
        hub.acceptOwnership();
        assertEq(hub.owner(), NEW_OWNER);
        assertEq(hub.pendingOwner(), address(0));
        assertEq(hub.treasury(), TREASURY);

        // Previous owner can no longer administer hub.
        vm.prank(OWNER);
        vm.expectRevert(KedayaDepositHub.OnlyOwner.selector);
        hub.pause();

        // Even the new owner can only rescue/sweep strictly to immutable TREASURY.
        bytes32 salt = hub.computeSalt(11);
        address dep = hub.predictDepositAddress(salt);
        usdc.mint(dep, 400e6);
        vm.prank(NEW_OWNER);
        uint256 rescued = hub.rescueERC20(salt, address(usdc));
        assertEq(rescued, 400e6);
        assertEq(usdc.balanceOf(TREASURY), 400e6);
        assertEq(usdc.balanceOf(NEW_OWNER), 0);
    }

    function test_PauseBlocksOperatorButAllowsOwnerRescueToTreasury() public {
        bytes32 salt = hub.computeSalt(20);
        address dep = hub.predictDepositAddress(salt);
        usdc.mint(dep, 300e6);
        vm.deal(dep, 0.25 ether);

        vm.prank(OWNER);
        vm.expectRevert(KedayaDepositHub.NotPaused.selector);
        hub.unpause();

        vm.prank(OWNER);
        hub.pause();
        assertTrue(hub.paused());

        vm.prank(OWNER);
        vm.expectRevert(KedayaDepositHub.AlreadyPaused.selector);
        hub.pause();

        // Operator sweeps blocked while paused.
        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositHub.ContractPaused.selector);
        hub.sweepERC20(salt, address(usdc));

        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositHub.ContractPaused.selector);
        hub.sweepNative(salt);

        // Owner emergency rescues still work while paused and go strictly to TREASURY.
        vm.prank(OWNER);
        assertEq(hub.rescueERC20(salt, address(usdc)), 300e6);
        assertEq(usdc.balanceOf(TREASURY), 300e6);
        assertEq(usdc.balanceOf(OWNER), 0);

        vm.prank(OWNER);
        assertEq(hub.rescueNative(salt), 0.25 ether);
        assertEq(TREASURY.balance, 0.25 ether);
        assertEq(OWNER.balance, 0);

        // Unpause restores operator sweeps.
        vm.prank(OWNER);
        hub.unpause();
        assertFalse(hub.paused());

        usdc.mint(dep, 50e6);
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(salt, address(usdc)), 50e6);
        assertEq(usdc.balanceOf(TREASURY), 350e6);
    }

    // -------------------------------------------------------------------------
    // 4. Token Allowlist & Rescue Wrong ERC-20 / Native Strictly to TREASURY
    // -------------------------------------------------------------------------

    function test_AllowlistBlocksJunkTokensAndRescueSendsWrongTokenToTreasury() public {
        MockStandardERC20 wrongToken = new MockStandardERC20();
        bytes32 salt = hub.computeSalt(30);
        address dep = hub.predictDepositAddress(salt);
        wrongToken.mint(dep, 999e18);

        // Operator blocked by allowlist.
        vm.prank(OPERATOR);
        vm.expectRevert(
            abi.encodeWithSelector(KedayaDepositHub.TokenNotAllowed.selector, address(wrongToken))
        );
        hub.sweepERC20(salt, address(wrongToken));

        // Owner rescues unlisted token strictly to TREASURY.
        vm.expectEmit(true, true, true, true, address(hub));
        emit Rescued(salt, dep, address(wrongToken), TREASURY, 999e18);
        vm.prank(OWNER);
        uint256 rescued = hub.rescueERC20(salt, address(wrongToken));
        assertEq(rescued, 999e18);
        assertEq(wrongToken.balanceOf(TREASURY), 999e18);
        assertEq(wrongToken.balanceOf(OWNER), 0);

        // Disabling allowlist lets operator sweep any ERC-20 (still strictly to TREASURY).
        vm.prank(OWNER);
        hub.setEnforceTokenAllowlist(false);
        wrongToken.mint(dep, 111e18);
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(salt, address(wrongToken)), 111e18);
        assertEq(wrongToken.balanceOf(TREASURY), 1_110e18);
    }

    function test_RescueHubAccidentalERC20AndForcedNativeStrictlyToTreasury() public {
        MockVoidReturnUSDT stray = new MockVoidReturnUSDT();
        stray.mint(address(hub), 777e6);
        vm.deal(address(hub), 0.3 ether);

        vm.prank(OWNER);
        uint256 rescuedTok = hub.rescueHubERC20(address(stray));
        assertEq(rescuedTok, 777e6);
        assertEq(stray.balanceOf(TREASURY), 777e6);
        assertEq(stray.balanceOf(OWNER), 0);

        vm.prank(OWNER);
        uint256 rescuedNative = hub.rescueHubNative();
        assertEq(rescuedNative, 0.3 ether);
        assertEq(TREASURY.balance, 0.3 ether);
        assertEq(OWNER.balance, 0);
    }

    // -------------------------------------------------------------------------
    // 5. Reentrancy Protection (ERC-20 Callback & Native Treasury Callback)
    // -------------------------------------------------------------------------

    function test_ReentrancyBlockedDuringERC20Sweep() public {
        MockReentrantERC20 evil = new MockReentrantERC20();
        bytes32 salt = hub.computeSalt(40);
        address dep = hub.predictDepositAddress(salt);
        evil.configure(hub, salt);
        evil.mint(dep, 500);

        // Worst-case stress test: even if evil token were ALSO an operator, nonReentrant blocks it.
        vm.startPrank(OWNER);
        hub.setTokenAllowed(address(evil), true);
        hub.setOperator(address(evil), true);
        vm.stopPrank();

        vm.prank(OPERATOR);
        uint256 swept = hub.sweepERC20(salt, address(evil));
        assertEq(swept, 500);
        assertTrue(evil.attempted());
        assertFalse(evil.reenterSucceeded());
        assertTrue(evil.reenterReturnData().length >= 4);
        assertEqBytes4(bytes4(evil.reenterReturnData()), KedayaDepositHub.Reentrancy.selector);
        assertEq(evil.balanceOf(TREASURY), 500);
    }

    function test_ReentrancyBlockedDuringNativeSweep() public {
        MockContractTreasury evilTreasury = new MockContractTreasury();
        KedayaDepositHub rHub = new KedayaDepositHub(address(evilTreasury), OWNER);

        bytes32 salt = rHub.computeSalt(41);
        address dep = rHub.predictDepositAddress(salt);
        vm.deal(dep, 1 ether);

        // Worst-case stress test: even if contract treasury were ALSO an operator, nonReentrant blocks it.
        vm.startPrank(OWNER);
        rHub.setOperator(OPERATOR, true);
        rHub.setOperator(address(evilTreasury), true);
        vm.stopPrank();

        evilTreasury.configureReentrancy(rHub, salt);

        vm.prank(OPERATOR);
        uint256 swept = rHub.sweepNative(salt);
        assertEq(swept, 1 ether);
        assertFalse(evilTreasury.reenterSucceeded());
        assertTrue(evilTreasury.reenterReturnData().length >= 4);
        assertEqBytes4(bytes4(evilTreasury.reenterReturnData()), KedayaDepositHub.Reentrancy.selector);
        assertEq(address(evilTreasury).balance, 1 ether);
    }

    // -------------------------------------------------------------------------
    // 6. Batch Partial-Zero & Per-Item Revert Isolation
    // -------------------------------------------------------------------------

    function test_SweepERC20Batch_PartialZeroAndRevertIsolation() public {
        MockRevertingERC20 brokenTok = new MockRevertingERC20();
        vm.prank(OWNER);
        hub.setTokenAllowed(address(brokenTok), true);

        bytes32[] memory salts = new bytes32[](4);
        address[] memory tokens = new address[](4);

        salts[0] = hub.computeSalt(100); // valid standard ERC-20
        salts[1] = hub.computeSalt(101); // zero balance -> no deploy, no failure
        salts[2] = hub.computeSalt(102); // reverting token -> isolated failure
        salts[3] = hub.computeSalt(103); // valid void-return USDT

        tokens[0] = address(usdc);
        tokens[1] = address(usdc);
        tokens[2] = address(brokenTok);
        tokens[3] = address(usdt);

        address dep0 = hub.predictDepositAddress(salts[0]);
        address dep3 = hub.predictDepositAddress(salts[3]);
        usdc.mint(dep0, 100e6);
        brokenTok.mint(hub.predictDepositAddress(salts[2]), 200e6);
        usdt.mint(dep3, 300e6);

        // Length mismatch reverts cleanly.
        bytes32[] memory shortSalts = new bytes32[](1);
        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositHub.ArrayLengthMismatch.selector);
        hub.sweepERC20Batch(shortSalts, tokens);

        vm.expectEmit(true, true, true, true, address(hub));
        emit DepositSweptERC20(salts[0], dep0, address(usdc), TREASURY, 100e6);
        vm.expectEmit(true, true, false, false, address(hub));
        emit BatchSweepFailed(salts[2], address(brokenTok), "");
        vm.expectEmit(true, true, true, true, address(hub));
        emit DepositSweptERC20(salts[3], dep3, address(usdt), TREASURY, 300e6);

        vm.prank(OPERATOR);
        uint256[] memory amounts = hub.sweepERC20Batch(salts, tokens);

        assertEq(amounts.length, 4);
        assertEq(amounts[0], 100e6);
        assertEq(amounts[1], 0);
        assertEq(amounts[2], 0);
        assertEq(amounts[3], 300e6);

        // Zero-balance item (1) and reverted item (2) must remain undeployed.
        assertTrue(hub.predictDepositAddress(salts[0]).code.length > 0);
        assertEq(hub.predictDepositAddress(salts[1]).code.length, 0);
        assertEq(hub.predictDepositAddress(salts[2]).code.length, 0);
        assertTrue(hub.predictDepositAddress(salts[3]).code.length > 0);

        assertEq(usdc.balanceOf(TREASURY), 100e6);
        assertEq(usdt.balanceOf(TREASURY), 300e6);
    }

    function test_SweepNativeBatch_PartialZeroAndRevertIsolation() public {
        MockContractTreasury toggleTreasury = new MockContractTreasury();
        KedayaDepositHub bHub = new KedayaDepositHub(address(toggleTreasury), OWNER);
        vm.prank(OWNER);
        bHub.setOperator(OPERATOR, true);

        bytes32[] memory salts = new bytes32[](4);
        salts[0] = bHub.computeSalt(200); // 1 ether -> succeeds
        salts[1] = bHub.computeSalt(201); // 0 ether -> skipped without deploying
        salts[2] = bHub.computeSalt(202); // 2 ether -> treasury rejects dep2, isolated
        salts[3] = bHub.computeSalt(203); // 3 ether -> succeeds

        address dep0 = bHub.predictDepositAddress(salts[0]);
        address dep2 = bHub.predictDepositAddress(salts[2]);
        address dep3 = bHub.predictDepositAddress(salts[3]);

        // Stateless predicate: rejects only transfers from dep2 even after EVM rollback.
        toggleTreasury.setRejectSender(dep2);

        vm.deal(dep0, 1 ether);
        vm.deal(dep2, 2 ether);
        vm.deal(dep3, 3 ether);

        vm.expectEmit(true, true, true, true, address(bHub));
        emit DepositSweptNative(salts[0], dep0, address(toggleTreasury), 1 ether);
        vm.expectEmit(true, true, false, false, address(bHub));
        emit BatchSweepFailed(salts[2], address(0), "");
        vm.expectEmit(true, true, true, true, address(bHub));
        emit DepositSweptNative(salts[3], dep3, address(toggleTreasury), 3 ether);

        vm.prank(OPERATOR);
        uint256[] memory amounts = bHub.sweepNativeBatch(salts);

        assertEq(amounts.length, 4);
        assertEq(amounts[0], 1 ether);
        assertEq(amounts[1], 0);
        assertEq(amounts[2], 0);
        assertEq(amounts[3], 3 ether);

        assertTrue(dep0.code.length > 0);
        assertEq(bHub.predictDepositAddress(salts[1]).code.length, 0);
        assertEq(dep2.code.length, 0);
        assertEq(dep2.balance, 2 ether);
        assertTrue(dep3.code.length > 0);
        assertEq(address(toggleTreasury).balance, 4 ether);
    }

    // -------------------------------------------------------------------------
    // 7. TREASURY Co-Rescue (Zero Privilege Escalation) & Selector Parity
    // -------------------------------------------------------------------------

    function test_TreasuryCanRescueAllFourFunctionsWhenOwnerDiffersIncludingWhilePaused() public {
        assertTrue(OWNER != TREASURY);

        MockStandardERC20 wrongToken = new MockStandardERC20();
        MockVoidReturnUSDT strayHubUsdt = new MockVoidReturnUSDT();

        bytes32 saltUnpaused = hub.computeSalt(300);
        address depUnpaused = hub.predictDepositAddress(saltUnpaused);
        wrongToken.mint(depUnpaused, 123e18);
        vm.deal(depUnpaused, 0.4 ether);
        strayHubUsdt.mint(address(hub), 456e6);
        vm.deal(address(hub), 0.15 ether);

        // Unpaused: TREASURY calls all 4 rescue functions directly.
        vm.expectEmit(true, true, true, true, address(hub));
        emit Rescued(saltUnpaused, depUnpaused, address(wrongToken), TREASURY, 123e18);
        vm.prank(TREASURY);
        assertEq(hub.rescueERC20(saltUnpaused, address(wrongToken)), 123e18);
        assertEq(wrongToken.balanceOf(TREASURY), 123e18);
        assertEq(wrongToken.balanceOf(OWNER), 0);

        vm.expectEmit(true, true, true, true, address(hub));
        emit Rescued(saltUnpaused, depUnpaused, address(0), TREASURY, 0.4 ether);
        vm.prank(TREASURY);
        assertEq(hub.rescueNative(saltUnpaused), 0.4 ether);
        assertEq(TREASURY.balance, 0.4 ether);

        vm.expectEmit(true, true, true, true, address(hub));
        emit Rescued(bytes32(0), address(hub), address(strayHubUsdt), TREASURY, 456e6);
        vm.prank(TREASURY);
        assertEq(hub.rescueHubERC20(address(strayHubUsdt)), 456e6);
        assertEq(strayHubUsdt.balanceOf(TREASURY), 456e6);

        vm.expectEmit(true, true, true, true, address(hub));
        emit Rescued(bytes32(0), address(hub), address(0), TREASURY, 0.15 ether);
        vm.prank(TREASURY);
        assertEq(hub.rescueHubNative(), 0.15 ether);
        assertEq(TREASURY.balance, 0.55 ether);

        // Owner pauses hub (simulating lost/compromised owner DoS).
        vm.prank(OWNER);
        hub.pause();
        assertTrue(hub.paused());

        // Paused: TREASURY STILL rescues all 4 paths strictly to itself.
        bytes32 saltPaused = hub.computeSalt(301);
        address depPaused = hub.predictDepositAddress(saltPaused);
        wrongToken.mint(depPaused, 77e18);
        vm.deal(depPaused, 0.25 ether);
        strayHubUsdt.mint(address(hub), 88e6);
        vm.deal(address(hub), 0.2 ether);

        vm.prank(TREASURY);
        assertEq(hub.rescueERC20(saltPaused, address(wrongToken)), 77e18);
        assertEq(wrongToken.balanceOf(TREASURY), 200e18);

        vm.prank(TREASURY);
        assertEq(hub.rescueNative(saltPaused), 0.25 ether);
        assertEq(TREASURY.balance, 0.8 ether);

        vm.prank(TREASURY);
        assertEq(hub.rescueHubERC20(address(strayHubUsdt)), 88e6);
        assertEq(strayHubUsdt.balanceOf(TREASURY), 544e6);

        vm.prank(TREASURY);
        assertEq(hub.rescueHubNative(), 0.2 ether);
        assertEq(TREASURY.balance, 1.0 ether);
        assertEq(OWNER.balance, 0);
    }

    function test_TreasuryHasZeroPrivilegeEscalationWhenOwnerDiffers() public {
        assertTrue(OWNER != TREASURY);
        bytes32 salt = hub.computeSalt(302);

        // TREASURY cannot call any onlyOwner admin function.
        vm.prank(TREASURY);
        vm.expectRevert(KedayaDepositHub.OnlyOwner.selector);
        hub.setOperator(ATTACKER, true);

        vm.prank(TREASURY);
        vm.expectRevert(KedayaDepositHub.OnlyOwner.selector);
        hub.setTokenAllowed(address(usdc), false);

        vm.prank(TREASURY);
        vm.expectRevert(KedayaDepositHub.OnlyOwner.selector);
        hub.setEnforceTokenAllowlist(false);

        vm.prank(TREASURY);
        vm.expectRevert(KedayaDepositHub.OnlyOwner.selector);
        hub.pause();

        vm.prank(OWNER);
        hub.pause();

        vm.prank(TREASURY);
        vm.expectRevert(KedayaDepositHub.OnlyOwner.selector);
        hub.unpause();

        vm.prank(TREASURY);
        vm.expectRevert(KedayaDepositHub.OnlyOwner.selector);
        hub.transferOwnership(TREASURY);

        vm.prank(OWNER);
        hub.unpause();

        // TREASURY is not implicitly an operator.
        vm.prank(TREASURY);
        vm.expectRevert(KedayaDepositHub.OnlyOperator.selector);
        hub.sweepERC20(salt, address(usdc));

        vm.prank(TREASURY);
        vm.expectRevert(KedayaDepositHub.OnlyOperator.selector);
        hub.sweepNative(salt);

        bytes32[] memory salts = new bytes32[](1);
        address[] memory tokens = new address[](1);
        salts[0] = salt;
        tokens[0] = address(usdc);

        vm.prank(TREASURY);
        vm.expectRevert(KedayaDepositHub.OnlyOperator.selector);
        hub.sweepERC20Batch(salts, tokens);

        vm.prank(TREASURY);
        vm.expectRevert(KedayaDepositHub.OnlyOperator.selector);
        hub.sweepNativeBatch(salts);
    }

    function test_UnauthorizedAndOperatorRevertWithOnlyOwnerOrTreasuryOnAllFourRescues() public {
        bytes32 salt = hub.computeSalt(303);
        address dep = hub.predictDepositAddress(salt);
        usdc.mint(dep, 50e6);
        vm.deal(dep, 0.1 ether);
        usdc.mint(address(hub), 25e6);
        vm.deal(address(hub), 0.1 ether);

        // Attacker reverts on all 4 rescues.
        vm.prank(ATTACKER);
        vm.expectRevert(KedayaDepositHub.OnlyOwnerOrTreasury.selector);
        hub.rescueERC20(salt, address(usdc));

        vm.prank(ATTACKER);
        vm.expectRevert(KedayaDepositHub.OnlyOwnerOrTreasury.selector);
        hub.rescueNative(salt);

        vm.prank(ATTACKER);
        vm.expectRevert(KedayaDepositHub.OnlyOwnerOrTreasury.selector);
        hub.rescueHubERC20(address(usdc));

        vm.prank(ATTACKER);
        vm.expectRevert(KedayaDepositHub.OnlyOwnerOrTreasury.selector);
        hub.rescueHubNative();

        // Operator reverts on all 4 rescues.
        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositHub.OnlyOwnerOrTreasury.selector);
        hub.rescueERC20(salt, address(usdc));

        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositHub.OnlyOwnerOrTreasury.selector);
        hub.rescueNative(salt);

        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositHub.OnlyOwnerOrTreasury.selector);
        hub.rescueHubERC20(address(usdc));

        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositHub.OnlyOwnerOrTreasury.selector);
        hub.rescueHubNative();

        // Previous owner after ownership transfer also reverts on all 4 rescues.
        vm.prank(OWNER);
        hub.transferOwnership(NEW_OWNER);
        vm.prank(NEW_OWNER);
        hub.acceptOwnership();

        vm.prank(OWNER);
        vm.expectRevert(KedayaDepositHub.OnlyOwnerOrTreasury.selector);
        hub.rescueERC20(salt, address(usdc));

        vm.prank(OWNER);
        vm.expectRevert(KedayaDepositHub.OnlyOwnerOrTreasury.selector);
        hub.rescueNative(salt);

        vm.prank(OWNER);
        vm.expectRevert(KedayaDepositHub.OnlyOwnerOrTreasury.selector);
        hub.rescueHubERC20(address(usdc));

        vm.prank(OWNER);
        vm.expectRevert(KedayaDepositHub.OnlyOwnerOrTreasury.selector);
        hub.rescueHubNative();
    }

    function test_FunctionSelectorsAndSmokeSaltParity() public view {
        // Owner/pendingOwner getters and rescue selectors must remain stable.
        assertEqBytes4(hub.owner.selector, bytes4(0x8da5cb5b));
        assertEqBytes4(hub.pendingOwner.selector, bytes4(0xe30c3978));
        assertEqBytes4(hub.rescueERC20.selector, bytes4(0xf68e84eb));
        assertEqBytes4(hub.rescueNative.selector, bytes4(0x77abb54b));
        assertEqBytes4(hub.rescueHubERC20.selector, bytes4(0xa9a51eff));
        assertEqBytes4(hub.rescueHubNative.selector, bytes4(0x1d465fd6));
        assertEqBytes4(KedayaDepositHub.OnlyOwnerOrTreasury.selector, bytes4(0x8ec00133));

        // Documented independent smoke-test salt vector.
        assertEq(
            keccak256("kedaya:deposit:smoke-test:v1"),
            bytes32(0x057df9eaa017406ef9018813e3068dd4f77ae79190a1269eee3cb6911ebfb4ba)
        );
    }

    // -------------------------------------------------------------------------
    // 8. DeployKedayaDepositHub Determinism & Post-Deploy Verification Invariants
    // -------------------------------------------------------------------------

    function test_DeployScript_PredictHubAddressMatchesCreate2AndInputs() public {
        DeployKedayaDepositHub deployScript = new DeployKedayaDepositHub();
        MockCreate2Factory factory = new MockCreate2Factory();
        bytes32 deploySalt = deployScript.DEFAULT_DEPLOY_SALT();

        address predicted = deployScript.predictHubAddress(
            TREASURY,
            OWNER,
            deploySalt,
            address(factory)
        );

        // Actual CREATE2 deployment matches prediction byte-for-byte.
        KedayaDepositHub deployed = factory.deployHub(deploySalt, TREASURY, OWNER);
        assertEq(address(deployed), predicted);
        assertEq(deployed.treasury(), TREASURY);
        assertEq(deployed.owner(), OWNER);
        assertTrue(deployed.enforceTokenAllowlist());

        // Prediction is independent of caller/broadcaster, but sensitive to every input parameter.
        vm.prank(ATTACKER);
        assertEq(
            deployScript.predictHubAddress(TREASURY, OWNER, deploySalt, address(factory)),
            predicted
        );
        assertTrue(
            deployScript.predictHubAddress(NEW_OWNER, OWNER, deploySalt, address(factory)) !=
                predicted
        );
        assertTrue(
            deployScript.predictHubAddress(TREASURY, NEW_OWNER, deploySalt, address(factory)) !=
                predicted
        );
        assertTrue(
            deployScript.predictHubAddress(
                TREASURY,
                OWNER,
                keccak256("other-salt"),
                address(factory)
            ) != predicted
        );
        assertTrue(
            deployScript.predictHubAddress(
                TREASURY,
                OWNER,
                deploySalt,
                deployScript.DEFAULT_CREATE2_DEPLOYER()
            ) != predicted
        );
    }

    function test_DeployScript_CheckExpectedHubAddressFailsClosedOnMismatch() public {
        DeployKedayaDepositHub deployScript = new DeployKedayaDepositHub();
        address predicted = deployScript.predictHubAddress(
            TREASURY,
            OWNER,
            deployScript.DEFAULT_DEPLOY_SALT(),
            deployScript.DEFAULT_CREATE2_DEPLOYER()
        );

        // Unset (address(0)) or exact match succeeds.
        deployScript.checkExpectedHubAddress(predicted, address(0));
        deployScript.checkExpectedHubAddress(predicted, predicted);

        // Non-zero mismatch fails closed before broadcast.
        vm.expectRevert(
            abi.encodeWithSelector(
                DeployKedayaDepositHub.HubVerificationFailed.selector,
                "predicted hub does not match EXPECTED_HUB_ADDRESS"
            )
        );
        deployScript.checkExpectedHubAddress(predicted, ATTACKER);
    }

    function test_DeployScript_VerifyDeployedHubFreshAndOwnerTransferredRerun() public {
        DeployKedayaDepositHub deployScript = new DeployKedayaDepositHub();
        MockCreate2Factory factory = new MockCreate2Factory();
        bytes32 deploySalt = deployScript.DEFAULT_DEPLOY_SALT();

        address expectedHub = deployScript.predictHubAddress(
            TREASURY,
            OWNER,
            deploySalt,
            address(factory)
        );
        KedayaDepositHub deployed = factory.deployHub(deploySalt, TREASURY, OWNER);

        // Fresh deploy with no optional operator/token passes and returns receiver initCodeHash.
        bytes32 initHash = deployScript.verifyDeployedHub(
            DeployKedayaDepositHub.VerifyParams({
                hub: address(deployed),
                expectedHub: expectedHub,
                treasury: TREASURY,
                initialOwner: OWNER,
                initialOperator: address(0),
                initialAllowedToken: address(0),
                existedBefore: false
            })
        );
        assertEq(initHash, deployed.initCodeHash());
        assertTrue(initHash != bytes32(0));

        // Fresh deploy with unconfigured operator or token fails closed.
        vm.expectRevert(
            abi.encodeWithSelector(
                DeployKedayaDepositHub.HubVerificationFailed.selector,
                "initial operator not enabled"
            )
        );
        deployScript.verifyDeployedHub(
            DeployKedayaDepositHub.VerifyParams({
                hub: address(deployed),
                expectedHub: expectedHub,
                treasury: TREASURY,
                initialOwner: OWNER,
                initialOperator: OPERATOR,
                initialAllowedToken: address(0),
                existedBefore: false
            })
        );

        vm.expectRevert(
            abi.encodeWithSelector(
                DeployKedayaDepositHub.HubVerificationFailed.selector,
                "initial allowed token not enabled"
            )
        );
        deployScript.verifyDeployedHub(
            DeployKedayaDepositHub.VerifyParams({
                hub: address(deployed),
                expectedHub: expectedHub,
                treasury: TREASURY,
                initialOwner: OWNER,
                initialOperator: address(0),
                initialAllowedToken: address(usdc),
                existedBefore: false
            })
        );

        // Enable operator and token -> fresh deploy verification succeeds.
        vm.startPrank(OWNER);
        deployed.setOperator(OPERATOR, true);
        deployed.setTokenAllowed(address(usdc), true);
        vm.stopPrank();

        assertEq(
            deployScript.verifyDeployedHub(
                DeployKedayaDepositHub.VerifyParams({
                    hub: address(deployed),
                    expectedHub: expectedHub,
                    treasury: TREASURY,
                    initialOwner: OWNER,
                    initialOperator: OPERATOR,
                    initialAllowedToken: address(usdc),
                    existedBefore: false
                })
            ),
            initHash
        );

        // Fresh deploy requires enforceTokenAllowlist() == true.
        vm.prank(OWNER);
        deployed.setEnforceTokenAllowlist(false);

        vm.expectRevert(
            abi.encodeWithSelector(
                DeployKedayaDepositHub.HubVerificationFailed.selector,
                "token allowlist not enforced"
            )
        );
        deployScript.verifyDeployedHub(
            DeployKedayaDepositHub.VerifyParams({
                hub: address(deployed),
                expectedHub: expectedHub,
                treasury: TREASURY,
                initialOwner: OWNER,
                initialOperator: OPERATOR,
                initialAllowedToken: address(usdc),
                existedBefore: false
            })
        );

        // Restore allowlist enforcement and transfer ownership away from INITIAL_OWNER.
        vm.startPrank(OWNER);
        deployed.setEnforceTokenAllowlist(true);
        deployed.transferOwnership(NEW_OWNER);
        vm.stopPrank();
        vm.prank(NEW_OWNER);
        deployed.acceptOwnership();
        assertEq(deployed.owner(), NEW_OWNER);

        // Fresh-deploy mode rejects owner != initialOwner.
        vm.expectRevert(
            abi.encodeWithSelector(
                DeployKedayaDepositHub.HubVerificationFailed.selector,
                "owner mismatch"
            )
        );
        deployScript.verifyDeployedHub(
            DeployKedayaDepositHub.VerifyParams({
                hub: address(deployed),
                expectedHub: expectedHub,
                treasury: TREASURY,
                initialOwner: OWNER,
                initialOperator: OPERATOR,
                initialAllowedToken: address(usdc),
                existedBefore: false
            })
        );

        // Re-run mode (existedBefore == true) succeeds even after owner transferred to NEW_OWNER.
        assertEq(
            deployScript.verifyDeployedHub(
                DeployKedayaDepositHub.VerifyParams({
                    hub: address(deployed),
                    expectedHub: expectedHub,
                    treasury: TREASURY,
                    initialOwner: OWNER,
                    initialOperator: OPERATOR,
                    initialAllowedToken: address(usdc),
                    existedBefore: true
                })
            ),
            initHash
        );

        // Paused hub fails closed in both modes.
        vm.prank(NEW_OWNER);
        deployed.pause();
        vm.expectRevert(
            abi.encodeWithSelector(
                DeployKedayaDepositHub.HubVerificationFailed.selector,
                "hub paused"
            )
        );
        deployScript.verifyDeployedHub(
            DeployKedayaDepositHub.VerifyParams({
                hub: address(deployed),
                expectedHub: expectedHub,
                treasury: TREASURY,
                initialOwner: OWNER,
                initialOperator: OPERATOR,
                initialAllowedToken: address(usdc),
                existedBefore: true
            })
        );

        // Hub address mismatch and treasury mismatch fail closed.
        vm.prank(NEW_OWNER);
        deployed.unpause();
        vm.expectRevert(
            abi.encodeWithSelector(
                DeployKedayaDepositHub.HubVerificationFailed.selector,
                "hub address mismatch"
            )
        );
        deployScript.verifyDeployedHub(
            DeployKedayaDepositHub.VerifyParams({
                hub: address(deployed),
                expectedHub: ATTACKER,
                treasury: TREASURY,
                initialOwner: OWNER,
                initialOperator: address(0),
                initialAllowedToken: address(0),
                existedBefore: true
            })
        );

        vm.expectRevert(
            abi.encodeWithSelector(
                DeployKedayaDepositHub.HubVerificationFailed.selector,
                "treasury mismatch"
            )
        );
        deployScript.verifyDeployedHub(
            DeployKedayaDepositHub.VerifyParams({
                hub: address(deployed),
                expectedHub: expectedHub,
                treasury: ATTACKER,
                initialOwner: OWNER,
                initialOperator: address(0),
                initialAllowedToken: address(0),
                existedBefore: true
            })
        );

        // Existing hub with zero owner fails closed.
        MockZeroOwnerHub zeroOwnerHub = new MockZeroOwnerHub(TREASURY);
        vm.expectRevert(
            abi.encodeWithSelector(
                DeployKedayaDepositHub.HubVerificationFailed.selector,
                "zero owner"
            )
        );
        deployScript.verifyDeployedHub(
            DeployKedayaDepositHub.VerifyParams({
                hub: address(zeroOwnerHub),
                expectedHub: address(zeroOwnerHub),
                treasury: TREASURY,
                initialOwner: OWNER,
                initialOperator: address(0),
                initialAllowedToken: address(0),
                existedBefore: true
            })
        );
    }
}
