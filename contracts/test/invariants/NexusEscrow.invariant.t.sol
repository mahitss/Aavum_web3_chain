// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

import {Test} from "forge-std/Test.sol";
import {MessageHashUtils} from "@openzeppelin/contracts/utils/cryptography/MessageHashUtils.sol";

import {NexusEscrow} from "../../src/NexusEscrow.sol";
import {MockERC20} from "../../src/mock/MockERC20.sol";
import {EscrowStatus, SessionConfig, TaskEscrow} from "../../src/types/NexusTypes.sol";

/// @notice Randomized actor sequences against the frozen escrow. Ghosts move only after a call succeeds.
contract NexusEscrowHandler is Test {
    uint256 internal constant PRINCIPAL_PK = 0xA11CE;
    uint256 internal constant AGENT_PK = 0xA6E47;
    uint256 internal constant WORKER_PK = 0xB0B;
    uint256 internal constant EVALUATOR_PK = 0xE4A1;
    uint256 internal constant HOURLY = 50_000_000;
    uint256 internal constant PER_TASK = 5_000_000;

    NexusEscrow public escrow;
    MockERC20 public token;
    address public principal;
    address public agent;
    address public worker;
    address public evaluator;

    uint256 public ghostPending;
    uint256 public ghostTabs;
    uint256 public openedWhilePaused;
    uint256 public openedWhileInactive;

    bytes32[] public taskIds;
    mapping(bytes32 => uint256) public lockedAmount;
    mapping(bytes32 => bool) public settled;
    mapping(bytes32 => uint8) public terminalStatus;

    bytes32[] public tabIds;
    mapping(bytes32 => uint256) public tabDeposit;
    mapping(bytes32 => bool) public tabOpen;

    constructor(NexusEscrow escrow_, MockERC20 token_) {
        escrow = escrow_;
        token = token_;
        principal = vm.addr(PRINCIPAL_PK);
        agent = vm.addr(AGENT_PK);
        worker = vm.addr(WORKER_PK);
        evaluator = vm.addr(EVALUATOR_PK);
        token_.mint(principal, 100_000_000_000);
        vm.prank(principal);
        token_.approve(address(escrow_), type(uint256).max);

        uint256 expiresAt = block.timestamp + 365 days;
        uint256 nonce = escrow_.nonces(principal);
        bytes32 digest = keccak256(
            abi.encodePacked(
                "\x19\x01",
                escrow_.domainSeparator(),
                keccak256(
                    abi.encode(
                        escrow_.SESSION_TYPEHASH(), principal, agent, HOURLY, PER_TASK, expiresAt, nonce
                    )
                )
            )
        );
        (uint8 v, bytes32 r, bytes32 s) = vm.sign(PRINCIPAL_PK, digest);
        escrow_.registerSessionWithSig(principal, agent, HOURLY, PER_TASK, expiresAt, v, r, s);
        vm.prank(principal);
        escrow_.setOrgVaultLimits(HOURLY);
    }

    function lockTaskEscrow(uint256 seed, bytes32 taskHash) external {
        uint256 amount = bound(seed, 1, 100_000);
        bool paused = escrow.getOrgVault(principal).globalPaused;
        bool active = escrow.getSession(principal, agent).isActive;
        vm.prank(agent);
        try escrow.lockTaskEscrow(principal, worker, amount, 50, taskHash) returns (bytes32 taskId) {
            _noteLock(taskId, amount, paused, active);
        } catch {}
    }

    function lockEvaluatedEscrow(uint256 seed, bytes32 taskHash) external {
        uint256 amount = bound(seed, 1, 100_000);
        bool paused = escrow.getOrgVault(principal).globalPaused;
        bool active = escrow.getSession(principal, agent).isActive;
        vm.prank(agent);
        try escrow.lockEvaluatedEscrow(principal, worker, evaluator, amount, 50, 20, taskHash) returns (
            bytes32 taskId
        ) {
            _noteLock(taskId, amount, paused, active);
        } catch {}
    }

    function completeTaskWithProof(uint256 index, bytes32 resultHash) external {
        bytes32 taskId = _task(index);
        if (taskId == bytes32(0)) return;
        TaskEscrow memory task = escrow.getTask(taskId);
        if (task.status != EscrowStatus.PENDING || task.evaluator != address(0)) return;
        try escrow.completeTaskWithProof(taskId, resultHash, _signProof(taskId, resultHash)) {
            _release(taskId);
        } catch {}
    }

    function completeTaskMetered(uint256 index, uint256 actualSeed, bytes32 resultHash) external {
        bytes32 taskId = _task(index);
        if (taskId == bytes32(0)) return;
        TaskEscrow memory task = escrow.getTask(taskId);
        if (task.status != EscrowStatus.PENDING || task.evaluator != address(0) || task.amount == 0) return;
        uint256 actual = bound(actualSeed, 1, task.amount);
        bytes32 digest =
            MessageHashUtils.toEthSignedMessageHash(keccak256(abi.encodePacked(taskId, actual, resultHash)));
        (uint8 v, bytes32 r, bytes32 s) = vm.sign(WORKER_PK, digest);
        try escrow.completeTaskMetered(taskId, actual, resultHash, abi.encodePacked(r, s, v)) {
            _release(taskId);
        } catch {}
    }

    function evaluateTask(uint256 index, bool approved, bytes32 evaluationHash) external {
        bytes32 taskId = _task(index);
        if (taskId == bytes32(0)) return;
        TaskEscrow memory task = escrow.getTask(taskId);
        if (task.evaluator != evaluator) return;
        if (task.status == EscrowStatus.PENDING) {
            if (block.number > task.deadline) return;
            try escrow.submitWorkForEvaluation(taskId, evaluationHash, _signProof(taskId, evaluationHash)) {}
            catch {
                return;
            }
        }
        task = escrow.getTask(taskId);
        if (task.status != EscrowStatus.SUBMITTED) return;
        bytes32 digest = MessageHashUtils.toEthSignedMessageHash(
            keccak256(abi.encodePacked(taskId, approved, evaluationHash))
        );
        (uint8 v, bytes32 r, bytes32 s) = vm.sign(EVALUATOR_PK, digest);
        try escrow.evaluateTask(taskId, approved, evaluationHash, abi.encodePacked(r, s, v)) {
            _release(taskId);
        } catch {}
    }

    function refundExpiredTask(uint256 index) external {
        bytes32 taskId = _task(index);
        if (taskId == bytes32(0)) return;
        TaskEscrow memory task = escrow.getTask(taskId);
        if (task.status != EscrowStatus.PENDING) return;
        vm.roll(task.deadline + 1);
        try escrow.refundExpiredTask(taskId) {
            _release(taskId);
        } catch {}
    }

    function openSessionTab(uint256 seed) external {
        uint256 deposit = bound(seed, 1, 100_000);
        bool paused = escrow.getOrgVault(principal).globalPaused;
        bool active = escrow.getSession(principal, agent).isActive;
        vm.prank(agent);
        try escrow.openSessionTab(principal, worker, deposit, 50) returns (bytes32 tabId) {
            if (paused) openedWhilePaused += 1;
            if (!active) openedWhileInactive += 1;
            tabIds.push(tabId);
            tabDeposit[tabId] = deposit;
            tabOpen[tabId] = true;
            ghostTabs += deposit;
        } catch {}
    }

    function settleVoucherBatch(uint256 index) external {
        if (tabIds.length == 0) return;
        bytes32 tabId = tabIds[index % tabIds.length];
        if (!tabOpen[tabId]) return;
        uint256 deposit = tabDeposit[tabId];
        uint256 validBefore = block.timestamp + 1 hours;
        bytes32 digest = keccak256(
            abi.encodePacked(
                "\x19\x01",
                escrow.domainSeparator(),
                keccak256(abi.encode(escrow.PAYMENT_VOUCHER_TYPEHASH(), tabId, deposit, uint256(1), validBefore))
            )
        );
        (uint8 v, bytes32 r, bytes32 s) = vm.sign(AGENT_PK, digest);
        try escrow.settleVoucherBatch(tabId, deposit, 1, validBefore, abi.encodePacked(r, s, v)) {
            if (tabOpen[tabId]) {
                ghostTabs -= deposit;
                tabOpen[tabId] = false;
            }
        } catch {}
    }

    function revokeSession() external {
        vm.prank(principal);
        try escrow.emergencyRevokeSession(agent) {} catch {}
    }

    function emergencyPauseAllAgents() external {
        vm.prank(principal);
        escrow.emergencyPauseAllAgents();
    }

    function unpauseAllAgents() external {
        vm.prank(principal);
        escrow.unpauseAllAgents();
    }

    function taskCount() external view returns (uint256) {
        return taskIds.length;
    }

    function _noteLock(bytes32 taskId, uint256 amount, bool paused, bool active) internal {
        if (paused) openedWhilePaused += 1;
        if (!active) openedWhileInactive += 1;
        if (lockedAmount[taskId] != 0) return;
        taskIds.push(taskId);
        lockedAmount[taskId] = amount;
        ghostPending += amount;
    }

    function _release(bytes32 taskId) internal {
        if (settled[taskId] || lockedAmount[taskId] == 0) return;
        EscrowStatus status = escrow.getTask(taskId).status;
        if (status != EscrowStatus.COMPLETED && status != EscrowStatus.REFUNDED && status != EscrowStatus.REJECTED) {
            return;
        }
        ghostPending -= lockedAmount[taskId];
        settled[taskId] = true;
        terminalStatus[taskId] = uint8(status);
    }

    function _task(uint256 index) internal view returns (bytes32) {
        if (taskIds.length == 0) return bytes32(0);
        return taskIds[index % taskIds.length];
    }

    function _signProof(bytes32 taskId, bytes32 resultHash) internal pure returns (bytes memory) {
        bytes32 digest = MessageHashUtils.toEthSignedMessageHash(keccak256(abi.encodePacked(taskId, resultHash)));
        (uint8 v, bytes32 r, bytes32 s) = vm.sign(WORKER_PK, digest);
        return abi.encodePacked(r, s, v);
    }
}

contract NexusEscrowInvariantTest is Test {
    NexusEscrowHandler internal handler;
    NexusEscrow internal escrow;
    MockERC20 internal token;

    function setUp() public {
        token = new MockERC20();
        escrow = new NexusEscrow(address(token));
        handler = new NexusEscrowHandler(escrow, token);
        targetContract(address(handler));
        bytes4[] memory selectors = new bytes4[](11);
        selectors[0] = handler.lockTaskEscrow.selector;
        selectors[1] = handler.lockEvaluatedEscrow.selector;
        selectors[2] = handler.completeTaskWithProof.selector;
        selectors[3] = handler.completeTaskMetered.selector;
        selectors[4] = handler.evaluateTask.selector;
        selectors[5] = handler.refundExpiredTask.selector;
        selectors[6] = handler.openSessionTab.selector;
        selectors[7] = handler.settleVoucherBatch.selector;
        selectors[8] = handler.revokeSession.selector;
        selectors[9] = handler.emergencyPauseAllAgents.selector;
        selectors[10] = handler.unpauseAllAgents.selector;
        targetSelector(FuzzSelector({addr: address(handler), selectors: selectors}));
    }

    function invariant_SolvencyConservation() public view {
        assertEq(token.balanceOf(address(escrow)), handler.ghostPending() + handler.ghostTabs());
    }

    function invariant_VelocityCapIntegrity() public view {
        SessionConfig memory session = escrow.getSession(handler.principal(), handler.agent());
        if (session.hourlyLimit > 0) {
            assertLe(session.spentInWindow, session.hourlyLimit);
        }
        uint256 orgLimit = escrow.getOrgVault(handler.principal()).globalHourlyLimit;
        if (orgLimit > 0) {
            assertLe(escrow.getOrgVault(handler.principal()).globalSpentInWindow, orgLimit);
        }
    }

    function invariant_TerminalStateImmutability() public view {
        uint256 count = handler.taskCount();
        for (uint256 i = 0; i < count; i++) {
            bytes32 taskId = handler.taskIds(i);
            uint8 terminal = handler.terminalStatus(taskId);
            if (terminal == 0) continue;
            assertEq(uint8(escrow.getTask(taskId).status), terminal);
            assertEq(escrow.getTask(taskId).amount, handler.lockedAmount(taskId));
        }
    }

    function invariant_PauseAndRevocationEnforcement() public view {
        assertEq(handler.openedWhilePaused(), 0);
        assertEq(handler.openedWhileInactive(), 0);
    }
}
