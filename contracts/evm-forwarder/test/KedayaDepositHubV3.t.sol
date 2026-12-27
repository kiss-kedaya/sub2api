// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

import {KedayaDepositReceiverV3, IKedayaSweepContextV3} from "../src/KedayaDepositReceiverV3.sol";
import {KedayaDepositHubProxy, IKedayaUUPS} from "../src/KedayaDepositHubProxy.sol";
import {KedayaDepositHubV3} from "../src/KedayaDepositHubV3.sol";
import {HubV3DeployVerifier} from "../script/DeployV3.s.sol";

/// @notice Minimal Foundry VM cheatcode interface (zero external submodules).
interface IVmV3 {
    function prank(address msgSender) external;
    function startPrank(address msgSender) external;
    function stopPrank() external;
    function deal(address account, uint256 newBalance) external;
    function warp(uint256 newTimestamp) external;
    function getBlockTimestamp() external view returns (uint256);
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

/// @dev Standard boolean-return ERC-20 mock.
contract MockV3StandardERC20 {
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
contract MockV3VoidUSDT {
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

/// @dev 1%-fee ERC-20 for exact treasury balance-delta accounting checks.
contract MockV3FeeOnTransferERC20 {
    mapping(address => uint256) public balanceOf;
    event Transfer(address indexed from, address indexed to, uint256 value);

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
        emit Transfer(address(0), to, amount);
    }

    function transfer(address to, uint256 amount) external returns (bool) {
        require(balanceOf[msg.sender] >= amount, "insufficient");
        uint256 net = amount - (amount / 100);
        balanceOf[msg.sender] -= amount;
        balanceOf[to] += net;
        emit Transfer(msg.sender, to, net);
        return true;
    }
}

/// @dev Reverting ERC-20 used for batch fault-isolation tests.
contract MockV3RevertingERC20 {
    mapping(address => uint256) public balanceOf;

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
    }

    function transfer(address, uint256) external pure returns (bool) {
        revert("transfer blocked");
    }
}

/// @dev Smart-contract treasury whose `receive()` reverts (proves `selfdestruct(treasury)` still succeeds).
contract MockV3NonPayableContractTreasury {
    function ping() external pure returns (uint256) {
        return 1;
    }
}

/// @dev Smart-contract treasury simulating a Safe multisig (> 2,300 gas in `receive`).
contract MockV3SafeTreasury {
    uint256 public receivedCount;
    uint256 public totalReceived;

    receive() external payable {
        receivedCount += 1;
        totalReceived += msg.value;
    }
}

/// @dev Simulates a legacy contract/exchange sender using 2,300-gas `.transfer()` / `.send()`.
contract StipendSenderV3 {
    function sendWith2300GasTransfer(address payable to) external payable {
        to.transfer(msg.value);
    }

    function sendWith2300GasSend(address payable to) external payable returns (bool) {
        return to.send(msg.value);
    }
}

/// @dev Valid future V4 UUPS implementation preserving V3 ERC-7201 storage and ReceiverV3 bytecode.
contract KedayaDepositHubV4FutureMock is KedayaDepositHubV3 {
    bytes32 public constant V4_STORAGE_SLOT = bytes32(
        uint256(keccak256(abi.encode(uint256(keccak256("kedaya.storage.DepositHubV4")) - 1)))
            & ~uint256(0xff)
    );

    struct V4Storage {
        uint256 tag;
        string note;
    }

    event V4Initialized(uint256 tag);

    function hubVersion() external pure virtual override returns (uint256) {
        return 4;
    }

    function initializeV4(uint256 tag_, string calldata note_) external reinitializer(2) {
        V4Storage storage $ = _getV4Storage();
        $.tag = tag_;
        $.note = note_;
        emit V4Initialized(tag_);
    }

    function v4Tag() external view returns (uint256) {
        return _getV4Storage().tag;
    }

    function v4Note() external view returns (string memory) {
        return _getV4Storage().note;
    }

    function _getV4Storage() private pure returns (V4Storage storage $) {
        bytes32 slot = V4_STORAGE_SLOT;
        assembly {
            $.slot := slot
        }
    }
}

/// @dev Second valid upgrade target for testing empty-initData V4 -> V5 upgrade.
contract KedayaDepositHubV5FutureMock is KedayaDepositHubV4FutureMock {
    function hubVersion() external pure override returns (uint256) {
        return 5;
    }
}

/// @dev Real EVM CREATE2 factory for testing deterministic `DeployV3` address prediction.
contract MockCreate2FactoryV3 {
    function deployImpl(bytes32 implSalt) external returns (KedayaDepositHubV3) {
        return new KedayaDepositHubV3{salt: implSalt}();
    }

    function deployProxy(bytes32 proxySalt, address implementation_, bytes memory initData_)
        external
        returns (KedayaDepositHubProxy)
    {
        return new KedayaDepositHubProxy{salt: proxySalt}(implementation_, initData_);
    }
}

contract KedayaDepositHubV3Test {
    IVmV3 private constant vm = IVmV3(address(uint160(uint256(keccak256("hevm cheat code")))));

    address private constant OWNER = address(0x1001);
    address private constant NEW_OWNER = address(0x1002);
    address private constant OPERATOR = address(0x2001);
    address private constant ATTACKER = address(0x9999);
    address private constant TREASURY_1 = address(0xC01D);
    address private constant TREASURY_2 = address(0xC02D);
    uint64 private constant DELAY_48H = 48 hours;

    KedayaDepositHubV3 private impl;
    KedayaDepositHubProxy private proxy;
    KedayaDepositHubV3 private hub;
    MockV3StandardERC20 private usdc;
    MockV3VoidUSDT private usdt;
    MockV3FeeOnTransferERC20 private fot;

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

    function setUp() public {
        vm.warp(1_700_000_000);
        impl = new KedayaDepositHubV3();
        bytes memory initData =
            abi.encodeCall(KedayaDepositHubV3.initialize, (TREASURY_1, OWNER, DELAY_48H));
        proxy = new KedayaDepositHubProxy(address(impl), initData);
        hub = KedayaDepositHubV3(address(proxy));

        usdc = new MockV3StandardERC20();
        usdt = new MockV3VoidUSDT();
        fot = new MockV3FeeOnTransferERC20();

        vm.startPrank(OWNER);
        hub.setOperator(OPERATOR, true);
        hub.setTokenAllowed(address(usdc), true);
        hub.setTokenAllowed(address(usdt), true);
        hub.setTokenAllowed(address(fot), true);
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

    function assertEq(string memory a, string memory b) internal pure {
        require(keccak256(bytes(a)) == keccak256(bytes(b)), "string mismatch");
    }

    function assertTrue(bool v) internal pure {
        require(v, "expected true");
    }

    function assertFalse(bool v) internal pure {
        require(!v, "expected false");
    }

    // -------------------------------------------------------------------------
    // 1. Initialization, ERC-7201 Slot Formula, Metadata & Salt/Address Parity
    // -------------------------------------------------------------------------

    function test_InitialStateAndMetadataParity() public view {
        assertEq(hub.hubVersion(), 3);
        assertEq(hub.factory(), address(hub));
        assertEq(hub.implementation(), address(impl));
        assertEq(hub.treasury(), TREASURY_1);
        assertEq(hub.owner(), OWNER);
        assertEq(hub.pendingOwner(), address(0));
        assertEq(hub.ownershipEffectiveAt(), 0);
        assertEq(hub.governanceDelay(), DELAY_48H);
        assertTrue(hub.enforceTokenAllowlist());
        assertFalse(hub.paused());
        assertTrue(hub.isOperator(OPERATOR));
        assertFalse(hub.isOperator(ATTACKER));
        assertTrue(hub.isTokenAllowed(address(usdc)));
        assertTrue(hub.isTokenAllowed(address(usdt)));

        // ERC-7201 formula check.
        bytes32 expectedSlot = bytes32(
            uint256(keccak256(abi.encode(uint256(keccak256("kedaya.storage.DepositHubV3")) - 1)))
                & ~uint256(0xff)
        );
        assertEq(hub.STORAGE_SLOT(), expectedSlot);

        // EIP-1967 implementation slot check.
        bytes32 expectedImplSlot = bytes32(uint256(keccak256("eip1967.proxy.implementation")) - 1);
        assertEq(hub.IMPLEMENTATION_SLOT(), expectedImplSlot);
        assertEq(impl.proxiableUUID(), expectedImplSlot);

        // Receiver initCodeHash has zero constructor arguments and matches ReceiverV3 creationCode.
        bytes32 expectedInitHash = keccak256(type(KedayaDepositReceiverV3).creationCode);
        assertEq(hub.initCodeHash(), expectedInitHash);
        assertEq(impl.initCodeHash(), expectedInitHash);

        // Salt & CREATE2 address parity with Go crypto.CreateAddress2(hubProxy, salt, initCodeHash).
        bytes32 salt0 = hub.computeSalt(0);
        assertEq(salt0, keccak256(abi.encodePacked("kedaya:deposit:v1:", uint64(0))));
        address predicted = hub.predictDepositAddress(salt0);
        address manual = address(
            uint160(
                uint256(
                    keccak256(abi.encodePacked(bytes1(0xff), address(hub), salt0, expectedInitHash))
                )
            )
        );
        assertEq(predicted, manual);
        assertEq(predicted.code.length, 0);
    }

    function test_CannotReinitializeProxyOrBareImplementation() public {
        vm.expectRevert(KedayaDepositHubV3.InvalidInitialization.selector);
        hub.initialize(ATTACKER, ATTACKER, 0);

        vm.expectRevert(KedayaDepositHubV3.InvalidInitialization.selector);
        impl.initialize(ATTACKER, ATTACKER, 0);

        // proxiableUUID MUST revert when called through proxy (ERC-1822 rule).
        vm.expectRevert(KedayaDepositHubV3.MustNotBeCalledThroughDelegatecall.selector);
        hub.proxiableUUID();
    }

    // -------------------------------------------------------------------------
    // 2. Ephemeral ERC-20 Sweeps (Standard, Void USDT, Fee-on-Transfer, Co-Native)
    // -------------------------------------------------------------------------

    function test_SweepERC20_StandardVoidAndFeeOnTransfer() public {
        bytes32 saltStd = hub.computeSalt(10);
        bytes32 saltVoid = hub.computeSalt(11);
        bytes32 saltFot = hub.computeSalt(12);
        address depStd = hub.predictDepositAddress(saltStd);
        address depVoid = hub.predictDepositAddress(saltVoid);
        address depFot = hub.predictDepositAddress(saltFot);

        // Zero balance returns 0 without deploying.
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(saltStd, address(usdc)), 0);
        assertEq(depStd.code.length, 0);

        usdc.mint(depStd, 250e6);
        usdt.mint(depVoid, 125e6);
        fot.mint(depFot, 1_000e6);

        // Standard ERC-20 sweep.
        vm.expectEmit(true, true, true, true, address(hub));
        emit DepositSweptERC20(saltStd, depStd, address(usdc), TREASURY_1, 250e6);
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(saltStd, address(usdc)), 250e6);
        assertEq(usdc.balanceOf(depStd), 0);
        assertEq(usdc.balanceOf(TREASURY_1), 250e6);

        // Void-return USDT sweep.
        vm.expectEmit(true, true, true, true, address(hub));
        emit DepositSweptERC20(saltVoid, depVoid, address(usdt), TREASURY_1, 125e6);
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(saltVoid, address(usdt)), 125e6);
        assertEq(usdt.balanceOf(depVoid), 0);
        assertEq(usdt.balanceOf(TREASURY_1), 125e6);

        // 1% fee-on-transfer ERC-20 emits exact treasury received delta (990e6).
        vm.expectEmit(true, true, true, true, address(hub));
        emit DepositSweptERC20(saltFot, depFot, address(fot), TREASURY_1, 990e6);
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(saltFot, address(fot)), 990e6);
        assertEq(fot.balanceOf(depFot), 0);
        assertEq(fot.balanceOf(TREASURY_1), 990e6);
    }

    function test_SweepERC20_WithIncidentalNativeEmitsBothEvents() public {
        bytes32 salt = hub.computeSalt(20);
        address dep = hub.predictDepositAddress(salt);

        usdc.mint(dep, 500e6);
        vm.deal(dep, 0.25 ether);

        // Both DepositSweptERC20 and DepositSweptNative MUST be emitted atomically.
        vm.expectEmit(true, true, true, true, address(hub));
        emit DepositSweptERC20(salt, dep, address(usdc), TREASURY_1, 500e6);
        vm.expectEmit(true, true, true, true, address(hub));
        emit DepositSweptNative(salt, dep, TREASURY_1, 0.25 ether);

        vm.prank(OPERATOR);
        uint256 swept = hub.sweepERC20(salt, address(usdc));
        assertEq(swept, 500e6);
        assertEq(usdc.balanceOf(TREASURY_1), 500e6);
        assertEq(TREASURY_1.balance, 0.25 ether);
        assertEq(dep.balance, 0);
    }

    function test_SweepNative_WorksFor2300GasStipendAndNonPayableContractTreasury() public {
        MockV3NonPayableContractTreasury nonPayableTreasury = new MockV3NonPayableContractTreasury();
        KedayaDepositHubProxy customProxy = new KedayaDepositHubProxy(
            address(impl),
            abi.encodeCall(
                KedayaDepositHubV3.initialize, (address(nonPayableTreasury), OWNER, DELAY_48H)
            )
        );
        KedayaDepositHubV3 customHub = KedayaDepositHubV3(address(customProxy));
        vm.prank(OWNER);
        customHub.setOperator(OPERATOR, true);

        bytes32 salt = customHub.computeSalt(30);
        address dep = customHub.predictDepositAddress(salt);

        // Deposit via strict 2,300-gas .transfer() and .send() succeeds because dep has code=0x.
        StipendSenderV3 sender = new StipendSenderV3();
        vm.deal(address(this), 2 ether);
        sender.sendWith2300GasTransfer{value: 0.4 ether}(payable(dep));
        assertTrue(sender.sendWith2300GasSend{value: 0.6 ether}(payable(dep)));
        assertEq(dep.balance, 1 ether);

        // Even though treasury contract has NO receive()/fallback(), selfdestruct(treasury) delivers 100%!
        vm.expectEmit(true, true, true, true, address(customHub));
        emit DepositSweptNative(salt, dep, address(nonPayableTreasury), 1 ether);
        vm.prank(OPERATOR);
        assertEq(customHub.sweepNative(salt), 1 ether);
        assertEq(address(nonPayableTreasury).balance, 1 ether);
        assertEq(dep.balance, 0);

        // Zero balance native sweep is idempotent.
        vm.prank(OPERATOR);
        assertEq(customHub.sweepNative(salt), 0);
    }

    function test_BatchSweeps_IsolateFaultsAndSameTxDuplicateSalt() public {
        MockV3RevertingERC20 badToken = new MockV3RevertingERC20();
        vm.prank(OWNER);
        hub.setTokenAllowed(address(badToken), true);

        bytes32 saltA = hub.computeSalt(40);
        bytes32 saltB = hub.computeSalt(41);
        address depA = hub.predictDepositAddress(saltA);
        address depB = hub.predictDepositAddress(saltB);

        usdc.mint(depA, 100e6);
        badToken.mint(depB, 200e6);
        // Same saltA with second token USDT inside the SAME transaction: item 0 succeeds,
        // item 2 fails cleanly via BatchSweepFailed (same-tx EIP-6780 collision) without reverting item 0!
        usdt.mint(depA, 300e6);

        bytes32[] memory salts = new bytes32[](3);
        address[] memory tokens = new address[](3);
        salts[0] = saltA;
        tokens[0] = address(usdc);
        salts[1] = saltB;
        tokens[1] = address(badToken);
        salts[2] = saltA;
        tokens[2] = address(usdt);

        vm.prank(OPERATOR);
        uint256[] memory amounts = hub.sweepERC20Batch(salts, tokens);
        assertEq(amounts[0], 100e6);
        assertEq(amounts[1], 0);
        assertEq(amounts[2], 0);
        assertEq(usdc.balanceOf(TREASURY_1), 100e6);
        // Reverting items left funds untouched on deposit addresses.
        assertEq(badToken.balanceOf(depB), 200e6);
        assertEq(usdt.balanceOf(depA), 300e6);

        // Native batch with distinct salts.
        bytes32 saltN1 = hub.computeSalt(42);
        bytes32 saltN2 = hub.computeSalt(43);
        vm.deal(hub.predictDepositAddress(saltN1), 0.3 ether);
        vm.deal(hub.predictDepositAddress(saltN2), 0.7 ether);

        bytes32[] memory nSalts = new bytes32[](2);
        nSalts[0] = saltN1;
        nSalts[1] = saltN2;
        vm.prank(OPERATOR);
        uint256[] memory nAmounts = hub.sweepNativeBatch(nSalts);
        assertEq(nAmounts[0], 0.3 ether);
        assertEq(nAmounts[1], 0.7 ether);
        assertEq(TREASURY_1.balance, 1 ether);
    }

    // -------------------------------------------------------------------------
    // 3. Treasury Rotation With Timelock & Treasury Veto
    // -------------------------------------------------------------------------

    function test_TreasuryRotation_TimelockVetoAndPermanentAddress() public {
        bytes32 salt1 = hub.computeSalt(50);
        bytes32 salt2 = hub.computeSalt(51);
        address dep1 = hub.predictDepositAddress(salt1);
        address dep2 = hub.predictDepositAddress(salt2);

        usdc.mint(dep1, 100e6);
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(salt1, address(usdc)), 100e6);
        assertEq(usdc.balanceOf(TREASURY_1), 100e6);

        // Schedule rotation to TREASURY_2.
        uint64 eff = uint64(vm.getBlockTimestamp()) + DELAY_48H;
        vm.expectEmit(true, false, false, true, address(hub));
        emit TreasuryChangeScheduled(TREASURY_2, eff);
        vm.prank(OWNER);
        hub.scheduleTreasuryChange(TREASURY_2);

        assertEq(hub.pendingTreasury(), TREASURY_2);
        assertEq(hub.treasuryEffectiveAt(), eff);

        // 1s early MUST revert.
        vm.warp(eff - 1);
        vm.prank(OWNER);
        vm.expectRevert(
            abi.encodeWithSelector(KedayaDepositHubV3.TimelockNotExpired.selector, eff, eff - 1)
        );
        hub.executeTreasuryChange();

        // Active TREASURY_1 can veto immediately (even while paused).
        vm.prank(OWNER);
        hub.pause();
        vm.expectEmit(true, true, false, false, address(hub));
        emit TreasuryChangeCancelled(TREASURY_2, TREASURY_1);
        vm.prank(TREASURY_1);
        hub.cancelTreasuryChange();
        assertEq(hub.pendingTreasury(), address(0));
        assertEq(hub.treasuryEffectiveAt(), 0);
        vm.prank(OWNER);
        hub.unpause();

        // Re-schedule and execute at maturity.
        eff = uint64(vm.getBlockTimestamp()) + DELAY_48H;
        vm.prank(OWNER);
        hub.scheduleTreasuryChange(TREASURY_2);
        vm.warp(eff);
        vm.expectEmit(true, true, false, false, address(hub));
        emit TreasuryUpdated(TREASURY_1, TREASURY_2);
        vm.prank(OWNER);
        hub.executeTreasuryChange();

        assertEq(hub.treasury(), TREASURY_2);
        assertEq(hub.pendingTreasury(), address(0));
        // Permanent addresses unchanged!
        assertEq(hub.predictDepositAddress(salt1), dep1);
        assertEq(hub.predictDepositAddress(salt2), dep2);

        // New sweep routes strictly to TREASURY_2.
        usdc.mint(dep2, 200e6);
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(salt2, address(usdc)), 200e6);
        assertEq(usdc.balanceOf(TREASURY_2), 200e6);
        assertEq(usdc.balanceOf(TREASURY_1), 100e6);
    }

    // -------------------------------------------------------------------------
    // 4. UUPS Upgrade V3 -> V4 -> V5 Preserving Permanent Deposit Addresses
    // -------------------------------------------------------------------------

    function test_UUPSUpgrade_V3ToV4ToV5_PreservesStateAndAddresses() public {
        bytes32 salt1 = hub.computeSalt(60);
        bytes32 salt2 = hub.computeSalt(61);
        address dep1 = hub.predictDepositAddress(salt1);
        address dep2 = hub.predictDepositAddress(salt2);
        bytes32 initHashBefore = hub.initCodeHash();

        usdc.mint(dep1, 500e6);
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(salt1, address(usdc)), 500e6);

        KedayaDepositHubV4FutureMock v4Impl = new KedayaDepositHubV4FutureMock();
        bytes memory v4InitData =
            abi.encodeCall(KedayaDepositHubV4FutureMock.initializeV4, (20261227, "mode3-v4"));
        bytes32 v4InitHash = keccak256(v4InitData);
        uint64 eff = uint64(vm.getBlockTimestamp()) + DELAY_48H;

        vm.expectEmit(true, true, false, true, address(hub));
        emit UpgradeScheduled(address(v4Impl), v4InitHash, eff);
        vm.prank(OWNER);
        hub.scheduleUpgrade(address(v4Impl), v4InitHash);

        vm.warp(eff);
        vm.expectEmit(true, false, false, false, address(hub));
        emit Upgraded(address(v4Impl));
        vm.prank(OWNER);
        hub.executeUpgrade(v4InitData);

        KedayaDepositHubV4FutureMock hubV4 = KedayaDepositHubV4FutureMock(address(hub));
        assertEq(hubV4.hubVersion(), 4);
        assertEq(hubV4.implementation(), address(v4Impl));
        assertEq(hubV4.v4Tag(), 20261227);
        assertEq(hubV4.v4Note(), "mode3-v4");

        // All V3 state & addresses intact.
        assertEq(hubV4.treasury(), TREASURY_1);
        assertEq(hubV4.owner(), OWNER);
        assertEq(hubV4.governanceDelay(), DELAY_48H);
        assertTrue(hubV4.isOperator(OPERATOR));
        assertTrue(hubV4.isTokenAllowed(address(usdc)));
        assertEq(hubV4.initCodeHash(), initHashBefore);
        assertEq(hubV4.predictDepositAddress(salt1), dep1);
        assertEq(hubV4.predictDepositAddress(salt2), dep2);

        // V4 sweeps cleanly to TREASURY_1.
        usdt.mint(dep2, 700e6);
        vm.deal(dep2, 0.5 ether);
        vm.prank(OPERATOR);
        assertEq(hubV4.sweepERC20(salt2, address(usdt)), 700e6);
        assertEq(usdt.balanceOf(TREASURY_1), 700e6);
        assertEq(TREASURY_1.balance, 0.5 ether);

        // Re-initializing V4 reverts.
        vm.expectRevert(KedayaDepositHubV3.InvalidInitialization.selector);
        hubV4.initializeV4(999, "tamper");

        // Upgrade V4 -> V5 with empty initData.
        KedayaDepositHubV5FutureMock v5Impl = new KedayaDepositHubV5FutureMock();
        bytes32 emptyHash = hubV4.EMPTY_INIT_CALL_HASH();
        vm.prank(OWNER);
        hubV4.scheduleUpgrade(address(v5Impl), emptyHash);
        vm.warp(vm.getBlockTimestamp() + DELAY_48H);
        vm.prank(OWNER);
        hubV4.executeUpgrade("");

        assertEq(hubV4.hubVersion(), 5);
        assertEq(hubV4.implementation(), address(v5Impl));
        assertEq(hubV4.v4Tag(), 20261227);
        assertEq(hubV4.predictDepositAddress(salt1), dep1);
    }

    // -------------------------------------------------------------------------
    // 5. Governance Delay Ratchet, Timelocked Ownership & Pause Rescues
    // -------------------------------------------------------------------------

    function test_GovernanceDelayOwnershipAndRescueWhilePaused() public {
        // Bootstrap delay=0 proxy -> immediate ratchet to 48h -> timelocked reduction.
        KedayaDepositHubV3 bootHub = KedayaDepositHubV3(
            address(
                new KedayaDepositHubProxy(
                    address(impl),
                    abi.encodeCall(KedayaDepositHubV3.initialize, (TREASURY_1, OWNER, 0))
                )
            )
        );
        assertEq(bootHub.governanceDelay(), 0);

        vm.startPrank(OWNER);
        bootHub.increaseGovernanceDelay(DELAY_48H);
        assertEq(bootHub.governanceDelay(), DELAY_48H);

        uint64 eff = uint64(vm.getBlockTimestamp()) + DELAY_48H;
        bootHub.scheduleGovernanceDelay(12 hours);
        assertTrue(bootHub.governanceDelayPending());
        assertEq(bootHub.pendingGovernanceDelay(), 12 hours);
        assertEq(bootHub.governanceDelayEffectiveAt(), eff);

        // Increasing delay cancels pending reduction.
        bootHub.increaseGovernanceDelay(72 hours);
        assertFalse(bootHub.governanceDelayPending());
        assertEq(bootHub.governanceDelay(), 72 hours);
        vm.stopPrank();

        // Two-step timelocked ownership transfer + treasury veto while paused.
        vm.prank(OWNER);
        hub.transferOwnership(NEW_OWNER);
        uint64 ownEff = hub.ownershipEffectiveAt();
        vm.warp(ownEff - 1);
        vm.prank(NEW_OWNER);
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV3.TimelockNotExpired.selector, ownEff, ownEff - 1
            )
        );
        hub.acceptOwnership();

        vm.warp(ownEff);
        vm.prank(NEW_OWNER);
        hub.acceptOwnership();
        assertEq(hub.owner(), NEW_OWNER);

        // Pause blocks operator, allows owner/treasury rescue of ERC-20 + incidental native + hub funds.
        bytes32 salt = hub.computeSalt(77);
        address dep = hub.predictDepositAddress(salt);
        MockV3StandardERC20 unlisted = new MockV3StandardERC20();
        unlisted.mint(dep, 333e18);
        vm.deal(dep, 0.2 ether);
        usdt.mint(address(hub), 444e6);
        vm.deal(address(hub), 0.1 ether);

        vm.prank(NEW_OWNER);
        hub.pause();

        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositHubV3.ContractPaused.selector);
        hub.sweepERC20(salt, address(usdc));

        // rescueERC20 atomically rescues BOTH unlisted ERC-20 AND incidental 0.2 ETH, emitting two Rescued events!
        vm.expectEmit(true, true, true, true, address(hub));
        emit Rescued(salt, dep, address(unlisted), TREASURY_1, 333e18);
        vm.expectEmit(true, true, true, true, address(hub));
        emit Rescued(salt, dep, address(0), TREASURY_1, 0.2 ether);
        vm.prank(NEW_OWNER);
        assertEq(hub.rescueERC20(salt, address(unlisted)), 333e18);
        assertEq(unlisted.balanceOf(TREASURY_1), 333e18);
        assertEq(TREASURY_1.balance, 0.2 ether);

        // Treasury rescues hub-held funds while paused.
        vm.prank(TREASURY_1);
        assertEq(hub.rescueHubERC20(address(usdt)), 444e6);
        assertEq(usdt.balanceOf(TREASURY_1), 444e6);

        vm.prank(TREASURY_1);
        assertEq(hub.rescueHubNative(), 0.1 ether);
        assertEq(TREASURY_1.balance, 0.3 ether);

        // Standalone rescueNative on fresh deposit.
        bytes32 saltN = hub.computeSalt(78);
        address depN = hub.predictDepositAddress(saltN);
        vm.deal(depN, 0.4 ether);
        vm.prank(TREASURY_1);
        assertEq(hub.rescueNative(saltN), 0.4 ether);
        assertEq(TREASURY_1.balance, 0.7 ether);
    }

    // -------------------------------------------------------------------------
    // 6. DeployV3 CREATE2 Determinism & HubV3DeployVerifier Fail-Closed Checks
    // -------------------------------------------------------------------------

    function test_DeployV3_Create2DeterminismAndPostDeployVerifier() public {
        HubV3DeployVerifier verifier = new HubV3DeployVerifier();
        MockCreate2FactoryV3 factory = new MockCreate2FactoryV3();
        bytes32 implSalt = keccak256("kedaya:deposit-hub-impl:v3");
        bytes32 proxySalt = keccak256("kedaya:deposit-hub-proxy:v3");

        bytes32 implInitHash = keccak256(type(KedayaDepositHubV3).creationCode);
        address predictedImpl =
            verifier.computeCreate2Address(address(factory), implSalt, implInitHash);
        address predictedProxy = verifier.predictProxyAddress(
            predictedImpl, TREASURY_1, OWNER, DELAY_48H, proxySalt, address(factory)
        );

        KedayaDepositHubV3 deployedImpl = factory.deployImpl(implSalt);
        assertEq(address(deployedImpl), predictedImpl);

        bytes memory initData = verifier.buildInitData(TREASURY_1, OWNER, DELAY_48H);
        KedayaDepositHubProxy deployedProxy =
            factory.deployProxy(proxySalt, address(deployedImpl), initData);
        assertEq(address(deployedProxy), predictedProxy);

        // Fresh deploy verification passes and returns receiverInitCodeHash + deposit0.
        (bytes32 rHash, address dep0) = verifier.verifyDeployedHubV3(
            HubV3DeployVerifier.VerifyParamsV3({
                proxy: address(deployedProxy),
                expectedProxy: predictedProxy,
                implementation: address(deployedImpl),
                expectedImplementation: predictedImpl,
                treasury: TREASURY_1,
                initialOwner: OWNER,
                initialDelay: DELAY_48H,
                initialOperator: address(0),
                initialAllowedToken: address(0),
                proxyExistedBefore: false
            })
        );
        assertEq(rHash, keccak256(type(KedayaDepositReceiverV3).creationCode));
        assertEq(
            dep0,
            KedayaDepositHubV3(address(deployedProxy))
                .predictDepositAddress(KedayaDepositHubV3(address(deployedProxy)).computeSalt(0))
        );

        // Expected address pin check fails closed on mismatch.
        verifier.checkExpectedAddress(predictedProxy, address(0), "pin");
        verifier.checkExpectedAddress(predictedProxy, predictedProxy, "pin");
        vm.expectRevert(
            abi.encodeWithSelector(
                HubV3DeployVerifier.HubV3VerificationFailed.selector,
                bytes32("expected proxy mismatch")
            )
        );
        verifier.checkExpectedAddress(predictedProxy, ATTACKER, "expected proxy mismatch");

        // Re-run verification succeeds even after ownership transfer, treasury rotation, & V4 upgrade.
        {
            KedayaDepositHubV3 dHub = KedayaDepositHubV3(address(deployedProxy));
            vm.prank(OWNER);
            dHub.transferOwnership(NEW_OWNER);
            vm.warp(vm.getBlockTimestamp() + DELAY_48H);
            vm.prank(NEW_OWNER);
            dHub.acceptOwnership();

            vm.prank(NEW_OWNER);
            dHub.scheduleTreasuryChange(TREASURY_2);
            vm.warp(vm.getBlockTimestamp() + DELAY_48H);
            vm.prank(NEW_OWNER);
            dHub.executeTreasuryChange();

            KedayaDepositHubV4FutureMock v4Impl = new KedayaDepositHubV4FutureMock();
            bytes32 emptyHash = dHub.EMPTY_INIT_CALL_HASH();
            vm.prank(NEW_OWNER);
            dHub.scheduleUpgrade(address(v4Impl), emptyHash);
            vm.warp(vm.getBlockTimestamp() + DELAY_48H);
            vm.prank(NEW_OWNER);
            dHub.executeUpgrade("");
        }

        (bytes32 rHashAfter, address dep0After) = verifier.verifyDeployedHubV3(
            HubV3DeployVerifier.VerifyParamsV3({
                proxy: address(deployedProxy),
                expectedProxy: predictedProxy,
                implementation: address(deployedImpl),
                expectedImplementation: predictedImpl,
                treasury: TREASURY_1,
                initialOwner: OWNER,
                initialDelay: DELAY_48H,
                initialOperator: address(0),
                initialAllowedToken: address(0),
                proxyExistedBefore: true
            })
        );
        assertEq(rHashAfter, rHash);
        assertEq(dep0After, dep0);

        // Fresh mode fails closed if hubVersion drifted.
        vm.expectRevert(
            abi.encodeWithSelector(
                HubV3DeployVerifier.HubV3VerificationFailed.selector, bytes32("hubVersion mismatch")
            )
        );
        verifier.verifyDeployedHubV3(
            HubV3DeployVerifier.VerifyParamsV3({
                proxy: address(deployedProxy),
                expectedProxy: predictedProxy,
                implementation: address(deployedImpl),
                expectedImplementation: predictedImpl,
                treasury: TREASURY_1,
                initialOwner: OWNER,
                initialDelay: DELAY_48H,
                initialOperator: address(0),
                initialAllowedToken: address(0),
                proxyExistedBefore: false
            })
        );
    }
}
