---
title: "Container management plan"
---

This page records the original design for container management. Use [Docker inventory and management](./docker.md) for operator procedures, [Git-backed stacks](./git-backed-stacks.md) for Compose, and [Container image updates](./image-updates.md) for update checks and opt-in policies.

## Decisions

| Topic | Decision |
|---|---|
| Live transport | Each agent opens one persistent **outbound WebSocket** to the server. It multiplexes RPC calls, log and stats streams, and exec terminals. Polling remains for backups and as a fallback. Agents never accept inbound connections. |
| Stack source of truth | Stack deployment follows the [Compose contract v1](compose-management.md): Git authoritative, SOPS-encrypted secrets, profiles and fenced ownership. There is no separate database-only stack store. |
| Users | Add `viewer`, `operator`, and `admin` roles. Viewers read; operators run lifecycle actions and terminals on hosts that allow them; admins manage hosts, users, and agent capability settings. |
| Docker authority | Write access to the Docker socket is effectively root. It is an explicit, local, per-agent opt-in that the server can never enable on its own. |

## What exists today

- **Containers** lists containers from connected devices, with search, device and state filters, and **By stack** and **Flat** views. Open a container to see **Logs**, **Overview**, **Stats**, **Terminal**, and **Inspect**. The Overview can link to mounted files when the host and user's access allow it.
- Lifecycle actions, terminals, and image, network, and volume maintenance depend on the user's permissions and the agent's accepted Docker tier. See [users and roles](./users-and-roles.md) for sharing and audit history.
- **Stacks** supports importing Compose projects, editing files and encrypted environment inputs, committing changes to Git, and reviewing and deploying a saved revision. Use **Updates** to review image updates.
- Agents open an outbound WebSocket for live calls and streams alongside their polling loop. Container and device views support direct links. See the [live channel protocol](./protocol.md#live-channel).

## Architecture

### Agent capability tiers

Each tier is enabled locally on the host, for example with `VIGARA_DOCKER_MODE`. A higher tier includes the lower ones.

| Tier | Allows |
|---|---|
| `read` | Today's collection, plus live inspect, logs, and stats on request |
| `manage` | Start, stop, restart, pause, unpause, kill, remove, pull, recreate, and image, network, and volume maintenance |
| `exec` | Interactive terminals inside containers |
| `deploy` | Running Compose operations for assigned stacks |

The server reports each agent's enabled tier and refuses requests above it. The agent also refuses them, because the local setting is the authority.

### Server and agent channel

- The agent connects to a WebSocket endpoint with its existing bearer credential. Reconnects use bounded backoff with jitter.
- Messages are versioned and carry a request ID. Requests have deadlines; long-lived streams have explicit open and close messages and flow control.
- The browser connects to the server over its own WebSocket. The server authorizes each request against the user's role, writes the audit record, then relays to the agent. Log and terminal bytes pass through the server and are not stored.
- The plain-HTTP private-network option applies here too: the same server URL policy governs the channel.

### Docker client

The current agent uses a dedicated HTTP client for the Docker Engine API. See the [Docker guide](./docker.md) for supported endpoints and API versions.

### Security and audit

- Every state-changing action and every terminal session is recorded: user, agent, target, action, outcome, and time. Terminal audit records open and close, not keystrokes.
- Inspect output hides environment values by default. Revealing them needs a permission and is audited.
- Destructive actions require confirmation in the UI. Terminals have idle and maximum-duration limits and a per-agent opt-in.
- Requests keep the existing same-origin check, and WebSocket upgrades enforce the same origin rules.

## Phases

These are the original delivery phases. The current workflows are summarized above.

### P0: Foundations (implemented)

- WebSocket channel between server, agent, and browser, with an RPC and stream message format.
- Capability tiers and local configuration on the agent.
- Audit table and role model; migrate the `role` constraint to allow the three roles.
- Web routing so containers and hosts can be deep-linked.

### P1: Containers page (read-only) (implemented)

- A **Containers** sidebar item listing containers across all enrolled hosts, with search, host and state filters, and grouping by Compose project.
- Pagination in place of the 32-container cap.
- Detail view with live inspect, streaming logs (tail, follow, search, download), and live CPU, memory, network, and disk stats.
- Compose project grouping from the existing Compose observation, which resolves the "Compose stack details are not yet available" notice.

### P2: Lifecycle actions (implemented)

- Start, stop, restart, pause, unpause, kill, and remove, including bulk selection.
- Pull and recreate, with image digest shown before and after.
- Permission checks, confirmations, and audit entries for every action.

### P3: Terminal (implemented)

- Interactive exec using xterm.js over a PTY relay, with resize, shell selection, idle timeout, and per-agent opt-in.

### P4: Images, networks, and volumes (implemented)

- List, inspect, pull, remove, and prune, with usage and unused indicators.
- Volume and network details with the containers that use them.

### P5: Stacks

- Discover and adopt existing Compose projects using the existing adoption preview.
- View, edit, and validate Compose files, then deploy, redeploy, stop, and remove through the contract's preflight, assignment, ownership, and release-record flow.
- Secret editing through the SOPS workflow; plaintext never reaches logs or the browser after save.
- The agent shells out to `docker compose` with an explicit project name, so hosts need the Compose plugin installed. Preflight should report a missing plugin clearly.

### P6: Later

- The original roadmap considered a Docker events feed, registry credentials, redeploy webhooks, app templates, and alerts on container state. [Image update detection and policy controls](./image-updates.md) are available in **Updates**.

## Open questions

- Pagination and storage: whether the container list stays inside the telemetry snapshot or moves to a dedicated table.
- Whether container metrics history needs a longer retention than host metrics.
- How to present multi-host stacks that share a profile.
- Windows container hosts: out of scope until a Windows Docker host exists.
