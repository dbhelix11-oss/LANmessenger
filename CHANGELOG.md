# Changelog

## 2026-12-04 — Remote shred, strikes, machine grouping, send gating; GUI 0.1.18 (relay 0.1.16)

### Added
- **Admin Shred user / Shred profile** (signed `admin_shred`, queued on the relay, runs on the target's next connect, loud admin alert, pending indicator, cancel). After a shred the registration is revoked and the client stops reconnecting.
- **Failed-attempt strikes** on a claimed device id: warnings at 5, 10, 15 (`attempt_warn_step`), the third warning says it, and the 15th triggers an automatic full profile shred. Reset when the device becomes active/pending or ready.
- **Same-machine grouping** in the contact list (`┏ ┣ ┗` brackets): signed `machine` fact (hash of machine-id); ids remembered in `machines.json` so grouping survives admin lock and restart.
- File transfer: save dialog on Accept, open-containing-folder menu, Enter sends / Shift+Enter newline, scroll to bottom, stale offers can be declined.
- GUI 0.1.18: sending is switched off, with an explanation, when the open person is not in the relay directory (revoked, shredded, waiting); typed text is kept on "unknown peer".

### Not yet done
- None of the new screens (shred menus, brackets, send gating) has been seen on real hardware beyond the tests. Manifest seq 20 (GUI/CLI 0.1.18) is built but not signed.

## 2026-12-03 (later) — Attempt console, typing and read receipts, picture metadata stripping, version 0.1.6 (not yet released)

### Added
- **Refused-attempt record on the relay** (migration `0005_refused_attempts`): wrong household passphrase, client too
  old, unknown device ID, denied device, rate-limited connection, broken handshake. Each row keeps time, entrance
  (`lan` / `tunnel` / `direct`), source address, TLS hello hash, the device ID/name the caller claimed, and client
  kind/OS/version. 30 days or 5000 rows kept. Rate-limit rows are written at most once a minute per source. Through the
  onion tunnel the real source is invisible; only the entrance is recorded. Revoked-device attempts keep their own table
  and are merged into the same view.
- **`admin_attempts` frame** (signed, LAN only), `clientcore.Client.AdminAttempts`, live alert `refused_attempt` at the
  1st, 5th, 25th and 100th attempt from one source in 24 hours. GUI "Attempts" tab; `lanmsg-cli admin attempts`.
- **Typing indicators** with a household switch (`admin_set_typing`, config `disable_typing`, GUI check box in Relay
  settings, `lanmsg-cli admin typing on|off|show`). The setting reaches clients in `ready` and a new `settings_update`
  frame. Advisory only: typing is sealed end to end, so the relay cannot filter it.
- **Read receipts** (`StateRead`, inbound `StateSeen`): sent when a conversation is open and the window has focus
  (CLI watch counts as read). Batched in one frame (`msg_ids`). This device's own sending can be switched off, only
  inside admin mode (GUI Relay settings); everyone else's devices always send.
- **Delivery status in words**, in colour, under each sent message: queued, sent, delivered (red, not read yet), read
  (green). The check marks are gone.
- **Picture metadata stripping** (`internal/stripmeta`, standard library only): JPEG, PNG, WebP, GIF are copied without
  EXIF/XMP/IPTC/comments/thumbnails/trailing data, picture bytes unchanged; JPEG keeps only the EXIF Orientation flag.
  A damaged picture is refused. Other file types are sent as they are with a note ("may carry hidden metadata").
  The original is never touched. `lanmsg-cli sendfile -to NAME -file PATH`.
- **Transfer progress line** in the GUI: size, bytes done, speed, time left, and the metadata note.
- Needs a new relay binary on the router.

### Changed
- Admin-alert desktop notifications and pop-ups disappear after 30 seconds; a newer pop-up replaces an older one.
- File chunks are paced (one per 600 ms): the relay allows 20 frames per 10 s per device, so files over about 9 MB
  would have broken mid-transfer before.
- A late "delivered" never replaces "read".

### TODO added
- Metadata stripping for PDF, Office, audio/video, HEIC. Admin conversation tree (see TODO.md).

## 2026-12-03 — set-passphrase, admin key reset, Android 2.0.5 staged

### Added
- **`lanmsg-server set-passphrase [-config path] [-passphrase p]`**: replaces only the household passphrase verifier in an
  existing config (certificate, database and admin key untouched). Restart the relay afterwards; every enrolled device is
  then refused ("passphrase incorrect") until it is given the new passphrase. Tested on a throwaway config.

### Operations (not in the code)
- Lost admin passphrase: new admin key created, public half installed on the router relay, relay restarted; admin access
  confirmed. Old key kept as `~/.lanmsg-keys/admin.key.forgotten`; router backup `etc/server.toml.bak3`.
- Household passphrase changed on the router (hard cutover). Android phone re-registered keeping its history (same server,
  mode and port keeps the identity). Manifest seq 9 staged by the user: GUI 0.1.5, remote CLI 0.1.5, Android 2.0.5.

### TODO added
- Connection-attempt alert console (refused attempts, especially bad passphrase via the onion path).
- Android: messenger port belongs in the profile, not hardcoded.

## 2026-11-19 — Client kind/OS, admin session polish, CLI admin console, update-route hardening (not yet released)

### Added
- **Client kind, OS and CPU** are declared in the hello (`gui`, `cli`, `remote-cli`; unsigned, advisory), stored per
  connection (migration `0003_conn_client_kind`) and shown in Properties ("Client", "Operating sys"). Android does not
  send them yet.
- **GUI admin session polish:** the Admin button shows "Admin · unlocked m:ss" counting down to the 15-minute idle
  lock, the console shows the same, and while unlocked the roster adds "via <path> · <kind> <os>" (online) or
  "last seen … via <path>" (offline), refreshed every 30 s. Watching never restarts the idle clock.
- **`lanmsg-cli admin devices|stats|pending|show|approve|deny|remove|reauth`** (`-yes`, `-key`): passphrase prompt on the
  terminal, every action signed by the admin key, remove/reauth/deny ask you to type the device name with its
  fingerprint shown. Report formatting moved to `clientcore.FormatDeviceReport` (shared with the GUI).

- **Revoke registration** (admin; right-click, console "Revoke…", `lanmsg-cli admin revoke`): the device is dropped and hidden from
  everyone else, but its record is kept and shown greyed out ("(revoked)") in the admin's roster. New state `revoked`,
  frame `admin_revoke`, migration `0004_revocation`. Re-authorize (back to pending) restores it; **Delete from household**
  (the old Remove, now in the context menu too) forgets it entirely.
- **Return alerts:** a sign-in or enrolment with a revoked device's ID or signing key is refused, recorded and pushed to admin
  devices on the LAN (`admin_alert`; the GUI shows a notification and a dialog even while admin mode is locked). A **new** key
  is not refused, but if the connection resembles a revoked device's (at least two of: same TLS handshake shape, same
  program/OS/CPU, same LAN address) the admin is told it may be the same machine and which signals matched. Hints, not proof:
  every install of one build shares a TLS shape and client string. Properties shows revocation time, attempts and last match.
- A stored denied or revoked registration is no longer overwritten by a fresh enrol with the same key.

- **Admin setting: require approval for new devices.** New signed admin frame `admin_set_approval` (LAN-only like the rest;
  the signature binds "on"/"off"), shown in the admin console's new "Relay settings" tab and as
  `lanmsg-cli admin approval on|off|show`. The relay applies it at once and writes it to its config (`require_admin_approval`);
  if the file cannot be written the change is undone. `AdminOverview` returns the device list plus the setting.

- **Admin rename** (right-click "Rename… (admin)", console "Rename…", `lanmsg-cli admin rename NAME -as "New Name"`): the relay
  changes the display name it holds (1..64 printable characters, signature binds device and name), pushes a directory update
  to everyone, and tells the renamed device itself (`profile_update` live, and `display_name` in the `ready` frame for devices
  that were offline), which adopts and saves it (`EventSelfRenamed`). Old conversations relabel too: messages carry no names.
  Android 2.0.4 adopts it as well; GUI 0.1.4 and Android 2.0.3 ignore it. Per-recipient names (option C) are in TODO.md.
- **Your own name:** Settings shows "My display name" with a "Change… (admin)" button (admin key required), because the roster never lists you so the right-click menu cannot reach your own entry. The relay already allowed renaming any device including the admin's own.
- Version 0.1.5 (GUI, remote CLI), relay ready-frame field `display_name`.

### Changed
- Relay `/updates/*`: no directory listing of `/updates/artifacts/` (404), 60 requests per minute per source address.
  Deployed 2026-11-19; old builds moved to `/mnt/ssd/lanmsg/data/updates-old/` on the router.

## 2026-11-18 — Admin key, key-checking console, device Properties (not yet released)

### Added

- **Admin key** (`internal/crypto/adminkey.go`): an Ed25519 key sealed with an Argon2id-derived passphrase,
  kept in `~/.lanmsg-keys/admin.key` (override: `LANMSG_ADMIN_KEY`). `lanmsg-cli admin-keygen` creates it,
  `lanmsg-cli admin-pub` prints the public half, `lanmsg-server admin-key set|show` installs it in the relay
  config (`admin_key_pub`; restart the relay). With a key installed, every admin frame needs a fresh signature
  from it (`proto.AdminAuth`: timestamp within 2 min + one-time nonce); the per-device admin flag no longer
  grants anything. Without one the relay behaves as before.
- **Remove** and **force re-authorization** (`admin_remove`, `admin_reauth`): remove deletes the device and
  drops its session; re-auth sets it back to pending and drops its session.
- **Device report** (`admin_devices`): fingerprint, state, online, enrolled/approved times, declared facts
  with a change log, connection history, distinct paths and TLS hashes.
- **Recording from now on** (migration `0002_device_records`): per connection the relay stores the path
  (`lan`/`direct`/`tunnel`, by listener, since tunnelled clients all look like 127.0.0.1), a JA3-style TLS
  ClientHello hash (built from the fields Go exposes; not comparable to public JA3 lists), client version and
  heartbeat round-trip times. Clients send device-key-signed facts (version, OS, arch, sha256 of the running
  binary, optional model, time zone); field changes are logged. History is capped at 500 rows per device.
- **GUI**: an "Admin" button (shown when a key file exists) that asks for the key passphrase and auto-locks
  after 15 idle minutes; a console with Pending and "Devices & keys" tabs (fingerprint compare box, Properties,
  Force re-authorization, Remove); "Properties… (admin)" in the roster right-click menu.
- Tests: `TestAdminKeyConsole` (locked/wrong/right key, approve, facts, history, re-auth, remove),
  `TestAdminKeyRoundTrip`, replay cache, RTT stats, fact-change log.

- **LAN-only admin** (`adminPathOK`): every admin frame (including approve/deny/list) is refused unless the
  connection arrived on the `lan` path, even with a valid admin signature. A tunnelled client (Tor/AWS) or a
  public-address client can never administer. Consequence: approvals, removal and re-authorization need the
  home network. Tests: `TestAdminIsLANOnly`, `TestPathLabel`.

### Deliberately not built

- Real source address via the PROXY protocol, or anything that unmasks Tor clients.

### Known limits

- The relay cannot tell an SSH forward from a Tor circuit when both enter through the same tunnel.
- Device resume still proves only the household passphrase, not possession of the device key (see TODO.md).
- The Android app does not yet send a hardware model or show any admin UI.
- Not yet run against the live router relay, and GUI screens were compiled but not clicked through.

## 2026-11-17 (night) — GUI: update check + install, tray badge with focus, click fix, version 0.1.3

### Added

- **GUI update check** (`cmd/lanmsg/update.go`): after each (re)connect (at most every 10 min) and from
  Settings -> "Check for updates", the GUI reads the relay's signed update list, and offers a newer `lanmsg`
  build for its OS/CPU. On Linux/Windows "Install and restart" downloads, verifies the SHA-256, swaps the
  program file and re-execs; on macOS it only shows a notice (a signed .app cannot be patched in place).
  Proven end to end on Linux: 0.1.1 -> 0.1.2 swapped itself and restarted.
- `update.Fetcher.CheckManifest` — verifies like `FetchManifest` but accepts an equal sequence number and
  writes nothing, so a notice survives reconnects and a just-installed release reads "up to date";
  `RestoreSeq` records the sequence only on install. Tested (`TestCheckManifestAcceptsEqualSeqAndWritesNothing`).
- Tray badge now appears for any message that does not land in the open conversation of a focused window;
  focus comes from Fyne's own foreground/background callbacks (driven by the OS focus event on Windows,
  macOS, Linux). Windows and macOS paths untested here.

### Fixed

- Left-click on a roster row did nothing since the right-click wrapper (`rosterItem`) swallowed the click;
  it now implements `Tapped` and selects the row.

### Changed

- `internal/version.Version` is 0.1.3 (0.1.2 and 0.1.3 were each built, signed and staged on the relay for
  update testing; 0.1.3 staging was still waiting for its signature when the session closed).


## 2026-11-17 (evening) — lanmsg-cli clear; Android client gains delete-history and update check

### Added

- `lanmsg-cli clear -to NAME [-both]` — delete the local conversation with
  someone; `-both` also sends the sealed `clear_history` request. Used by the
  AndroidSSH interop test to prove the phone honours LANmessenger's request.

### Related (AndroidSSH repo)

- The Android messenger now reads the relay's signed update list, shows a
  download progress bar and installs via Android's installer, and implements
  delete-history both ways (wire-compatible `clear_history`). Android entries
  (`target androidssh, os android, arch any`) are published through the same
  `lanmsg-signrelease` manifest. Interop test against a real relay: 24 checks.

### Changed

- `cmd/lanmsg/FyneApp.toml` build number 10 (bumped by `fyne package`).


## 2026-11-17 (later) — GUI: delete history + re-enroll; self-update staged and proven; release key

### Added

- **Delete history** (GUI roster, right-click a person): "for me only" or
  "for me and <name>". "For both" sends a new end-to-end sealed message
  kind, `clear_history` (`proto.InnerClearHistory`, `ClearHistoryBody{UpTo}`);
  the peer's client deletes its own copy of messages up to that timestamp,
  immediately or at next connect. The relay is unchanged. Older clients
  (including the Android app today) ignore it. `clientcore.Client.ClearHistory`,
  `EventHistoryCleared`, `TestClearHistory`.
- **Re-enroll** (GUI Settings, red button): `clientcore.ResetConnection` forgets
  the relay address, pinned fingerprint, saved passphrase and enrollment and
  reopens the setup wizard; optional checkbox also deletes keys and history.
- `deploy/lanmsg-tunnel2.service` — second cloud tunnel instance (ports
  8444/9444) beside the original.
- `Fetcher.LastSeq` / `RestoreSeq` in `internal/update`.

### Changed

- **Release signing key is now real**: `internal/update.UpdatePubKey` holds the
  public half (private key lives offline, outside the repo). Self-update is
  therefore enabled in `lanmsg-cli` and `lanmsg-remote-cli`.
- Self-update (both CLIs): 3-minute budget (was 10 s / 30 s) so it survives
  Tor; a failed download restores the manifest sequence number so the next
  run retries the same release; `LANMSG_DEBUG=1` prints why a check failed.
- `internal/version.Version` is 0.1.1.
- GUI event pump takes its own context/client so it can be restarted after a
  re-enroll.

### Verified

- `go test -race ./internal/...` green. A remote CLI on the AWS host
  self-updated 0.1.0 -> 0.1.1 over Tor through the tunnel from a manifest
  served by the router relay (signed, seq 2).


## 2026-11-17 — relay moved onto the OpenWrt router (fresh identity) + second tunnel

### Added

- `deploy/lanmsg-tunnel2.service` — systemd unit for a second, independent
  `lanmsg-tunnel` instance on the cloud box (own binary name, config dir
  and local ports 8444/9444), so a new relay can be tunnelled without
  touching the existing one.

### Changed

- `deploy/lanmsg-server.init` — paths now `/mnt/ssd/lanmsg/...` (the drive
  that is actually mounted on the router) instead of `/mnt/lanmsg`.

### Deployed (not in the repo)

- Router (OpenWrt 25.12.5, ipq40xx, ARMv7): relay binary, procd service,
  fresh TLS identity and roster; Tor installed with `apk add tor` (client
  SOCKS only). OpenWrt 25.12 uses `apk`, not `opkg`.
- Cloud box: Tor hidden-service entry #2 forwarding 8443/9443 to
  127.0.0.1:8444/9444; `lanmsg-tunnel2` running beside the old tunnel.
- Router dials the new tunnel over Tor and authenticates. The Pi relay and
  old tunnel are untouched as rollback. Clients must re-enroll
  (new fingerprint).

## 2026-09-29 — deploy: procd init script for an OpenWRT router deployment

### Added

- `deploy/lanmsg-server.init` — procd equivalent of `deploy/lanmsg-server.service`,
  for running the relay directly on an OpenWRT router instead of a
  Raspberry Pi/systemd host. Part of an in-progress migration (see
  `DEVLOG.md` 2026-09-29) that keeps the AWS Tor-tunnel box unchanged and
  moves only the resident relay + its tunnel-dialing role onto the router.

## 2026-09-22 — desktop client: fix blank window on taskbar restore; visible build version

### Added

- The desktop client's window title and main toolbar now show a build
  identifier (release version plus a 7-char git commit hash, e.g.
  `v0.1.0 (77d0884)`, `-dirty` suffixed if built from an uncommitted tree) —
  for confirming at a glance that a running instance is actually the build
  you think it is. Needs no build-script changes: Go embeds this
  automatically for any build made from a git checkout.

### Fixed

- Restoring the desktop client from the taskbar (a single click, as opposed
  to using the tray menu's "Show" item) left the window showing only its
  frame with no rendered content — transparent, showing whatever was behind
  it. Root cause: minimizing calls Fyne's `Window.Hide()`, which marks
  Fyne's *own* internal visibility state hidden, not just the OS window; a
  taskbar click restores the window by sending `_NET_ACTIVE_WINDOW` straight
  to the window manager, remapping the X11 window directly with no call into
  Fyne's API at all — so the frame becomes visible but Fyne's render loop,
  still believing itself hidden, never resumes drawing into it. Two earlier
  attempts at a fix (forcing `Content().Refresh()`, then a window-resize
  nudge) both missed this, since the problem was never "needs a repaint."
  Fixed by explicitly calling `Show()` (matching the tray menu's own working
  path) whenever the window is detected coming back while still marked
  hidden. Reproduced and verified with a scripted `xdotool`/`wmctrl`
  minimize-then-taskbar-restore loop against a real enrolled client, not
  just by inspection — full details, including two dead-end fix attempts,
  in `DEVLOG.md`.

## 2026-09-21 — client auto-update system; desktop tray/notification polish

### Added

- **Client auto-update.** Two independent mechanisms:
  - A protocol compatibility gate on the `ready` frame
    (`ServerVersion`/`MinClientVersion`): a client below the relay's
    configured minimum (`min_client_version` in `server.toml`, no floor by
    default) is rejected at `Hello` time and stops reconnecting; anything
    else gets a soft "update available" notice (GUI status line, CLI
    stderr).
  - A signed, per-artifact self-update manifest. New `internal/update`
    package (manifest fetch, Ed25519 signature verification, `seq`
    anti-rollback check, SHA-256-verified download, atomic swap, and
    re-exec for long-lived processes) that `lanmsg-cli` and
    `lanmsg-remote-cli` check on every connect and update themselves from —
    the desktop GUI only ever shows the notice, it never self-swaps. New
    admin-only `cmd/lanmsg-signrelease` tool (never built by CI or shipped
    anywhere) generates the release keypair and signs manifests, always
    re-deriving artifact hashes from the actual bytes on disk. The relay
    (`internal/servercore/updates.go`) only ever distributes whatever's
    placed in its `updates/` directory — it never builds or signs anything.
  - New `internal/version` package as the single source of truth for the
    build version, replacing a write-only constant.
  - New `scripts/pi-release.sh` cross-compiles `lanmsg-cli`,
    `lanmsg-remote-cli`, and `lanmsg-server` for every supported
    platform locally (no CI needed for routine releases); a new `gui-build`
    job in `.github/ci.yml.example` (tag-triggered) covers the one binary
    that can't be cross-compiled from the Pi. Signing always happens on a
    third machine, separate from both — see `docs/SETUP.md`'s new
    "Updates" section and `docs/DESIGN.md` §12.2 for the full design and
    release workflow.
- **Desktop client: unread tray badge.** The tray icon gets a red-dot badge
  (computed at runtime from the existing app icon) when a message arrives
  while the window is hidden to the tray; clears when the window is shown
  again.
- **Desktop client (Linux): notifications persist until clicked** when the
  session's notification server supports it (detected via
  `GetCapabilities`), instead of a fixed 6-second expiry — clicking one
  brings the window to front and clears the unread badge. Falls back to the
  old fixed timeout on notification servers that can't tell us about a
  click.
- `docs/DEPLOY-TO-PI.html` — a step-by-step tutorial for building a new
  relay version, installing it on the Pi in place, and independently
  verifying its TLS certificate fingerprint from a third computer before
  trusting it.
- `docs/MACOS-NOTIFICATIONS.md` — troubleshooting checklist for the known
  macOS signed-`.app` notification-permission requirement.

### Fixed

- `internal/clientcore`: the client handshake only expected an
  `auth_challenge` frame immediately after `hello`; an `error` frame
  arriving there instead (as the new `client_too_old` rejection does) was
  silently mangled into a generic error instead of a `*RelayError`, so the
  hard-stop path could never actually be detected. Found by the new
  version-gate integration test.
- `internal/update`: `DownloadAndVerify`'s cleanup of a failed download used
  a named return value from inside a `defer`, which had already been
  overwritten to `""` by the failing `return` statement — the temp file was
  never actually deleted. Found by its own test.
- Desktop client (Linux): restoring the main window through a path other
  than the tray's own "Show" item (e.g. a native window-manager restore)
  could leave just the window frame on screen with no repainted content,
  since the X11 property watcher only ever reacted to the window becoming
  minimized, never to it becoming un-minimized. Now forces a repaint on
  either transition.

## 2026-09-20 — desktop client: start-minimized flag, tray-watcher shutdown fix

### Added

- `lanmsg -start-minimized` starts the desktop client hidden in the system
  tray instead of opening the main window — for launching on login without
  the roster popping up every time. No-op (window shows as normal) if the
  desktop has no system tray.

### Fixed

- `cmd/lanmsg/traywatch_linux.go`: the X11 tray-watcher connection could be
  closed twice on shutdown (once by its own deferred close, once by the
  goroutine watching for app-context cancellation), and the underlying
  `xgb` library panics on a second `Close()`. Found while setting up
  autostart, which made a clean exit-on-logout a routine path instead of a
  rare one. Now guarded with `sync.Once`.

### Docs

- `docs/SETUP.md`: a new "Starting automatically" section under the client
  setup steps — installing the desktop client per-user under `~/.local`
  (no `sudo`), adding it to the application menu and/or Desktop, and
  autostarting it via the XDG autostart spec (`~/.config/autostart/`) with
  `-start-minimized`.

## 2026-09-20 — docs: README build commands for lanmsg-remote-cli on Android

### Changed

- `README.md`'s Building section now includes the `GOOS=android
  GOARCH=arm64` cross-compile command for `lanmsg-remote-cli`, plus the
  on-device alternative (`pkg install golang` under Termux, no GOOS/GOARCH
  needed). Previously this was documented only in `docs/SETUP.md`.

## 2026-09-20 — lanmsg-remote-cli: add a `watch` command

### Added

- `lanmsg-remote-cli watch` — stays connected and prints incoming messages,
  presence, and connection-state changes as they arrive, same idea as
  `lanmsg-cli watch`. Previously the remote CLI was send-only: replies still
  arrived and were safely acknowledged and stored locally, but nothing ever
  displayed them.

## 2026-09-20 — fix: sending right after connecting could miss the roster

### Fixed

- `lanmsg-cli send` and `lanmsg-remote-cli send` could fail with "no peer
  matching ..." for a genuinely valid recipient. The relay sends the
  directory snapshot (the roster's actual contents) as a separate frame
  right after `ready`; a fresh connection could report ready a moment
  before that snapshot was processed, so an immediate roster lookup could
  race against a still-empty roster. Far more likely over Tor, whose
  latency is higher and more variable than a LAN connection. Both commands
  now retry the lookup for a few seconds instead of checking once. Found
  during the first live deployment.

## 2026-09-20 — fix: lanmsg-remote-cli's default config dir collided with the GUI's

### Fixed

- `lanmsg-remote-cli` defaulted to the same config directory as the GUI
  (`lanmsg`) and `lanmsg-cli`. Running `enroll` here with no `-config` flag
  silently overwrote a LAN client's `config.json` with `socks_proxy` set,
  breaking its LAN connection (Tor refuses to proxy to private-use
  addresses — surfaced as "general SOCKS server failure"). Found during the
  first live deployment. Now defaults to its own sibling directory
  (`lanmessenger-remote`) so it can never collide.

## 2026-09-20 — reach the relay from outside the LAN (Tor-tunneled cloud relay)

### Added

- **Cloud tunnel** (`cmd/lanmsg-tunnel`, `internal/tunnel`): a small, stateless
  byte-forwarder deployed on a cloud VM, reachable only via a Tor hidden
  service — no inbound port on the home network or the cloud box. The relay
  dials out through its own local Tor SOCKS proxy, authenticates with a
  shared secret (Argon2id + HMAC, the same construction as the household
  passphrase), and the resulting connection is multiplexed
  (`github.com/hashicorp/yamux`) so many remote clients can be relayed
  concurrently. TLS for the app protocol still terminates only at the relay.
- **Rate limiting** (`internal/ratelimit`): a sliding-window limiter bounding
  connection attempts (per source IP) and inbound frames (per device), wired
  into the relay's existing LAN listener and the new cloud tunnel.
- `cmd/lanmsg-remote-cli`: a minimal, one-shot terminal client for sending a
  message through the cloud tunnel — no roster, no presence, no daemon.
  Reuses `internal/clientcore` end to end, with one added optional setting
  (a local SOCKS5 proxy) to route through Tor. Cross-compiles for
  `android/arm64` and runs under Termux.
- `internal/clientcore`: optional `SOCKSProxy` config field and a
  SOCKS5-aware certificate-fingerprint probe
  (`FingerprintOfPresentedCertVia`), used only by remote/Tor clients —
  existing LAN clients are unaffected.
- `internal/servercore`: optional `[tunnel]` config block; when present the
  relay also dials out to the cloud tunnel alongside its normal LAN
  listener.
- `deploy/lanmsg-tunnel.service` — systemd unit for the cloud tunnel,
  sandboxed tighter than the relay's own unit since it holds no database or
  queue.
- `docs/DESIGN.md` §13, `docs/NETWORK.md` ("Case D"), `docs/SETUP.md` §5 —
  design, topology, and a full deployment walkthrough (Tor setup on both
  ends, the cloud box, and Android/Termux).
- `DEVLOG.md` — a new narrative dev notebook alongside this changelog.

### Fixed

- A rate limiter keyed by the full `ip:port` remote address defeats itself,
  since every new connection gets a fresh ephemeral port; now keyed by IP
  only.

## 2026-08-31 — desktop client: minimize-to-tray, notification fix

### Fixed

- **Minimize now hides to the system tray** like the close button already did.
  Fyne has no minimize hook, so on X11 (`cmd/lanmsg/traywatch_linux.go`) a
  second read-only X connection watches this window's `WM_STATE` /
  `_NET_WM_STATE` and calls `Hide()` when the WM iconifies it. Best-effort: no X
  display / no tray / window-not-found leaves minimize unchanged. macOS/Windows
  keep native minimize for now. New dep: `github.com/BurntSushi/xgb` (pure Go).
- **Linux desktop notifications now expire.** Fyne 2.8 sends the freedesktop
  `Notify` call with `expire_timeout = 0` ("never expire"); minimal X11
  notifiers then leave popups stuck on screen with no close button.
  `cmd/lanmsg/notify_linux.go` issues the D-Bus call directly with a 6 s
  timeout and falls back to Fyne if the session bus is unreachable.
  `github.com/godbus/dbus/v5` promoted from indirect to direct.

### Changed

- `docs/SETUP.md` — macOS packaging section now covers signing the `.app` and
  the notification-permission requirement (a bare `go build` binary shows no
  notifications on macOS).
- `docs/DESIGN.md` §7 — new "Window, tray, and notifications" note; §12.2
  reworked so binary-delta ("bit comparison") updates are a designed-in but
  separate, opt-in module (`internal/updatedelta` behind a `Patcher` interface)
  that never changes the signed-manifest trust model.

## 2026-08-31 — docs, packaging, v2 design

No code changes; documentation, packaging assets, and the deployment unit.

### Added

- `docs/INSTALL.html` — a standalone, offline installation guide covering
  installing Go on macOS / Linux / Raspberry Pi OS / Windows, cross-compiling the
  relay for a Pi, the full systemd walkthrough, building and packaging the
  desktop client, first-run enrollment, contact verification, and a
  troubleshooting section (`203/EXEC`, `go`/`fyne` not found, fingerprint
  mismatch, cross-subnet reachability).
- `cmd/lanmsg/icon.png` — 512×512 application icon (metadata-stripped).
- `cmd/lanmsg/FyneApp.toml` — app metadata so `fyne package` needs no flags.
- `docs/DESIGN.md` §12 — design for two v2 features: **paging** (high-priority
  attention alerts as new end-to-end `Inner` payloads; per-OS always-on-top
  shim; abuse controls) and a **signed client-update system** (CI builds, relay
  distributes, client verifies an offline-signed manifest; protocol
  version-negotiation gate first; no binary diffing; mobile updates via the app
  stores).

### Changed

- `docs/SETUP.md` — restructured into a linear relay walkthrough (get the binary
  → `setup` → systemd) with a symptom/cause/fix troubleshooting table; the
  packaging section now states that each OS bundle is built on that OS and shows
  the `fyne-cross` path for Windows-from-Linux.
- `deploy/lanmsg-server.service` — header comment points at `docs/SETUP.md`;
  `ReadWritePaths` now includes `/etc/lanmsg` so the first-device-becomes-admin
  config write succeeds under `ProtectSystem=strict`.
- `README.md` — v2 list now mentions paging and the client-update system.
- `.gitignore` — ignore `fyne package` output (`*.tar.xz`, `*.app`).

## 2026-08-29 — initial v1

First complete version of lanmessenger: an end-to-end-encrypted messenger for a
home network.

### Added

- **Wire protocol** (`internal/proto`): versioned JSON envelopes over a TLS
  WebSocket; frames for enrollment, directory, presence, message relay, acks,
  and admin actions; end-to-end `Inner` payloads (text, file offer/chunk,
  receipts).
- **Crypto** (`internal/crypto`): per-device Ed25519 (signing) + X25519
  (`nacl/box`) identities stored `0600`; `Seal`/`Open` authenticated encryption;
  human-readable key fingerprints; household-passphrase challenge/response
  (Argon2id + HMAC, constant-time verify); Ed25519 signatures for admin actions.
- **Relay server** (`cmd/lanmsg-server`, `internal/servercore`): self-signed TLS
  with a printed fingerprint; enrollment with optional admin approval (first
  device becomes admin); device directory; presence fan-out; end-to-end-blind
  message relay; SQLite offline queue with retention and per-recipient caps;
  `setup` / `run` / `fingerprint` subcommands; systemd unit, Dockerfile and
  docker-compose in `deploy/`.
- **Client engine** (`internal/clientcore`): auto-reconnecting connection with
  exponential backoff; enrollment (immediate and pending-approval); TLS
  certificate pinning (trust on first use); local SQLite history, roster and
  outbox; text messaging; outbox flush of messages composed offline; chunked
  file transfer with whole-file SHA-256 verification; presence including
  do-not-disturb; a UI-agnostic event stream; admin approve/deny.
- **Desktop client** (`cmd/lanmsg`, Fyne): first-run wizard with certificate
  fingerprint confirmation; roster with presence; 1:1 chat; file send via file
  dialog; system-tray status switcher; desktop notifications (muted under DND);
  peer fingerprint verification; admin panel for pending devices.
- **Terminal client** (`cmd/lanmsg-cli`): `enroll`, `roster`, `send`, `status`,
  `watch`.
- **Docs**: `docs/DESIGN.md` (architecture and rationale, with primers on Go and
  on cryptography), `docs/SETUP.md`, `docs/NETWORK.md`.
- CI workflow: gofmt check, `go vet`, `go test -race`, and a cross-compile matrix
  for the relay and engine.

### Known limitations (targeted for v2)

- No forward secrecy (each device has one long-lived box key).
- Identity is per-device, not per-person-across-devices.
- No group rooms.
- No local web front-end or mobile apps yet.
- The relay can see metadata (who talks to whom, when, message sizes) though not
  contents.
