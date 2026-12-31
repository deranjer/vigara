---
title: "Android mobile client"
---

`apps/mobile` is a native Android (Kotlin, Jetpack Compose) client for a Vigara server. It is separate from the
[Android companion](android.md), which is an enrolled agent that uploads selected files. The mobile client is an
operator console: you sign in with a normal Vigara user and it calls the same `/api` as the web UI. Extended login requires a server with migration 24 and secure cookies.

## Features

| Area | Android workflows |
| --- | --- |
| Overview | Paginated inventory, alerts, CPU trends for the five busiest devices and unused Docker resources by host |
| Devices | Current metrics, charts, telemetry delivery, awake schedules, maintenance, agent updates, reinstall and device deletion |
| Enrollment | Installer downloads, managed backups, Docker and mounted file access on compatible agents |
| Monitors | TCP targets, TP-Link credentials and tests, Synology SNMP, MIB browsing and numeric OID tracking |
| Containers | Lifecycle, logs, stats, terminal, recreate, mount browsing and version-checked text edits |
| Docker | Images, networks, volumes, dry-run pruning, connection tests and registry credentials |
| Stacks | File drafts, environment secrets, imports, Git setup, history, revision loading, deployment plans, reconciliation, comparisons, tags, removal preview, publications and profile bindings |
| Image updates | Checks, tracking tags, ignored containers, global maintenance, stack policy exclusions and confirmed service updates |
| Alerts | Acknowledge, mute, notes, timeline, rule creation, editing and toggles |
| Delivery | Direct alerts, UnifiedPush, phone management, ntfy, Gotify, Discord, quiet hours and routing |
| Backups | Fleet policies, history, uncovered named volumes, recovery and snapshot downloads |
| Administration | Users, global roles, scheduled tasks, bundle retention, recent audit events and MCP instructions |

Advanced controls depend on the server role and host capabilities. Restricted accounts still lack the dedicated web Shared Resources screen and grant editor. Backup paths are entered as the agent sees them. Select an uncovered volume to prefill its mountpoint.

## Editor and terminals

The stack editor checks YAML syntax locally. Files with compose in the YAML filename also get top-level and service key suggestions and diagnostics from the web Compose schema. Server validation still applies. The changes view shows the region between the first and last changed lines per file.

Choose **Open interactive terminal** for the bundled xterm.js screen, or **Open line terminal** for a command field with dedicated control keys. Both use the existing terminal WebSocket. Leaving the screen closes the session. The interactive view only loads packaged assets and sends terminal input and resize events through a local bridge. To refresh the bundled assets after installing workspace dependencies, run `sh apps/mobile/app/src/main/assets/terminal/sync.sh`.

## Connecting

Enter the server address on the sign-in screen. HTTPS is strongly recommended; plain HTTP works for trusted LANs and the
app warns when it is used. If the server sets `VIGARA_COOKIE_SECURE=true` it only works over HTTPS. Certificates that
chain to a system or user-installed CA are accepted. The session cookie is encrypted with an Android Keystore key in app-private preferences, excluded
from Android backup and device transfer, and cleared on sign-out or when the server address changes. Ordinary sessions last 30 days. On HTTPS servers with `VIGARA_COOKIE_SECURE=true`, select **Stay signed in on this device** for automatic renewal during app use. Sign in again after 90 days of inactivity or one year. Revoke a lost phone in Settings → Account → Remembered devices on web or from the Account screen on another phone. The server rotates the renewal credential and 12-hour cookie together. A lost renewal response can require a fresh login. Use Show or Hide to check a password as you type. Passwords are masked again when the app goes into the background.

## Notifications

In **More > Notifications**, choose a delivery method and turn on notifications. Direct is the default for new setups.
Existing UnifiedPush registrations stay active. To switch, turn notifications off, choose the other method and turn them back on.

**Direct** keeps an authenticated WebSocket open to your server and shows an ongoing connection notification.
Use HTTPS and allow WebSocket upgrades through your reverse proxy. Keep your VPN connected if the server needs it.
If your session expires while monitoring in the background, reopen Vigara to renew it or sign in again. No Firebase account or separate app is required.

Deep sleep, Battery Saver and network changes can delay alerts. Open **Vigara app info** from the Notifications screen,
then look for **App battery usage > Allow background usage > Unrestricted**. This can use more battery and does not
guarantee immediate delivery. Reopen Vigara after a force-stop. When the connection returns, the server offers the
latest 100 unconfirmed messages per phone from the previous 24 hours. Use a second channel for time-sensitive alerts.

**UnifiedPush** uses a separate [distributor](https://unifiedpush.org/) such as ntfy and encrypts alerts for your phone.

Alerts arrive in three Android categories (Critical, Warnings, Cleared) whose
sound can be changed in Android settings, and tapping one opens Alerts. Signing out removes the phone. Which alerts are
sent, and quiet hours, are set by an administrator; see [Notification channels](notification-channels.md#vigara-app-android).

## Build

```sh
cd apps/mobile
./gradlew assembleDebug        # debug APK
./gradlew assembleRelease      # unsigned unless RELEASE_STORE_FILE etc. are set
```

Requires JDK 17+ and Android SDK platform 36. The toolchain (Gradle 9.3.1, AGP 9.1.1) mirrors Domitara.

## Releasing through the personal F-Droid repo

Releases are automatic. Every push to `main` runs *Mobile Android Release*, which uses semantic-release
(`.releaserc.json`) on **conventional commits scoped `mobile`**:

| Commit | Release |
| --- | --- |
| `fix(mobile): ...`, `perf(mobile): ...` | patch |
| `feat(mobile): ...` | minor |
| `feat(mobile)!: ...` (any type with `!`) | major |
| anything else (`docs(mobile):`, `chore(mobile):`, server commits, unscoped commits) | no release |

semantic-release reads every commit that reaches `main`, not only the merge commit. With squash merges the **PR title**
is the commit message, so title mobile PRs like `feat(mobile): add widget`. With merge commits the PR's own commit
messages count instead, and a PR needs at least one commit written this way; "Merge pull request #1" and plain
messages are ignored. A push to `main` that touches `apps/mobile/**`, `.releaserc.json` or the release workflow runs the
workflow; anything else (such as docs only) does not. A release creates the tag `android-vX.Y.Z` and a GitHub release, builds the signed APK in
the same workflow (versionCode = major*10000 + minor*100 + patch) and attaches `vigara-mobile-X.Y.Z.apk` with a
`.sha256` checksum. Before attaching, the workflow checks that the APK is signed with the keystore secret and reports
the expected package, versionName and versionCode, and logs the signing certificate fingerprint. `android-v1.0.0` was
tagged by the first run but has no APK (its build failed), so the first APK release is the next one. To rebuild an APK
for an existing tag, run the workflow manually and enter the tag.

The signing secrets are `ANDROID_KEYSTORE_BASE64`, `ANDROID_KEYSTORE_PASSWORD`, `ANDROID_KEY_ALIAS` and
`ANDROID_KEY_PASSWORD`. Keep this keystore forever: F-Droid clients refuse updates signed with a different key.

The `deranjer/fdroid` daily workflow (06:00 UTC, or run it manually) downloads the newest release with an APK and
regenerates the index. Metadata is `metadata/org.vigara.mobile.yml` there. In F-Droid, add
`https://deranjer.github.io/fdroid/repo` and install Vigara.
