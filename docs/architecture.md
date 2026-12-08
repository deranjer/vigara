---
title: "Server and agent architecture"
---

The central Go server owns inventory, configuration, policies, schedules, job state, telemetry ingestion, alerts, and the web API. Native Go agents poll the server for configuration and authorized jobs and open an outbound WebSocket for [live operations](./protocol.md#live-channel). Monitoring and backup providers use separate interfaces while sharing inventory, scheduling, credentials, and events.

The first deployment is one server process and PostgreSQL. React assets are embedded into the server binary at build time. Server and agent share versioned protocol types under `internal/protocol`. Start with compiled modules rather than dynamic plugins. Restic remains independently usable for recovery.

See [Docker deployment](./deployment/docker.md) for server setup and [Git-backed stacks](./git-backed-stacks.md) for the Git, database, and agent responsibilities in a Compose deployment.
