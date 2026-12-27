---
title: Published services for Hamara
---

Vigara can share launch links and observed container status with a dashboard. An installation starts with an empty catalog. Publishing a link writes metadata and an audit event in PostgreSQL. It leaves Git, saved drafts, deployment history and running containers unchanged.

## Publish a service

1. As an administrator, open **Stacks**, choose a stack and select **Published services**.
2. Choose **Add service** and select a Compose service from the saved stack. For Plex, enter a display name, a launch address such as `https://plex.example.com/web`, the icon slug `plex` and the category **Media**.
3. Check the preview. **Save privately** keeps the entry in Vigara. **Publish service** makes it visible to every active dashboard credential.
4. Use **Edit** to change the service key after a rename. To move the link to another stack, edit it from **Stacks → Published services**. Both operations retain the UUID. Several links can target one Compose service.

Use a browser-facing HTTP or HTTPS address with a simple path or hash route. Queries, percent escapes, embedded credentials, unresolved variables and token-like paths are rejected. Treat every field as shared information. Keep secrets, widget connection settings and dashboard layout in Hamara.

**Unpublish** removes a shortcut from the next successful sync, even if Git is unavailable. **Edit or restore** lets you publish it again. Vigara makes entries private before deleting the stack from Git. If Git fails or cannot confirm deletion, the entries stay private. Verify the stack before rebinding. If Git succeeds but database cleanup fails, retry deletion with device cleanup skipped. Review them under **Stacks → Published services** and use **Rebind** to attach one to a saved service. Recreating the stack alone leaves them private. Changes made directly to the Git remote do not synchronize publications.

## Review Homepage labels

Choose **Import from Homepage labels** from the stack panel or from the catalog to scan all saved stacks. Vigara reads the manifest's Compose files in order. It accepts mapping and list labels and combines them by key. It ignores comments, drafts and widget connection data. It never executes Compose or expands environment variables.

The preview maps `homepage.name`, `homepage.href`, `homepage.icon`, `homepage.description`, `homepage.group` and `homepage.widget.type`. Correct blank or flagged fields manually. Check the source when the scanner flags aliases, merges or other unsupported Compose features. Review each candidate before publishing.

A later scan matches the stack and Compose service to the existing import, even if its URL changed. You can compare fields and explicitly apply proposed values. Scanning leaves manual edits and visibility intact. Removing a label leaves the entry available for review.

## Connect the Hamara backend

Under **Stacks → Published services → Dashboard credentials**, enter an audience name and a lifetime of 1–365 days. Optionally enable **View in Vigara** for that audience. Issue the credential and copy it once into the backend's secret store. Vigara stores its hash. Rotation invalidates the previous token immediately and preserves the audience and link setting. Revocation disables the credential.

Use HTTPS and send the bearer token only from the backend. The sole scope is `services.read`. Each audience sees the entire published catalog. The token grants no stack, Docker, log, environment, deployment or MCP access.

```http
GET /api/v1/services HTTP/1.1
Host: vigara.example.com
Authorization: Bearer <service-credential>
```

See the [sample response](./examples/hamara-services.json) and the installation's `/openapi.json`. Key tile preferences by the Vigara connection and service UUID. When present, resolve `vigaraPath` against the configured browser-facing Vigara base URL. The link opens the normal stack page, which requires a signed-in administrator. Never append credentials.

| Result | Dashboard behavior |
| --- | --- |
| HTTP 200 with `complete: true` | Reconcile the full list, including removals. Keep layout preferences separately. |
| HTTP 401 or 403 | Clear access to protected catalog data. Check the backend credential. |
| Timeout, HTTP 5xx, invalid or incomplete response | Retain the previous catalog and mark status stale. Do not infer removals. |

## Runtime observations

On authorized reads, Vigara groups published entries by host. Each API process caches up to 256 host observations, shares concurrent reads and refreshes on demand after 30 seconds or on reconnect. Observations expire after 90 seconds. Vigara matches the agent, Compose project and service, using the last successful deployment for the host and project when available. Upgrade agents for one-off job exclusion and structured health. Older agents can omit these fields.

| State | Meaning |
| --- | --- |
| `host_offline` | The agent is disconnected. Keep the shortcut and pause integration polling. |
| `unknown` | Placement is unresolved, inventory is incomplete, failed or stale, or replicas are in an ambiguous state. |
| `missing` | A complete fresh inventory has no matching containers. |
| `stopped` | All replicas are stopped or exited. Pause widget polling. |
| `starting` | Replicas are starting or restarting with none ready. |
| `degraded` | A check is unhealthy or running replicas coexist with failed replicas. |
| `running` | All replicas are running with no pending or failing checks. HTTP reachability remains unverified. |

Health is reported separately as `healthy`, `unhealthy`, `starting` or `unknown`. Missing checks yield unknown health. The optional `observedAt` keeps the last complete inventory timestamp during collection failures. The normalized `reason` contains no raw agent errors.
