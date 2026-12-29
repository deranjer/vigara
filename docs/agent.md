---
title: "Agent enrollment and services"
---

For dashboard-triggered and automatic client package installation, see
[Client self updates](client-updates.md).

## Investigating CPU and memory

Update the server and web app first, then the Linux agent. The agent starts
sending resource details after the server advertises support at check-in.
Older reports still support container rankings when Docker metrics are present.
Compose grouping needs a reported project name.

1. Open **Devices → Overview → Top consumers**. Choose CPU or memory and
   compare containers or stacks. **Now** uses the latest report. **1h** and
   **24h** calculate sample averages or peaks on demand. A stack peak uses
   the sum of its containers at the same observation. Missing readings are
   excluded from averages. In **Containers**, use the CPU and memory column
   headers to sort. The flat view sorts across stacks.
2. Select a point on the device CPU and memory chart. The investigation uses
   the underlying reports from that chart interval. Choose CPU or memory to
   rank workloads at the corresponding host peak. Compare each workload with
   its own interval average and check nearby process samples and backup starts.
3. On Linux, open **Processes → Live** to search and sort visible processes.
   **History** includes a selector for the 100 most recent threshold captures.
   For individual metric trends and custom time windows use **Metrics**.

Container rankings use percent of the whole host. One busy core is 12.5% of
an eight-core host and 100% in the process list. Unattributed CPU is an estimate
because host and Docker counters can cover slightly different intervals.
It can include missing containers. Process RSS includes shared pages, so
summing it can double-count memory. Compare Docker working sets with available
memory, swap rates and memory pressure. Page cache can be reclaimed. Memory
pressure measures the fraction of time at least one task stalled on memory
over the last ten seconds. The OOM kill count is cumulative since boot.

### Collection and retention

Process monitoring is enabled by default on Linux. Accounts with device read
access can see process names, local users or numeric UIDs, IDs, start times,
CPU, RSS and matched container IDs. The agent reads the visible procfs namespace
and uses cgroups for attribution. Hidden processes and brief spikes between
samples may be missed. Unmatched cgroups appear as Host. The agent collects
no command lines or process environments. No shell permission is needed.

| Data | Bound | Lifetime |
| --- | --- | --- |
| Regular sample | Top 10 CPU and top 10 RSS, deduplicated, at most once per 30 seconds | 7 days |
| Threshold capture | Top 30 of each, at most once per 15 minutes | 30 days |
| Live list | Up to 1,024 entries, shared two-second cache while requested | Memory only |
| Host details | Up to 18 additional fixed metrics and 256 per-core values | Existing telemetry settings, per-core values in raw reports only |

The procfs scan stops at 8,192 PIDs or 250 ms. CPU needs two readings of
the same process. The server stores one bounded process payload per time slot,
separately from raw reports and rollups. The retention worker expires samples
in batches. Check the server's telemetry table storage logs for the actual
size of `process_samples`. The normal metric limit still applies, so a full
report may omit some host details.

Set these environment variables on the agent service and restart to change
the defaults. Thresholds are host percentages greater than zero and at most
100. Either threshold triggers a detailed capture at the next observation.

```dotenv
VIGARA_PROCESSES_ENABLED=true
VIGARA_SPIKE_CPU=85
VIGARA_SPIKE_MEMORY=90
```

Setting `VIGARA_PROCESSES_ENABLED=false` disables both live and historical
process collection. Previously captured samples expire on their usual schedule.

## Device shells

Open a device's **Shell** tab for an interactive terminal. Linux uses bash when
available and falls back to sh; Windows uses PowerShell 7 (`pwsh.exe`) when
available and falls back to Windows PowerShell. Windows requires ConPTY support
(Windows 10 version 1809 / Windows Server 2019 or newer).

An administrator must select **Device shell access → Enabled** in Add device or
Device info → Reinstall agent, then run the installer on that device. This grants
the separate `host.exec` enrollment capability and enables the agent locally.
Reinstall can preserve, enable, or disable shell access. Docker terminal access
does not grant a device shell. Both the server and agent must be updated.

Administrators and operators can open shells; viewers cannot. Commands run as
the agent service account, with its filesystem restrictions and privileges.
Linux monitoring services retain their existing restrictions; backup/deploy
agents may run as root, and Windows services commonly run as LocalSystem.
Opening a shell does not elevate the agent or relax service restrictions.

Sessions use the existing outbound agent connection and require no inbound SSH
or PowerShell port. They close when leaving the tab, after 15 minutes without
typing, or after four hours. Opens and closes are audited; input and output are
not recorded. The same per-user terminal limit covers device and container shells.

For manual installation, include `host.exec` in the enrollment token and run
`vigara-agent --config PATH configure-shell true` locally before enrolling.
Use `configure-shell false` and restart the service to disable local access.

## Device hardware inventory

Device info shows a used/free capacity bar for every filesystem in the latest
telemetry snapshot. Bars represent each drive's own total capacity; missing free
space remains unknown. Operating systems have platform-specific icons.

Updated agents collect static hardware inventory on their first report and then
refresh it hourly. The inventory has its own collection timestamp. Windows uses
CIM to report graphics adapter names and driver versions, memory module slots,
capacities and configured speeds, baseboard manufacturer/model/version, and BIOS
manufacturer/version. GPU VRAM is omitted because the CIM AdapterRAM field cannot
reliably represent modern adapter capacities. PowerShell runs without a visible
window and has a 12-second timeout.

Linux reads motherboard and BIOS information from sysfs and identifies display
adapters by PCI vendor/device IDs and their bound driver. Memory module details
require an installed `dmidecode` and permission to read SMBIOS data; the agent
does not elevate privileges. This command has a three-second timeout. Other
platforms report these inventory categories as unsupported. Missing tools,
permission restrictions, or unavailable firmware tables leave individual
categories unavailable without failing ordinary monitoring. Serial numbers are
not included. Older agents continue to work and show unreported hardware fields.

Linux and Windows also collect reported system manufacturer/model values and
identify common virtual machine signatures. Linux falls back to
`systemd-detect-virt --vm` with a one-second timeout when SMBIOS does not identify
the guest. Missing detection data means unknown, not confirmed physical hardware.
QEMU/KVM does not imply Proxmox; a Proxmox label requires an explicit SMBIOS
identifier and is marked as reported metadata.

Confirmed guests show virtual CPU counts and guest-visible memory. Empty
motherboard and memory module cards are hidden with an explanation, while
reported entries remain visible as guest-reported components. Graphics and BIOS
remain visible. These values describe the guest view, not the host's physical
components or authoritative VM configuration and ballooning limits. Updated
agents must report a fresh hardware inventory before VM-specific display applies.

## Enrollment

The API creates one-use enrollment tokens that are limited to a set of module
capabilities. Sign in as an administrator, then create a token with the
authenticated `POST /api/agents/enrollment-tokens` endpoint:

```json
{"capabilities":[],"expiresInHours":24}
```

The response includes the token once and its expiry. For monitoring-only agents, use an empty list. Backup-capable enrollment tokens
must include `restic.backup`; managed backup bundles handle this automatically. Keep the token private
and use it once. Enrollment creates a distinct device record and agent
identity; the agent identity receives a unique random credential, stored by the
server only as a hash. Revoke an identity with the authenticated
`POST /api/agents/{agentID}/revoke` endpoint. Revocation takes effect on the
next request.

Enrollment is interactive so the one-time token does not appear in process
arguments. The agent asks for it on standard input and saves its returned
credential in its private state file:

```sh
vigara-agent enroll --server https://vigara.example --name "Kitchen PC"
```

The agent accepts HTTPS server URLs and loopback HTTP for development. See
[server addresses and plain HTTP](#server-addresses-and-plain-http) for the
opt-in private-network HTTP configuration. Redirects are never followed, which prevents a server
redirect from forwarding the bearer credential to another endpoint. The agent
polls outbound, reconnects with bounded backoff and jitter, saves complete
configuration snapshots atomically, and retains up to 500 job reports while
offline. It rejects requests to exceed the capabilities allowed by its
enrollment token.

## Linux systemd

Create the service account and state directory, enroll while running as that
account, install the supplied unit, and enable it:

```sh
sudo useradd --system --home /var/lib/vigara-agent --shell /usr/sbin/nologin vigara-agent
sudo install -d -o vigara-agent -g vigara-agent -m 0700 /var/lib/vigara-agent
sudo -u vigara-agent /usr/local/bin/vigara-agent --config /var/lib/vigara-agent/agent.json enroll --server https://vigara.example --name "Kitchen PC"
sudo install -m 0644 deploy/systemd/vigara-agent.service /etc/systemd/system/vigara-agent.service
sudo systemctl daemon-reload
sudo systemctl enable --now vigara-agent
```

The unit runs with a dedicated account, a private state directory, a read-only
system view, and no new privileges. Review the permissions needed by the
modules you choose to deploy before granting them on a host.

## Windows service

Run enrollment from an elevated terminal, enter the one-time token at the
prompt, then register the service:

```powershell
New-Item -ItemType Directory -Force 'C:\Program Files\Vigara'
& 'C:\Program Files\Vigara\vigara-agent.exe' --config 'C:\ProgramData\Vigara\agent.json' enroll --server https://vigara.example --name 'Kitchen PC'
sc.exe create VigaraAgent binPath= '"C:\Program Files\Vigara\vigara-agent.exe" --config "C:\ProgramData\Vigara\agent.json" run' start= auto
sc.exe start VigaraAgent
```

The Windows agent runs in the background as the `VigaraAgent` service; it does not currently have a tray icon. Run the bundle installer from PowerShell opened **as Administrator**. The installer keeps its window open to show success or failure (use `-NonInteractive` only for automated installs), verifies service startup, and can reuse a saved enrollment when repairing an interrupted installation.

To inspect an installation from an elevated PowerShell terminal:

```powershell
Get-Service VigaraAgent
& 'C:\Program Files\Vigara\vigara-agent.exe' --config 'C:\ProgramData\Vigara\agent.json' run
```

Stop the service before running the agent in the foreground for diagnosis. Running the downloaded binary without `--config` looks for a separate per-user state file under `%APPDATA%\vigara\agent.json`, which can report “not enrolled” even when the service is enrolled. A device listed as enrolled only confirms the server accepted enrollment; it does not confirm local credential persistence or service startup. If enrollment was accepted but no state file was saved, its one-use token cannot be reused: download a fresh bundle.

The state directory and file use a protected Windows ACL for the enrolling
account, local administrators, and LocalSystem, so the service can read the
credential while ordinary users cannot. The service handles stop and shutdown
signals and reconnects after transient network failures.

The current agent build advertises compiled module capabilities that are
enabled by valid local operator configuration; a capability report does not
grant execution by itself. A job still needs enabled desired configuration and
an explicit scoped permission grant. The agent refuses jobs it cannot support.
When choosing a custom `--config` path, place it in a dedicated private
directory that the service account can access; the agent secures newly created
state directories and always protects the credential file itself.

## Downloading configured client bundles

The Devices page offers Windows x64, Linux x64, and Linux ARM64 bundles when
the server has verified release artifacts. Build them from the repository root
and copy the output directory to a private, operator-managed location readable
by the API process:

```sh
python scripts/package_agent_releases.py 0.1.0 ./agent-releases
```

Published server images can automatically fetch matching agent assets; see
[automatic release downloads](deployment/docker.md#automatic-agent-release-downloads).
The manual procedure below remains supported for offline or private deployments.

Set `VIGARA_AGENT_RELEASE_DIR` to that directory and `VIGARA_PUBLIC_URL` to the
reachable HTTPS base URL of this Vigara instance (for example
`https://vigara.example`). The directory must contain the generated
`manifest.json` and fixed artifact filenames. The API verifies each SHA-256
digest on availability checks and downloads. Missing or invalid artifacts are
shown as unavailable; the server does not build binaries during downloads.

### Server addresses and plain HTTP

Bundles point agents at a server URL chosen from addresses the operator configures:

- `VIGARA_PUBLIC_URL` is the default address.
- `VIGARA_PUBLIC_URLS` is an optional comma-separated list of alternates, for example a LAN address and a Tailscale address. When more than one address is configured, **Add device** lets the administrator pick which one the new device should use. A request can only select a configured address; it cannot supply its own.

HTTPS addresses are always accepted. Plain HTTP is accepted only when you set `VIGARA_ALLOW_INSECURE_AGENT_HTTP=true` **and** the host is a private-network address: loopback, RFC 1918 (`10/8`, `172.16/12`, `192.168/16`), IPv6 unique-local or link-local, the Tailscale/CGNAT range `100.64.0.0/10`, a `.local` or `.ts.net` name, or a single-label name such as `nas`. A public IP or dotted public hostname must use HTTPS even with the flag on, and entries that break the rule are ignored with a startup warning.

Plain HTTP means the agent's credential, telemetry, and inventory cross the network unencrypted, so anyone who can observe or alter that traffic can impersonate the agent or read its data. Use it only on a network you trust or over a VPN such as Tailscale (whose traffic is already encrypted), and never across the internet. The Add device dialog shows a warning whenever the selected address is not encrypted, and the installers repeat it. Prefer HTTPS where practical: for example put Caddy in front with `tls internal`, or use `tailscale serve` for a real certificate on a `*.ts.net` name.

A bundle for an HTTP address passes `--allow-insecure-private-http` to `enroll`, which stores that choice in the agent's private state file so later polls keep working. To enroll by hand, add the same flag:

```sh
vigara-agent --config /var/lib/vigara-agent/agent.json enroll --server http://192.168.1.97:8080 --name "Kitchen PC" --allow-insecure-private-http
```

Without the flag the agent still accepts HTTP only for `localhost` and loopback addresses.

Authenticated bundle creation issues a single-use enrollment token that expires
after 30 minutes. The archive contains a bootstrap file, so handle it like a
secret. Run its installer on the target device; after successful enrollment the
installer removes the extracted bootstrap file and the agent stores its
per-device credential in protected state. Canceling a waiting enrollment
revokes its token. Backup-enabled bundles install pinned Restic and enable server-managed backup
configuration. Selecting **Enable Docker access** also bundles the endpoint and
access level and configures the agent service during installation. See [Managed device
backups](managed-backups.md).

### Configure Docker during installation

In **Add device**, select **Enable Docker access** and choose view-only,
management, container terminals, or (Linux only) stack deployment. Linux defaults
to `unix:///var/run/docker.sock`; a loopback HTTP IP and port can be selected
instead. Windows requires an already configured loopback HTTP endpoint; named
pipes are not supported. The installer never enables a network listener on Docker.

On Linux the installer writes a private `/etc/vigara-agent/docker.env`, adds a
systemd override, and grants the service account membership in the selected
socket's group without changing socket permissions. The service permits Unix
sockets. It probes Docker as that account before reporting success. For stack
deployment it checks the Compose CLI, creates the selected managed root without
changing existing files, and runs as root with that root writable in the service
filesystem restrictions. Encrypted stacks still require an operator-provisioned
SOPS binary and age identity. `VIGARA_COMPOSE_TARGETS_FILE` is optional for new
managed stacks; set it only to approve existing deployment targets.

Windows installs the selected `VIGARA_DOCKER_ENABLED`, `VIGARA_DOCKER_HOST`, and
`VIGARA_DOCKER_MODE` values in the service environment, preserving unrelated
settings, after checking the local endpoint. Both installers preserve existing
Docker settings when the option is not selected. A failed endpoint check is an
installation error; correct the local prerequisites and rerun the installer.

Docker socket or unrestricted API access can control the host, even when Vigara
is configured for view-only access. Only select it for a trusted agent installation.

## Reinstalling and deleting devices

Device names in Add device must be unique (ignoring case and surrounding whitespace). For an existing device, use **Settings → Reinstall agent**. This issues a new 30-minute, one-use bundle bound to the existing agent and platform, preserving its identity, policies, and history. In **Access**, select **Enable backup permission** to add managed backups or leave it unchecked to preserve current backup access. Docker and host terminal settings are independent. Downloading alone changes neither the current credential nor its permissions. Successful enrollment replaces the credential and applies the approved permissions. A newer reinstall bundle cancels earlier pending reinstall bundles.

For Windows, extract the bundle and run **install.cmd**. It requests administrator permission and opens a PowerShell window that remains visible. Enrollment accepted by the server does not itself prove that the service was installed or is running.

To move a Windows computer from a lab server to production, download a fresh **Add device** bundle from production, extract it, and run **install.cmd**. When a saved enrollment is found, the installer shows the saved and bundle server addresses and offers a reset. Type exactly **RESET** after reading the warning; pressing Enter preserves the saved enrollment. You can also run `./install.ps1 -ResetEnrollment` from an administrator PowerShell terminal to explicitly request the confirmation. Reset is unavailable with `-NonInteractive` or a **Reinstall agent** bundle.

Reset creates a new identity on the target server. History and policies stay with the old device record; local settings, managed-backup configuration, and queued reports are not carried over. Backup files are not deleted. The installer saves the previous state as `C:\ProgramData\Vigara\agent.before-reset-<unique-id>.json` in the protected state directory, and restores it if enrollment fails before credentials are saved. If enrollment succeeds but service installation fails, it keeps the new credentials so rerunning the installer can repair the service. The old server record is not deleted automatically.

Linux x64 and ARM64 use the same reset flow. With a fresh **Add device** bundle,
run `sh install.sh --reset-enrollment` and type exactly `RESET`. Interactive
installation also offers the choice when saved enrollment exists. Enter keeps
the saved enrollment; `--non-interactive`, missing bootstrap settings, and
**Reinstall agent** bundles cannot authorize a reset. The previous state is
backed up privately as `/var/lib/vigara-agent/agent.before-reset-<unique-id>.json`.
Failed enrollment restores it and restarts the previously running service;
successful enrollment retains its new credentials even if service startup fails.

Administrators can permanently remove a device under **Device settings → Delete device**. The server requires the exact current device name. Deletion removes the device record, agent credentials, monitoring data, backup policies and job history, and stack deployment records. An audit entry remains. Active or uncertain backup jobs and stack deployments must be resolved first. Deletion does not uninstall software, stop containers, modify Git repositories, or erase backup files in their storage. Adding the computer again creates a new record.

## Migrating the original Vigira name

New downloads contain `vigara-agent.exe` (Windows) or `vigara-agent` (Linux). The Windows service is `VigaraAgent`, with credentials in `C:\ProgramData\Vigara\agent.json` and its binary in `C:\Program Files\Vigara`. The Linux unit is `vigara-agent.service`, with state in `/var/lib/vigara-agent`.

Installers recognize the original `VigiraAgent` / `vigira-agent.service` installations and migrate their saved state without creating a new device. Original files remain available for rollback. Windows migration preserves the service environment and supports the original LocalSystem installation; a custom account or binary path requires manual migration. Linux migration retains the legacy service account so operator-managed backup files and configuration remain accessible.

Rename `VIGIRA_*` variables to `VIGARA_*` in the agent service environment, including systemd drop-ins and environment files or the Windows service environment. Carry over the existing values. The agent also recognizes the known legacy service variables during binary-only self-updates. Explicit modern settings take precedence; an explicit `VIGARA_DOCKER_ENABLED` setting selects the modern Docker configuration group, so leftover legacy Docker permissions are ignored.

Windows capacity collection covers mounted local drives. Protected system/recovery volumes do not suppress other measurements. A drive without disk-performance support has no throughput series; actual access failures still identify the affected drive rather than reporting a false zero.

### Linux reinstall account and Compose directory

Reinstall renews credentials using the existing service account. Docker deploy
and managed-backup installations use root-owned state; the installer does not
make that state readable by the unprivileged account to renew enrollment.

When configuring Docker deploy during reinstall, leave **Managed Compose
directory** blank to preserve the host's existing installer configuration. A
nonempty path explicitly changes it. Fresh installs without a selected path use
`/var/lib/vigara-agent/compose-stacks`. The main setup script passes its chosen
shared stacks directory into initial host registration. The agent does not move
existing stacks when this setting changes.

If an older reinstall replaced your selected path with the default, enter the
original path explicitly when generating the replacement reinstall bundle. The
server cannot infer a path that has already been overwritten on the host.

### Linux stack folder and configuration ownership

For Docker deploy installations, **Stack folder and configuration owner** accepts
an existing Linux user or UID, optionally followed by `:group` or `:GID`, such as
`deranjer` or `1000:1000`. The installer checks that the account exists and can
access the selected Compose directory or its existing parent. Use an accessible
location such as `/home/deranjer/stacks` rather than the agent's private state
directory when choosing a non-root owner.

Blank preserves the host's setting during reinstall. A fresh installation with
no owner selected retains root ownership. Enter `root` explicitly to restore
root ownership. Manual installations use `VIGARA_COMPOSE_OWNER` on the agent
service. The account choice is local configuration, not a remotely supplied
deployment parameter. It does not change the agent's service account, container
users, or Docker privileges.

New stack folders use the selected owner and remain private (`0700`). On the
next approved deployment, an existing stack's top-level directory and the
configuration files that Vigara writes use that owner; files remain `0600`.
New configuration subdirectories also use the selected owner. Existing
subdirectories retain their owners because they may be bind mount sources or
application data; adjust access to such directories separately when needed.

No recursive ownership change is performed. Database files, bind mount data,
volumes, existing unrelated files and directories, `.vigara-import` keys and
registrations, and `.vigara-jobs` journals retain their ownership. Setting an
owner or reinstalling the agent does not itself deploy or restart a stack.

Generated standalone recovery files (`start.sh` and `.vigara-recovery/`) also
remain private to the deploying service account. For a root-run deploy agent,
run the launcher as root, for example `sudo ./start.sh`, even when the ordinary
stack configuration belongs to your selected user.
