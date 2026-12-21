---
title: "Docker inventory module"
---

For the optional administrator file browser and text editor for bind mounts and local volumes, see [Browse and edit mounted files](docker-files.md).

The Docker collector is disabled unless `VIGARA_DOCKER_ENABLED=true` is set on
the agent. When enabled, set `VIGARA_DOCKER_HOST` to an explicit endpoint such
as `unix:///var/run/docker.sock` or `http://127.0.0.1:2375`. HTTP endpoints are
restricted to loopback IP addresses. There is no default socket discovery,
remote host, credential, or automatic permission grant. Invalid enabled
configuration is reported as a collection error and does not stop host
telemetry.

Docker Engine access is powerful: membership in the group that can open the
Docker socket generally grants effective root control of the host. The module's
`docker.read` permission describes its application capability; it does not
reduce the operating-system authority of a Docker socket. Prefer a local
read-only API proxy configured to allow only `GET /containers/json` and
`GET /containers/{id}/stats`, deny all other methods and paths, and bind it to
loopback. The agent rejects non-loopback HTTP endpoints. Protect the socket or
proxy with operating-system permissions appropriate to the host.

The module advertises ID `docker_inventory`, version `1.0.0`, capabilities
`docker_inventory` and `docker_container_resources`, and required permission
`docker.read` scoped to `configured-endpoint`. It is disabled by default and
only calls read endpoints. Job settings cannot select an endpoint or pass
credentials. These capability names describe telemetry collected by the local
opt-in path; the agent does not advertise Docker as a remotely executable job
capability. For an embedding that invokes the `modules.Module` adapter, an
explicit `docker.read` job grant is required. In automatic collection, the
local `VIGARA_DOCKER_ENABLED=true` setting is the operator's opt-in grant. The
Engine API v1.44 `one-shot=true` stats mode is used to avoid
waiting for two internal samples; the collector retains its own prior sample
and emits CPU percentage and network byte-per-second rates only after a valid,
monotonic delta exists. CPU percentage is normalized by online CPU capacity
and therefore stays within the server's 0–100 percent contract.

Inventory includes all containers returned within the Docker API response limit,
in stable ID order. The agent reports
container ID, first name, image reference, and state, plus resource gauges for
memory usage/limit and process count. CPU and network rates are omitted until
their second sample. A failed container stats request is isolated from other
containers and host collection. Each API response is capped at 1 MiB, each
collection has a 10-second total budget, per-request timeout is 3 seconds, and
the capability returns at most 32 container errors. The collector never calls
inspect and never reads environment variables, mounts, command arguments,
labels, or secret configuration.

The server stores `dockerContainers` as an optional part of the latest raw
telemetry snapshot and validates unique IDs and bounded strings. The agent splits
queued snapshots into requests of up to 1 MiB. If a single snapshot exceeds
that limit with its Docker inventory, the agent omits the inventory and reports
a `docker_inventory` collection error with the rest of the snapshot.
Docker metrics use canonical units `By`, `%`, `1`, and `By/s`; resource series
carry only the stable container ID label. The Devices detail page shows the
latest inventory. Upgrade the server before the agents so it can accept Docker
inventories with more than 32 containers.

The module requires Docker Engine API v1.44 (Docker Engine 25 or newer). This also supports Engine 29.0–29.2, whose minimum API is v1.44. Older daemons fail as an isolated collection error; the module does not weaken daemon protections.

The implementation follows Docker's [Engine API reference](https://docs.docker.com/reference/api/engine/) and its
[v1.44 API version history](https://docs.docker.com/reference/api/engine/version-history/).

## Management tiers

Collection stays read-only. Management features use separate tiers that the host's own operator enables locally, in addition to `VIGARA_DOCKER_ENABLED=true`:

| `VIGARA_DOCKER_MODE` | Capabilities offered | Allows |
|---|---|---|
| unset or `read` | none | Today's collection, plus read-only views |
| `manage` | `docker.manage` | Lifecycle actions, image pulls, and network and volume maintenance |
| `exec` | `docker.manage`, `docker.exec` | Everything in `manage`, plus terminals inside containers |
| `deploy` | all three | Everything in `exec`, plus Compose stack deployment |

A tier takes effect only when both sides agree. The agent offers it because its operator set `VIGARA_DOCKER_MODE`; the server accepts it because the device's enrollment scope includes the matching capability. Choose the scope in the **Add device** dialog ("Container management allowed for this device") or list the capabilities when creating an enrollment token. A report that exceeds the enrollment scope is rejected by the server. In that case the agent logs a warning, stops offering the tiers, and keeps monitoring; re-enroll with the needed access to enable them. An unrecognized `VIGARA_DOCKER_MODE` offers nothing.

These tiers control which actions are available in the web app. The live channel connects the server to the agent for management requests. Because Docker socket access is effectively root on the host, grant the highest tier only where you need it.

## Live container views

With Docker collection enabled, the agent also answers read-only requests from the server over the [live channel](protocol.md#live-channel), which power the **Containers** page. They need no management tier and issue only `GET` requests to the same configured endpoint:

| Method | Returns |
|---|---|
| `docker.list` | Running and stopped containers, with their Compose project and service. The live result is capped at 2,000 per host and is marked when truncated |
| `docker.inspect` | A curated view of one container: state, command, ports, mounts, networks, limits, labels, and environment variable names |
| `docker.logs` | A stream of log lines (stdout and stderr), following if asked, from the last 100 to 5000 lines |
| `docker.stats` | A stream of CPU, memory, network, disk, and process readings, about one per second |

A host that has not set `VIGARA_DOCKER_ENABLED=true` does not register these methods, and the Containers page reports that Docker is not enabled there. Container references are validated as plain Docker names or IDs before any request is made, responses are size-limited, and log lines over 16 KiB are cut and marked.

Environment variable **values** are not sent unless an administrator asks to reveal them; that request is recorded in the [audit log](users-and-roles.md#audit-log) as `container.env.reveal`. Command arguments, labels, and mounts are shown, so avoid putting secrets there.

## Changing containers

Hosts at the `manage` tier or above also answer methods that change containers. They are registered only when `VIGARA_DOCKER_MODE` is `manage`, `exec`, or `deploy`, and the channel refuses them below that tier, so a read-only host can never run them.

| Method | What it does |
|---|---|
| `docker.action` | One lifecycle action: `start`, `stop`, `restart`, `pause`, `unpause`, `kill` (with a signal from a fixed list), or `remove` (optionally forced, optionally deleting anonymous volumes) |
| `docker.recreate` | Replaces a container with a fresh copy built from its own settings, optionally pulling its image first, and streams progress |

Actions return Docker's own explanation when it refuses, for example removing a running container without force. Starting a container that is running, or stopping one that is stopped, is reported as already in that state rather than as an error.

**Recreate** builds the replacement while the original keeps running, so a failure to create it, for example because the image is missing or the pull fails, leaves the original untouched. It then stops the original, moves the names, starts the replacement, and waits a couple of seconds to confirm it is still running before removing the original. If anything fails after the swap begins, the replacement is removed and the original is renamed back and started again. Once the swap begins it always finishes or rolls back, even if the browser disconnects. A container that was stopped stays stopped.

The replacement keeps the original's image reference, environment, command, labels, mounts and bind mounts, ports, restart policy, limits, and network attachments (including static addresses and aliases). Docker-assigned values such as the generated hostname, container ID, and dynamic addresses are not copied. Volumes are reused, so data in them carries over. Pulls support the agent's configured registry credentials. Images pinned by digest are not pulled. A container managed by Docker Compose keeps its Compose labels, but recreating it here does not apply changes made to the Compose file; redeploy the stack for that.

## Terminals

A host at the `exec` tier (`VIGARA_DOCKER_MODE=exec` or `deploy`, with the matching enrollment scope) can open an interactive shell inside a running container from the Containers page. The agent creates a Docker exec with a terminal attached, upgrades the connection to a raw two-way stream, and runs only the chosen shell: `sh`, `bash`, or an automatic choice that prefers bash and falls back to sh. Optionally the shell runs as another user, given as a name or number with an optional group; anything else is rejected before Docker is contacted. A container with no shell reports Docker's own explanation.

Treat a terminal as full control of the container, and often as root inside it. That is why it is a separate tier from managing containers, and why only operators and administrators can use it.

Limits and records:

- A terminal closes after 15 minutes without keystrokes, after 4 hours in total, when the browser tab or page is left, and when the shell exits. Output alone does not keep a session alive.
- One person can hold at most 8 terminals open at a time.
- Opening and closing a terminal are recorded in the [audit log](users-and-roles.md#audit-log) as `container.exec.open` and `container.exec.close`, with the shell, user, duration, byte counts, and why it ended. What you type and what appears is never recorded, so avoid typing secrets only if you do not trust the terminal's own history inside the container.
- A refused attempt, such as a viewer trying to open a terminal, is audited as denied.
- Paste size is bounded: a message can be up to 1 MiB and is delivered to the host in pieces of at most 64 KiB.

## Images, networks, and volumes

The **Images**, **Networks**, and **Volumes** pages list what is on a host, with the containers that use each item, and let operators and administrators pull, remove, and prune. Listing and inspecting need only read access; pulling, removing, and pruning need the `manage` tier.

What "used by" means: it is worked out from the host's container list, so a stopped container still counts. Docker will not remove an image, network, or volume that a container refers to, even a stopped one, and the pages show that reason instead of letting you try.

| Page | Shows | Can do |
|---|---|---|
| Images | Tags, size, age, and users; untagged "dangling" images are flagged | Pull by name, remove by ID, prune |
| Networks | Driver, scope, subnets, attached containers; built-in networks (`bridge`, `host`, `none`) are marked | Remove, prune |
| Volumes | Size when Docker reports it, whether it is anonymous, mount point, and users | Remove, prune |

**Prune always previews first.** The dialog lists exactly what would be removed and how much space it frees, computed the same way Docker decides: an image is unused when no container refers to it (by default only untagged ones are removed, with an option for tagged ones too); a network is unused when nothing is attached, and built-in networks are never removed; a volume is unused when no container mounts it (by default only anonymous ones, with an option for named volumes). Only then can you confirm. Between the preview and the confirmation the host's state can change, so the result reports what was actually removed.

**Volumes hold data.** Removing or pruning one deletes its contents permanently, and Vigara does not back volumes up. Removing a volume requires typing its name, and pruning volumes requires typing a confirmation such as `delete 3 volumes`. Images, networks, and the built-in networks need no typing because nothing is lost that cannot be recreated.

An image's details show its environment variable **names** only, not their values, because images sometimes carry defaults that are secrets. Image names accepted for a pull are checked on both the server and the agent; an image ID cannot be pulled. Pulls support the agent's configured registry credentials. Pulling, removing, and pruning are recorded in the [audit log](users-and-roles.md#audit-log) as `image.pull`, `image.remove`, `image.prune`, `network.remove`, `network.prune`, `volume.remove`, and `volume.prune`. A preview changes nothing and is not recorded.


## Private container registries

The agent resolves registry credentials from the Docker credential configuration of
the account running the agent (including Docker credential helpers). This applies
to manual image pulls and container recreation, Compose preview/deployment, tag
browsing and update checks. The Docker Engine receives credentials only on the
local image-create request for the image's registry. Anonymous pulls continue
to work when no credential exists.

For GHCR, authenticate using a GitHub classic personal access token with
`read:packages` access to the private package. Use `docker login ghcr.io -u YOUR_USER`
interactively as the **agent service account**, or use a supported credential
helper. Do not paste tokens into a Compose file, shell arguments, or Vigara logs.
Docker login uses a client-side store, not a daemon-wide credential.

If the service's home directory is inaccessible, provision a service-owned,
restricted Docker configuration directory and set `DOCKER_CONFIG` in the
agent's trusted service environment (not a stack environment). On a hardened
systemd installation a directory under the agent's state directory is a suitable
location. For example, ensure the directory is accessible to the service and
use the same directory when logging in and running the agent. Restart the agent
after changing its service environment. Do not weaken systemd sandboxing.
Prefer a credential helper compatible with unattended service use; without one
Docker stores credentials in reversible base64 format, so protect the files.

See [Docker login](https://docs.docker.com/reference/cli/docker/login/) and
[GitHub Container registry](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry).
Registry credentials are not returned through Vigara APIs or MCP; authenticated
pull errors are sanitized. An HTTP 401/403 means check the token and package
permissions for that registry. No registry settings or public exposure are
changed by this feature.

### Managed registry credentials (device-scoped)

On native Linux agents with the locally enabled Docker deploy tier and HTTPS
agent transport, the agent automatically provisions its own private registry
vault. GHCR and Docker Hub are permitted by default. No SSH, Docker login,
external credential helper or systemd environment edit is required for these
registries after upgrading the agent.

1. Open Vigara over HTTPS as an administrator: Settings → Container registries.
2. Select one or more online Docker devices.
3. Enter a full image reference (e.g. `ghcr.io/owner/package:tag`), the registry
   username and a least-privilege read-only token.
4. Verify & save. Each device verifies the exact image independently and stores
   the credential only on successful verification. The inventory lists device,
   registry, username, last verified image/time and access status, never tokens.
5. Test, rotate or remove through the same form. Removal deletes only the
   managed credential on a vault-enabled device; existing externally provisioned
   Docker credentials remain available as fallback.

The vault uses age-encrypted records and a local identity in the agent's
private state directory (0700 directory, 0600 files). A local read-only Docker
credential helper serves authorized registry lookups to the agent and its
Compose subprocesses. The original Docker config is not modified; its existing
credentials are used as fallback. The isolated agent Docker config is not a
copy of all CLI preferences or contexts. The vault protects credentials at rest
from other ordinary users, not from root, the agent account, or compromise of
the whole state directory (which includes the key). Protect state backups.

Explicit local policy remains authoritative: `VIGARA_MANAGED_REGISTRIES` can
override the default with comma-separated exact HTTPS registry hosts or an
empty value to disable managed registries. Custom registry hosts require local
approval. There are no wildcards. Other agent tiers/platforms retain the
existing opt-in and supported external credential helper requirements; their
external credential stores cannot be inventoried.

No credential is retained in the server database, logs, stack, browser
storage or exposed by MCP. The browser sends the token only when saving to
explicitly chosen online devices. Multi-device results are independent, not a
transaction; offline assignments and scheduled rotation are not supported.
No stack deployment or public endpoint is created by a registry operation.
