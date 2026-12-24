// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

import {KedayaDepositReceiverV2, IKedayaTreasurySource} from "../src/KedayaDepositReceiverV2.sol";
import {KedayaDepositHubProxy, IKedayaUUPS} from "../src/KedayaDepositHubProxy.sol";
import {KedayaDepositHubV2} from "../src/KedayaDepositHubV2.sol";

/// @notice Minimal Foundry VM cheatcode interface (zero external submodules).
interface IVmAdv {
    function prank(address msgSender) external;
    function startPrank(address msgSender) external;
    function stopPrank() external;
    function deal(address account, uint256 newBalance) external;
    function warp(uint256 newTimestamp) external;
    function load(address target, bytes32 slot) external view returns (bytes32);
    function expectRevert(bytes4 revertData) external;
    function expectRevert(bytes calldata revertData) external;
}

// =============================================================================
// Adversarial Mocks
// =============================================================================

contract AdvStandardERC20 {
    mapping(address => uint256) public balanceOf;

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
    }

    function transfer(address to, uint256 amount) external returns (bool) {
        require(balanceOf[msg.sender] >= amount, "insufficient");
        balanceOf[msg.sender] -= amount;
        balanceOf[to] += amount;
        return true;
    }
}

contract AdvVoidUSDT {
    mapping(address => uint256) public balanceOf;

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
    }

    function transfer(address to, uint256 amount) external {
        require(balanceOf[msg.sender] >= amount, "insufficient");
        balanceOf[msg.sender] -= amount;
        balanceOf[to] += amount;
    }
}

contract AdvFalseReturnERC20 {
    mapping(address => uint256) public balanceOf;

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
    }

    function transfer(address, uint256) external pure returns (bool) {
        return false;
    }
}

contract AdvNoOpERC20 {
    mapping(address => uint256) public balanceOf;

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
    }

    function transfer(address, uint256) external pure returns (bool) {
        return true;
    }
}

/// @dev 100%-fee ERC-20 that debits sender but credits 0 to treasury (delta == 0).
contract Adv100PctFeeERC20 {
    mapping(address => uint256) public balanceOf;

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
    }

    function transfer(address, uint256 amount) external returns (bool) {
        require(balanceOf[msg.sender] >= amount, "insufficient");
        balanceOf[msg.sender] -= amount;
        return true;
    }
}

/// @dev 1%-fee ERC-20 to verify exact received delta accounting.
contract Adv1PctFeeERC20 {
    mapping(address => uint256) public balanceOf;

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
    }

    function transfer(address to, uint256 amount) external returns (bool) {
        require(balanceOf[msg.sender] >= amount, "insufficient");
        uint256 net = amount - (amount / 100);
        balanceOf[msg.sender] -= amount;
        balanceOf[to] += net;
        return true;
    }
}

/// @dev Malicious ERC-20 that attempts arbitrary reentrancy calldata back into Hub during transfer.
contract AdvReentrantERC20 {
    mapping(address => uint256) public balanceOf;
    address public targetHub;
    bytes public attackCalldata;
    bool public armed;
    bool public attempted;
    bool public reenterSucceeded;
    bytes public reenterReturnData;

    function arm(address hub_, bytes calldata calldata_) external {
        targetHub = hub_;
        attackCalldata = calldata_;
        armed = true;
        attempted = false;
        reenterSucceeded = false;
        reenterReturnData = "";
    }

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
    }

    function transfer(address to, uint256 amount) external returns (bool) {
        require(balanceOf[msg.sender] >= amount, "insufficient");
        balanceOf[msg.sender] -= amount;
        balanceOf[to] += amount;

        if (armed) {
            armed = false;
            attempted = true;
            (reenterSucceeded, reenterReturnData) = targetHub.call(attackCalldata);
        }
        return true;
    }
}

/// @dev Malicious contract treasury that tries arbitrary reentrancy on native receipt.
contract AdvReentrantTreasury {
    address public targetHub;
    bytes public attackCalldata;
    bool public armed;
    bool public attempted;
    bool public reenterSucceeded;
    bytes public reenterReturnData;

    function arm(address hub_, bytes calldata calldata_) external {
        targetHub = hub_;
        attackCalldata = calldata_;
        armed = true;
        attempted = false;
        reenterSucceeded = false;
        reenterReturnData = "";
    }

    receive() external payable {
        if (armed) {
            armed = false;
            attempted = true;
            (reenterSucceeded, reenterReturnData) = targetHub.call(attackCalldata);
        }
    }
}

/// @dev UUPS upgrade target whose `initData` attempts to reenter Hub during `executeUpgrade`.
contract AdvReentrantUpgradeImpl is KedayaDepositHubV2 {
    bool public reenterSucceeded;
    bytes public reenterReturnData;

    function hubVersion() external pure override returns (uint256) {
        return 3;
    }

    function maliciousInit(bytes calldata reentryCalldata) external reinitializer(2) {
        // Attempt external self-reentry into the proxy while `executeUpgrade` holds `nonReentrant`.
        (bool ok, bytes memory ret) = address(this).call(reentryCalldata);
        require(!ok && ret.length >= 4 && bytes4(ret) == Reentrancy.selector, "expected reentrancy");
    }

    function failingInit() external pure {
        revert("upgrade init aborted");
    }
}

/// @dev Mutable proxiableUUID mock: passes `scheduleUpgrade`, then turns malicious before `executeUpgrade`.
contract AdvBaitAndSwitchUUIDImpl is IKedayaUUPS {
    bytes32 public currentUUID;

    constructor(bytes32 initialUUID) {
        currentUUID = initialUUID;
    }

    function setUUID(bytes32 nextUUID) external {
        currentUUID = nextUUID;
    }

    function proxiableUUID() external view override returns (bytes32) {
        return currentUUID;
    }
}

/// @dev Non-UUPS contract without `proxiableUUID`.
contract AdvNonUUPS {
    function noop() external pure returns (bool) {
        return true;
    }
}

/// @dev Malicious hub mock returning invalid treasury addresses directly to `KedayaDepositReceiverV2`.
contract AdvBadTreasuryHub is IKedayaTreasurySource {
    address public override treasury;

    function setTreasury(address t) external {
        treasury = t;
    }

    function deployReceiver(bytes32 salt) external returns (KedayaDepositReceiverV2) {
        return new KedayaDepositReceiverV2{salt: salt}();
    }

    function callFlushERC20(KedayaDepositReceiverV2 r, address token) external returns (uint256) {
        return r.flushERC20(token);
    }

    function callFlushNative(KedayaDepositReceiverV2 r) external returns (uint256) {
        return r.flushNative();
    }
}

/// @dev Valid V3 implementation writing to its own ERC-7201 namespace for storage-collision checks.
contract AdvV3StorageCheckImpl is KedayaDepositHubV2 {
    bytes32 public constant V3_SLOT = bytes32(
        uint256(keccak256(abi.encode(uint256(keccak256("kedaya.storage.DepositHubV3")) - 1)))
            & ~uint256(0xff)
    );

    struct V3Data {
        uint256 sentinelA;
        uint256 sentinelB;
        mapping(uint256 => uint256) extra;
    }

    function hubVersion() external pure override returns (uint256) {
        return 3;
    }

    function initV3(uint256 a, uint256 b) external reinitializer(2) {
        V3Data storage d = _v3();
        d.sentinelA = a;
        d.sentinelB = b;
        d.extra[0] = a ^ b;
    }

    function readSentinels() external view returns (uint256, uint256, uint256) {
        V3Data storage d = _v3();
        return (d.sentinelA, d.sentinelB, d.extra[0]);
    }

    function _v3() private pure returns (V3Data storage d) {
        bytes32 slot = V3_SLOT;
        assembly {
            d.slot := slot
        }
    }
}

contract AdvStipendSender {
    function sendTransfer(address payable to) external payable {
        to.transfer(msg.value);
    }

    function sendSend(address payable to) external payable returns (bool) {
        return to.send(msg.value);
    }
}

// =============================================================================
// Red-Team Exploit Suite
// =============================================================================

contract KedayaDepositHubV2AdversarialTest {
    IVmAdv private constant vm = IVmAdv(address(uint160(uint256(keccak256("hevm cheat code")))));

    address private constant OWNER = address(0x1001);
    address private constant OPERATOR = address(0x2001);
    address private constant ATTACKER = address(0x9999);
    address private constant TREASURY_1 = address(0xC01D);
    address private constant TREASURY_2 = address(0xC02D);
    uint64 private constant DELAY_48H = 48 hours;

    KedayaDepositHubV2 private impl;
    KedayaDepositHubV2 private hub;
    AdvStandardERC20 private usdc;
    AdvVoidUSDT private usdt;

    function setUp() public {
        vm.warp(1_700_000_000);
        impl = new KedayaDepositHubV2();
        KedayaDepositHubProxy proxy = new KedayaDepositHubProxy(
            address(impl),
            abi.encodeCall(KedayaDepositHubV2.initialize, (TREASURY_1, OWNER, DELAY_48H))
        );
        hub = KedayaDepositHubV2(address(proxy));
        usdc = new AdvStandardERC20();
        usdt = new AdvVoidUSDT();

        vm.startPrank(OWNER);
        hub.setOperator(OPERATOR, true);
        hub.setTokenAllowed(address(usdc), true);
        hub.setTokenAllowed(address(usdt), true);
        vm.stopPrank();
    }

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

    function assertTrue(bool c) internal pure {
        require(c, "assertTrue failed");
    }

    function assertFalse(bool c) internal pure {
        require(!c, "assertFalse failed");
    }

    // 1. Bare implementation takeover attempt
    function test_Exploit_BareImplementationTakeoverBlocked() public {
        address dummyV3 = address(new AdvV3StorageCheckImpl());
        bytes32 emptyHash = impl.EMPTY_INIT_CALL_HASH();

        vm.startPrank(ATTACKER);

        vm.expectRevert(KedayaDepositHubV2.InvalidInitialization.selector);
        impl.initialize(ATTACKER, ATTACKER, 0);

        vm.expectRevert(KedayaDepositHubV2.OnlyOwner.selector);
        impl.setOperator(ATTACKER, true);

        vm.expectRevert(KedayaDepositHubV2.OnlyOwner.selector);
        impl.scheduleTreasuryChange(ATTACKER);

        vm.expectRevert(KedayaDepositHubV2.OnlyOwner.selector);
        impl.scheduleUpgrade(dummyV3, emptyHash);

        vm.expectRevert(KedayaDepositHubV2.OnlyOwner.selector);
        impl.executeUpgrade("");

        vm.expectRevert(KedayaDepositHubV2.OnlyOwnerOrTreasury.selector);
        impl.rescueHubNative();

        vm.stopPrank();

        assertEq(impl.owner(), address(0));
        assertEq(impl.treasury(), address(0));
    }

    // 2. Operator full-pwn privilege escalation attempt
    function test_Exploit_CompromisedOperatorCannotEscalateOrRedirect() public {
        bytes32 salt = hub.computeSalt(1);
        address dep = hub.predictDepositAddress(salt);
        usdc.mint(dep, 1_000e6);
        vm.deal(dep, 1 ether);

        AdvV3StorageCheckImpl v3 = new AdvV3StorageCheckImpl();
        bytes32 emptyHash = hub.EMPTY_INIT_CALL_HASH();

        vm.startPrank(OPERATOR);

        // Governance / treasury / upgrade / delay escalation -> ALL revert.
        vm.expectRevert(KedayaDepositHubV2.OnlyOwner.selector);
        hub.scheduleTreasuryChange(ATTACKER);

        vm.expectRevert(KedayaDepositHubV2.OnlyOwnerOrTreasury.selector);
        hub.cancelTreasuryChange();

        vm.expectRevert(KedayaDepositHubV2.OnlyOwner.selector);
        hub.executeTreasuryChange();

        vm.expectRevert(KedayaDepositHubV2.OnlyOwner.selector);
        hub.scheduleUpgrade(address(v3), emptyHash);

        vm.expectRevert(KedayaDepositHubV2.OnlyOwnerOrTreasury.selector);
        hub.cancelUpgrade();

        vm.expectRevert(KedayaDepositHubV2.OnlyOwner.selector);
        hub.executeUpgrade("");

        vm.expectRevert(KedayaDepositHubV2.OnlyOwner.selector);
        hub.scheduleGovernanceDelay(0);

        vm.expectRevert(KedayaDepositHubV2.OnlyOwnerOrTreasury.selector);
        hub.cancelGovernanceDelay();

        vm.expectRevert(KedayaDepositHubV2.OnlyOwner.selector);
        hub.executeGovernanceDelay();

        vm.expectRevert(KedayaDepositHubV2.OnlyOwner.selector);
        hub.increaseGovernanceDelay(72 hours);

        // Admin / pause / ownership / rescue / internal self-calls -> ALL revert.
        vm.expectRevert(KedayaDepositHubV2.OnlyOwner.selector);
        hub.setOperator(ATTACKER, true);

        vm.expectRevert(KedayaDepositHubV2.OnlyOwner.selector);
        hub.setTokenAllowed(address(usdc), false);

        vm.expectRevert(KedayaDepositHubV2.OnlyOwner.selector);
        hub.setEnforceTokenAllowlist(false);

        vm.expectRevert(KedayaDepositHubV2.OnlyOwner.selector);
        hub.pause();

        vm.expectRevert(KedayaDepositHubV2.OnlyOwner.selector);
        hub.transferOwnership(ATTACKER);

        vm.expectRevert(KedayaDepositHubV2.OnlyOwnerOrTreasury.selector);
        hub.cancelOwnershipTransfer();

        vm.expectRevert(KedayaDepositHubV2.NotPendingOwner.selector);
        hub.acceptOwnership();

        vm.expectRevert(KedayaDepositHubV2.OnlyOwnerOrTreasury.selector);
        hub.rescueERC20(salt, address(usdc));

        vm.expectRevert(KedayaDepositHubV2.OnlyOwnerOrTreasury.selector);
        hub.rescueNative(salt);

        vm.expectRevert(KedayaDepositHubV2.OnlyOwnerOrTreasury.selector);
        hub.rescueHubERC20(address(usdc));

        vm.expectRevert(KedayaDepositHubV2.OnlyOwnerOrTreasury.selector);
        hub.rescueHubNative();

        vm.expectRevert(KedayaDepositHubV2.OnlySelf.selector);
        hub._execSweepERC20(salt, address(usdc));

        vm.expectRevert(KedayaDepositHubV2.OnlySelf.selector);
        hub._execSweepNative(salt);

        // Even valid operator sweep sends 100% strictly to TREASURY_1, 0 to OPERATOR or ATTACKER.
        assertEq(hub.sweepERC20(salt, address(usdc)), 1_000e6);
        assertEq(hub.sweepNative(salt), 1 ether);

        // Direct receiver calls by compromised operator also revert.
        KedayaDepositReceiverV2 rec = KedayaDepositReceiverV2(payable(dep));
        vm.expectRevert(KedayaDepositReceiverV2.OnlyHub.selector);
        rec.flushERC20(address(usdc));
        vm.expectRevert(KedayaDepositReceiverV2.OnlyHub.selector);
        rec.flushNative();

        vm.stopPrank();

        assertEq(usdc.balanceOf(TREASURY_1), 1_000e6);
        assertEq(TREASURY_1.balance, 1 ether);
        assertEq(usdc.balanceOf(OPERATOR), 0);
        assertEq(usdc.balanceOf(ATTACKER), 0);
        assertEq(OPERATOR.balance, 0);
        assertEq(ATTACKER.balance, 0);
    }

    // 3. Timelock 1-second-early bypass attempt across ALL 4 timelocked operations
    function test_Exploit_TimelockOneSecondEarlyBypassBlocked() public {
        AdvV3StorageCheckImpl v3 = new AdvV3StorageCheckImpl();
        uint64 expectedEffective = uint64(block.timestamp) + DELAY_48H;

        vm.startPrank(OWNER);
        hub.scheduleTreasuryChange(TREASURY_2);
        hub.scheduleUpgrade(address(v3), hub.EMPTY_INIT_CALL_HASH());
        hub.scheduleGovernanceDelay(12 hours);
        hub.transferOwnership(ATTACKER);

        // At t = effectiveAt - 1: ALL 4 revert with TimelockNotExpired.
        vm.warp(expectedEffective - 1);

        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV2.TimelockNotExpired.selector,
                expectedEffective,
                expectedEffective - 1
            )
        );
        hub.executeTreasuryChange();

        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV2.TimelockNotExpired.selector,
                expectedEffective,
                expectedEffective - 1
            )
        );
        hub.executeUpgrade("");

        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV2.TimelockNotExpired.selector,
                expectedEffective,
                expectedEffective - 1
            )
        );
        hub.executeGovernanceDelay();
        vm.stopPrank();

        vm.prank(ATTACKER);
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV2.TimelockNotExpired.selector,
                expectedEffective,
                expectedEffective - 1
            )
        );
        hub.acceptOwnership();
        assertEq(hub.owner(), OWNER);

        // At exact maturity t = effectiveAt: all 4 succeed once, and replay immediately reverts.
        vm.warp(expectedEffective);
        vm.startPrank(OWNER);
        hub.executeTreasuryChange();
        vm.expectRevert(KedayaDepositHubV2.NoPendingTreasuryChange.selector);
        hub.executeTreasuryChange();

        hub.executeGovernanceDelay();
        vm.expectRevert(KedayaDepositHubV2.NoPendingGovernanceDelay.selector);
        hub.executeGovernanceDelay();

        hub.executeUpgrade("");
        vm.expectRevert(KedayaDepositHubV2.NoPendingUpgrade.selector);
        hub.executeUpgrade("");
        vm.stopPrank();

        vm.startPrank(ATTACKER);
        hub.acceptOwnership();
        assertEq(hub.owner(), ATTACKER);
        assertEq(hub.pendingOwner(), address(0));
        assertEq(hub.ownershipEffectiveAt(), 0);
        vm.expectRevert(KedayaDepositHubV2.NotPendingOwner.selector);
        hub.acceptOwnership();
        vm.stopPrank();
    }

    // 4. Compromised owner delay-drop bypass attempt
    function test_Exploit_DelayDropBypassBlocked() public {
        vm.startPrank(OWNER);

        // Cannot use ratchet to lower delay.
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV2.GovernanceDelayMustIncrease.selector, uint64(0), DELAY_48H
            )
        );
        hub.increaseGovernanceDelay(0);

        // Scheduling delay = 0 MUST wait full current 48h delay before taking effect.
        uint64 delayEffective = uint64(block.timestamp) + DELAY_48H;
        hub.scheduleGovernanceDelay(0);

        // Immediate execution fails.
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV2.TimelockNotExpired.selector, delayEffective, block.timestamp
            )
        );
        hub.executeGovernanceDelay();

        // Treasury change scheduled right now STILL enforces full 48h delay!
        hub.scheduleTreasuryChange(ATTACKER);
        assertEq(hub.treasuryEffectiveAt(), delayEffective);
        vm.warp(delayEffective - 1);
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV2.TimelockNotExpired.selector, delayEffective, delayEffective - 1
            )
        );
        hub.executeTreasuryChange();
        vm.stopPrank();
    }

    // 5. initData swap attack & reverting initData atomic rollback
    function test_Exploit_InitDataSwapAndRevertingInitRollback() public {
        AdvReentrantUpgradeImpl v3 = new AdvReentrantUpgradeImpl();
        bytes memory committedInit = abi.encodeCall(
            AdvReentrantUpgradeImpl.maliciousInit,
            (abi.encodeCall(KedayaDepositHubV2.executeTreasuryChange, ()))
        );
        bytes memory swappedInit = abi.encodeCall(AdvReentrantUpgradeImpl.failingInit, ());

        vm.startPrank(OWNER);
        hub.scheduleUpgrade(address(v3), keccak256(committedInit));
        vm.warp(block.timestamp + DELAY_48H);

        // Swapping empty bytes fails.
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV2.UpgradeCallHashMismatch.selector,
                keccak256(committedInit),
                keccak256("")
            )
        );
        hub.executeUpgrade("");

        // Swapping different calldata fails.
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV2.UpgradeCallHashMismatch.selector,
                keccak256(committedInit),
                keccak256(swappedInit)
            )
        );
        hub.executeUpgrade(swappedInit);

        // Now schedule with failingInit: revert bubbles & implementation stays on V2 atomically!
        hub.scheduleUpgrade(address(v3), keccak256(swappedInit));
        vm.warp(block.timestamp + DELAY_48H);
        vm.expectRevert(bytes("upgrade init aborted"));
        hub.executeUpgrade(swappedInit);
        assertEq(hub.implementation(), address(impl));
        assertEq(hub.hubVersion(), 2);
        vm.stopPrank();
    }

    // 6. Non-UUPS, wrong UUID, EOA, self-proxy, same-impl, and bait-and-switch UUID targets
    function test_Exploit_InvalidUpgradeTargetsAllBlocked() public {
        AdvNonUUPS nonUups = new AdvNonUUPS();
        AdvBaitAndSwitchUUIDImpl baitImpl = new AdvBaitAndSwitchUUIDImpl(hub.IMPLEMENTATION_SLOT());
        AdvBaitAndSwitchUUIDImpl wrongUuid = new AdvBaitAndSwitchUUIDImpl(bytes32(uint256(42)));
        bytes32 emptyHash = hub.EMPTY_INIT_CALL_HASH();

        vm.startPrank(OWNER);

        // Zero address
        vm.expectRevert(KedayaDepositHubV2.ZeroAddress.selector);
        hub.scheduleUpgrade(address(0), emptyHash);

        // EOA
        vm.expectRevert(
            abi.encodeWithSelector(KedayaDepositHubV2.InvalidImplementation.selector, ATTACKER)
        );
        hub.scheduleUpgrade(ATTACKER, emptyHash);

        // Same current implementation
        vm.expectRevert(KedayaDepositHubV2.SameImplementation.selector);
        hub.scheduleUpgrade(address(impl), emptyHash);

        // Non-UUPS contract
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV2.InvalidImplementation.selector, address(nonUups)
            )
        );
        hub.scheduleUpgrade(address(nonUups), emptyHash);

        // Wrong UUID
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV2.UnsupportedProxiableUUID.selector, bytes32(uint256(42))
            )
        );
        hub.scheduleUpgrade(address(wrongUuid), emptyHash);

        // Passing the proxy itself as implementation reverts because `proxiableUUID` is `onlyNotDelegated`!
        vm.expectRevert(
            abi.encodeWithSelector(KedayaDepositHubV2.InvalidImplementation.selector, address(hub))
        );
        hub.scheduleUpgrade(address(hub), emptyHash);

        // Bait-and-switch: valid UUID at schedule time, mutated to invalid UUID before execute time!
        hub.scheduleUpgrade(address(baitImpl), emptyHash);
        baitImpl.setUUID(bytes32(uint256(0xbad)));
        vm.warp(block.timestamp + DELAY_48H);
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV2.UnsupportedProxiableUUID.selector, bytes32(uint256(0xbad))
            )
        );
        hub.executeUpgrade("");
        assertEq(hub.implementation(), address(impl));

        vm.stopPrank();
    }

    // 7. Cold treasury emergency veto neutralizes compromised rogue owner (even while paused)
    function test_Exploit_TreasuryEmergencyVetoStopsRogueOwner() public {
        AdvV3StorageCheckImpl rogueImpl = new AdvV3StorageCheckImpl();
        bytes32 salt = hub.computeSalt(88);
        address dep = hub.predictDepositAddress(salt);
        usdc.mint(dep, 5_000e6);
        vm.deal(dep, 2 ether);

        // Compromised owner schedules all 4 attacks and pauses hub.
        vm.startPrank(OWNER);
        hub.scheduleTreasuryChange(ATTACKER);
        hub.scheduleUpgrade(address(rogueImpl), hub.EMPTY_INIT_CALL_HASH());
        hub.scheduleGovernanceDelay(0);
        hub.transferOwnership(ATTACKER);
        hub.pause();
        vm.stopPrank();

        // Attacker / operator cannot cancel any pending queue.
        vm.startPrank(ATTACKER);
        vm.expectRevert(KedayaDepositHubV2.OnlyOwnerOrTreasury.selector);
        hub.cancelTreasuryChange();
        vm.expectRevert(KedayaDepositHubV2.OnlyOwnerOrTreasury.selector);
        hub.cancelOwnershipTransfer();
        vm.stopPrank();

        // Cold TREASURY_1 vetoes ALL 4 pending attacks immediately even while paused!
        vm.startPrank(TREASURY_1);
        hub.cancelTreasuryChange();
        hub.cancelUpgrade();
        hub.cancelGovernanceDelay();
        hub.cancelOwnershipTransfer();

        assertEq(hub.pendingTreasury(), address(0));
        assertEq(hub.pendingImplementation(), address(0));
        assertFalse(hub.governanceDelayPending());
        assertEq(hub.pendingOwner(), address(0));
        assertEq(hub.ownershipEffectiveAt(), 0);

        // TREASURY_1 evacuates user funds safely to itself despite rogue pause.
        assertEq(hub.rescueERC20(salt, address(usdc)), 5_000e6);
        assertEq(hub.rescueNative(salt), 2 ether);

        // TREASURY_1 still has ZERO admin escalation.
        vm.expectRevert(KedayaDepositHubV2.OnlyOwner.selector);
        hub.unpause();
        vm.expectRevert(KedayaDepositHubV2.OnlyOwner.selector);
        hub.transferOwnership(TREASURY_1);
        vm.stopPrank();

        // Even after 48h passes, cancelled ownership transfer cannot be accepted by ATTACKER.
        vm.warp(block.timestamp + DELAY_48H);
        vm.prank(ATTACKER);
        vm.expectRevert(KedayaDepositHubV2.NotPendingOwner.selector);
        hub.acceptOwnership();
        assertEq(hub.owner(), OWNER);

        assertEq(usdc.balanceOf(TREASURY_1), 5_000e6);
        assertEq(TREASURY_1.balance, 2 ether);
        assertEq(usdc.balanceOf(ATTACKER), 0);
        assertEq(ATTACKER.balance, 0);
    }

    // 8. Cross-function reentrancy across sweep, rescue, treasury rotation & upgrade
    function test_Exploit_ReentrancyBlockedAcrossSweepRescueUpgradeTreasury() public {
        AdvReentrantERC20 evilTok = new AdvReentrantERC20();
        AdvReentrantTreasury evilTreasury = new AdvReentrantTreasury();
        KedayaDepositHubV2 rHub = KedayaDepositHubV2(
            address(
                new KedayaDepositHubProxy(
                    address(impl),
                    abi.encodeCall(KedayaDepositHubV2.initialize, (address(evilTreasury), OWNER, 0))
                )
            )
        );

        vm.startPrank(OWNER);
        rHub.setOperator(OPERATOR, true);
        rHub.setOperator(address(evilTok), true);
        rHub.setOperator(address(evilTreasury), true);
        rHub.setTokenAllowed(address(evilTok), true);
        vm.stopPrank();

        bytes32 salt = rHub.computeSalt(40);
        address dep = rHub.predictDepositAddress(salt);

        // (a) ERC-20 reentering `sweepERC20`
        evilTok.mint(dep, 100);
        evilTok.arm(
            address(rHub), abi.encodeCall(KedayaDepositHubV2.sweepERC20, (salt, address(evilTok)))
        );
        vm.prank(OPERATOR);
        assertEq(rHub.sweepERC20(salt, address(evilTok)), 100);
        assertTrue(evilTok.attempted());
        assertFalse(evilTok.reenterSucceeded());
        assertEqBytes4(bytes4(evilTok.reenterReturnData()), KedayaDepositHubV2.Reentrancy.selector);

        // (b) ERC-20 reentering `executeTreasuryChange` during `rescueHubERC20`
        vm.prank(OWNER);
        rHub.scheduleTreasuryChange(TREASURY_2);
        evilTok.mint(address(rHub), 200);
        evilTok.arm(address(rHub), abi.encodeCall(KedayaDepositHubV2.executeTreasuryChange, ()));
        vm.prank(OWNER);
        assertEq(rHub.rescueHubERC20(address(evilTok)), 200);
        assertTrue(evilTok.attempted());
        assertFalse(evilTok.reenterSucceeded());
        assertEqBytes4(bytes4(evilTok.reenterReturnData()), KedayaDepositHubV2.Reentrancy.selector);
        assertEq(rHub.treasury(), address(evilTreasury)); // unchanged during reentrancy!

        // (c) Smart-contract treasury reentering `sweepNative` during `sweepNative`
        vm.deal(dep, 1 ether);
        evilTreasury.arm(address(rHub), abi.encodeCall(KedayaDepositHubV2.sweepNative, (salt)));
        vm.prank(OPERATOR);
        assertEq(rHub.sweepNative(salt), 1 ether);
        assertTrue(evilTreasury.attempted());
        assertFalse(evilTreasury.reenterSucceeded());
        assertEqBytes4(
            bytes4(evilTreasury.reenterReturnData()), KedayaDepositHubV2.Reentrancy.selector
        );

        // (d) Smart-contract treasury reentering `executeUpgrade` during `rescueHubNative`
        AdvReentrantUpgradeImpl v3 = new AdvReentrantUpgradeImpl();
        bytes memory reenterUpgradeInit = abi.encodeCall(
            AdvReentrantUpgradeImpl.maliciousInit,
            (abi.encodeCall(KedayaDepositHubV2.executeTreasuryChange, ()))
        );
        vm.prank(OWNER);
        rHub.scheduleUpgrade(address(v3), keccak256(reenterUpgradeInit));

        vm.deal(address(rHub), 0.5 ether);
        evilTreasury.arm(
            address(rHub), abi.encodeCall(KedayaDepositHubV2.executeUpgrade, (reenterUpgradeInit))
        );
        vm.prank(OWNER);
        assertEq(rHub.rescueHubNative(), 0.5 ether);
        assertTrue(evilTreasury.attempted());
        assertFalse(evilTreasury.reenterSucceeded());
        assertEqBytes4(
            bytes4(evilTreasury.reenterReturnData()), KedayaDepositHubV2.Reentrancy.selector
        );

        // (e) Upgrade `initData` attempting to reenter `executeTreasuryChange` is blocked by `nonReentrant`!
        // `maliciousInit` asserts internally that the reentrant call reverts with `Reentrancy.selector`.
        vm.prank(OWNER);
        rHub.executeUpgrade(reenterUpgradeInit);
        assertEq(rHub.hubVersion(), 3);
        assertEq(rHub.treasury(), address(evilTreasury));
    }

    // 9. Weird ERC-20s (void USDT, false-return, 100%-fee, zero-delta, 1%-fee, EOA) + bad treasury
    function test_Exploit_WeirdERC20AndReceiverBadTreasuryGuards() public {
        AdvFalseReturnERC20 falseTok = new AdvFalseReturnERC20();
        AdvNoOpERC20 noopTok = new AdvNoOpERC20();
        Adv100PctFeeERC20 fullFeeTok = new Adv100PctFeeERC20();
        Adv1PctFeeERC20 onePctTok = new Adv1PctFeeERC20();

        vm.startPrank(OWNER);
        hub.setTokenAllowed(address(falseTok), true);
        hub.setTokenAllowed(address(noopTok), true);
        hub.setTokenAllowed(address(fullFeeTok), true);
        hub.setTokenAllowed(address(onePctTok), true);
        hub.setTokenAllowed(address(0xDEAD), true);
        vm.stopPrank();

        bytes32 salt = hub.computeSalt(7);
        address dep = hub.predictDepositAddress(salt);

        // EOA rejected
        vm.prank(OPERATOR);
        vm.expectRevert(
            abi.encodeWithSelector(KedayaDepositHubV2.TokenNotContract.selector, address(0xDEAD))
        );
        hub.sweepERC20(salt, address(0xDEAD));

        // False-return rejected
        falseTok.mint(dep, 100);
        vm.prank(OPERATOR);
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositReceiverV2.TokenTransferFailed.selector, address(falseTok)
            )
        );
        hub.sweepERC20(salt, address(falseTok));

        // No-op zero-delta rejected
        noopTok.mint(dep, 100);
        vm.prank(OPERATOR);
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositReceiverV2.TokenTransferFailed.selector, address(noopTok)
            )
        );
        hub.sweepERC20(salt, address(noopTok));

        // 100%-fee zero-delta rejected
        fullFeeTok.mint(dep, 100);
        vm.prank(OPERATOR);
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositReceiverV2.TokenTransferFailed.selector, address(fullFeeTok)
            )
        );
        hub.sweepERC20(salt, address(fullFeeTok));

        // 1%-fee reports exact net delta received at TREASURY_1
        onePctTok.mint(dep, 1_000);
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(salt, address(onePctTok)), 990);
        assertEq(onePctTok.balanceOf(TREASURY_1), 990);

        // ReceiverV2 directly rejects HUB returning address(0), address(receiver), or address(HUB).
        AdvBadTreasuryHub badHub = new AdvBadTreasuryHub();
        KedayaDepositReceiverV2 rec = badHub.deployReceiver(bytes32(uint256(1)));
        usdc.mint(address(rec), 50);
        vm.deal(address(rec), 1 ether);

        badHub.setTreasury(address(0));
        vm.expectRevert(KedayaDepositReceiverV2.InvalidTreasury.selector);
        badHub.callFlushERC20(rec, address(usdc));
        vm.expectRevert(KedayaDepositReceiverV2.InvalidTreasury.selector);
        badHub.callFlushNative(rec);

        badHub.setTreasury(address(rec));
        vm.expectRevert(KedayaDepositReceiverV2.InvalidTreasury.selector);
        badHub.callFlushERC20(rec, address(usdc));
        vm.expectRevert(KedayaDepositReceiverV2.InvalidTreasury.selector);
        badHub.callFlushNative(rec);

        badHub.setTreasury(address(badHub));
        vm.expectRevert(KedayaDepositReceiverV2.InvalidTreasury.selector);
        badHub.callFlushERC20(rec, address(usdc));
        vm.expectRevert(KedayaDepositReceiverV2.InvalidTreasury.selector);
        badHub.callFlushNative(rec);
    }

    // 10. 2,300-gas repeat native deposit AFTER deployment, AFTER V2->V3 upgrade, AND AFTER treasury rotation
    function test_Exploit_2300GasRepeatDepositSurvivesUpgradeAndTreasuryRotation() public {
        bytes32 salt = hub.computeSalt(99);
        address dep = hub.predictDepositAddress(salt);

        vm.deal(dep, 1 ether);
        vm.prank(OPERATOR);
        assertEq(hub.sweepNative(salt), 1 ether);
        assertTrue(dep.code.length > 0);

        // Upgrade V2 -> V3 AND rotate treasury TREASURY_1 -> TREASURY_2.
        AdvV3StorageCheckImpl v3 = new AdvV3StorageCheckImpl();
        vm.startPrank(OWNER);
        hub.scheduleUpgrade(address(v3), hub.EMPTY_INIT_CALL_HASH());
        hub.scheduleTreasuryChange(TREASURY_2);
        vm.warp(block.timestamp + DELAY_48H);
        hub.executeUpgrade("");
        hub.executeTreasuryChange();
        vm.stopPrank();

        // Send repeat native deposits with strict 2,300-gas stipend.
        AdvStipendSender sender = new AdvStipendSender();
        vm.deal(address(this), 1 ether);
        sender.sendTransfer{value: 0.3 ether}(payable(dep));
        assertTrue(sender.sendSend{value: 0.2 ether}(payable(dep)));

        vm.prank(OPERATOR);
        assertEq(hub.sweepNative(salt), 0.5 ether);
        assertEq(TREASURY_1.balance, 1 ether);
        assertEq(TREASURY_2.balance, 0.5 ether);
    }

    // 11. Storage collision check across V2 -> V3 upgrade
    function test_Exploit_ZeroStorageCollisionAcrossV2ToV3Upgrade() public {
        AdvV3StorageCheckImpl v3 = new AdvV3StorageCheckImpl();
        bytes32 slotImpl = hub.IMPLEMENTATION_SLOT();
        bytes32 slotV2 = hub.STORAGE_SLOT();
        bytes32 slotV3 = v3.V3_SLOT();

        // All three storage roots are mutually distinct and slot 0 of proxy stays untouched (0).
        assertTrue(slotImpl != slotV2 && slotImpl != slotV3 && slotV2 != slotV3);
        assertEq(vm.load(address(hub), bytes32(0)), bytes32(0));

        // Execute upgrade to V3 writing heavy sentinels into V3 namespace.
        bytes memory initV3Data = abi.encodeCall(
            AdvV3StorageCheckImpl.initV3, (type(uint256).max - 7, 0x123456789abcdef)
        );
        vm.startPrank(OWNER);
        hub.scheduleUpgrade(address(v3), keccak256(initV3Data));
        vm.warp(block.timestamp + DELAY_48H);
        hub.executeUpgrade(initV3Data);
        vm.stopPrank();

        // Slot 0 STILL zero, EIP-1967 slot holds V3 impl, V2 fields intact, V3 sentinels intact.
        assertEq(vm.load(address(hub), bytes32(0)), bytes32(0));
        assertEq(address(uint160(uint256(vm.load(address(hub), slotImpl)))), address(v3));
        assertEq(hub.treasury(), TREASURY_1);
        assertEq(hub.owner(), OWNER);
        assertEq(hub.governanceDelay(), DELAY_48H);
        assertTrue(hub.isOperator(OPERATOR));
        assertTrue(hub.isTokenAllowed(address(usdc)));
        assertTrue(hub.enforceTokenAllowlist());

        (uint256 sA, uint256 sB, uint256 sX) = AdvV3StorageCheckImpl(address(hub)).readSentinels();
        assertEq(sA, type(uint256).max - 7);
        assertEq(sB, 0x123456789abcdef);
        assertEq(sX, (type(uint256).max - 7) ^ 0x123456789abcdef);

        // Verify ERC-7201 slot packing: `pendingOwner` + `ownershipEffectiveAt` share slot+3
        // (20 + 8 <= 32 B -> 0 extra slots), while `pendingTreasury` + `treasuryEffectiveAt`
        // remain at slot+4 (`uint256[40] __gap` unchanged).
        vm.startPrank(OWNER);
        hub.transferOwnership(ATTACKER);
        hub.scheduleTreasuryChange(TREASURY_2);
        vm.stopPrank();
        uint256 packedOwnerSlot = uint256(vm.load(address(hub), bytes32(uint256(slotV2) + 3)));
        assertEq(address(uint160(packedOwnerSlot)), ATTACKER);
        assertEq(uint64(packedOwnerSlot >> 160), hub.ownershipEffectiveAt());
        uint256 packedTreasurySlot = uint256(vm.load(address(hub), bytes32(uint256(slotV2) + 4)));
        assertEq(address(uint160(packedTreasurySlot)), TREASURY_2);
        assertEq(uint64(packedTreasurySlot >> 160), hub.treasuryEffectiveAt());
    }
}

// =============================================================================
// Foundry Stateful Invariant Fuzzing
// =============================================================================

contract HubV2InvariantHandler {
    IVmAdv private constant vm = IVmAdv(address(uint160(uint256(keccak256("hevm cheat code")))));

    uint256 public constant NUM_SLOTS = 8;
    uint256 public constant NUM_TREASURIES = 3;

    KedayaDepositHubV2 public immutable hub;
    KedayaDepositHubV2 public immutable implV2;
    AdvV3StorageCheckImpl public immutable implV3;
    AdvStandardERC20 public immutable usdc;
    AdvVoidUSDT public immutable usdt;

    address public immutable owner;
    address public immutable operator;
    address public immutable attacker;

    address[3] public knownTreasuries;
    bytes32[8] public salts;
    address[8] public depositAddrs;

    uint256 public totalMintedUsdc;
    uint256 public totalMintedUsdt;
    uint256 public totalDealtNative;
    uint256 public successfulSweeps;
    uint256 public successfulRotations;
    uint256 public successfulUpgrades;

    constructor(
        KedayaDepositHubV2 hub_,
        KedayaDepositHubV2 implV2_,
        AdvV3StorageCheckImpl implV3_,
        AdvStandardERC20 usdc_,
        AdvVoidUSDT usdt_,
        address owner_,
        address operator_,
        address attacker_,
        address[3] memory treasuries_
    ) {
        hub = hub_;
        implV2 = implV2_;
        implV3 = implV3_;
        usdc = usdc_;
        usdt = usdt_;
        owner = owner_;
        operator = operator_;
        attacker = attacker_;
        knownTreasuries = treasuries_;

        for (uint256 i = 0; i < NUM_SLOTS; ++i) {
            salts[i] = hub.computeSalt(uint64(i));
            depositAddrs[i] = hub.predictDepositAddress(salts[i]);
        }
    }

    function isKnownTreasury(address candidate) external view returns (bool) {
        for (uint256 i = 0; i < NUM_TREASURIES; ++i) {
            if (knownTreasuries[i] == candidate) return true;
        }
        return false;
    }

    function depositERC20(uint8 slotSeed, uint96 rawAmount, bool useUsdt) external {
        uint256 idx = uint256(slotSeed) % NUM_SLOTS;
        uint256 amt = (uint256(rawAmount) % 1_000_000e6) + 1;
        address dep = depositAddrs[idx];
        if (useUsdt) {
            usdt.mint(dep, amt);
            totalMintedUsdt += amt;
        } else {
            usdc.mint(dep, amt);
            totalMintedUsdc += amt;
        }
    }

    function depositNative(uint8 slotSeed, uint96 rawAmount) external {
        uint256 idx = uint256(slotSeed) % NUM_SLOTS;
        uint256 amt = (uint256(rawAmount) % 5 ether) + 1;
        address dep = depositAddrs[idx];
        vm.deal(dep, dep.balance + amt);
        totalDealtNative += amt;
    }

    function operatorSweepERC20(uint8 slotSeed, bool useUsdt) external {
        if (hub.paused()) return;
        uint256 idx = uint256(slotSeed) % NUM_SLOTS;
        address token = useUsdt ? address(usdt) : address(usdc);
        vm.prank(operator);
        uint256 swept = hub.sweepERC20(salts[idx], token);
        if (swept > 0) successfulSweeps += 1;
    }

    function operatorSweepNative(uint8 slotSeed) external {
        if (hub.paused()) return;
        uint256 idx = uint256(slotSeed) % NUM_SLOTS;
        vm.prank(operator);
        uint256 swept = hub.sweepNative(salts[idx]);
        if (swept > 0) successfulSweeps += 1;
    }

    function ownerTogglePause() external {
        bool isPaused = hub.paused();
        vm.prank(owner);
        if (isPaused) {
            hub.unpause();
        } else {
            hub.pause();
        }
    }

    function treasuryRescue(uint8 slotSeed, uint8 kind) external {
        uint256 idx = uint256(slotSeed) % NUM_SLOTS;
        address activeTreasury = hub.treasury();
        vm.prank(activeTreasury);
        uint256 mode = uint256(kind) % 3;
        if (mode == 0) {
            hub.rescueERC20(salts[idx], address(usdc));
        } else if (mode == 1) {
            hub.rescueERC20(salts[idx], address(usdt));
        } else {
            hub.rescueNative(salts[idx]);
        }
    }

    function rotateTreasury(uint8 treasurySeed, uint32 warpSeed, bool vetoByTreasury) external {
        address currentTreasury = hub.treasury();
        address target = knownTreasuries[uint256(treasurySeed) % NUM_TREASURIES];
        if (target == currentTreasury) return;

        vm.prank(owner);
        hub.scheduleTreasuryChange(target);

        if (vetoByTreasury) {
            vm.prank(currentTreasury);
            hub.cancelTreasuryChange();
            return;
        }

        uint64 delay = hub.governanceDelay();
        uint256 dt = uint256(warpSeed) % (uint256(delay) + 4 hours + 1);
        uint256 nextTs = block.timestamp + dt;
        vm.warp(nextTs);

        uint64 effectiveAt = hub.treasuryEffectiveAt();
        if (nextTs < effectiveAt) {
            vm.prank(owner);
            try hub.executeTreasuryChange() {
                revert("early treasury exec must fail");
            } catch {}
            vm.prank(currentTreasury);
            hub.cancelTreasuryChange();
        } else {
            vm.prank(owner);
            hub.executeTreasuryChange();
            successfulRotations += 1;
        }
    }

    function upgradeHub(uint32 warpSeed, bool vetoByTreasury) external {
        address currentImpl = hub.implementation();
        address nextImpl = currentImpl == address(implV2) ? address(implV3) : address(implV2);
        bytes32 emptyHash = hub.EMPTY_INIT_CALL_HASH();
        address currentTreasury = hub.treasury();

        vm.prank(owner);
        hub.scheduleUpgrade(nextImpl, emptyHash);

        if (vetoByTreasury) {
            vm.prank(currentTreasury);
            hub.cancelUpgrade();
            return;
        }

        uint64 delay = hub.governanceDelay();
        uint256 dt = uint256(warpSeed) % (uint256(delay) + 4 hours + 1);
        uint256 nextTs = block.timestamp + dt;
        vm.warp(nextTs);

        uint64 effectiveAt = hub.upgradeEffectiveAt();
        if (nextTs < effectiveAt) {
            vm.prank(owner);
            try hub.executeUpgrade("") {
                revert("early upgrade exec must fail");
            } catch {}
            vm.prank(currentTreasury);
            hub.cancelUpgrade();
        } else {
            vm.prank(owner);
            hub.executeUpgrade("");
            successfulUpgrades += 1;
        }
    }

    function proposeAndVetoOwnership(uint32 warpSeed, bool vetoImmediately) external {
        address currentTreasury = hub.treasury();

        vm.prank(owner);
        hub.transferOwnership(attacker);

        if (vetoImmediately) {
            vm.prank(currentTreasury);
            hub.cancelOwnershipTransfer();
            return;
        }

        uint64 delay = hub.governanceDelay();
        uint256 dt = delay > 0 ? uint256(warpSeed) % uint256(delay) : 0;
        uint256 nextTs = block.timestamp + dt;
        vm.warp(nextTs);

        uint64 effectiveAt = hub.ownershipEffectiveAt();
        if (nextTs < effectiveAt) {
            vm.prank(attacker);
            try hub.acceptOwnership() {
                revert("early acceptOwnership must fail");
            } catch {}
        }

        vm.prank(currentTreasury);
        hub.cancelOwnershipTransfer();
    }

    function attackerAndRogueOperatorProbes(uint8 actionSeed, uint8 slotSeed) external {
        uint256 idx = uint256(slotSeed) % NUM_SLOTS;
        uint256 act = uint256(actionSeed) % 6;

        if (act == 0) {
            vm.prank(attacker);
            (bool ok,) = address(hub)
                .call(abi.encodeCall(KedayaDepositHubV2.sweepERC20, (salts[idx], address(usdc))));
            require(!ok, "attacker sweepERC20 must fail");
        } else if (act == 1) {
            vm.prank(attacker);
            (bool ok,) = address(hub)
                .call(abi.encodeCall(KedayaDepositHubV2.scheduleTreasuryChange, (attacker)));
            require(!ok, "attacker scheduleTreasuryChange must fail");
        } else if (act == 2) {
            vm.prank(operator);
            (bool ok,) = address(hub)
                .call(abi.encodeCall(KedayaDepositHubV2.scheduleTreasuryChange, (attacker)));
            require(!ok, "operator scheduleTreasuryChange must fail");
        } else if (act == 3) {
            vm.prank(operator);
            (bool ok,) =
                address(hub).call(abi.encodeCall(KedayaDepositHubV2.rescueNative, (salts[idx])));
            require(!ok, "operator rescueNative must fail");
        } else if (act == 4) {
            address dep = depositAddrs[idx];
            if (dep.code.length > 0) {
                vm.prank(attacker);
                (bool ok,) =
                    dep.call(abi.encodeCall(KedayaDepositReceiverV2.flushERC20, (address(usdc))));
                require(!ok, "direct receiver flushERC20 must fail");
            }
        } else {
            vm.prank(attacker);
            (bool ok,) = address(implV2)
                .call(abi.encodeCall(KedayaDepositHubV2.initialize, (attacker, attacker, 0)));
            require(!ok, "bare impl init must fail");
        }
    }
}

contract KedayaDepositHubV2InvariantTest {
    IVmAdv private constant vm = IVmAdv(address(uint160(uint256(keccak256("hevm cheat code")))));

    address private constant OWNER = address(0x1001);
    address private constant OPERATOR = address(0x2001);
    address private constant ATTACKER = address(0x9999);
    address private constant TREASURY_A = address(0xC01D);
    address private constant TREASURY_B = address(0xC02D);
    address private constant TREASURY_C = address(0xC03D);

    KedayaDepositHubV2 private hub;
    AdvStandardERC20 private usdc;
    AdvVoidUSDT private usdt;
    HubV2InvariantHandler private handler;

    bytes32 private initialInitCodeHash;
    address[8] private initialDepositAddrs;
    address[] private _targetContracts;

    function setUp() public {
        vm.warp(1_700_000_000);
        KedayaDepositHubV2 implV2 = new KedayaDepositHubV2();
        AdvV3StorageCheckImpl implV3 = new AdvV3StorageCheckImpl();

        KedayaDepositHubProxy proxy = new KedayaDepositHubProxy(
            address(implV2),
            abi.encodeCall(KedayaDepositHubV2.initialize, (TREASURY_A, OWNER, 48 hours))
        );
        hub = KedayaDepositHubV2(address(proxy));
        usdc = new AdvStandardERC20();
        usdt = new AdvVoidUSDT();

        vm.startPrank(OWNER);
        hub.setOperator(OPERATOR, true);
        hub.setTokenAllowed(address(usdc), true);
        hub.setTokenAllowed(address(usdt), true);
        vm.stopPrank();

        address[3] memory treasuries = [TREASURY_A, TREASURY_B, TREASURY_C];
        handler = new HubV2InvariantHandler(
            hub, implV2, implV3, usdc, usdt, OWNER, OPERATOR, ATTACKER, treasuries
        );

        initialInitCodeHash = hub.initCodeHash();
        for (uint256 i = 0; i < 8; ++i) {
            initialDepositAddrs[i] = hub.predictDepositAddress(hub.computeSalt(uint64(i)));
        }

        _targetContracts.push(address(handler));
    }

    /// @notice Foundry invariant target selector (zero `forge-std` dependency).
    function targetContracts() public view returns (address[] memory) {
        return _targetContracts;
    }

    function invariant_attackerNeverProfits() public view {
        require(usdc.balanceOf(ATTACKER) == 0, "attacker gained USDC");
        require(usdt.balanceOf(ATTACKER) == 0, "attacker gained USDT");
        require(ATTACKER.balance == 0, "attacker gained native");
        require(usdc.balanceOf(OPERATOR) == 0, "operator gained USDC");
        require(usdt.balanceOf(OPERATOR) == 0, "operator gained USDT");
        require(OPERATOR.balance == 0, "operator gained native");
    }

    function invariant_treasuryValid() public view {
        address t = hub.treasury();
        require(t != address(0), "zero treasury");
        require(t != address(hub), "treasury == hub");
        require(handler.isKnownTreasury(t), "unknown treasury");
        require(hub.owner() == OWNER, "owner hijacked");
        require(hub.pendingOwner() == address(0), "dangling pendingOwner");
        require(hub.ownershipEffectiveAt() == 0, "dangling ownershipEffectiveAt");
    }

    function invariant_depositAddressPermanent() public view {
        for (uint256 i = 0; i < 8; ++i) {
            address current = hub.predictDepositAddress(hub.computeSalt(uint64(i)));
            require(current == initialDepositAddrs[i], "deposit address drifted");
        }
    }

    function invariant_initCodeHashConstant() public view {
        bytes32 h = hub.initCodeHash();
        require(h == initialInitCodeHash, "initCodeHash drifted");
        require(
            h == keccak256(type(KedayaDepositReceiverV2).creationCode),
            "initCodeHash != ReceiverV2 creationCode hash"
        );
    }

    function invariant_conservationOfFunds() public view {
        uint256 sumUsdc = usdc.balanceOf(address(hub));
        uint256 sumUsdt = usdt.balanceOf(address(hub));
        uint256 sumNative = address(hub).balance;

        for (uint256 i = 0; i < 8; ++i) {
            address dep = initialDepositAddrs[i];
            sumUsdc += usdc.balanceOf(dep);
            sumUsdt += usdt.balanceOf(dep);
            sumNative += dep.balance;
        }
        for (uint256 j = 0; j < 3; ++j) {
            address t = handler.knownTreasuries(j);
            sumUsdc += usdc.balanceOf(t);
            sumUsdt += usdt.balanceOf(t);
            sumNative += t.balance;
        }

        require(sumUsdc == handler.totalMintedUsdc(), "USDC leaked");
        require(sumUsdt == handler.totalMintedUsdt(), "USDT leaked");
        require(sumNative == handler.totalDealtNative(), "native leaked");
    }
}
