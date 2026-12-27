# Vigara mobile parity plan

This source review compares the current [web routes](../web/src/route.ts) and [web components](../web/src/) with the [Android operator navigation](app/src/main/java/org/vigara/mobile/ui/AppRoot.kt) and [Compose screens](app/src/main/java/org/vigara/mobile/ui/screens/). It excludes the Android backup agent. The review covers reachable workflows, without a live server or device walkthrough.

## Delivery order

Each row is a separately testable slice. Start with access because every new screen needs the correct permissions. Develop login persistence independently. Reuse existing API contracts for parity and check older servers for unsupported features before exposing controls.

| Priority and area | Mobile today | Work to add and verify |
| --- | --- | --- |
| 1. Restricted accounts | The normal tabs use global roles and Docker tiers. Web routes restricted users to Shared Resources. | Mirror shared-resources.tsx using the filtered /api/containers response. Show stats and only explicitly granted logs, restart, recreate and pull/recreate. Check every row before group actions. Add the restricted role and grant editor to More → Administration. Verify an empty grant set, mixed permissions, direct navigation, push entry and revocation. |
| 2. Fleet overview | Device, container, incident and update summaries. Overview and device lookup request only the first 100 devices. | Page inventory in Overview.kt and Devices.kt. Add web CPU trends, unused Docker resources and links to the filtered lists. Verify totals and opening device 101, including from an incident. |
| 2. Incident response | Acknowledge, mute, notes, create and disable rules. Schedule and maintenance are read-only. | Add the alert timeline, rule editing and re-enabling, maintenance creation/cancellation and awake schedule editing. Use alerts.tsx and device-panels.tsx as references. Verify time zones, overlapping windows, and that a saved rule is reflected on web. |
| 2. Notifications | Registers and tests this phone via UnifiedPush. | Add server channel checks, creation, editing, tests and removal, delivery settings, quiet hours and phone management from notification-settings.tsx. Verify a test reaches the selected destination and failed saves preserve edits. |
| 3. Image updates | Overview and Check all, plus manual container recreation. | Add per-container tracking, stack update policy and image selection, and global settings from image-updates.tsx. Show the target host, tag and affected services before applying. Verify a failed check cannot be mistaken for a successful update. |
| 3. Stack operations | Create, import, edit, save drafts, reveal/replace encrypted environment, review a plan, deploy, inspect history and reconcile. | Add deployed vs saved vs draft diffs, revision restore to draft, image tags, selective refresh, runtime links and failure details. Then add profiles, placement bindings, and deletion with preview and explicit cleanup choices. Test stale drafts, failed plans and cancelled deletion. |
| 3. Published services | No publication controls. The web implementation is in the current working tree. | Once the API ships, add service publication, status, links and removal using published-services.tsx. Check behavior on a server without publications. |
| 3. Containers and storage | Lifecycle actions, logs, stats, shell, image pull, resource removal and prune preview. | Add host ping, mounted file and volume browsing, text editing where allowed, and registry settings. Follow mount-files.tsx and registry-settings.tsx. Start read-only. Verify denied paths, stale writes and read-only hosts. |
| 4. Backups | Per-device managed settings, recent jobs, recovery, snapshot browse and download. Paths are typed. | Add a fleet Backups destination, policy history, uncovered volumes and path pickers from backups.tsx and backup-config.tsx. Reuse the device editor. Verify a newly covered volume disappears from the uncovered list. |
| 4. Device operations | Enrollment ZIP, host metrics, history charts and device shell. | Add enrollment options for backups and mounted files, reinstall, agent updates, delivery diagnostics and confirmed device deletion. Add trend summaries, network monitoring, TP-Link testing and Synology status, MIB browsing and OID tracking. Test offline agents and devices without those capabilities. |
| 4. Administration | User creation and role changes, task toggles and manual runs, Git setup, MCP status and connected apps. | Add audit history, advanced scheduled task settings, agent release management and MCP deployment instructions. Check viewer, operator and admin visibility against web. |
| 5. Editor and terminal | Plain text Compose editor and line-oriented terminal. | Prioritize validation diagnostics and touch-friendly navigation. Evaluate a full terminal emulator separately with resize, escape sequences and full-screen CLI tests. |

For each slice, add API fixture tests for success, forbidden and unsupported responses, then exercise the screen on a phone-sized emulator. Check server authorization independently of button visibility. Confirm mutations in web after refresh. Keep existing drafts on recoverable errors and require confirmation for destructive operations.

## Long-lived login options

[The API](../api/internal/auth/service.go) issues a fixed 30-day session at setup and login. [Password changes](../api/internal/auth/password_change.go) issue a replacement. [VigaraApi](app/src/main/java/org/vigara/mobile/data/Api.kt) persists cookies in private preferences and AppRoot checks /api/auth/me on startup. A network failure currently shows login too. Add Retry and Change server for transient failures, preserving the session until authentication is actually rejected.

The durations below are proposals. Keep ordinary web sessions at 30 days. Offer extended login explicitly on HTTPS with server-controlled limits.

| Choice | When a password is needed again | Trade-off |
| --- | --- | --- |
| Fixed 180-day cookie | Six months after sign-in | Least work. A copied cookie can work for the remaining term unless revoked. |
| Rolling cookie | After 90 days idle or one year total | Moderate work. Renew both database expiry and cookie on foreground use near expiry. A copied cookie can also renew. |
| Rotating device credential (recommended) | After 90 days idle or one year total, or earlier on revocation | More work. A short session cookie limits exposure from a leaked cookie. Each phone can be revoked separately and reuse of a spent renewal credential can be detected. |

### Recommended implementation

1. Add an opt-in device login flow to the API. Store a hash of the random renewal credential, user, device label, rotation family, last use, absolute expiry and revocation state. Issue a short session cookie, for example 12 hours. Rotate the renewal credential atomically and revoke the family and related sessions on detected reuse. Enforce expiry on the server. See [OWASP session guidance](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html) and [RFC 9700 rotation guidance](https://www.rfc-editor.org/rfc/rfc9700.html#section-4.14).
2. Add “Stay signed in on this device” with the actual limits. Encrypt stored credentials with an [Android Keystore](https://developer.android.com/privacy-and-security/keystore) key. Never store the password. Bind credentials to the exact server origin. Keep the renewal credential out of WebView, logs and backups.
3. Serialize renewal across startup, polling, downloads and socket reconnects. Refresh before expiry and retry safe reads once. Never silently replay a deployment or other mutation. Count foreground use for idle expiry so background traffic cannot keep an abandoned phone signed in.
4. Add device listing and remote sign-out to account settings. Revoke on logout, password change, role or grant change and account removal. Clear local credentials and WebView cookies on logout or server switch. Explain if offline logout could only clear this phone.
5. Test process death, reboot, offline startup, concurrent expiry, a lost renewal response, token reuse, clock boundaries, key loss and remote revocation. Verify the original 30-day web flow and fallback on older servers.

### Password visibility acceptance checks

On login, first-user setup, password change, user creation and existing backup repository setup, verify masking by default, independent Show/Hide controls, unchanged input and masking after backgrounding or clearing. Test with TalkBack and a narrow screen. Visibility applies only to text being entered.
