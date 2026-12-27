// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

import {KedayaDepositReceiverV3, IKedayaSweepContextV3} from "../src/KedayaDepositReceiverV3.sol";
import {KedayaDepositHubProxy, IKedayaUUPS} from "../src/KedayaDepositHubProxy.sol";
import {KedayaDepositHubV3} from "../src/KedayaDepositHubV3.sol";

/// @notice Minimal Foundry VM cheatcode interface (zero external submodules).
interface IVmAdvV3 {
    function prank(address msgSender) external;
    function startPrank(address msgSender) external;
    function stopPrank() external;
    function deal(address account, uint256 newBalance) external;
    function warp(uint256 newTimestamp) external;
    function getBlockTimestamp() external view returns (uint256);
    function load(address target, bytes32 slot) external view returns (bytes32);
    function expectRevert(bytes4 revertData) external;
    function expectRevert(bytes calldata revertData) external;
    function expectEmit(bool checkTopic1, bool checkTopic2, bool checkTopic3, bool checkData, address emitter) external;
}

// =============================================================================
// Adversarial Mocks for Mode 3 V3 (EIP-6780 Ephemeral Receiver)
// =============================================================================

contract AdvV3StandardERC20 {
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

contract AdvV3VoidUSDT {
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

contract AdvV3FalseReturnERC20 {
    mapping(address => uint256) public balanceOf;

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
    }

    function transfer(address, uint256) external pure returns (bool) {
        return false;
    }
}

contract AdvV3NoOpERC20 {
    mapping(address => uint256) public balanceOf;

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
    }

    function transfer(address, uint256) external pure returns (bool) {
        return true;
    }
}

contract AdvV3100PctFeeERC20 {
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

/// @dev Malicious ERC-777-style token that attempts arbitrary reentrancy back into Hub during `transfer()`.
contract AdvV3ReentrantERC20 {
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

/// @dev Malicious Hub trying to supply invalid treasury to `KedayaDepositReceiverV3`.
contract AdvV3BadContextHub is IKedayaSweepContextV3 {
    address public token;
    address payable public treasury;

    function configure(address token_, address payable treasury_) external {
        token = token_;
        treasury = treasury_;
    }

    function consumeSweepContext()
        external
        view
        override
        returns (address token_, address payable treasury_)
    {
        return (token, treasury);
    }

    function reportNativeSwept(uint256) external override {}

    function deployReceiver(bytes32 salt) external returns (KedayaDepositReceiverV3) {
        return new KedayaDepositReceiverV3{salt: salt}();
    }
}

/// @dev UUPS upgrade target whose `initData` attempts to reenter Hub during `executeUpgrade`.
contract AdvV3ReentrantUpgradeImpl is KedayaDepositHubV3 {
    function hubVersion() external pure override returns (uint256) {
        return 4;
    }

    function maliciousInit(bytes calldata reentryCalldata) external reinitializer(2) {
        (bool ok, bytes memory ret) = address(this).call(reentryCalldata);
        require(!ok && ret.length >= 4 && bytes4(ret) == Reentrancy.selector, "expected reentrancy");
    }

    function failingInit() external pure {
        revert("upgrade init aborted");
    }
}

/// @dev Mutable proxiableUUID mock: passes `scheduleUpgrade`, then turns malicious before `executeUpgrade`.
contract AdvV3BaitAndSwitchUUIDImpl is IKedayaUUPS {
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

contract AdvV3NonUUPS {
    function noop() external pure returns (bool) {
        return true;
    }
}

/// @dev Force-sends native coin via `selfdestruct` to an arbitrary recipient.
contract AdvV3ForceSender {
    constructor(address payable target) payable {
        selfdestruct(target);
    }
}

/// @dev Weird ERC-20 that either force-sends native coin to the receiver (`msg.sender`)
///      or sends unrelated native coin directly to `treasury` (`to`) during `transfer()`.
contract AdvV3NativeSideEffectERC20 {
    mapping(address => uint256) public balanceOf;
    uint256 public forceSendToReceiverWei;
    uint256 public directSendToTreasuryWei;

    receive() external payable {}

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
    }

    function configureSideEffects(uint256 toReceiverWei, uint256 toTreasuryWei) external {
        forceSendToReceiverWei = toReceiverWei;
        directSendToTreasuryWei = toTreasuryWei;
    }

    function transfer(address to, uint256 amount) external returns (bool) {
        require(balanceOf[msg.sender] >= amount, "insufficient");
        balanceOf[msg.sender] -= amount;
        balanceOf[to] += amount;

        if (forceSendToReceiverWei > 0) {
            uint256 amt = forceSendToReceiverWei;
            forceSendToReceiverWei = 0;
            new AdvV3ForceSender{value: amt}(payable(msg.sender));
        }
        if (directSendToTreasuryWei > 0) {
            uint256 amt = directSendToTreasuryWei;
            directSendToTreasuryWei = 0;
            (bool ok,) = payable(to).call{value: amt}("");
            require(ok, "direct treasury send failed");
        }
        return true;
    }
}

/// @dev Valid V4 implementation writing to its own ERC-7201 namespace for storage-collision checks.
contract AdvV3NextStorageImpl is KedayaDepositHubV3 {
    bytes32 public constant V4_SLOT = bytes32(
        uint256(keccak256(abi.encode(uint256(keccak256("kedaya.storage.DepositHubV4Adv")) - 1)))
            & ~uint256(0xff)
    );

    struct V4Data {
        uint256 sentinelA;
        uint256 sentinelB;
    }

    function hubVersion() external pure override returns (uint256) {
        return 4;
    }

    function initV4(uint256 a, uint256 b) external reinitializer(2) {
        V4Data storage $ = _getV4();
        $.sentinelA = a;
        $.sentinelB = b;
    }

    function readSentinels() external view returns (uint256, uint256) {
        V4Data storage $ = _getV4();
        return ($.sentinelA, $.sentinelB);
    }

    function _getV4() private pure returns (V4Data storage $) {
        bytes32 slot = V4_SLOT;
        assembly {
            $.slot := slot
        }
    }
}

// =============================================================================
// Red-Team Adversarial Exploit Suite for Mode 3 V3
// =============================================================================

contract KedayaDepositHubV3AdversarialTest {
    IVmAdvV3 private constant vm = IVmAdvV3(address(uint160(uint256(keccak256("hevm cheat code")))));

    address private constant OWNER = address(0x1001);
    address private constant OPERATOR = address(0x2001);
    address private constant ATTACKER = address(0x9999);
    address private constant TREASURY_1 = address(0xC01D);
    address private constant TREASURY_2 = address(0xC02D);
    uint64 private constant DELAY_48H = 48 hours;

    KedayaDepositHubV3 private impl;
    KedayaDepositHubProxy private proxy;
    KedayaDepositHubV3 private hub;
    AdvV3StandardERC20 private usdc;
    AdvV3VoidUSDT private usdt;

    function setUp() public {
        vm.warp(1_700_000_000);
        impl = new KedayaDepositHubV3();
        proxy = new KedayaDepositHubProxy(
            address(impl),
            abi.encodeCall(KedayaDepositHubV3.initialize, (TREASURY_1, OWNER, DELAY_48H))
        );
        hub = KedayaDepositHubV3(address(proxy));
        usdc = new AdvV3StandardERC20();
        usdt = new AdvV3VoidUSDT();

        vm.startPrank(OWNER);
        hub.setOperator(OPERATOR, true);
        hub.setTokenAllowed(address(usdc), true);
        hub.setTokenAllowed(address(usdt), true);
        vm.stopPrank();
    }

    function assertEq(uint256 a, uint256 b) internal pure {
        require(a == b, "uint256 mismatch");
    }

    function assertEq(address a, address b) internal pure {
        require(a == b, "address mismatch");
    }

    function assertEq(bytes32 a, bytes32 b) internal pure {
        require(a == b, "bytes32 mismatch");
    }

    function assertTrue(bool v) internal pure {
        require(v, "expected true");
    }

    function assertFalse(bool v) internal pure {
        require(!v, "expected false");
    }

    // 1. Direct unauthorized call to `consumeSweepContext()` MUST revert
    function test_Exploit_UnauthorizedConsumeSweepContextReverts() public {
        vm.prank(ATTACKER);
        vm.expectRevert(KedayaDepositHubV3.UnauthorizedSweepContext.selector);
        hub.consumeSweepContext();

        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositHubV3.UnauthorizedSweepContext.selector);
        hub.consumeSweepContext();

        vm.prank(OWNER);
        vm.expectRevert(KedayaDepositHubV3.UnauthorizedSweepContext.selector);
        hub.consumeSweepContext();

        vm.prank(ATTACKER);
        vm.expectRevert(KedayaDepositHubV3.UnauthorizedSweepContext.selector);
        hub.reportNativeSwept(1 ether);

        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositHubV3.UnauthorizedSweepContext.selector);
        hub.reportNativeSwept(1 ether);
    }

    // 1b. Native value force-sent to receiver during ERC-20 transfer() (starting from 0 native balance)
    //     must be accurately reported & emitted in both operator sweepERC20 and owner rescueERC20;
    //     unrelated direct native receipts to treasury during transfer() must NOT be attributed to depositAddress.
    function test_Exploit_NativeAccountingDuringTokenTransferHooks() public {
        AdvV3NativeSideEffectERC20 tricky = new AdvV3NativeSideEffectERC20();
        vm.deal(address(tricky), 5 ether);
        vm.prank(OWNER);
        hub.setTokenAllowed(address(tricky), true);

        // (a) Starting from 0 native balance, token force-sends 0.25 ETH to receiver during transfer().
        //     Receiver forwards it via selfdestruct(treasury) and Hub MUST emit DepositSweptNative(..., 0.25 ether).
        bytes32 s1 = hub.computeSalt(501);
        address dep1 = hub.predictDepositAddress(s1);
        tricky.mint(dep1, 100e6);
        assertEq(dep1.balance, 0);
        tricky.configureSideEffects(0.25 ether, 0);

        uint256 tBefore1 = TREASURY_1.balance;
        vm.expectEmit(true, true, true, true, address(hub));
        emit KedayaDepositHubV3.DepositSweptERC20(s1, dep1, address(tricky), TREASURY_1, 100e6);
        vm.expectEmit(true, true, true, true, address(hub));
        emit KedayaDepositHubV3.DepositSweptNative(s1, dep1, TREASURY_1, 0.25 ether);
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(s1, address(tricky)), 100e6);
        assertEq(TREASURY_1.balance - tBefore1, 0.25 ether);
        assertEq(dep1.balance, 0);

        // (b) Deposit holds 0.10 ETH; token ALSO sends 0.50 ETH directly to treasury during transfer().
        //     Treasury gains 0.60 ETH, but DepositSweptNative MUST report ONLY 0.10 ETH (receiver's actual forwarded balance).
        bytes32 s2 = hub.computeSalt(502);
        address dep2 = hub.predictDepositAddress(s2);
        tricky.mint(dep2, 200e6);
        vm.deal(dep2, 0.10 ether);
        tricky.configureSideEffects(0, 0.50 ether);

        uint256 tBefore2 = TREASURY_1.balance;
        vm.expectEmit(true, true, true, true, address(hub));
        emit KedayaDepositHubV3.DepositSweptERC20(s2, dep2, address(tricky), TREASURY_1, 200e6);
        vm.expectEmit(true, true, true, true, address(hub));
        emit KedayaDepositHubV3.DepositSweptNative(s2, dep2, TREASURY_1, 0.10 ether);
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(s2, address(tricky)), 200e6);
        assertEq(TREASURY_1.balance - tBefore2, 0.60 ether);
        assertEq(dep2.balance, 0);

        // (c) Same invariant on rescueERC20: starting from 0 native + force-send 0.15 ETH + direct treasury 0.40 ETH
        //     -> Rescued native event emits exact 0.15 ETH, NOT 0.55 ETH.
        bytes32 s3 = hub.computeSalt(503);
        address dep3 = hub.predictDepositAddress(s3);
        tricky.mint(dep3, 300e6);
        assertEq(dep3.balance, 0);
        tricky.configureSideEffects(0.15 ether, 0.40 ether);

        uint256 tBefore3 = TREASURY_1.balance;
        vm.expectEmit(true, true, true, true, address(hub));
        emit KedayaDepositHubV3.Rescued(s3, dep3, address(tricky), TREASURY_1, 300e6);
        vm.expectEmit(true, true, true, true, address(hub));
        emit KedayaDepositHubV3.Rescued(s3, dep3, address(0), TREASURY_1, 0.15 ether);
        vm.prank(OWNER);
        assertEq(hub.rescueERC20(s3, address(tricky)), 300e6);
        assertEq(TREASURY_1.balance - tBefore3, 0.55 ether);
        assertEq(dep3.balance, 0);

        // (d) Token attempting to spoof reportNativeSwept mid-transfer MUST revert UnauthorizedSweepContext.
        AdvV3ReentrantERC20 evil = new AdvV3ReentrantERC20();
        vm.prank(OWNER);
        hub.setTokenAllowed(address(evil), true);
        bytes32 s4 = hub.computeSalt(504);
        evil.mint(hub.predictDepositAddress(s4), 50e6);
        evil.arm(address(hub), abi.encodeCall(KedayaDepositHubV3.reportNativeSwept, (999 ether)));
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(s4, address(evil)), 50e6);
        assertTrue(evil.attempted());
        assertFalse(evil.reenterSucceeded());
        assertEq(bytes4(evil.reenterReturnData()), KedayaDepositHubV3.UnauthorizedSweepContext.selector);
    }

    // 2. Malicious ERC-777 token trying to reenter `consumeSweepContext`, `sweepERC20`,
    //    `sweepNative`, `rescueERC20`, `rescueHubNative`, `executeTreasuryChange`, `executeUpgrade`
    function test_Exploit_MaliciousTokenReentrancyFullyBlocked() public {
        AdvV3ReentrantERC20 evil = new AdvV3ReentrantERC20();
        vm.prank(OWNER);
        hub.setTokenAllowed(address(evil), true);

        // (a) Reenter consumeSweepContext() mid-transfer: already cleared BEFORE returning (CEI)!
        bytes32 s1 = hub.computeSalt(100);
        address dep1 = hub.predictDepositAddress(s1);
        evil.mint(dep1, 100e6);
        evil.arm(address(hub), abi.encodeCall(KedayaDepositHubV3.consumeSweepContext, ()));
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(s1, address(evil)), 100e6);
        assertTrue(evil.attempted());
        assertFalse(evil.reenterSucceeded());
        assertEq(bytes4(evil.reenterReturnData()), KedayaDepositHubV3.UnauthorizedSweepContext.selector);

        // (b) Reenter sweepERC20() on another deposit -> blocked by nonReentrant!
        bytes32 s2 = hub.computeSalt(101);
        bytes32 s3 = hub.computeSalt(102);
        evil.mint(hub.predictDepositAddress(s2), 100e6);
        evil.mint(hub.predictDepositAddress(s3), 100e6);
        evil.arm(address(hub), abi.encodeCall(KedayaDepositHubV3.sweepERC20, (s3, address(evil))));
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(s2, address(evil)), 100e6);
        assertTrue(evil.attempted());
        assertFalse(evil.reenterSucceeded());
        assertEq(bytes4(evil.reenterReturnData()), KedayaDepositHubV3.Reentrancy.selector);

        // (c) Reenter sweepNative() -> blocked by nonReentrant!
        bytes32 s4 = hub.computeSalt(103);
        evil.mint(hub.predictDepositAddress(s4), 100e6);
        evil.arm(address(hub), abi.encodeCall(KedayaDepositHubV3.sweepNative, (s4)));
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(s4, address(evil)), 100e6);
        assertTrue(evil.attempted());
        assertFalse(evil.reenterSucceeded());
        assertEq(bytes4(evil.reenterReturnData()), KedayaDepositHubV3.Reentrancy.selector);

        // (d) Reenter executeTreasuryChange() -> blocked by nonReentrant!
        bytes32 s5 = hub.computeSalt(104);
        evil.mint(hub.predictDepositAddress(s5), 100e6);
        evil.arm(address(hub), abi.encodeCall(KedayaDepositHubV3.executeTreasuryChange, ()));
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(s5, address(evil)), 100e6);
        assertTrue(evil.attempted());
        assertFalse(evil.reenterSucceeded());
        assertEq(bytes4(evil.reenterReturnData()), KedayaDepositHubV3.Reentrancy.selector);
    }

    // 3. Lying / false-return / 100%-fee ERC-20 MUST revert and leave deposit & native funds untouched
    function test_Exploit_LyingAndZeroDeltaTokensRevertAtomically() public {
        AdvV3FalseReturnERC20 falseTok = new AdvV3FalseReturnERC20();
        AdvV3NoOpERC20 noopTok = new AdvV3NoOpERC20();
        AdvV3100PctFeeERC20 fee100Tok = new AdvV3100PctFeeERC20();

        vm.startPrank(OWNER);
        hub.setTokenAllowed(address(falseTok), true);
        hub.setTokenAllowed(address(noopTok), true);
        hub.setTokenAllowed(address(fee100Tok), true);
        vm.stopPrank();

        bytes32 s1 = hub.computeSalt(200);
        bytes32 s2 = hub.computeSalt(201);
        bytes32 s3 = hub.computeSalt(202);
        address d1 = hub.predictDepositAddress(s1);
        address d2 = hub.predictDepositAddress(s2);
        address d3 = hub.predictDepositAddress(s3);

        falseTok.mint(d1, 100e6);
        noopTok.mint(d2, 100e6);
        fee100Tok.mint(d3, 100e6);
        vm.deal(d1, 0.5 ether);
        vm.deal(d2, 0.5 ether);
        vm.deal(d3, 0.5 ether);

        vm.startPrank(OPERATOR);
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositReceiverV3.TokenTransferFailed.selector, address(falseTok)
            )
        );
        hub.sweepERC20(s1, address(falseTok));

        vm.expectRevert(
            abi.encodeWithSelector(KedayaDepositHubV3.TokenTransferFailed.selector, address(noopTok))
        );
        hub.sweepERC20(s2, address(noopTok));

        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV3.TokenTransferFailed.selector, address(fee100Tok)
            )
        );
        hub.sweepERC20(s3, address(fee100Tok));
        vm.stopPrank();

        // Atomic rollback: native balances, token balances, and zero receiver code all preserved.
        assertEq(d1.balance, 0.5 ether);
        assertEq(d2.balance, 0.5 ether);
        assertEq(d3.balance, 0.5 ether);
        assertEq(TREASURY_1.balance, 0);
        assertEq(d1.code.length, 0);
        assertEq(d2.code.length, 0);
        assertEq(d3.code.length, 0);
    }

    // 4. ReceiverV3 rejects bad treasury addresses (0, self, hub) directly
    function test_Exploit_ReceiverV3RejectsInvalidTreasury() public {
        AdvV3BadContextHub badHub = new AdvV3BadContextHub();

        badHub.configure(address(0), payable(address(0)));
        vm.expectRevert(KedayaDepositReceiverV3.InvalidTreasury.selector);
        badHub.deployReceiver(bytes32(uint256(1)));

        badHub.configure(address(0), payable(address(badHub)));
        vm.expectRevert(KedayaDepositReceiverV3.InvalidTreasury.selector);
        badHub.deployReceiver(bytes32(uint256(2)));

        // treasury == address(this) (deposit address itself)
        bytes32 saltSelf = bytes32(uint256(3));
        bytes32 initHash = keccak256(type(KedayaDepositReceiverV3).creationCode);
        address predictedSelf = address(
            uint160(
                uint256(
                    keccak256(abi.encodePacked(bytes1(0xff), address(badHub), saltSelf, initHash))
                )
            )
        );
        badHub.configure(address(0), payable(predictedSelf));
        vm.expectRevert(KedayaDepositReceiverV3.InvalidTreasury.selector);
        badHub.deployReceiver(saltSelf);
    }

    // 5. Compromised Operator privilege isolation (cannot touch governance, rescues, or unlisted tokens)
    function test_Exploit_CompromisedOperatorCannotEscalate() public {
        AdvV3StandardERC20 unlisted = new AdvV3StandardERC20();
        bytes32 salt = hub.computeSalt(300);
        unlisted.mint(hub.predictDepositAddress(salt), 100e6);

        bytes32 emptyHash = hub.EMPTY_INIT_CALL_HASH();
        vm.startPrank(OPERATOR);
        vm.expectRevert(
            abi.encodeWithSelector(KedayaDepositHubV3.TokenNotAllowed.selector, address(unlisted))
        );
        hub.sweepERC20(salt, address(unlisted));

        vm.expectRevert(KedayaDepositHubV3.OnlyOwner.selector);
        hub.scheduleTreasuryChange(ATTACKER);

        vm.expectRevert(KedayaDepositHubV3.OnlyOwner.selector);
        hub.scheduleUpgrade(address(impl), emptyHash);

        vm.expectRevert(KedayaDepositHubV3.OnlyOwner.selector);
        hub.transferOwnership(ATTACKER);

        vm.expectRevert(KedayaDepositHubV3.OnlyOwner.selector);
        hub.setTokenAllowed(address(unlisted), true);

        vm.expectRevert(KedayaDepositHubV3.OnlyOwnerOrTreasury.selector);
        hub.rescueERC20(salt, address(unlisted));

        vm.expectRevert(KedayaDepositHubV3.OnlyOwnerOrTreasury.selector);
        hub.rescueNative(salt);

        vm.expectRevert(KedayaDepositHubV3.OnlySelf.selector);
        hub._execSweepERC20(salt, address(usdc));

        vm.expectRevert(KedayaDepositHubV3.OnlySelf.selector);
        hub._execSweepNative(salt);
        vm.stopPrank();
    }

    // 6. UUPS upgrade attacks: non-UUPS, bait-and-switch UUID, wrong initData hash, reentrant initData, bare impl upgrade
    function test_Exploit_UUPSUpgradeDefenses() public {
        AdvV3NonUUPS nonUups = new AdvV3NonUUPS();
        AdvV3BaitAndSwitchUUIDImpl bait = new AdvV3BaitAndSwitchUUIDImpl(hub.IMPLEMENTATION_SLOT());
        AdvV3ReentrantUpgradeImpl reentImpl = new AdvV3ReentrantUpgradeImpl();

        bytes32 emptyHash = hub.EMPTY_INIT_CALL_HASH();
        // Bare implementation rejects scheduleUpgrade / executeUpgrade / cancelUpgrade.
        vm.prank(OWNER);
        vm.expectRevert(KedayaDepositHubV3.OnlyOwner.selector);
        impl.scheduleUpgrade(address(reentImpl), emptyHash);

        // Non-UUPS target rejected at schedule time.
        vm.prank(OWNER);
        vm.expectRevert(
            abi.encodeWithSelector(KedayaDepositHubV3.InvalidImplementation.selector, address(nonUups))
        );
        hub.scheduleUpgrade(address(nonUups), emptyHash);

        // Bait-and-switch UUID passes schedule, then flips UUID before execute -> blocked!
        vm.prank(OWNER);
        hub.scheduleUpgrade(address(bait), emptyHash);
        bait.setUUID(bytes32(uint256(0xbad)));
        vm.warp(vm.getBlockTimestamp() + DELAY_48H);
        vm.prank(OWNER);
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV3.UnsupportedProxiableUUID.selector, bytes32(uint256(0xbad))
            )
        );
        hub.executeUpgrade("");

        // Wrong initData hash rejected.
        bytes memory goodInit = abi.encodeCall(
            AdvV3ReentrantUpgradeImpl.maliciousInit,
            (abi.encodeCall(KedayaDepositHubV3.executeTreasuryChange, ()))
        );
        vm.prank(OWNER);
        hub.scheduleUpgrade(address(reentImpl), keccak256(goodInit));
        vm.warp(vm.getBlockTimestamp() + DELAY_48H);
        vm.prank(OWNER);
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV3.UpgradeCallHashMismatch.selector,
                keccak256(goodInit),
                keccak256("tampered")
            )
        );
        hub.executeUpgrade("tampered");

        // Reentrant initData is blocked by `executeUpgrade`'s `nonReentrant` guard.
        vm.prank(OWNER);
        hub.executeUpgrade(goodInit);
        assertEq(hub.hubVersion(), 4);
    }

    // 7. Zero storage collision across V3 -> V4 upgrade & pendingSweep* slots stay 0
    function test_Exploit_ZeroStorageCollisionAndCleanTransientSlots() public {
        AdvV3NextStorageImpl v4 = new AdvV3NextStorageImpl();
        bytes32 slotImpl = hub.IMPLEMENTATION_SLOT();
        bytes32 slotV3 = hub.STORAGE_SLOT();
        bytes32 slotV4 = v4.V4_SLOT();

        assertTrue(slotImpl != slotV3 && slotImpl != slotV4 && slotV3 != slotV4);
        assertEq(vm.load(address(hub), bytes32(0)), bytes32(0));

        // Sweep first to exercise pendingSweep* slots and verify they are zeroed out cleanly.
        bytes32 s = hub.computeSalt(400);
        usdc.mint(hub.predictDepositAddress(s), 50e6);
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(s, address(usdc)), 50e6);

        // Verify pendingSweepDeposit, pendingSweepToken, pendingSweepTreasury slots (slot+9, +10, +11) are zero!
        assertEq(vm.load(address(hub), bytes32(uint256(slotV3) + 9)), bytes32(0));
        assertEq(vm.load(address(hub), bytes32(uint256(slotV3) + 10)), bytes32(0));
        assertEq(vm.load(address(hub), bytes32(uint256(slotV3) + 11)), bytes32(0));

        // Upgrade V3 -> V4 writing heavy sentinels.
        bytes memory initV4Data = abi.encodeCall(
            AdvV3NextStorageImpl.initV4, (type(uint256).max - 13, 0xabcdef0123456789)
        );
        vm.prank(OWNER);
        hub.scheduleUpgrade(address(v4), keccak256(initV4Data));
        vm.warp(vm.getBlockTimestamp() + DELAY_48H);
        vm.prank(OWNER);
        hub.executeUpgrade(initV4Data);

        assertEq(vm.load(address(hub), bytes32(0)), bytes32(0));
        assertEq(address(uint160(uint256(vm.load(address(hub), slotImpl)))), address(v4));
        assertEq(hub.treasury(), TREASURY_1);
        assertEq(hub.owner(), OWNER);
        assertEq(hub.governanceDelay(), DELAY_48H);
        assertTrue(hub.isOperator(OPERATOR));
        assertTrue(hub.isTokenAllowed(address(usdc)));

        (uint256 sA, uint256 sB) = AdvV3NextStorageImpl(address(hub)).readSentinels();
        assertEq(sA, type(uint256).max - 13);
        assertEq(sB, 0xabcdef0123456789);
    }
}

// =============================================================================
// Foundry Stateful Invariant Fuzzing for Mode 3 V3
// =============================================================================

contract HubV3InvariantHandler {
    IVmAdvV3 private constant vm = IVmAdvV3(address(uint160(uint256(keccak256("hevm cheat code")))));

    uint256 public constant NUM_SLOTS = 8;
    uint256 public constant NUM_TREASURIES = 3;

    KedayaDepositHubV3 public immutable hub;
    KedayaDepositHubV3 public immutable implV3;
    AdvV3NextStorageImpl public immutable implV4;
    AdvV3StandardERC20 public immutable usdc;
    AdvV3VoidUSDT public immutable usdt;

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
        KedayaDepositHubV3 hub_,
        KedayaDepositHubV3 implV3_,
        AdvV3NextStorageImpl implV4_,
        AdvV3StandardERC20 usdc_,
        AdvV3VoidUSDT usdt_,
        address owner_,
        address operator_,
        address attacker_,
        address[3] memory treasuries_
    ) {
        hub = hub_;
        implV3 = implV3_;
        implV4 = implV4_;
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
        uint256 nextTs = vm.getBlockTimestamp() + dt;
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
        address nextImpl = currentImpl == address(implV3) ? address(implV4) : address(implV3);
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
        uint256 nextTs = vm.getBlockTimestamp() + dt;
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

    function attackerProbes(uint8 actionSeed, uint8 slotSeed) external {
        uint256 idx = uint256(slotSeed) % NUM_SLOTS;
        uint256 act = uint256(actionSeed) % 5;

        if (act == 0) {
            vm.prank(attacker);
            (bool ok,) =
                address(hub).call(abi.encodeCall(KedayaDepositHubV3.consumeSweepContext, ()));
            require(!ok, "attacker consumeSweepContext must fail");
        } else if (act == 1) {
            vm.prank(attacker);
            (bool ok,) = address(hub)
                .call(abi.encodeCall(KedayaDepositHubV3.sweepERC20, (salts[idx], address(usdc))));
            require(!ok, "attacker sweepERC20 must fail");
        } else if (act == 2) {
            vm.prank(operator);
            (bool ok,) = address(hub)
                .call(abi.encodeCall(KedayaDepositHubV3.scheduleTreasuryChange, (attacker)));
            require(!ok, "operator scheduleTreasuryChange must fail");
        } else if (act == 3) {
            vm.prank(operator);
            (bool ok,) =
                address(hub).call(abi.encodeCall(KedayaDepositHubV3.rescueNative, (salts[idx])));
            require(!ok, "operator rescueNative must fail");
        } else {
            vm.prank(attacker);
            (bool ok,) = address(implV3)
                .call(abi.encodeCall(KedayaDepositHubV3.initialize, (attacker, attacker, 0)));
            require(!ok, "bare impl init must fail");
        }
    }
}

contract KedayaDepositHubV3InvariantTest {
    IVmAdvV3 private constant vm = IVmAdvV3(address(uint160(uint256(keccak256("hevm cheat code")))));

    address private constant OWNER = address(0x1001);
    address private constant OPERATOR = address(0x2001);
    address private constant ATTACKER = address(0x9999);
    address private constant TREASURY_A = address(0xC01D);
    address private constant TREASURY_B = address(0xC02D);
    address private constant TREASURY_C = address(0xC03D);

    KedayaDepositHubV3 private hub;
    AdvV3StandardERC20 private usdc;
    AdvV3VoidUSDT private usdt;
    HubV3InvariantHandler private handler;

    bytes32 private initialInitCodeHash;
    address[8] private initialDepositAddrs;
    address[] private _targetContracts;

    function setUp() public {
        vm.warp(1_700_000_000);
        KedayaDepositHubV3 implV3 = new KedayaDepositHubV3();
        AdvV3NextStorageImpl implV4 = new AdvV3NextStorageImpl();

        KedayaDepositHubProxy proxy = new KedayaDepositHubProxy(
            address(implV3),
            abi.encodeCall(KedayaDepositHubV3.initialize, (TREASURY_A, OWNER, 48 hours))
        );
        hub = KedayaDepositHubV3(address(proxy));
        usdc = new AdvV3StandardERC20();
        usdt = new AdvV3VoidUSDT();

        vm.startPrank(OWNER);
        hub.setOperator(OPERATOR, true);
        hub.setTokenAllowed(address(usdc), true);
        hub.setTokenAllowed(address(usdt), true);
        vm.stopPrank();

        address[3] memory treasuries = [TREASURY_A, TREASURY_B, TREASURY_C];
        handler = new HubV3InvariantHandler(
            hub, implV3, implV4, usdc, usdt, OWNER, OPERATOR, ATTACKER, treasuries
        );

        initialInitCodeHash = hub.initCodeHash();
        for (uint256 i = 0; i < 8; ++i) {
            initialDepositAddrs[i] = hub.predictDepositAddress(hub.computeSalt(uint64(i)));
        }

        _targetContracts.push(address(handler));
    }

    function targetContracts() public view returns (address[] memory) {
        return _targetContracts;
    }

    function invariant_v3DepositAddressesAlwaysCleanEOA() public view {
        for (uint256 i = 0; i < 8; ++i) {
            require(initialDepositAddrs[i].code.length == 0, "deposit address retained code");
        }
    }

    function invariant_v3PendingSweepContextAlwaysCleared() public view {
        bytes32 root = hub.STORAGE_SLOT();
        require(vm.load(address(hub), bytes32(uint256(root) + 9)) == bytes32(0), "dangling pendingSweepDeposit");
        require(vm.load(address(hub), bytes32(uint256(root) + 10)) == bytes32(0), "dangling pendingSweepToken");
        require(vm.load(address(hub), bytes32(uint256(root) + 11)) == bytes32(0), "dangling pendingSweepTreasury");
        require(vm.load(address(hub), bytes32(uint256(root) + 12)) == bytes32(0), "dangling pendingSweepReportDeposit");
        require(vm.load(address(hub), bytes32(uint256(root) + 13)) == bytes32(0), "dangling pendingSweepNativeReported");
    }

    function invariant_v3AttackerAndOperatorNeverProfit() public view {
        require(usdc.balanceOf(ATTACKER) == 0, "attacker gained USDC");
        require(usdt.balanceOf(ATTACKER) == 0, "attacker gained USDT");
        require(ATTACKER.balance == 0, "attacker gained native");
        require(usdc.balanceOf(OPERATOR) == 0, "operator gained USDC");
        require(usdt.balanceOf(OPERATOR) == 0, "operator gained USDT");
        require(OPERATOR.balance == 0, "operator gained native");
    }

    function invariant_v3TreasuryAndOwnerIntegrity() public view {
        address t = hub.treasury();
        require(t != address(0) && t != address(hub), "invalid treasury");
        require(handler.isKnownTreasury(t), "unknown treasury");
        require(hub.owner() == OWNER, "owner hijacked");
    }

    function invariant_v3DepositAddressAndInitHashPermanent() public view {
        require(hub.initCodeHash() == initialInitCodeHash, "initCodeHash drifted");
        for (uint256 i = 0; i < 8; ++i) {
            require(
                hub.predictDepositAddress(hub.computeSalt(uint64(i))) == initialDepositAddrs[i],
                "deposit address drifted"
            );
        }
    }

    function invariant_v3ConservationOfFunds() public view {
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
