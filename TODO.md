# TODO

## Measurement report for delta updates (do before designing anything)
Compare two real builds with tools already installed (no new tools without consent):
- Build `lanmsg-server` for `linux/arm` at 0.1.2 and 0.1.3 into a scratch dir; also the GUI.
- Report: file size, ELF section sizes, Go build ID, count of differing bytes (`cmp -l`),
  xz and zstd compressed sizes, and `zstd --patch-from` delta size.
- Decide from the numbers whether deltas are worth it.

## Next steps for the update system (after the report)
1. Delta computed on the build host and listed in the signed manifest
   (`deltas`: base sha256, patch sha256, size). The router only serves static files.
2. Client applies the patch to its own running binary, verifies the result against the
   signed full-file sha256, and falls back to the full download on any failure.
3. The router never holds the release key and never decides what is trusted.

## Needs a relay (central server) change, so a coordinated relay + client release (added 2026-11-19)
- **Resume proves the device key.** Today a resuming device proves only the household passphrase; add a relay-issued
  challenge signed by the device key. Old clients would stop connecting, so ship relay and clients together.
- **Layer 5: per-connection admin challenge.** The admin key signs a relay-issued challenge (bound to the TLS session)
  instead of a timestamp. Replaces the replay cache for admin frames.
- **Tunnel entrance label.** Second public port on the AWS tunnel hub (e.g. 8445 = `ssh-forward`, 8444 = `direct-cli`),
  label carried in the stream preamble to the relay, stored as `tunnel/<label>` in the path. Needs the AWS hub
  redeployed and the Android profile pointed at the new port. THEN show the label in Properties and the roster line.
  (A label separates entrances, not individual SSH users; per-user ports would be needed for that.)
- Android: send client kind/OS/arch in its hello and the model in signed facts (AndroidSSH project).

## Revoke / return alerts: follow-ups (2026-11-19)
- Fingerprint comparison cannot use the signed facts (build hash, model) of a NEW pending registration: facts are sent only
  after the device is ready. Consider sending them while pending too, so a lookalike can be compared by build hash.
- A client refused as "forbidden" (revoked) stops retrying until restarted; after Re-authorize + approve the person must
  restart their app. Consider a slow retry (e.g. every 10 minutes) for that case.
- If `require_admin_approval` is off in the router's config, a lookalike with a new key becomes active at once (only the
  alert fires). Check `/mnt/ssd/lanmsg/etc/server.toml` before relying on this.

## Connection-attempt alert console (raised by the user 2026-12-03)
Wanted: the admin is told about EVERY connection attempt that is refused, for any reason, especially a wrong
household passphrase, and above all attempts that arrive through the onion (Tor hidden-service) address. Applies to the
outside (tunnel/onion) path first, the LAN path as well.
- Today the relay only logs it (`conn.go:291`, "bad passphrase") and sends the client an error; nothing is recorded in the
  database or shown to the admin. Other refusals (client too old, revoked device, unknown device, rate limit, bad admin
  signature) need the same treatment.
- Record each refused attempt: time, path label (lan / tunnel), reason, TLS hello hash, claimed device ID and name if any,
  and a running count per path. Surface it in the admin GUI as a console with a live alert (badge/notification) and a
  history, plus `lanmsg-cli admin attempts`. Repeated failures from one entrance should escalate.
- Limit to know about: through Tor/tunnel the relay sees only the tunnel's address, not the real source (the PROXY
  protocol idea stays OUT, and nothing tries to unmask Tor). So an onion alert can say "N bad-passphrase attempts via the
  tunnel in 10 minutes", not who. The per-entrance tunnel label (above) would at least separate entrances.
- Needs a relay change (new table/migration), an admin frame to read it, and a GUI/CLI view; clients need no change.
- Consider throttling/lockout after repeated bad passphrases (separate decision, not assumed).

## Metadata stripping beyond images (raised by the user 2026-12-03, deferred)
The file-transfer work strips metadata losslessly from JPEG, PNG, WebP and GIF using only the standard library.
Not covered: PDF (author, producer, XMP), Office documents (author, revision history), audio/video tags and embedded
GPS, HEIC/HEIF. Those need a PDF/media library or an external tool such as exiftool, which needs the user's
explicit consent (no automatic tool acquisition). Until then the sender sees "may carry metadata, sent as is".

## Admin mode: collapsible conversation tree under each user (raised by the user 2026-12-03)
Wanted: in admin mode, under each user's name a collapsible tree (click to expand/collapse) listing all the
conversations that person has had with anyone else registered on the messenger.
- What is possible today: messages are end-to-end encrypted (sealed with the recipient's key inside the `Inner`), so the
  relay can see who sent to whom and when, never what was said. It also keeps no history: it only holds a message while
  the recipient is offline, then deletes it. So the tree can show partners, counts and first/last time only if the relay
  starts recording that metadata (a new table per sender/recipient pair, no content), which is a privacy decision to make
  explicitly (retention, whether users are told).
- Showing message CONTENT to the admin is not possible without breaking end-to-end encryption (e.g. key escrow or
  copying every message to the admin's key). Not assumed; needs a separate, explicit decision by the user.
- Needs: relay migration + recording in `handleMsg`, an admin frame (signed, LAN only) to read it, and a GUI tree widget
  in Devices & keys (plus `lanmsg-cli admin show` lines).

## Several people on one device, grouped (raised by the user 2026-12-03)
Wanted: a messenger menu item "Add a new user" so more than one name can be registered on the same device, with a clear
indicator (for example grouping the names under one heading) that they are the same device.
- Today the relay's identity is the device's signing key: one key = one name. Two names on one device therefore need
  either (a) one extra key pair per extra name, each enrolled separately, with the app holding several identities and a
  way to switch between them, or (b) one device key with several display names ("profiles") registered under it.
- Grouping needs the relay to know which registrations belong together. Cleanest is (b): the relay keeps one device and a
  list of names, and the roster draws them as a group. (a) would need a signed statement from each extra key naming the
  main device so nobody can claim to be someone else's second user.
- Open questions for the user: who may add a name (anyone, or only after admin approval), whether a message to a name
  is readable by every name on that device (shared key under (b), separate under (a)), and how read receipts and typing
  show per name. Needs a design discussion before any code.

## Android: messenger port belongs in the profile, not hardcoded (raised by the user 2026-12-03)
Today `8443` is baked into the AndroidSSH app (`MsgConfig.java` defaults `relayPort`/`directPort`, `MsgConfig.decode`
fallbacks, and the initial value in `MessengerSetupDialog.java`), and the setup dialog shows a Port field every time.
Wanted: ask for the messenger port ONCE, as an extra question when the SSH/tunnel profile is created (a profile
attribute, stored with the profile), and then do not show it in the messenger setup again unless the person opens an
advanced/edit view. No default number compiled into the app. Direct (home Wi-Fi) mode needs its own stored port, asked once.
Careful: `MessengerService.beginSetup` treats a different port as a different server (fresh identity, history wiped), so
moving the port into the profile must keep the saved value for existing installs (migrate from `relayPort`), or a
passphrase re-setup like the one on 2026-12-03 would silently create a new device. Work happens in the AndroidSSH repo.

## Other open items
- Sign and stage GUI 0.1.3 (`lanmsg-signrelease sign ... -out-dir dist/signed6`).
- Stray untracked files: `New file`, `QUICKREF.md`, `capture_names.json`.
- Device resume does not prove possession of the device key (passphrase only); consider a signed challenge.

## Discussion: relay admin console / web page / update interface (raised 2026-11-18)
- Today the relay takes no runtime commands: only `lanmsg-server` subcommands run locally (restart needed
  for config changes), signed admin frames, and read-only `/updates/*`. Updates are staged by tar over ssh.
- Recommendation: no admin web page by default (the tunnel exposes the same HTTP mux to the internet).
  Build first: `lanmsg-cli admin devices|stats|remove|reauth`, `lanmsg-server stats` (local DB read),
  and a signed `admin_upload_update` frame (admin key only; release key never on the router).
- Optional later: separate off-by-default LAN/loopback-only read-only stats page, one self-contained file.

## Admin-key hardening: this computer only (raised 2026-11-18)
Decision so far: admin must never be possible over the AWS Tor box; the relay must enforce it (client-side
checks are not security).
- Layer 1 (DONE 2026-11-18): relay rejects every admin frame not arriving on the `lan` path, even with a valid
  signature. Consequence: approve/remove/re-auth become LAN-only. NEEDS the user's yes before building.
- Layer 4 (planned): compile admin code out of `lanmsg-remote-cli` (build tag).
- Layer 5 (planned): per-connection challenge signed by the admin key (channel binding) instead of a timestamp.
- Optional: pin admin to this machine's LAN address (weak; addresses can be spoofed).
- Legacy gap: until an admin key is installed on the relay, a device-flagged admin can still approve/deny
  over the tunnel. Install the admin key first.

## TPM (Trusted Platform Module) for the admin key: research later
- Goal: create the admin key inside a TPM so it can never be copied off this machine.
- First find out, with read-only checks and the user's go-ahead: does this computer have a TPM
  (`/sys/class/tpm`, `/dev/tpm0`, `/dev/tpmrm0`, firmware setting), is it 1.2 or 2.0, and which other
  devices the user owns might have one (other PCs, laptops, phone secure element, router?).
- Then compare: TPM 2.0 on this box vs a FIDO2 hardware key (USB token) vs the current passphrase file.
- Tools likely needed (`tpm2-tools` or a Go TPM library) are NOT installed; installing needs explicit consent.
- Discuss in a later session before any code.

## Discussion: client rollback / signed downgrade (raised 2026-11-18; user wants a fuller explanation first)
- Today clients refuse anything not newer: manifest `Seq` must rise (anti-replay) and `CheckSelf` only offers a
  strictly newer version. Relay rollback is manual (`lanmsg-server.prev`), by design.
- Idea: a rollback is published as a NEW higher-Seq manifest whose entry is the older binary, with a signed
  `downgrade` flag (and a `min_compatible` version); only the release key can trigger it; `lanmsg-signrelease`
  needs an explicit `--allow-downgrade`.
- Open choice: general downgrade vs only "emergency withdraw" (stop new installs, move nobody backward).
- Cautions: local database migrations across versions; Android refuses lower version codes; per-target flag.
- Come back to this when working through the TODO list, with a plain-language walkthrough first.

## NEXT TASK (set by the user 2026-11-18, after GUI 0.1.4 is staged): command presentation
- Every command shown back in a reply's command section: (1) each command name is a link to a man page
  describing it, (2) shell syntax highlighting (fenced ```bash blocks).
- To clarify with the user first: "command section" = the command blocks in Claude's replies, or a section
  of one of their apps/docs? Man page source to use (e.g. manpages.debian.org) and whether links are checked.

## Per-recipient display names (option C), to discuss later (raised 2026-11-19)
The owner would like to present a different display name to each person. Today the relay holds ONE display name per device
and every client resolves senders by device ID, so this needs per-viewer names in the relay's directory (and a signed way to
set them), or a local-only nickname layer in each client. Much more work than the admin rename (option B), which is the
version being built first.

## Banning (discussed 2026-12-03, needs its own design conversation)
- The roster menu for someone waiting for approval already has a "Ban…" item (admin mode, after the password); it only explains that banning is not built.
- Open design question: what a ban rests on. An IP address means nothing through Tor, so candidates are the key hash/fingerprint, the TCP/TLS fingerprint of the client, and other signals. The owner already knows the means; the conversation is about which to use and how they combine. Related: the revoked-registration warnings in admin mode.

## Remote shred ("shred user" / "shred profile") (asked 2026-12-03; BUILT 2026-12-04 in relay/GUI 0.1.14, Android 2.1.10; not yet tried on screen or a device)
- Built: queue/cancel with the admin key, delivery after `ready`, desktop and Android wipe, loud non-expiring alert, pending badge, automatic profile shred on the 3rd attempt on a revoked registration, same-machine grouping in the admin's contacts. Design in DEVLOG ("Plan (approved): remote shred").
- Still open from the original wish list: a line for shred events in the Attempts/alert log (today only the live alert exists); the banning and admin-signed-order ideas; "same device" grouping for NON-admin views (deliberately admin-only).
- Admin right-click items on a user: **Shred user** and **Shred profile**, each with a confirmation on the admin's side.
- Confirming does not act at once: it QUEUES a warningless shredding that runs the moment that user's app reconnects (no prompt, no notice on their screen first).
  - *Shred user*: that one user's data on the device (identity, contacts, history, files) is overwritten and deleted.
  - *Shred profile*: the whole profile and ALL user data on that device, including other users registered on the same phone.
- Same-device rule the owner described: if the shred is queued against one user who shares a device with others, the others can still connect normally until the queued user connects; at that moment everything on the device is shredded, even for users with no shred pending of their own.
- To decide when designing: where the queue lives (relay vs. admin-signed order held by the relay), how the order is authenticated so nobody else can trigger it, what happens to a user who never reconnects, whether the admin can cancel a queued shred, and how this interacts with the planned "same device" grouping of users (see the several-users-on-one-device item).
- Added by the owner (2026-12-03), part of the shred design above:
  - **Loud notice on execution:** when a queued shred actually runs, the admin must be told loudly (a pop-up and notification that do NOT expire after 30 s like ordinary alerts, plus a line in the Attempts/alert log), naming the profile or user it was queued on.
  - **Pending indicator:** a user with a shred queued shows an indicator in the admin's contacts list (and Properties) saying whether a *user shred* or a *full profile shred* is pending, until it runs or is cancelled.
- Question from the owner (2026-12-03): can the Android app be uninstalled without confirmation during a total shred? Answer found while planning (verify on a real device before relying on it): **no, not by the app itself.** Android always shows the system "Do you want to uninstall this app?" dialog for an ordinary app (ACTION_DELETE / ACTION_UNINSTALL_PACKAGE, PackageInstaller.uninstall); the REQUEST_DELETE_PACKAGES permission only allows asking. Silent uninstall exists only for a device owner / managed-profile app (an enterprise "device policy controller"), or with root, neither of which fits a personal phone. What the app CAN do without asking: overwrite and delete its own files, delete its Keystore keys, and call ActivityManager.clearApplicationUserData(), which wipes ALL the app's data and kills it, leaving an empty installed shell that asks to be set up again. Recommended design: shred files, delete the Keystore keys, then clearApplicationUserData(); optionally also raise the system uninstall prompt afterwards (the person still has to tap OK).

## Automatic hash checking, shown to both sides (asked 2026-12-03)
- Today the receiver already checks the whole file's SHA-256 against the offer, but only silently (a mismatch deletes the file and raises an error); the sender is told "complete" when the last chunk is handed to the relay, not when the receiver's check passed.
- Wanted: the receiver reports the result back (a new sealed message: verified, or mismatch with the received hash), the sender's row then says "Complete, verified" (or a loud "damaged in transit, resend" with a one-tap resend), and both rows can show the short hash. A mismatch should also offer an automatic retry. Needs a protocol addition on both clients, so it is a later build.

## Graphics/UX: Connect / Disconnect button on the Android messenger (asked 2026-12-04; BUILT in Android 2.1.12, not seen on a device; with several or no users the button is hidden)
- Where: on the messenger screen, next to the UPDATE button.
- States (one button, one place):
  - **Green "Connect"** (brighter green): shown while disconnected. Pressing it connects.
  - **Red "Disconnect"**: shown while connected. Pressing it disconnects, and the button goes back to green Connect.
  - **Grey "Reconnecting…"**: shown while the app is reconnecting by itself after a drop. It does nothing when pressed (no action in that state).
- Gate: the button works only when exactly one user is registered on the phone, whether or not that user has been approved yet. With several users the menu's Connect (with its picker of users) stays the way in; with none, the menu's "Register user" stays.
  - To confirm with the owner when this is built: with several users, should the button be hidden, or grey, or open the same user picker as the menu?
- Notes for the build: the states already exist in the messenger service (OFFLINE, CONNECTING, SIGNING_IN, READY, PENDING_APPROVAL, FAILED), so the button only needs to follow them; "reconnecting" is CONNECTING or SIGNING_IN that follows a drop, not a first connect. A user with a local password must still unlock before connecting (same flow as the menu). Desktop GUI has no equivalent request yet.
