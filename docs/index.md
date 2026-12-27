---
title: "Vigara documentation"
---

Vigara is a self-hosted tool for monitoring devices, managing Docker Compose stacks, and backing up data with Restic.

## Get started

- [Quick start](./quick-start.md) walks through installing the server, enrolling a device, and checking its first report.
- [Docker deployment](./deployment/docker.md) covers HTTPS, persistent storage, agent downloads, and upgrades.

## Operate Vigara

- [Git-backed stacks](./git-backed-stacks.md) explains how to connect Git, save changes, deploy, and delete stacks. Use [Compose import](./compose-adoption.md) to bring an existing project under management.
- [Published services](./published-services.md) covers publishing launch links and sharing observed status with Hamara.
- [Device inventory](./inventory.md) and the [metric explorer](./web-metric-explorer.md) show what enrolled devices report. Set up [alerts](./alerts.md) and [notification channels](./notification-channels.md) to act on those signals.
- [Managed device backups](./managed-backups.md) covers selecting paths and schedules and browsing snapshots. The [recovery runbook](./recovery.md) covers restoring Vigara and its data.

## Troubleshoot

- [Agent connections during Caddy reloads](./deployment/docker.md#keep-agent-connections-open-during-caddy-reloads) explains how to diagnose a disconnect during a stack operation.
- [Starting deployed stacks without Vigara](./compose-recovery.md) covers recovery from the device when the server is unavailable.

## Technical reference

- [Architecture](./architecture.md) describes server and agent responsibilities.
- [Agent protocol](./protocol.md) covers the wire contract and live channel.
- [Deployment and recovery decisions](./decisions.md) records earlier design decisions.
