// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

import {KedayaDepositReceiverV2} from "../src/KedayaDepositReceiverV2.sol";
import {KedayaDepositHubProxy, IKedayaUUPS} from "../src/KedayaDepositHubProxy.sol";
import {KedayaDepositHubV2} from "../src/KedayaDepositHubV2.sol";
import {HubV2DeployVerifier} from "../script/DeployV2.s.sol";

/// @notice Minimal Foundry VM cheatcode interface (zero external submodules).
interface IVmV2 {
    function prank(address msgSender) external;
    function startPrank(address msgSender) external;
    function stopPrank() external;
    function deal(address account, uint256 newBalance) external;
    function warp(uint256 newTimestamp) external;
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
contract MockV2StandardERC20 {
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
contract MockV2VoidUSDT {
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

/// @dev Reverting ERC-20 used for batch fault-isolation tests.
contract MockV2RevertingERC20 {
    mapping(address => uint256) public balanceOf;

    function mint(address to, uint256 amount) external {
        balanceOf[to] += amount;
    }

    function transfer(address, uint256) external pure returns (bool) {
        revert("transfer blocked");
    }
}

/// @dev Smart-contract treasury simulating a Safe multisig (> 2,300 gas in `receive`).
contract MockV2ContractTreasury {
    uint256 public receivedCount;
    uint256 public totalReceived;
    address public rejectSender;

    function setRejectSender(address sender) external {
        rejectSender = sender;
    }

    receive() external payable {
        if (rejectSender != address(0) && msg.sender == rejectSender) {
            revert("treasury rejected");
        }
        receivedCount += 1;
        totalReceived += msg.value;
    }
}

/// @dev Simulates a legacy contract/exchange sender using 2,300-gas `.transfer()` / `.send()`.
contract StipendSenderV2 {
    function sendWith2300GasTransfer(address payable to) external payable {
        to.transfer(msg.value);
    }

    function sendWith2300GasSend(address payable to) external payable returns (bool) {
        return to.send(msg.value);
    }
}

/// @dev Valid future V3 UUPS implementation preserving V2 ERC-7201 storage and ReceiverV2 bytecode.
contract KedayaDepositHubV3Mock is KedayaDepositHubV2 {
    /// @dev Dedicated ERC-7201 namespace:
    ///      `keccak256(abi.encode(uint256(keccak256("kedaya.storage.DepositHubV3")) - 1)) & ~bytes32(uint256(0xff))`.
    bytes32 public constant V3_STORAGE_SLOT = bytes32(
        uint256(keccak256(abi.encode(uint256(keccak256("kedaya.storage.DepositHubV3")) - 1)))
            & ~uint256(0xff)
    );

    struct V3Storage {
        uint256 tag;
        string note;
    }

    event V3Initialized(uint256 tag);

    function hubVersion() external pure virtual override returns (uint256) {
        return 3;
    }

    function initializeV3(uint256 tag_, string calldata note_) external reinitializer(2) {
        V3Storage storage $ = _getV3Storage();
        $.tag = tag_;
        $.note = note_;
        emit V3Initialized(tag_);
    }

    function v3Tag() external view returns (uint256) {
        return _getV3Storage().tag;
    }

    function v3Note() external view returns (string memory) {
        return _getV3Storage().note;
    }

    function _getV3Storage() private pure returns (V3Storage storage $) {
        bytes32 slot = V3_STORAGE_SLOT;
        assembly {
            $.slot := slot
        }
    }
}

/// @dev Second valid upgrade target for testing empty-initData V3 -> V4 upgrade.
contract KedayaDepositHubV4Mock is KedayaDepositHubV3Mock {
    function hubVersion() external pure override returns (uint256) {
        return 4;
    }
}

/// @dev Non-UUPS contract (no `proxiableUUID`).
contract NonUUPSContractMock {
    function ping() external pure returns (uint256) {
        return 1;
    }
}

/// @dev Contract returning wrong ERC-1822 UUID.
contract WrongUUIDContractMock is IKedayaUUPS {
    function proxiableUUID() external pure override returns (bytes32) {
        return bytes32(uint256(0xdeadbeef));
    }
}

/// @dev Real EVM CREATE2 factory for testing deterministic `DeployV2` address prediction.
contract MockCreate2FactoryV2 {
    function deployImpl(bytes32 implSalt) external returns (KedayaDepositHubV2) {
        return new KedayaDepositHubV2{salt: implSalt}();
    }

    function deployProxy(bytes32 proxySalt, address implementation_, bytes memory initData_)
        external
        returns (KedayaDepositHubProxy)
    {
        return new KedayaDepositHubProxy{salt: proxySalt}(implementation_, initData_);
    }
}

contract KedayaDepositHubV2Test {
    IVmV2 private constant vm = IVmV2(address(uint160(uint256(keccak256("hevm cheat code")))));

    address private constant OWNER = address(0x1001);
    address private constant NEW_OWNER = address(0x1002);
    address private constant OPERATOR = address(0x2001);
    address private constant ATTACKER = address(0x9999);
    address private constant TREASURY_1 = address(0xC01D);
    address private constant TREASURY_2 = address(0xC02D);
    uint64 private constant DELAY_48H = 48 hours;

    KedayaDepositHubV2 private impl;
    KedayaDepositHubProxy private proxy;
    KedayaDepositHubV2 private hub;
    MockV2StandardERC20 private usdc;
    MockV2VoidUSDT private usdt;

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
    event OwnershipTransferStarted(
        address indexed previousOwner, address indexed newOwner, uint64 effectiveAt
    );
    event OwnershipTransferCancelled(
        address indexed cancelledPendingOwner, address indexed cancelledBy
    );

    function setUp() public {
        vm.warp(1_700_000_000);
        impl = new KedayaDepositHubV2();
        bytes memory initData =
            abi.encodeCall(KedayaDepositHubV2.initialize, (TREASURY_1, OWNER, DELAY_48H));
        proxy = new KedayaDepositHubProxy(address(impl), initData);
        hub = KedayaDepositHubV2(address(proxy));

        usdc = new MockV2StandardERC20();
        usdt = new MockV2VoidUSDT();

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

    function assertEq(string memory a, string memory b) internal pure {
        require(keccak256(bytes(a)) == keccak256(bytes(b)), "assertEq(string) failed");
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
    // 1. ERC-1967, ERC-7201, Proxy Validation, Initializer & Selector Parity
    // -------------------------------------------------------------------------

    function test_ERC1967AndERC7201ConstantsExactMatch() public view {
        bytes32 expectedImplSlot = bytes32(uint256(keccak256("eip1967.proxy.implementation")) - 1);
        assertEq(hub.IMPLEMENTATION_SLOT(), expectedImplSlot);

        bytes32 expectedStorageSlot = keccak256(
            abi.encode(uint256(keccak256("kedaya.storage.DepositHubV2")) - 1)
        ) & ~bytes32(uint256(0xff));
        assertEq(hub.STORAGE_SLOT(), expectedStorageSlot);

        assertEq(hub.EMPTY_INIT_CALL_HASH(), keccak256(""));
        assertEq(hub.MAX_GOVERNANCE_DELAY(), 30 days);
    }

    function test_ProxyConstructorValidationAndBubbledRevert() public {
        bytes memory validInit =
            abi.encodeCall(KedayaDepositHubV2.initialize, (TREASURY_1, OWNER, DELAY_48H));

        // EOA implementation rejected.
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubProxy.InvalidImplementation.selector, address(0xDEAD)
            )
        );
        new KedayaDepositHubProxy(address(0xDEAD), validInit);

        // Empty initData rejected (prevents uninitialized proxy deployment).
        vm.expectRevert(KedayaDepositHubProxy.EmptyInitData.selector);
        new KedayaDepositHubProxy(address(impl), "");

        // Non-UUPS contract rejected.
        NonUUPSContractMock nonUups = new NonUUPSContractMock();
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubProxy.InvalidImplementation.selector, address(nonUups)
            )
        );
        new KedayaDepositHubProxy(address(nonUups), validInit);

        // Wrong proxiableUUID rejected.
        WrongUUIDContractMock wrongUuid = new WrongUUIDContractMock();
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubProxy.UnsupportedProxiableUUID.selector,
                bytes32(uint256(0xdeadbeef))
            )
        );
        new KedayaDepositHubProxy(address(wrongUuid), validInit);

        // Invalid initialize args bubble exact custom errors from HubV2.
        vm.expectRevert(KedayaDepositHubV2.ZeroAddress.selector);
        new KedayaDepositHubProxy(
            address(impl),
            abi.encodeCall(KedayaDepositHubV2.initialize, (address(0), OWNER, DELAY_48H))
        );

        vm.expectRevert(KedayaDepositHubV2.ZeroAddress.selector);
        new KedayaDepositHubProxy(
            address(impl),
            abi.encodeCall(KedayaDepositHubV2.initialize, (TREASURY_1, address(0), DELAY_48H))
        );

        vm.expectRevert(KedayaDepositHubV2.InvalidTreasury.selector);
        new KedayaDepositHubProxy(
            address(impl),
            abi.encodeCall(KedayaDepositHubV2.initialize, (address(impl), OWNER, DELAY_48H))
        );

        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV2.GovernanceDelayTooLong.selector, uint64(31 days), uint64(30 days)
            )
        );
        new KedayaDepositHubProxy(
            address(impl),
            abi.encodeCall(KedayaDepositHubV2.initialize, (TREASURY_1, OWNER, 31 days))
        );
    }

    function test_InitialViews_ProxiableUUID_SingleUseInit_RejectDirectETH() public {
        // v1 views
        assertEq(hub.treasury(), TREASURY_1);
        assertEq(hub.factory(), address(hub));
        assertEq(hub.owner(), OWNER);
        assertEq(hub.pendingOwner(), address(0));
        assertEq(hub.ownershipEffectiveAt(), 0);
        assertFalse(hub.paused());
        assertTrue(hub.isOperator(OPERATOR));
        assertFalse(hub.isOperator(ATTACKER));
        assertTrue(hub.isTokenAllowed(address(usdc)));
        assertTrue(hub.enforceTokenAllowlist());
        assertEq(hub.initCodeHash(), keccak256(type(KedayaDepositReceiverV2).creationCode));

        // v2 governance views
        assertEq(hub.hubVersion(), 2);
        assertEq(hub.implementation(), address(impl));
        assertEq(hub.governanceDelay(), DELAY_48H);
        assertEq(hub.pendingTreasury(), address(0));
        assertEq(hub.treasuryEffectiveAt(), 0);
        assertEq(hub.pendingImplementation(), address(0));
        assertEq(hub.pendingUpgradeCallHash(), bytes32(0));
        assertEq(hub.upgradeEffectiveAt(), 0);
        assertEq(hub.pendingGovernanceDelay(), 0);
        assertFalse(hub.governanceDelayPending());
        assertEq(hub.governanceDelayEffectiveAt(), 0);

        // proxiableUUID works on direct call to impl, reverts through proxy.
        assertEq(impl.proxiableUUID(), hub.IMPLEMENTATION_SLOT());
        vm.expectRevert(KedayaDepositHubV2.MustNotBeCalledThroughDelegatecall.selector);
        hub.proxiableUUID();

        // Single-use initializer cannot be re-called on proxy.
        vm.expectRevert(KedayaDepositHubV2.InvalidInitialization.selector);
        hub.initialize(ATTACKER, ATTACKER, 0);

        // Accidental direct native transfer to proxy reverts cleanly (matches v1).
        vm.deal(ATTACKER, 1 ether);
        vm.prank(ATTACKER);
        (bool ok,) = address(hub).call{value: 1 ether}("");
        assertFalse(ok);
    }

    function test_AllV1AndV2SelectorsAndSaltVectorsParity() public view {
        // v1 parity selectors (must match Go forwarder/abi.go verbatim)
        assertEqBytes4(hub.sweepERC20.selector, bytes4(0xc17be753));
        assertEqBytes4(hub.sweepERC20Batch.selector, bytes4(0xf392478b));
        assertEqBytes4(hub.sweepNative.selector, bytes4(0xd77b2658));
        assertEqBytes4(hub.sweepNativeBatch.selector, bytes4(0xdeeaa152));
        assertEqBytes4(hub.treasury.selector, bytes4(0x61d027b3));
        assertEqBytes4(hub.factory.selector, bytes4(0xc45a0155));
        assertEqBytes4(hub.owner.selector, bytes4(0x8da5cb5b));
        assertEqBytes4(hub.pendingOwner.selector, bytes4(0xe30c3978));
        assertEqBytes4(hub.paused.selector, bytes4(0x5c975abb));
        assertEqBytes4(hub.isOperator.selector, bytes4(0x6d70f7ae));
        assertEqBytes4(hub.isTokenAllowed.selector, bytes4(0xf9eaee0d));
        assertEqBytes4(hub.enforceTokenAllowlist.selector, bytes4(0xb6ab6aa8));
        assertEqBytes4(hub.initCodeHash.selector, bytes4(0xdb4c545e));
        assertEqBytes4(hub.predictDepositAddress.selector, bytes4(0xea87fb47));
        assertEqBytes4(hub.computeSalt.selector, bytes4(0x2cfaf71d));
        assertEqBytes4(hub.rescueERC20.selector, bytes4(0xf68e84eb));
        assertEqBytes4(hub.rescueNative.selector, bytes4(0x77abb54b));
        assertEqBytes4(hub.rescueHubERC20.selector, bytes4(0xa9a51eff));
        assertEqBytes4(hub.rescueHubNative.selector, bytes4(0x1d465fd6));

        // v2 governance view selectors (must match Go forwarder/abi.go v2 extensions)
        assertEqBytes4(hub.hubVersion.selector, bytes4(0x22bc6087));
        assertEqBytes4(hub.implementation.selector, bytes4(0x5c60da1b));
        assertEqBytes4(hub.governanceDelay.selector, bytes4(0xbba32939));
        assertEqBytes4(hub.ownershipEffectiveAt.selector, bytes4(0x41cd87cf));
        assertEqBytes4(hub.cancelOwnershipTransfer.selector, bytes4(0x23452b9c));
        assertEqBytes4(hub.pendingTreasury.selector, bytes4(0x2ed6b75d));
        assertEqBytes4(hub.treasuryEffectiveAt.selector, bytes4(0x4a1fbd12));
        assertEqBytes4(hub.pendingImplementation.selector, bytes4(0x396f7b23));
        assertEqBytes4(hub.pendingUpgradeCallHash.selector, bytes4(0xd7086fbc));
        assertEqBytes4(hub.upgradeEffectiveAt.selector, bytes4(0xfd4728af));
        assertEqBytes4(hub.pendingGovernanceDelay.selector, bytes4(0x371f4fb6));
        assertEqBytes4(hub.governanceDelayPending.selector, bytes4(0x3a1cd85d));
        assertEqBytes4(hub.governanceDelayEffectiveAt.selector, bytes4(0xd80329b2));
        assertEqBytes4(hub.proxiableUUID.selector, bytes4(0x52d1902d));

        // Canonical Go salt vectors ("kedaya:deposit:v1:" || uint64_be)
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

    // -------------------------------------------------------------------------
    // 2. Counterfactual Sweeps, Batch Fault Isolation & 2,300-Gas Stipend Safety
    // -------------------------------------------------------------------------

    function test_ERC20AndVoidUSDT_CounterfactualSweepAndRepeatDeposit() public {
        bytes32 salt = hub.computeSalt(1);
        address dep = hub.predictDepositAddress(salt);
        address manual = address(
            uint160(
                uint256(
                    keccak256(
                        abi.encodePacked(bytes1(0xff), address(hub), salt, hub.initCodeHash())
                    )
                )
            )
        );
        assertEq(dep, manual);
        assertEq(dep.code.length, 0);

        // Zero balance: no-op without deploying receiver.
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(salt, address(usdt)), 0);
        assertEq(dep.code.length, 0);

        // 1st deposit (void-return USDT) deploys receiver bound to permanent Hub Proxy.
        usdt.mint(dep, 1_500e6);
        vm.expectEmit(true, true, true, true, address(hub));
        emit DepositSweptERC20(salt, dep, address(usdt), TREASURY_1, 1_500e6);
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(salt, address(usdt)), 1_500e6);

        assertTrue(dep.code.length > 0);
        assertEq(KedayaDepositReceiverV2(payable(dep)).HUB(), address(hub));
        assertEq(usdt.balanceOf(dep), 0);
        assertEq(usdt.balanceOf(TREASURY_1), 1_500e6);

        // 2nd deposit (standard USDC) reuses existing receiver cleanly.
        usdc.mint(dep, 800e6);
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(salt, address(usdc)), 800e6);
        assertEq(usdc.balanceOf(TREASURY_1), 800e6);

        // 3rd empty sweep is idempotent no-op.
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(salt, address(usdc)), 0);
    }

    function test_NativeSweep_ContractTreasuryAnd2300GasRepeatDeposit() public {
        MockV2ContractTreasury safeTreasury = new MockV2ContractTreasury();
        KedayaDepositHubProxy safeProxy = new KedayaDepositHubProxy(
            address(impl),
            abi.encodeCall(KedayaDepositHubV2.initialize, (address(safeTreasury), OWNER, DELAY_48H))
        );
        KedayaDepositHubV2 safeHub = KedayaDepositHubV2(address(safeProxy));
        vm.prank(OWNER);
        safeHub.setOperator(OPERATOR, true);

        bytes32 salt = safeHub.computeSalt(9);
        address dep = safeHub.predictDepositAddress(salt);

        vm.prank(OPERATOR);
        assertEq(safeHub.sweepNative(salt), 0);
        assertEq(dep.code.length, 0);

        vm.deal(dep, 1.25 ether);
        vm.expectEmit(true, true, true, true, address(safeHub));
        emit DepositSweptNative(salt, dep, address(safeTreasury), 1.25 ether);
        vm.prank(OPERATOR);
        assertEq(safeHub.sweepNative(salt), 1.25 ether);
        assertEq(address(safeTreasury).balance, 1.25 ether);
        assertEq(safeTreasury.receivedCount(), 1);
        assertTrue(dep.code.length > 0);

        // Repeat native deposits via 2,300-gas `.transfer()` and `.send()` succeed after deploy.
        StipendSenderV2 sender = new StipendSenderV2();
        vm.deal(address(this), 1 ether);
        sender.sendWith2300GasTransfer{value: 0.4 ether}(payable(dep));
        assertTrue(sender.sendWith2300GasSend{value: 0.35 ether}(payable(dep)));
        assertEq(dep.balance, 0.75 ether);

        vm.prank(OPERATOR);
        assertEq(safeHub.sweepNative(salt), 0.75 ether);
        assertEq(address(safeTreasury).balance, 2.0 ether);
        assertEq(safeTreasury.receivedCount(), 2);
    }

    function test_BatchSweeps_ERC20AndNativeFaultIsolation() public {
        MockV2RevertingERC20 brokenTok = new MockV2RevertingERC20();
        vm.prank(OWNER);
        hub.setTokenAllowed(address(brokenTok), true);

        bytes32[] memory salts = new bytes32[](4);
        address[] memory tokens = new address[](4);
        salts[0] = hub.computeSalt(100);
        salts[1] = hub.computeSalt(101);
        salts[2] = hub.computeSalt(102);
        salts[3] = hub.computeSalt(103);
        tokens[0] = address(usdc);
        tokens[1] = address(usdc);
        tokens[2] = address(brokenTok);
        tokens[3] = address(usdt);

        usdc.mint(hub.predictDepositAddress(salts[0]), 100e6);
        brokenTok.mint(hub.predictDepositAddress(salts[2]), 200e6);
        usdt.mint(hub.predictDepositAddress(salts[3]), 300e6);

        // Array length mismatch reverts.
        bytes32[] memory shortSalts = new bytes32[](1);
        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositHubV2.ArrayLengthMismatch.selector);
        hub.sweepERC20Batch(shortSalts, tokens);

        vm.prank(OPERATOR);
        uint256[] memory amounts = hub.sweepERC20Batch(salts, tokens);
        assertEq(amounts[0], 100e6);
        assertEq(amounts[1], 0);
        assertEq(amounts[2], 0);
        assertEq(amounts[3], 300e6);
        assertTrue(hub.predictDepositAddress(salts[0]).code.length > 0);
        assertEq(hub.predictDepositAddress(salts[1]).code.length, 0);
        assertEq(hub.predictDepositAddress(salts[2]).code.length, 0);
        assertTrue(hub.predictDepositAddress(salts[3]).code.length > 0);
        assertEq(usdc.balanceOf(TREASURY_1), 100e6);
        assertEq(usdt.balanceOf(TREASURY_1), 300e6);

        // Native batch isolation with rejecting treasury on item 2.
        MockV2ContractTreasury toggleTreasury = new MockV2ContractTreasury();
        KedayaDepositHubV2 nHub = KedayaDepositHubV2(
            address(
                new KedayaDepositHubProxy(
                    address(impl),
                    abi.encodeCall(
                        KedayaDepositHubV2.initialize, (address(toggleTreasury), OWNER, DELAY_48H)
                    )
                )
            )
        );
        vm.prank(OWNER);
        nHub.setOperator(OPERATOR, true);

        bytes32[] memory nSalts = new bytes32[](3);
        nSalts[0] = nHub.computeSalt(200);
        nSalts[1] = nHub.computeSalt(201);
        nSalts[2] = nHub.computeSalt(202);
        address dep0 = nHub.predictDepositAddress(nSalts[0]);
        address dep1 = nHub.predictDepositAddress(nSalts[1]);
        address dep2 = nHub.predictDepositAddress(nSalts[2]);
        toggleTreasury.setRejectSender(dep1);

        vm.deal(dep0, 1 ether);
        vm.deal(dep1, 2 ether);
        vm.deal(dep2, 3 ether);

        vm.prank(OPERATOR);
        uint256[] memory nAmounts = nHub.sweepNativeBatch(nSalts);
        assertEq(nAmounts[0], 1 ether);
        assertEq(nAmounts[1], 0);
        assertEq(nAmounts[2], 3 ether);
        assertEq(dep1.code.length, 0);
        assertEq(dep1.balance, 2 ether);
        assertEq(address(toggleTreasury).balance, 4 ether);
    }

    // -------------------------------------------------------------------------
    // 3. Treasury Rotation Redirects BOTH Already-Deployed & Counterfactual Receivers
    // -------------------------------------------------------------------------

    function test_TreasuryRotation_RedirectsDeployedAndCounterfactualAndPreservesAddresses()
        public
    {
        bytes32 saltDeployed = hub.computeSalt(10);
        bytes32 saltCounterfactual = hub.computeSalt(11);
        address depDeployed = hub.predictDepositAddress(saltDeployed);
        address depCounterfactual = hub.predictDepositAddress(saltCounterfactual);
        bytes32 initHashBefore = hub.initCodeHash();

        // Deploy `depDeployed` BEFORE treasury rotation by sweeping an initial deposit to TREASURY_1.
        usdc.mint(depDeployed, 100e6);
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(saltDeployed, address(usdc)), 100e6);
        assertTrue(depDeployed.code.length > 0);
        assertEq(depCounterfactual.code.length, 0);
        assertEq(usdc.balanceOf(TREASURY_1), 100e6);

        // Reject invalid treasury targets on scheduleTreasuryChange.
        vm.startPrank(OWNER);
        vm.expectRevert(KedayaDepositHubV2.ZeroAddress.selector);
        hub.scheduleTreasuryChange(address(0));

        vm.expectRevert(KedayaDepositHubV2.InvalidTreasury.selector);
        hub.scheduleTreasuryChange(address(hub));

        vm.expectRevert(KedayaDepositHubV2.InvalidTreasury.selector);
        hub.scheduleTreasuryChange(address(impl));

        vm.expectRevert(KedayaDepositHubV2.InvalidTreasury.selector);
        hub.scheduleTreasuryChange(TREASURY_1);
        vm.stopPrank();

        // Schedule treasury rotation to TREASURY_2.
        uint64 expectedEffective = uint64(block.timestamp) + DELAY_48H;
        vm.expectEmit(true, false, false, true, address(hub));
        emit TreasuryChangeScheduled(TREASURY_2, expectedEffective);
        vm.prank(OWNER);
        hub.scheduleTreasuryChange(TREASURY_2);

        assertEq(hub.pendingTreasury(), TREASURY_2);
        assertEq(hub.treasuryEffectiveAt(), expectedEffective);
        assertEq(hub.treasury(), TREASURY_1);

        // Warp to maturity and execute.
        vm.warp(expectedEffective);
        vm.expectEmit(true, true, false, false, address(hub));
        emit TreasuryUpdated(TREASURY_1, TREASURY_2);
        vm.prank(OWNER);
        hub.executeTreasuryChange();

        assertEq(hub.treasury(), TREASURY_2);
        assertEq(hub.pendingTreasury(), address(0));
        assertEq(hub.treasuryEffectiveAt(), 0);

        // Deposit addresses and initCodeHash MUST be 100% invariant after treasury rotation.
        assertEq(hub.initCodeHash(), initHashBefore);
        assertEq(hub.predictDepositAddress(saltDeployed), depDeployed);
        assertEq(hub.predictDepositAddress(saltCounterfactual), depCounterfactual);

        // New deposits to BOTH already-deployed and counterfactual receivers route 100% to TREASURY_2.
        usdc.mint(depDeployed, 250e6);
        vm.deal(depDeployed, 0.5 ether);
        usdt.mint(depCounterfactual, 400e6);
        vm.deal(depCounterfactual, 0.75 ether);

        vm.startPrank(OPERATOR);
        assertEq(hub.sweepERC20(saltDeployed, address(usdc)), 250e6);
        assertEq(hub.sweepNative(saltDeployed), 0.5 ether);
        assertEq(hub.sweepERC20(saltCounterfactual, address(usdt)), 400e6);
        assertEq(hub.sweepNative(saltCounterfactual), 0.75 ether);
        vm.stopPrank();

        assertEq(usdc.balanceOf(TREASURY_1), 100e6);
        assertEq(usdc.balanceOf(TREASURY_2), 250e6);
        assertEq(usdt.balanceOf(TREASURY_2), 400e6);
        assertEq(TREASURY_1.balance, 0);
        assertEq(TREASURY_2.balance, 1.25 ether);

        // Old TREASURY_1 loses co-rescue rights; new TREASURY_2 gains co-rescue rights.
        usdc.mint(address(hub), 50e6);
        vm.prank(TREASURY_1);
        vm.expectRevert(KedayaDepositHubV2.OnlyOwnerOrTreasury.selector);
        hub.rescueHubERC20(address(usdc));

        vm.prank(TREASURY_2);
        assertEq(hub.rescueHubERC20(address(usdc)), 50e6);
        assertEq(usdc.balanceOf(TREASURY_2), 300e6);
    }

    // -------------------------------------------------------------------------
    // 4. UUPS Upgrade (V2 -> V3 -> V4) Preserves Storage & Permanent Addresses
    // -------------------------------------------------------------------------

    function test_UUPSUpgradeV2ToV3AndV4_PreservesStorageAndPermanentAddresses() public {
        bytes32 saltDeployed = hub.computeSalt(50);
        bytes32 saltCounterfactual = hub.computeSalt(51);
        address depDeployed = hub.predictDepositAddress(saltDeployed);
        address depCounterfactual = hub.predictDepositAddress(saltCounterfactual);
        bytes32 initHashBefore = hub.initCodeHash();

        // Deploy one receiver under V2; keep the second counterfactual.
        usdc.mint(depDeployed, 500e6);
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(saltDeployed, address(usdc)), 500e6);
        assertTrue(depDeployed.code.length > 0);
        assertEq(depCounterfactual.code.length, 0);

        // Deploy V3 implementation and schedule timelocked upgrade with pinned initData hash.
        KedayaDepositHubV3Mock v3Impl = new KedayaDepositHubV3Mock();
        bytes memory v3InitData =
            abi.encodeCall(KedayaDepositHubV3Mock.initializeV3, (2026, "mode3-v3"));
        bytes32 v3InitHash = keccak256(v3InitData);
        uint64 effectiveAt = uint64(block.timestamp) + DELAY_48H;

        vm.expectEmit(true, true, false, true, address(hub));
        emit UpgradeScheduled(address(v3Impl), v3InitHash, effectiveAt);
        vm.prank(OWNER);
        hub.scheduleUpgrade(address(v3Impl), v3InitHash);

        assertEq(hub.pendingImplementation(), address(v3Impl));
        assertEq(hub.pendingUpgradeCallHash(), v3InitHash);
        assertEq(hub.upgradeEffectiveAt(), effectiveAt);

        // Warp to maturity and execute upgrade.
        vm.warp(effectiveAt);
        vm.expectEmit(true, false, false, false, address(hub));
        emit Upgraded(address(v3Impl));
        vm.prank(OWNER);
        hub.executeUpgrade(v3InitData);

        KedayaDepositHubV3Mock hubV3 = KedayaDepositHubV3Mock(address(hub));
        assertEq(hubV3.hubVersion(), 3);
        assertEq(hubV3.implementation(), address(v3Impl));
        assertEq(hubV3.v3Tag(), 2026);
        assertEq(hubV3.v3Note(), "mode3-v3");

        // All pending upgrade fields cleared (CEI).
        assertEq(hubV3.pendingImplementation(), address(0));
        assertEq(hubV3.pendingUpgradeCallHash(), bytes32(0));
        assertEq(hubV3.upgradeEffectiveAt(), 0);

        // All V2 ERC-7201 storage preserved identically.
        assertEq(hubV3.treasury(), TREASURY_1);
        assertEq(hubV3.owner(), OWNER);
        assertEq(hubV3.governanceDelay(), DELAY_48H);
        assertTrue(hubV3.isOperator(OPERATOR));
        assertTrue(hubV3.isTokenAllowed(address(usdc)));
        assertTrue(hubV3.isTokenAllowed(address(usdt)));
        assertTrue(hubV3.enforceTokenAllowlist());
        assertFalse(hubV3.paused());

        // Permanent deposit addresses & initCodeHash preserved 100%.
        assertEq(hubV3.initCodeHash(), initHashBefore);
        assertEq(hubV3.predictDepositAddress(saltDeployed), depDeployed);
        assertEq(hubV3.predictDepositAddress(saltCounterfactual), depCounterfactual);

        // V3 sweeps BOTH already-deployed and newly deployed counterfactual receivers cleanly.
        usdt.mint(depDeployed, 300e6);
        usdc.mint(depCounterfactual, 700e6);
        vm.deal(depCounterfactual, 0.5 ether);

        vm.startPrank(OPERATOR);
        assertEq(hubV3.sweepERC20(saltDeployed, address(usdt)), 300e6);
        assertEq(hubV3.sweepERC20(saltCounterfactual, address(usdc)), 700e6);
        assertEq(hubV3.sweepNative(saltCounterfactual), 0.5 ether);
        vm.stopPrank();

        assertEq(usdt.balanceOf(TREASURY_1), 300e6);
        assertEq(usdc.balanceOf(TREASURY_1), 1_200e6);
        assertEq(TREASURY_1.balance, 0.5 ether);

        // Re-initializing V3 (version 2) fails closed.
        vm.expectRevert(KedayaDepositHubV2.InvalidInitialization.selector);
        hubV3.initializeV3(9999, "tamper");

        // Upgrade V3 -> V4 with empty initData (`EMPTY_INIT_CALL_HASH`).
        KedayaDepositHubV4Mock v4Impl = new KedayaDepositHubV4Mock();
        bytes32 emptyHash = hubV3.EMPTY_INIT_CALL_HASH();
        vm.prank(OWNER);
        hubV3.scheduleUpgrade(address(v4Impl), emptyHash);
        vm.warp(block.timestamp + DELAY_48H);
        vm.prank(OWNER);
        hubV3.executeUpgrade("");

        assertEq(hubV3.hubVersion(), 4);
        assertEq(hubV3.implementation(), address(v4Impl));
        assertEq(hubV3.v3Tag(), 2026);
        assertEq(hubV3.predictDepositAddress(saltDeployed), depDeployed);
    }

    // -------------------------------------------------------------------------
    // 5. Governance Delay One-Way Ratchet & Timelocked Delay Changes
    // -------------------------------------------------------------------------

    function test_GovernanceDelayRatchetAndTimelockedChanges() public {
        // Bootstrap proxy with delay = 0, then ratchet up to 48 hours immediately.
        KedayaDepositHubV2 bootHub = KedayaDepositHubV2(
            address(
                new KedayaDepositHubProxy(
                    address(impl),
                    abi.encodeCall(KedayaDepositHubV2.initialize, (TREASURY_1, OWNER, 0))
                )
            )
        );
        assertEq(bootHub.governanceDelay(), 0);

        // Ratchet cannot stay equal or decrease, and cannot exceed 30 days.
        vm.startPrank(OWNER);
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV2.GovernanceDelayMustIncrease.selector, uint64(0), uint64(0)
            )
        );
        bootHub.increaseGovernanceDelay(0);

        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV2.GovernanceDelayTooLong.selector, uint64(31 days), uint64(30 days)
            )
        );
        bootHub.increaseGovernanceDelay(31 days);

        vm.expectEmit(false, false, false, true, address(bootHub));
        emit GovernanceDelayUpdated(0, DELAY_48H);
        bootHub.increaseGovernanceDelay(DELAY_48H);
        assertEq(bootHub.governanceDelay(), DELAY_48H);

        // Reject > 30 days and same-delay on scheduleGovernanceDelay.
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV2.GovernanceDelayTooLong.selector, uint64(31 days), uint64(30 days)
            )
        );
        bootHub.scheduleGovernanceDelay(31 days);

        vm.expectRevert(KedayaDepositHubV2.SameGovernanceDelay.selector);
        bootHub.scheduleGovernanceDelay(DELAY_48H);

        // Decreasing delay from 48h -> 12h requires waiting the FULL 48h current delay.
        uint64 effectiveAt = uint64(block.timestamp) + DELAY_48H;
        vm.expectEmit(false, false, false, true, address(bootHub));
        emit GovernanceDelayScheduled(12 hours, effectiveAt);
        bootHub.scheduleGovernanceDelay(12 hours);

        assertTrue(bootHub.governanceDelayPending());
        assertEq(bootHub.pendingGovernanceDelay(), 12 hours);
        assertEq(bootHub.governanceDelayEffectiveAt(), effectiveAt);

        // Increasing delay while a reduction is pending cancels the stale pending reduction.
        vm.expectEmit(true, false, false, true, address(bootHub));
        emit GovernanceDelayCancelled(12 hours, OWNER);
        bootHub.increaseGovernanceDelay(72 hours);
        assertEq(bootHub.governanceDelay(), 72 hours);
        assertFalse(bootHub.governanceDelayPending());
        assertEq(bootHub.pendingGovernanceDelay(), 0);
        assertEq(bootHub.governanceDelayEffectiveAt(), 0);

        // Schedule reduction to 0 (tests boolean pending flag when newDelay == 0).
        uint64 zeroEffective = uint64(block.timestamp) + 72 hours;
        bootHub.scheduleGovernanceDelay(0);
        assertTrue(bootHub.governanceDelayPending());
        assertEq(bootHub.pendingGovernanceDelay(), 0);
        assertEq(bootHub.governanceDelayEffectiveAt(), zeroEffective);

        vm.warp(zeroEffective);
        bootHub.executeGovernanceDelay();
        assertEq(bootHub.governanceDelay(), 0);
        assertFalse(bootHub.governanceDelayPending());
        vm.stopPrank();
    }

    // -------------------------------------------------------------------------
    // 6. Two-Step Ownership + Cancel + Pause/Unpause + Rescue While Paused
    // -------------------------------------------------------------------------

    function test_TwoStepOwnershipWithCancelAndRescueWhilePaused() public {
        vm.startPrank(OWNER);
        vm.expectRevert(KedayaDepositHubV2.NoPendingOwnershipTransfer.selector);
        hub.cancelOwnershipTransfer();

        vm.expectRevert(KedayaDepositHubV2.ZeroAddress.selector);
        hub.transferOwnership(address(0));

        vm.expectRevert(KedayaDepositHubV2.SameOwner.selector);
        hub.transferOwnership(OWNER);

        uint64 expectedEffective = uint64(block.timestamp) + DELAY_48H;
        vm.expectEmit(true, true, false, true, address(hub));
        emit OwnershipTransferStarted(OWNER, NEW_OWNER, expectedEffective);
        hub.transferOwnership(NEW_OWNER);
        assertEq(hub.pendingOwner(), NEW_OWNER);
        assertEq(hub.ownershipEffectiveAt(), expectedEffective);

        vm.expectEmit(true, true, false, false, address(hub));
        emit OwnershipTransferCancelled(NEW_OWNER, OWNER);
        hub.cancelOwnershipTransfer();
        assertEq(hub.pendingOwner(), address(0));
        assertEq(hub.ownershipEffectiveAt(), 0);
        vm.stopPrank();

        // Cancelled pendingOwner can no longer accept.
        vm.prank(NEW_OWNER);
        vm.expectRevert(KedayaDepositHubV2.NotPendingOwner.selector);
        hub.acceptOwnership();

        // Schedule valid two-step timelocked transfer: 1s early reverts, maturity succeeds.
        expectedEffective = uint64(block.timestamp) + DELAY_48H;
        vm.prank(OWNER);
        hub.transferOwnership(NEW_OWNER);
        assertEq(hub.pendingOwner(), NEW_OWNER);
        assertEq(hub.ownershipEffectiveAt(), expectedEffective);

        vm.warp(expectedEffective - 1);
        vm.prank(NEW_OWNER);
        vm.expectRevert(
            abi.encodeWithSelector(
                KedayaDepositHubV2.TimelockNotExpired.selector,
                expectedEffective,
                expectedEffective - 1
            )
        );
        hub.acceptOwnership();
        assertEq(hub.owner(), OWNER);

        vm.warp(expectedEffective);
        vm.prank(NEW_OWNER);
        hub.acceptOwnership();
        assertEq(hub.owner(), NEW_OWNER);
        assertEq(hub.pendingOwner(), address(0));
        assertEq(hub.ownershipEffectiveAt(), 0);

        // Pause blocks operator sweeps, but BOTH owner and treasury can rescue all 4 paths.
        bytes32 salt = hub.computeSalt(77);
        address dep = hub.predictDepositAddress(salt);
        MockV2StandardERC20 unlisted = new MockV2StandardERC20();
        unlisted.mint(dep, 333e18);
        vm.deal(dep, 0.2 ether);
        usdt.mint(address(hub), 444e6);
        vm.deal(address(hub), 0.1 ether);

        vm.prank(NEW_OWNER);
        hub.pause();
        assertTrue(hub.paused());

        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositHubV2.ContractPaused.selector);
        hub.sweepERC20(salt, address(usdc));

        vm.prank(OPERATOR);
        vm.expectRevert(KedayaDepositHubV2.ContractPaused.selector);
        hub.sweepNative(salt);

        // Owner rescues deposit ERC-20 & native while paused -> strictly to TREASURY_1.
        vm.prank(NEW_OWNER);
        assertEq(hub.rescueERC20(salt, address(unlisted)), 333e18);
        assertEq(unlisted.balanceOf(TREASURY_1), 333e18);
        assertEq(unlisted.balanceOf(NEW_OWNER), 0);

        vm.prank(NEW_OWNER);
        assertEq(hub.rescueNative(salt), 0.2 ether);
        assertEq(TREASURY_1.balance, 0.2 ether);

        // Treasury co-rescues hub ERC-20 & forced native while paused -> strictly to TREASURY_1.
        vm.prank(TREASURY_1);
        assertEq(hub.rescueHubERC20(address(usdt)), 444e6);
        assertEq(usdt.balanceOf(TREASURY_1), 444e6);

        vm.prank(TREASURY_1);
        assertEq(hub.rescueHubNative(), 0.1 ether);
        assertEq(TREASURY_1.balance, 0.3 ether);

        // Unpause restores operator sweeps.
        vm.prank(NEW_OWNER);
        hub.unpause();
        usdc.mint(dep, 25e6);
        vm.prank(OPERATOR);
        assertEq(hub.sweepERC20(salt, address(usdc)), 25e6);
        assertEq(usdc.balanceOf(TREASURY_1), 25e6);
    }

    function test_BootstrapZeroDelay_SameBlockOwnershipTransferAndTreasuryVetoWhilePaused() public {
        KedayaDepositHubV2 bootHub = KedayaDepositHubV2(
            address(
                new KedayaDepositHubProxy(
                    address(impl),
                    abi.encodeCall(KedayaDepositHubV2.initialize, (TREASURY_1, OWNER, 0))
                )
            )
        );
        uint256 startTs = block.timestamp;

        // With governanceDelay == 0 (initial bootstrap), transferOwnership -> acceptOwnership works same-block.
        vm.expectEmit(true, true, false, true, address(bootHub));
        emit OwnershipTransferStarted(OWNER, NEW_OWNER, uint64(startTs));
        vm.prank(OWNER);
        bootHub.transferOwnership(NEW_OWNER);
        assertEq(bootHub.pendingOwner(), NEW_OWNER);
        assertEq(bootHub.ownershipEffectiveAt(), startTs);

        vm.prank(NEW_OWNER);
        bootHub.acceptOwnership();
        assertEq(bootHub.owner(), NEW_OWNER);
        assertEq(bootHub.pendingOwner(), address(0));
        assertEq(bootHub.ownershipEffectiveAt(), 0);
        assertEq(block.timestamp, startTs);

        // Ratchet delay to 48h, simulate rogue owner scheduling transferOwnership(ATTACKER) + pause().
        vm.startPrank(NEW_OWNER);
        bootHub.increaseGovernanceDelay(DELAY_48H);
        bootHub.transferOwnership(ATTACKER);
        bootHub.pause();
        vm.stopPrank();
        assertEq(bootHub.pendingOwner(), ATTACKER);
        assertEq(bootHub.ownershipEffectiveAt(), startTs + DELAY_48H);

        // Cold TREASURY_1 immediately cancels ownership transfer even while paused.
        vm.expectEmit(true, true, false, false, address(bootHub));
        emit OwnershipTransferCancelled(ATTACKER, TREASURY_1);
        vm.prank(TREASURY_1);
        bootHub.cancelOwnershipTransfer();
        assertEq(bootHub.pendingOwner(), address(0));
        assertEq(bootHub.ownershipEffectiveAt(), 0);
        assertEq(bootHub.owner(), NEW_OWNER);
    }

    // -------------------------------------------------------------------------
    // 7. DeployV2 CREATE2 Determinism & HubV2DeployVerifier Invariants
    // -------------------------------------------------------------------------

    function test_DeployV2_Create2DeterminismAndPostDeployVerifier() public {
        HubV2DeployVerifier verifier = new HubV2DeployVerifier();
        MockCreate2FactoryV2 factory = new MockCreate2FactoryV2();
        bytes32 implSalt = keccak256("kedaya:deposit-hub-impl:v2");
        bytes32 proxySalt = keccak256("kedaya:deposit-hub-proxy:v2");

        bytes32 implInitHash = keccak256(type(KedayaDepositHubV2).creationCode);
        address predictedImpl =
            verifier.computeCreate2Address(address(factory), implSalt, implInitHash);
        address predictedProxy = verifier.predictProxyAddress(
            predictedImpl, TREASURY_1, OWNER, DELAY_48H, proxySalt, address(factory)
        );

        KedayaDepositHubV2 deployedImpl = factory.deployImpl(implSalt);
        assertEq(address(deployedImpl), predictedImpl);

        bytes memory initData = verifier.buildInitData(TREASURY_1, OWNER, DELAY_48H);
        KedayaDepositHubProxy deployedProxy =
            factory.deployProxy(proxySalt, address(deployedImpl), initData);
        assertEq(address(deployedProxy), predictedProxy);

        // Fresh deploy verification passes and returns receiverInitCodeHash + deposit0.
        (bytes32 rHash, address dep0) = verifier.verifyDeployedHubV2(
            HubV2DeployVerifier.VerifyParamsV2({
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
        assertEq(rHash, keccak256(type(KedayaDepositReceiverV2).creationCode));
        assertEq(
            dep0,
            KedayaDepositHubV2(address(deployedProxy))
                .predictDepositAddress(KedayaDepositHubV2(address(deployedProxy)).computeSalt(0))
        );

        // Expected address pin check fails closed on mismatch.
        verifier.checkExpectedAddress(predictedProxy, address(0), "pin");
        verifier.checkExpectedAddress(predictedProxy, predictedProxy, "pin");
        vm.expectRevert(
            abi.encodeWithSelector(
                HubV2DeployVerifier.HubV2VerificationFailed.selector,
                bytes32("expected proxy mismatch")
            )
        );
        verifier.checkExpectedAddress(predictedProxy, ATTACKER, "expected proxy mismatch");

        // Re-run verification succeeds even after ownership transfer, treasury rotation, & V3 upgrade.
        {
            KedayaDepositHubV2 dHub = KedayaDepositHubV2(address(deployedProxy));
            vm.prank(OWNER);
            dHub.transferOwnership(NEW_OWNER);
            vm.warp(block.timestamp + DELAY_48H);
            vm.prank(NEW_OWNER);
            dHub.acceptOwnership();

            vm.prank(NEW_OWNER);
            dHub.scheduleTreasuryChange(TREASURY_2);
            vm.warp(block.timestamp + DELAY_48H);
            vm.prank(NEW_OWNER);
            dHub.executeTreasuryChange();

            KedayaDepositHubV3Mock v3Impl = new KedayaDepositHubV3Mock();
            bytes32 emptyHash = dHub.EMPTY_INIT_CALL_HASH();
            vm.prank(NEW_OWNER);
            dHub.scheduleUpgrade(address(v3Impl), emptyHash);
            vm.warp(block.timestamp + DELAY_48H);
            vm.prank(NEW_OWNER);
            dHub.executeUpgrade("");
        }

        (bytes32 rHashAfter, address dep0After) = verifier.verifyDeployedHubV2(
            HubV2DeployVerifier.VerifyParamsV2({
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

        // Fresh mode fails closed if owner/treasury/version drifted.
        vm.expectRevert(
            abi.encodeWithSelector(
                HubV2DeployVerifier.HubV2VerificationFailed.selector, bytes32("hubVersion mismatch")
            )
        );
        verifier.verifyDeployedHubV2(
            HubV2DeployVerifier.VerifyParamsV2({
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
