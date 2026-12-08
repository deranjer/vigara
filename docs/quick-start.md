---
title: Quick start
description: Install Vigara on Linux, enroll a device, and confirm its first report.
---

Choose a Linux server with Docker and the Compose plugin. Decide which URL your devices will use to reach Vigara. If you use a reverse proxy, make sure the hostname resolves from the devices you plan to enroll.

## Install the server

From a clone of the Vigara repository, run:

```sh
bash deploy/setup.sh
```

The installer asks where to store the project and whether to publish a host port or use Caddy. Open the URL from setup, create the first administrator account, and sign in. Keep the private deployment directory and its `.env` file with your server backups. The [Docker deployment guide](./deployment/docker.md) describes the install choices and how to check that HTTPS works.

## Enroll a device

1. Open **Devices → Add device** while signed in as an administrator.
2. Select the target platform and the server address reachable from that device. Download the configured bundle and follow the commands shown in the dialog.
3. Return to **Devices** and open the device after its first report arrives. Check that its last check-in is recent and that inventory or telemetry is present.

If the device never appears, verify that it can reach the chosen server URL and check the agent service logs. See [agent downloads and services](./agent.md#downloading-configured-client-bundles) for Linux and Windows details.

## Choose what to set up next

| To do this | Open this guide |
| --- | --- |
| Manage an existing Compose project | [Compose discovery and import](./compose-adoption.md#import-from-the-web-ui) |
| Save and deploy a new stack | [Git-backed stacks](./git-backed-stacks.md#web-management) |
| Set alerts and route notifications | [Alerts](./alerts.md) and [notification channels](./notification-channels.md) |
| Back up device files and browse snapshots | [Managed device backups](./managed-backups.md) |
