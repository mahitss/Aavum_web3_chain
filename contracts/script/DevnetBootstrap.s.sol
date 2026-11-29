// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

import {Script, console2} from "forge-std/Script.sol";
import {MessageHashUtils} from "@openzeppelin/contracts/utils/cryptography/MessageHashUtils.sol";

import {MockERC20} from "../src/mock/MockERC20.sol";
import {NexusEscrow} from "../src/NexusEscrow.sol";
import {NexusIdentityRegistry} from "../src/NexusIdentityRegistry.sol";

/// @notice Funds a local Anvil chain and deploys the frozen Nexus402 contracts.
/// @dev The first two broadcasts from the deployer must stay the escrow and the registry,
///      in that order, so their CREATE addresses stay stable for the frontend image.
contract DevnetBootstrap is Script {
    address internal constant DEFAULT_TUSD8 = 0x456569838f1d43009A91ebA4263147Afd7233483;
    uint256 internal constant HOURLY = 10_000_000;
    uint256 internal constant PER_TASK = 1_000_000;
    uint256 internal constant MINT_UNITS = 100_000_000_000;

    function run() external {
        uint256 deployer = vm.envUint("ANVIL_DEPLOYER_KEY");
        uint256 principalKey = vm.envUint("ANVIL_PRINCIPAL_KEY");
        uint256 agentKey = vm.envUint("ANVIL_AGENT_KEY");
        uint256 alphaKey = vm.envUint("ANVIL_WORKER_ALPHA_KEY");
        uint256 betaKey = vm.envUint("ANVIL_WORKER_BETA_KEY");
        uint256 evaluatorKey = vm.envUint("ANVIL_EVALUATOR_KEY");
        uint256 expiresAt = vm.envUint("SESSION_EXPIRES_AT");
        address token = vm.envOr("TUSD8_ADDRESS", DEFAULT_TUSD8);

        address principal = vm.addr(principalKey);
        address agent = vm.addr(agentKey);
        address alpha = vm.addr(alphaKey);
        address beta = vm.addr(betaKey);
        address evaluator = vm.addr(evaluatorKey);

        vm.startBroadcast(deployer);
        NexusEscrow escrow = new NexusEscrow(token);
        NexusIdentityRegistry identity = new NexusIdentityRegistry();
        MockERC20(token).mint(principal, MINT_UNITS);
        MockERC20(token).mint(alpha, MINT_UNITS);
        MockERC20(token).mint(beta, MINT_UNITS);
        MockERC20(token).mint(evaluator, MINT_UNITS);
        MockERC20(token).mint(agent, MINT_UNITS);
        vm.stopBroadcast();

        vm.startBroadcast(principalKey);
        MockERC20(token).approve(address(escrow), type(uint256).max);
        vm.stopBroadcast();

        bytes32 structHash = keccak256(
            abi.encode(
                escrow.SESSION_TYPEHASH(), principal, agent, HOURLY, PER_TASK, expiresAt, escrow.nonces(principal)
            )
        );
        bytes32 digest = MessageHashUtils.toTypedDataHash(escrow.domainSeparator(), structHash);
        (uint8 v, bytes32 r, bytes32 s) = vm.sign(principalKey, digest);

        vm.startBroadcast(agentKey);
        escrow.registerSessionWithSig(principal, agent, HOURLY, PER_TASK, expiresAt, v, r, s);
        vm.stopBroadcast();

        vm.startBroadcast(alphaKey);
        identity.registerAgent("http://agent-worker-alpha:8080/.well-known/nexus402.json");
        vm.stopBroadcast();

        vm.startBroadcast(betaKey);
        identity.registerAgent("http://agent-worker-beta:8080/.well-known/nexus402.json");
        vm.stopBroadcast();

        string memory body = string.concat(
            "NEXUS_ESCROW_ADDRESS=",
            vm.toString(address(escrow)),
            "\n",
            "NEXUS_IDENTITY_REGISTRY_ADDRESS=",
            vm.toString(address(identity)),
            "\n",
            "TUSD8_ADDRESS=",
            vm.toString(token),
            "\n",
            "PRINCIPAL_ADDRESS=",
            vm.toString(principal),
            "\n",
            "AGENT_ADDRESS=",
            vm.toString(agent),
            "\n",
            "WORKER_ALPHA_ADDRESS=",
            vm.toString(alpha),
            "\n",
            "WORKER_BETA_ADDRESS=",
            vm.toString(beta),
            "\n",
            "EVALUATOR_ADDRESS=",
            vm.toString(evaluator),
            "\n",
            "SESSION_EXPIRES_AT=",
            vm.toString(expiresAt),
            "\n"
        );
        vm.writeFile("/devnet/addresses.env", body);
        console2.log("NexusEscrow", address(escrow));
        console2.log("NexusIdentityRegistry", address(identity));
        console2.log("sessionExpiresAt", expiresAt);
    }
}
