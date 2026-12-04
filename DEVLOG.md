# Dev Log

This is a running notebook, not a changelog. `CHANGELOG.md` stays the terse
"what shipped" list; this is where the *why* behind a design lives — the
reasoning, the dead ends, the small pieces of code that are actually worth
looking at rather than just describing. Started 2026-09-19.

## 2026-09-22 — the blank-window-on-taskbar-restore bug, three attempts in

The user reported the desktop client, restored from the taskbar with a
single left click, showed only its frame — transparent, whatever was behind
it showing through — but working fine via the tray menu's own "Show" item.
Three fix attempts before the real one, in order, each teaching something:

**Attempt 1 — `Content().Refresh()` on the iconic→non-iconic PropertyNotify
transition.** Reasonable first guess: Fyne's dirty-tracking just needed a
nudge after a hide/show cycle. Shipped it, restarted the client, user said
still broken.

**Attempt 2 — also watch `FocusIn`.** Maybe the specific panel doing the
restore never touches `WM_STATE`/`_NET_WM_STATE` at all, so the property
watch never even fired. Added a second, more universal trigger (gaining
input focus is common to essentially every restore path). Still broken —
and testing *this* one surfaced a real bug on its own: a `fyne.Do()` call
landing after Fyne's own main loop had already torn down during shutdown
panicked with "send on closed channel," an entirely separate, previously-
latent race this file's more frequent triggering finally exposed. Fixed
with a `g.ctx.Err() != nil` guard before dispatching — worth calling out on
its own, but still not the actual bug being chased.

**Attempt 3 — a 1px resize nudge instead of `Content().Refresh()`.**
Reasoning: maybe marking the canvas dirty isn't enough to force an actual
GL buffer swap, and a real OS-level resize is more forceful. Still broken.

**The actual problem, found only once real reproduction became possible.**
Up to this point every fix had been informed guessing — verified only by
"doesn't crash," never "does the bug still happen," because there was no
way to simulate a taskbar click. The user pointed out (correctly) that
every automated test so far had only ever exercised the first-run wizard
screen (fresh, empty config directories), never the actual main view the
bug happens on. Fixed both problems at once: enrolled a throwaway client
against a local test relay so a test instance would boot straight to the
real roster/conversation view, and asked the user to `apt install
xdotool wmctrl` so real X11 protocol messages could be sent — specifically,
`wmctrl -i -a <winid>` sends the exact `_NET_ACTIVE_WINDOW` client message a
taskbar click sends. That reproduced the bug immediately, screenshotted and
everything, on the very first try.

With debug logging turned on (`LANMSG_DEBUG=1`, already a supported env var,
just not normally used) and the real repro loop in hand, the actual
sequence became visible: `trayHidden` was still `true` after the restore.
Only the tray menu's own "Show" handler ever calls `g.win.Show()` and clears
that flag. Minimizing calls Fyne's `Window.Hide()`, which marks *Fyne's own*
internal visibility bookkeeping hidden — not just the OS-level window state.
A taskbar restore (`_NET_ACTIVE_WINDOW`) is handled entirely by the window
manager remapping the X11 window directly; it never goes through Fyne's API
at all. So the window becomes mapped (its frame paints, since that's purely
an X server/WM concern) while Fyne itself, still believing it's hidden,
never resumes its render loop for it — nothing ever gets drawn into the
newly-visible surface. That's why attempts 1–3 all missed: none of them were
wrong about "the content isn't repainting," they were all solving the wrong
layer of the problem. The window didn't need a repaint. It needed Fyne told
it exists again.

Fix: `cmd/lanmsg/traywatch_linux.go`'s new `restoreIfHidden`, triggered by
the same `FocusIn` hook from attempt 2 (kept
— it's still the most reliable universal signal), checks whether
`trayHidden` is still true and, if so, calls `g.win.Show()` +
`RequestFocus()` exactly as the tray menu's handler already did — bringing
Fyne's internal state back in sync with reality, rather than trying to force
a repaint of a window Fyne doesn't think is showing.

Verified for real this time: 4 consecutive minimize → `wmctrl -a` restore
cycles against the real main view, each one screenshotted, each one
rendering full content. Not "doesn't crash" — actually looked at the pixels.

**Also added along the way:** a visible build identifier (window title +
toolbar label) — `internal/version.BuildInfo()`, reading Go's automatic git
VCS build stamp (commit hash + dirty flag, embedded free by `go build`/`fyne
package`, confirmed via `go version -m` on the actual installed binary,
confirmed it survives `-trimpath`/`-ldflags="-s -w"`/fyne's packaging, and
confirmed it's *not* present in `go test`'s own build — so the test for it
exercises the pure formatting logic against constructed `debug.BuildSetting`
values instead of relying on the ambient build environment). This is
originally what made attempt-by-attempt verification possible at all in
this exact debugging session: the user could always check the title bar to
confirm they were actually running the build being tested, not a stale one.

## 2026-09-21 — Client auto-update, phase 5: making the docs stop lying

`docs/DESIGN.md` §12.2 had described the update system's *design* since
before any of it existed — CI-only, one blanket release version, an optional
`go-selfupdate` dependency, a `fetch-update` subcommand. None of that
survived contact with what actually got decided and built across phases
1–4: the hybrid Pi-local/CI split, signing kept off *every* automated
system rather than allowed in CI secrets, a per-artifact manifest instead of
one version number, and a hand-rolled `internal/update` rather than a
third-party updater. Left as-is, the doc would have been actively
misleading about a security-relevant design — worse than no doc at all.
Rewrote §12.2 in place: "Built" up front with a pointer at this file's own
entries for the full story, the real manifest shape as a worked example
(including the merged-across-releases case), corrected step numbering
in "why signing is non-negotiable" to match the actual client flow, marked
the binary-delta module explicitly "not built" (it wasn't touched — no
reason to imply otherwise), and swapped the version-negotiation section from
future-tense design language to "built," with the real `Ready` struct.

Also fixed two smaller staleness spots while in the area: `README.md`'s
"Deferred to v2" list still named "a signed client-update system" as
unbuilt — moved it into the feature list instead, since leaving a shipped
feature in the deferred-work list the first thing a reader sees felt like
exactly the kind of thing worth catching. And `SETUP.md`'s packaging section
never actually said `fyne package` only cross-*packages* by OS, not
architecture — confirmed during phase 1's original research
(`fyne package -os linux` on the Pi's arm64 produces an arm64 tarball, not
amd64) but never made it into the docs until now.

## 2026-09-21 — Client auto-update, phase 4: the actual release workflows

The two build/release paths designed with the user back in phase 1's
conversation, now as real, runnable artifacts rather than a plan.

**`scripts/pi-release.sh`** cross-compiles `lanmsg-cli`, `lanmsg-remote-cli`,
and `lanmsg-server` for every supported platform in one pass — 16 builds:
six each for the two CLIs (linux/amd64, linux/arm64, linux/armv7,
windows/amd64, darwin/amd64, darwin/arm64), plus `android/arm64` for
`lanmsg-remote-cli` specifically (Termux, per `docs/SETUP.md` §5), plus
three Linux builds of `lanmsg-server` itself for an admin's own manual relay
upgrade (deliberately *not* treated as a self-update artifact — the relay
doesn't self-update; see `docs/DEPLOY-TO-PI.html` for that separate,
simpler manual process). The script's own header comment is blunt about
where it's meant to run: a plain shell session under the Pi's normal login,
never inside `lanmsg-server.service` — that unit's `ProtectSystem=strict` +
`ReadWritePaths=/etc/lanmsg /var/lib/lanmsg` (confirmed by reading
`deploy/lanmsg-server.service` back in the original planning pass) would
block a writable source tree or `go build`/`git` from running inside it at
all.

Ran it for real rather than just eyeballing the loop — all 16 binaries came
out with the right filenames and, spot-checked with `file`, the right
architecture/format (`ELF 64-bit ... ARM aarch64`, `PE32+ ... MS Windows`,
`Mach-O 64-bit arm64`, `ELF 32-bit ... ARM, EABI5`). Then fed two of that
real output straight into `lanmsg-signrelease sign` — confirming the two
pieces actually chain together as documented, not just that each one works
in isolation.

**`.github/ci.yml.example`** gained a `gui-build` job, gated to version-tag
pushes only (`on.push.tags: ["v*"]`, added alongside the existing
`branches: [main]`/`pull_request` triggers) — a matrix over
`ubuntu-latest`/`macos-latest`/`windows-latest` running `fyne package` on
each native runner, since that's the one binary that categorically can't be
cross-compiled from the Pi (cgo + a native per-OS toolchain — already
established in phase 1's research). The existing `cross-build` job's matrix
still excludes `cmd/lanmsg` exactly as it already did — this is a new job,
not a change to that one. Deliberately uploads only *unsigned* workflow
artifacts; signing happens the identical way regardless of whether the
binaries came from the Pi or from CI, on the same separate trusted machine,
via the same `lanmsg-signrelease` tool. Did not run `gh auth refresh -s
workflow` or actually move the file into `.github/workflows/` — that's a
one-time step requiring the user's own GitHub auth, documented but not
something to do without being asked.

## 2026-09-21 — Client auto-update, phase 3: relay serves `/updates/`, and a real end-to-end run

Small phase, deliberately: the relay's job here is "serve some files
read-only," nothing more. Two new routes on the existing mux
(`internal/servercore/server.go`) alongside `/ws` and `/healthz`:
`/updates/manifest.json[.sig]` via a straight `http.ServeFile` (a relay with
nothing ever published just 404s — a normal, valid state, not an error), and
`/updates/artifacts/` via `http.FileServer(http.Dir(...))`. Added an explicit
path-traversal check in front of the artifacts handler even though Go's
`http.Dir` already guards against escaping the root on its own — the point
wasn't distrust of the stdlib, it was making that guarantee visible at the
call site instead of implicit in a library behavior a future reader would
have to go verify for themselves. Confirmed both layers actually hold with a
few `../` / percent-encoded traversal attempts against a fixture file
planted just outside the artifacts dir in `updates_test.go`.

**Then actually ran the whole pipeline for real**, not just phase-by-phase
unit tests — the only way to be sure phases 1 through 3 actually compose
into a working feature end to end. Built two `lanmsg-cli` binaries (v0.1.0
and v0.2.0), a real relay, signed a release naming the v0.2.0 build for
`linux/amd64` with `lanmsg-signrelease`, published it into the relay's data
dir, and ran the v0.1.0 binary's `enroll` against the live relay. It found
the update, downloaded it, verified the signature and hash, and swapped
itself out mid-command — `md5sum` on the binary file before and after
matched the real v0.2.0 build exactly. Running it again afterward was
silent, confirming `CheckSelf` correctly recognized it was now current
rather than looping on the same "update available" forever.

The one part of this that needed care: exercising it at all requires a
compiled-in `UpdatePubKey`, which is deliberately empty in this repo (no
real release key exists yet — see phase 2). Edited `internal/update/client.go`
and `internal/version/version.go` to a throwaway test key/version, built the
two test binaries, and reverted both source files **immediately after that
one build step**, before running anything else — `git diff` confirmed clean
before the actual relay/enroll/swap test ever ran. Baking in even a
temporary real-looking key and leaving it sitting in the working tree, even
briefly, felt like exactly the kind of mistake worth being deliberate about
avoiding, given the whole feature's premise is that this key must never
casually end up somewhere it doesn't belong.

## 2026-09-21 — Client auto-update, phase 2: the manifest, the signing tool, `internal/update`

Phase 1 (below) built the coarse "can this build even talk to the relay"
gate. This phase builds the actual convenience layer: a signed manifest
naming which binaries have newer builds, and the machinery to fetch,
verify, download, and swap one in.

**Design settled with the user first**, since it cuts across the household's
actual constraints: `lanmsg-cli`/`lanmsg-remote-cli` are cgo-free and
cross-compile for any OS/arch from anywhere — including the Pi itself — so
routine releases need no CI. The GUI needs a native per-OS toolchain the Pi
doesn't have, so GUI-affecting releases go through the (still dormant)
GitHub Actions config instead. Either way, **signing never happens on the Pi
or in CI** — confirmed explicitly with the user, since the whole point of a
separate signing step is that a compromised build machine still can't push a
trusted backdoored update (`docs/DESIGN.md` §12.2's "the relay is
distribution, not authority", predating this feature by a day). Also
confirmed: a `seq` anti-rollback counter in the manifest, and `/updates/*`
routes left unauthenticated (the signature is the trust boundary, not
secrecy).

**Manifest is per-artifact, not one blanket release version** — matched on
`(target, os, arch)`, each with its own `version`/`sha256`/`url`
(`internal/update/manifest.go`). This is what lets a CLI-only release leave
the GUI's manifest entries completely untouched, so GUI users are never told
"update available" for a platform where nothing actually changed. Verified
this concretely: signed a release with both a `lanmsg-cli` and a
`lanmsg-remote-cli` artifact (`seq=1`), then a second release
(`cmd/lanmsg-signrelease sign -prev ...`) touching only the remote-cli
artifact — the cli entry came out byte-identical in the merged manifest,
`seq` bumped to 2, exactly as designed.

**`cmd/lanmsg-signrelease`** is deliberately not built by CI, not shipped
anywhere, and not part of any release artifact — it's the one tool that's
supposed to only ever run on the admin's own machine. `init` generates the
Ed25519 keypair and prints the public half to paste into
`internal/update.UpdatePubKey`; `sign` takes a small JSON release spec
(target/os/arch/version/local-file-path per artifact) and always re-derives
SHA-256 from the bytes it actually reads off disk — never from anything the
spec file claims, since the spec is just admin input, not a trust boundary.

**Bug caught by the test suite, not by inspection**: `DownloadAndVerify`
originally used a named return `(tmpPath string, err error)`, with a
deferred cleanup closure reading `tmpPath` to `os.Remove` it on failure. Every
early-exit path did `return "", fmt.Errorf(...)` — which, because `tmpPath`
was the *named* return, overwrote it to `""` before the deferred closure
ever ran. So `os.Remove("")` fired instead of removing the actual leaked
temp file — silently, since `os.Remove` on a nonexistent/invalid path just
returns an ignored error. `TestDownloadAndVerifySHA256Mismatch` caught this
immediately (asserting the temp dir was empty after a failed download; it
wasn't). Fixed by using a plain local variable for the path inside the
function and only assigning to the return value on the success path —
a good reminder that a named return referenced from inside a `defer` is
reading whatever the *most recent* `return` statement set it to, not
necessarily the value some earlier line in the function assigned.

**Cross-platform swap is genuinely two different mechanisms**, split by
build tag (`internal/update/swap_unix.go` / `swap_windows.go`): Unix gets a
plain `rename(2)` (atomic, same filesystem, and safe to do to a binary that's
currently running — the process keeps its old inode open until it actually
exits) plus `syscall.Exec` to replace the process image in place for `watch`.
Windows has neither primitive — you can't overwrite a mapped-in-use
executable's file directly, and there's no `exec()` to replace a running
process — so `Swap` renames the current binary aside first, and `reexec`
spawns a detached child + `os.Exit(0)`. Confirmed both sides actually compile
(`GOOS=windows go build ./internal/update/...`) even though only the Unix
path can be exercised on this dev machine.

**Wiring into the CLIs deliberately isn't what the plan sketch said.** The
original plan called for triggering the one-shot check "in a background
goroutine right after `waitReady()`" — but a one-shot command's `main()`
returning kills any goroutine still in flight, so a fire-and-forget check
would rarely finish downloading anything before the process exited. Changed
to a plain synchronous call at the very end of `enroll`/`send`/`status`/
`roster`, after the command's real output is already printed — the fast-fail
case (no manifest published yet, which is every case right now since
`UpdatePubKey` is still empty) costs nothing measurable. `watch` is the one
place a background goroutine actually works as originally planned, since the
process lives for the goroutine's whole lifetime.

**`lanmsg-remote-cli`'s check needed its own SOCKS wiring** that the plan
hadn't called out: that binary's whole reason to exist is routing through
Tor, and `internal/update.NewFetcher` originally had no way to do that at
all — it would have dialed the relay directly, bypassing Tor entirely for
the update check specifically (at best failing outright against a
`.onion` address with no SOCKS route, at worst leaking that this machine is
checking updates outside the anonymized circuit). Added `socksDialContext`
to `internal/update/socks.go`, duplicating (not importing)
`internal/clientcore`'s equivalent — the two packages are meant to stay
independent of each other in both directions.

Live-verified end to end on a real relay: enrolled two devices, sent a
message, ran `watch` — all three commands' update checks no-op silently and
add no measurable latency in today's default (no manifest published,
`UpdatePubKey` empty) state; `time`d a `send` at 1.563s, matching the
pre-existing 1.5s post-send delivery wait almost exactly.

## 2026-09-21 — Desktop client: tray unread badge, notifications that persist until clicked, and a real window-refresh bug

Three related pieces of tray/notification polish, done in sequence, one of
which turned up a genuine rendering bug along the way.

**Tray unread badge** (`cmd/lanmsg/trayicon.go`): computed at runtime from
the existing `icon.png` via `image/draw` — a red dot with a white contrast
ring, top-right corner, rather than shipping a second static asset that
could drift out of sync whenever the real icon changes. Deliberately scoped
narrow: "unread" means "a message arrived while the window was hidden to the
tray," tracked via the same `trayHidden` atomic the minimize-to-tray feature
already maintained — there's no per-conversation read-state model in this
codebase to hang a richer definition off of, and building one wasn't what
was asked for.

**Notifications that persist until clicked** (`cmd/lanmsg/notify_linux.go`):
the existing fixed 6-second expiry (from the 2026-08-31 stuck-forever fix)
was a blunt compromise for notification servers with no dismiss affordance
at all. Queried this machine's actual notifier
(`lxqt-notificationd`) via `GetCapabilities` and found it advertises both
`actions` and `persistence` — so, when a server says it can do that,
`expire_timeout=0` plus a `["default", ""]` action pair is safe, and a
background goroutine subscribing to `ActionInvoked`/`NotificationClosed`
D-Bus signals (mirroring `traywatch_linux.go`'s existing "second connection,
best-effort" shape) brings the window forward and clears the badge on click.
Servers that don't advertise `actions` still get the old fixed timeout — the
capability check is what makes this safe rather than a straight revert of
the earlier fix.

Actually verified this rather than trusting the spec reading: sent a real
notification via the exact D-Bus call the code makes, screenshotted at t=0
and t=9s (past the old 6s cutoff) — still fully on screen, and
`lxqt-notificationd` renders its own close button regardless, so there's
always a manual dismiss path even before the click-handling code runs.
Separately confirmed the signal-matching logic itself (id-based, ignoring
notifications that aren't ours) with a throwaway harness that emitted a
synthetic `ActionInvoked(999, "default")` onto the session bus and watched
it get caught — since actually clicking a GUI notification isn't something
this environment can script (no `xdotool`/`wmctrl` here).

**The window-refresh bug** turned up while testing the above: minimizing the
GUI and bringing it back sometimes left just the window frame on screen,
showing whatever was behind it, until `traywatch_linux.go`'s minimize
watcher forces things through the tray's own "Show" path (which apparently
repaints correctly). Root cause: the X11 property watcher
(`minimizeToTrayLoop`) only ever reacted to the window *becoming* iconic (to
hide it) — it never reacted to the reverse transition. A window minimized by
the WM through some path other than our own `Hide()` (a missed event, or a
WM that manages iconify differently) restores natively without our code
ever touching it, and on this driver/WM combination that native restore
doesn't reliably repaint the GL surface. Fixed by watching both directions
and forcing a `Content().Refresh()` on any transition to non-iconic — cheap,
harmless if it wasn't actually needed, whichever path triggered it. Could
not script an actual WM-level minimize/restore cycle to confirm visually (no
`xdotool`/`wmctrl`); logic and build are verified, real end-to-end
confirmation is still pending the user trying it.

## 2026-09-21 — docs: macOS notification troubleshooting, Pi deployment + certificate verification

Two standalone docs, not code. `docs/MACOS-NOTIFICATIONS.md` — the user hit
silent notifications on a macOS build; traced to the known
signed-`.app`-bundle requirement already noted in passing in `SETUP.md`'s
packaging section, written up as its own checklist (signature → launch
method → System Settings entry → `tccutil reset` to force a fresh prompt)
since `cmd/lanmsg/notify_other.go` is a two-line passthrough to Fyne with no
custom logic of its own to actually be buggy.

`docs/DEPLOY-TO-PI.html` — a full walkthrough for shipping a new build to
the already-running relay, ending in the step this project's trust model
actually depends on: fetching the relay's TLS fingerprint from a *third*,
independent computer (`openssl s_client`) and cross-checking it against what
the relay reports about itself locally, so trust in the relay never rests on
a single machine or network hop. Matches the existing `docs/INSTALL.html`
styling exactly (shared CSS block, light/dark mode); screenshot-verified it
actually renders before calling it done.

## 2026-09-20 — Client auto-update, phase 1: the protocol compatibility gate

First slice of the auto-update feature (design conversation and full 7-phase
plan captured separately; phase 2 above, phases 3+ still ahead). This phase
is deliberately the smallest possible useful piece: extend the existing
`ready` frame with `ServerVersion`/`MinClientVersion`, since every client
already auto-reconnects with backoff (`internal/clientcore/client.go`'s
`runLoop`) — meaning a version check needs no new poller, it just rides a
frame that's already sent on every connect.

New `internal/version` package as the single source of truth, replacing a
`const clientVersion = "0.1.0"` in `internal/clientcore/conn.go` that had
been write-only (populated `Hello.ClientVersion`, never read back by
anything) since the very first version. Hand-rolled the major.minor.patch
comparator rather than pulling in a semver dependency — matches this
codebase's existing preference for stdlib-only crypto in `internal/crypto`.

**Real bug found by the new integration test, not by reasoning about the
code**: `TestUpdateRequiredStopsReconnecting` timed out waiting for the hard-stop
event that should fire when the relay rejects a build as too old. Traced it
to `internal/clientcore/conn.go`'s `handshake()` — the very first read after
sending `Hello` unconditionally expected `TypeAuthChallenge` next:

```go
env, err := w.read(ctx)
...
if env.Type != proto.TypeAuthChallenge {
    return res, unexpected(env, "auth_challenge")
}
```

A `TypeError` frame arriving there instead — exactly what the new
`client_too_old` rejection sends, straight after `Hello`, before any
challenge — fell into that generic branch and came back as a plain
`fmt.Errorf`, not a `*RelayError`. `runLoop`'s hard-stop detection
(`errors.As(err, &re)`) never matched a plain error, so the client just
backed off and retried forever against a relay that would keep rejecting it
— silently defeating the entire point of the hard-stop path before it had
even shipped. Fixed by checking for `TypeError` explicitly at that read,
same as the terminal-frame loop a few lines down already did. Worth
remembering: this class of bug — an early, narrower frame-type check that
doesn't yet know about a new error path introduced elsewhere — is exactly
the kind of thing that stays invisible until an actual end-to-end test
forces the new path to fire, which local `go build` obviously can't catch.

## 2026-09-20 (live deployment) — ready-before-roster race in both send commands

Second real bug caught by actually running this over a live Tor link
rather than loopback tests: `lanmsg-remote-cli send -to "Jessie" ...`
failed with `no peer matching "Jessie"` right after a *successful*
enrollment that had just put "Jessie" in the roster moments earlier — the
device unquestionably existed.

Traced it to `internal/clientcore/dispatch.go`: `ready` and
`directory_snapshot` are two separate frames. `handleReady` (dispatch.go:39-51)
flips state to `StateReady` the instant the `ready` frame arrives;
`handleSnapshot` populates the actual roster only once the *next* frame is
processed. Both `cmd/lanmsg-cli` and `cmd/lanmsg-remote-cli`'s `send`
commands did `waitReady(...)` then an immediate, one-shot `resolvePeer(...)`
— correct only if the snapshot always arrives before (or immediately with)
`ready`, which the protocol never actually guarantees. On a LAN this race
is narrow enough to almost never lose; over Tor, where latency is higher
and far more variable, it's easy to lose.

This is the same shape of bug the three-role integration test
(`internal/servercore/tunnel_integration_test.go`) had already caught and
fixed with `waitSeesPeer` — but that fix lived only in the test harness,
never in the actual shipped `cmd/` tools that have the identical pattern.
Worth remembering: a test catching a race in its *own* helper code doesn't
mean the same race isn't still live in the product.

Fixed by giving both `send` commands a `waitForPeer` retry loop (a few
seconds, short poll interval) instead of a single immediate lookup.

## 2026-09-20 (live deployment) — A shared config directory bit us on the first real run

First live deployment of the cloud tunnel (real AWS box, real Pi, real Tor)
went smoothly right up through the Pi authenticating to the cloud tunnel
and the fingerprint matching on a remote enrollment attempt — then the
*desktop GUI client*, on the same home machine used to test
`lanmsg-remote-cli`, started failing to reach the relay over the LAN with:

```
Clientcore: connect 192.168.1.118:8443: failed to WebSocket dial: ...
socks connect tcp 127.0.0.1:9050->192.168.1.118:8443: unknown error general SOCKS server failure
```

Cause, once traced through: `cmd/lanmsg-remote-cli` defaulted to
`clientcore.DefaultDir()` — the *exact same* directory `cmd/lanmsg` (the
GUI) and `cmd/lanmsg-cli` already use. Running `lanmsg-remote-cli enroll`
without an explicit `-config` (exactly what the SETUP.md walkthrough's
example command does) silently loaded and overwrote the GUI's own
`config.json` in place, setting `socks_proxy` on it. The GUI then tried to
reach its perfectly normal LAN address *through Tor*, which correctly
refuses to proxy to a private-use address.

This was a real gap in the plan and the SETUP.md walkthrough alike:
"reuse `internal/clientcore`" (true, and still the right call — no crypto
or protocol code was duplicated) quietly implied "reuse its default
directory too," which was never actually the right call for a *second,
independent* client identity that happens to run on the same machine as
a LAN one. Fixed by giving `lanmsg-remote-cli` its own sibling default
directory (`lanmessenger-remote`) — a one-line-of-intent fix
(`cmd/lanmsg-remote-cli/main.go`'s `defaultRemoteDir`), but the kind of
thing that only shows up by actually running the thing end to end on real
hardware, not in any of the loopback tests.

## 2026-09-19/20 — A real bug: TLS over a yamux stream, poisoned by net/http's own optimization

Found while writing the three-role loopback integration test
(`internal/servercore/tunnel_integration_test.go`) — the one that proves a
message crosses the tunnel end to end using the real relay, the real
`tunnel.Hub`, and a real, unmodified `clientcore.Client`. It failed on the
very first real exercise of the full path (TLS + WebSocket handshake over
a tunnel-arriving connection), with a strange, intermittent error: the
relay's handshake read would fail with `i/o deadline reached` — yamux's
own timeout error — despite no timeout anywhere in the code that should
have fired yet.

**Why it was hard to pin down.** It didn't reproduce in a direct,
in-process hand-off of a yamux stream to `net/http`'s `ServeTLS`, nor
without TLS, nor with a fake backend that just echoes bytes with no HTTP
involved at all — every one of `internal/tunnel`'s own unit tests passed
every time. It only showed up once a *pump* was in the path — the `Hub`
copying bytes between a real external TCP connection and the yamux data
stream, via `io.Copy` — the exact shape of the real production request
path, just never exercised end-to-end until this test.

**Root cause**, isolated with a series of shrinking standalone repros
(and finally a debug-instrumented local copy of `yamux` to watch exactly
which stream got which deadline, when): `net/http` runs an internal
optimization for every request with no body (which a WebSocket upgrade
GET always is) — it starts a background 1-byte "peek" read on the raw
connection immediately after headers are parsed, so it can detect the
client disconnecting early while the handler is still running. The moment
the handler hijacks the connection (which `websocket.Accept` does
internally), `net/http` aborts that peek read by setting its deadline to
a sentinel time in the past, waits for it to unblock, then restores no
deadline. Over a real OS TCP socket this abort is atomic at the syscall
level: the interrupted read either got real bytes or nothing, never
"some." Over a yamux stream — a pure-Go, channel-based implementation —
the same abort can land in the middle of `crypto/tls` assembling one TLS
record across more than one underlying `Read` call, and `crypto/tls`
treats *any* read error mid-record as permanently fatal to the
connection — poisoning every later `Read` with that same spurious
timeout, even though `net/http` correctly cleared its own deadline
immediately after. A direct hand-off (no pump) tends to deliver a whole
record in one `Read` call, which never hits this window; a pumped
connection, with genuine network-style chunking, hits it often enough to
fail reliably.

**Fix**: `internal/tunnel/bufferedconn.go` — a small wrapper
(`bufferedConn`) placed around every data stream before `SessionListener`
hands it to `net/http`. A background goroutine drains the raw yamux
stream continuously with **no deadline ever applied to it** by anyone
else, handing off whatever it reads as atomic, already-fully-retrieved
chunks over a channel. The conn `net/http`/`crypto/tls` actually see
implements `Read`/`SetReadDeadline` purely in terms of that channel and a
timer — a timeout can only ever fire *before* any bytes are handed over,
never mid-chunk, so `crypto/tls` can never observe a partially-delivered
record. Verified with the same standalone repro run 15 times clean
(previously failed reliably), then the real integration test run 20
times under `-race`, and the whole suite run 3 times under `-race` — all
clean.

Two smaller, genuinely separate bugs turned up alongside it, both fixed
in the same pass: rate limiting had been keyed by the full `ip:port`
remote address rather than just the IP, which defeats per-source limiting
entirely since every new connection gets a fresh ephemeral port (fixed
with a `hostOnly` helper in both `servercore` and `tunnel`); and a
pre-existing race in `internal/tunnel`'s own `hub_test.go`, where a test's
fake backend completing its handshake didn't guarantee the `Hub`'s
*own* post-handshake bookkeeping (opening the control stream, storing the
link) had finished before the test dialed the public listener — reliably
reproduced under `go test -count=10`, fixed by waiting on
`Hub.HasBackend()` before proceeding, mirroring what the servercore test
already did correctly.

## 2026-09-19 (later) — Correction found while building: fingerprint probe needs SOCKS5 too

The approved plan claimed the client's first-run certificate-probe helper
(`FingerprintOfPresentedCert`) "works unmodified" through the tunnel. That
was true back when the tunnel design was a plain public IP:port — but the
plan later pivoted to Tor, and nobody went back to re-check that claim
against the new design. It doesn't hold: the probe dials with a raw
`tls.Dialer`, which resolves hostnames via normal DNS, and no DNS server on
earth knows what a `.onion` address is — only Tor does. First-time
enrollment against the cloud tunnel would have failed outright unless the
fingerprint was always supplied manually with `-fingerprint`.

Fixed with a small addition rather than a workaround: `internal/clientcore`
gained `FingerprintOfPresentedCertVia(ctx, serverAddr, socksProxy)`, sharing
a new `dialSOCKS5` helper with the SOCKS5 dial path already added to the
main connection code. Same probe, same fingerprint check, just dialed
through Tor when a SOCKS proxy is configured. `lanmsg-remote-cli`'s
`enroll` command uses it unconditionally.

## 2026-09-19 (later) — Plan amendment: Android via Termux

Added to the cloud-tunnel plan after realizing it's nearly free: the whole
dependency chain the plan already depends on is pure Go —
`internal/store` uses `modernc.org/sqlite`, not a cgo driver, and
`yamux`/`golang.org/x/net/proxy` are pure Go too — so
`lanmsg-remote-cli` cross-compiles for `GOOS=android GOARCH=arm64` with
`CGO_ENABLED=0` and just runs under Termux (the no-root terminal-emulator
app that gives Android a real Linux userland and its own package
manager). Termux's repo already carries `tor`, so there's no Tor-bundling
work either — just a `pkg install tor` line in the docs, identical in
spirit to the `apt install tor` step already planned for the Pi and
desktop remote clients. One real tradeoff: Termux only reliably keeps
foreground processes alive, so a freshly started Tor daemon means a
several-second circuit-bootstrap wait before the first send of a Termux
session.

## 2026-09-19 — Approved plan: reaching the relay from outside the home LAN (Tor-tunneled cloud relay)

Approved through plan mode; archiving its plan text per the standing
practice (see `reference_devlog_convention.md`).

> # Reaching the LANmessenger relay from outside the home LAN (Tor-tunneled cloud relay)
>
> ## Context
>
> LANmessenger's relay (`cmd/lanmsg-server`, logic in `internal/servercore`) only
> works when a client can route to it directly — it was built for a home LAN
> where the Pi has no public IP and no port-forwarding (`docs/NETWORK.md`).
> Family members away from the house currently have no way to reach it.
>
> We (the user and I) designed the fix together in conversation. The
> requirements that came out of that discussion, in the order they were
> locked in:
>
> 1. **No inbound port anywhere** — not on the home router, and (once we got
>    to discussing Tor) not on the cloud box either. The Pi only ever *dials
>    out*, and so does every remote client — nothing accepts unsolicited
>    inbound connections except Tor's own protocol, which needs no firewall
>    hole to work.
> 2. **The cloud box stays "dumb" and stateless.** It never terminates the
>    app's TLS, never decrypts anything, never stores a byte at rest, and
>    holds no application secrets — only a narrow shared secret proving "this
>    connection may call itself the Pi."
> 3. **No presence/status forwarding** (idle/busy/away) for the outside path —
>    left out entirely; not a gap, just an omission, since presence is just
>    another message type a client can choose not to send.
> 4. **The outside participant is a new, minimal, one-shot CLI** — not the
>    full GUI, not even the full existing `lanmsg-cli` UX — point it at a key
>    location and a message, it sends and exits.
> 5. **Reachability via a Tor (.onion) hidden service**, not a plain public
>    IP:port. This was the last decision, made once the user learned that a
>    `.onion` address requires *zero* inbound firewall rules on the cloud box
>    either — strictly stronger than the original "AWS has one open port"
>    design, and consistent with locked decision #1.
>
> Two invariants from `docs/DESIGN.md` must not be violated:
> - §1: *"TLS protects the pipe; E2E protects the payload even from whoever
>   runs the pipe."* The cloud box sits inside the "pipe" layer only, for app
>   traffic — it never sees anything the existing relay-to-client TLS didn't
>   already expose to a LAN-based relay.
> - §12.2: *"The relay is distribution, not authority."* The cloud box has
>   even less authority than the relay: it can't approve devices, read the
>   roster, or read a message. Its only privilege is "is this TCP connection
>   allowed to call itself the backend."
>
> ---
>
> ## Architecture
>
> ```
>  remote family member         AWS box (Tor hidden service)          home Pi
>  ─────────────────────         ─────────────────────────           ────────
>  lanmsg-remote-cli                                                  lanmsg-server
>  (clientcore + SOCKS5)                                              (unmodified relay
>         │                                                            logic; gains an
>         │ dial <onion>.onion:8443                                   optional [tunnel]
>         │ via local Tor SOCKS proxy                                 dial-out block)
>         ▼
>    [ Tor network ]  ──rendezvous, no inbound port on AWS──▶  Tor daemon on AWS
>                                                               (torrc: HiddenServiceDir +
>                                                                two HiddenServicePort lines)
>                                                                      │
>                                                      forwards to loopback only:
>                                                      virtual :8443 → 127.0.0.1:8443 (public)
>                                                      virtual :9443 → 127.0.0.1:9443 (backend)
>                                                                      │
>                                                           ┌──────────┴──────────┐
>                                                           │   cmd/lanmsg-tunnel  │
>                                                           │  (new, stateless,   │
>                                                           │   loopback-only)    │
>                                                           └──────────┬──────────┘
>                                                                      │ yamux stream per
>                                                                      │ remote client,
>                                                                      │ raw byte pump
>                                                                      ▼
>                                                           persistent connection ◀── Pi dials OUT
>                                                           (Argon2id+HMAC auth,      via its own
>                                                            no extra TLS — Tor       local Tor SOCKS
>                                                            already authenticates    proxy, to
>                                                            the .onion endpoint)     <onion>.onion:9443
> ```
>
> Both of `cmd/lanmsg-tunnel`'s listeners are **loopback-only plain TCP**
> (`127.0.0.1:8443`, `127.0.0.1:9443`). Tor forwards two virtual ports on one
> `.onion` identity down to those loopback ports. The app code never binds a
> public interface and never needs to know Tor exists — Tor is a separate
> system daemon in front of it. The AWS security group can stay closed to all
> inbound traffic (aside from SSH for admin, out of scope here).
>
> Because a `.onion` address is a cryptographic proof of identity (derived
> from the service's own keypair), the Pi↔cloud backend leg does **not** get
> its own TLS+cert-pinning layer — that would be redundant. It keeps the
> Argon2id+HMAC challenge/response (the same primitive as the household
> passphrase) to prove "this connection is really the Pi," run directly over
> the Tor-provided connection.
>
> The public leg (remote client → cloud box) is unchanged in spirit from a
> plain-IP design: the cloud box never touches the client's actual app-layer
> TLS (`wss://` to the Pi's own fingerprint-pinned cert) — it's a blind byte
> pump, now reached via Tor instead of a direct socket.
>
> ---
>
> ## Package layout: new and changed files
>
> ### New package: `internal/ratelimit`
> Minimal in-memory sliding-window limiter, no disk, no external deps:
> ```go
> type Limiter struct { max int; window time.Duration; mu sync.Mutex; hits map[string][]time.Time }
> func New(max int, window time.Duration) *Limiter
> func (l *Limiter) Allow(key string) bool
> func (l *Limiter) GC(now time.Time)
> ```
> Used in `servercore` (connection-attempt limiter keyed by remote IP, frame-rate
> limiter keyed by device ID — this is the "generic per-sender frame rate
> limit... N msg frames per 10s, set in server.toml" already sketched as
> backlog in `docs/DESIGN.md:910-912`, built now instead of deferred) and once
> in `lanmsg-tunnel` (connection-attempt limiter at the public listener).
>
> ### New package: `internal/tunnel` (shared by `servercore` and `cmd/lanmsg-tunnel`)
> - **`frame.go`** — tiny length-prefixed JSON framing over a plain `net.Conn`
>   (modeled on the existing frame-reading helper in
>   `internal/servercore/conn.go`), used only for the pre-multiplexing
>   handshake.
> - **`protocol.go`** — handshake message shapes:
>   ```go
>   type Hello struct { Version int; Role string } // Role must be "backend"
>   type Challenge struct { Nonce, Salt string }   // base64
>   type Response struct { Proof string }          // base64 HMAC
>   type Result struct { OK bool; Message string }
>   type StreamPreamble struct { RemoteAddr string; OpenedAtUnixMs int64 }
>   ```
>   `StreamPreamble` is written as the first frame of every yamux stream the
>   cloud box opens toward the Pi (one per accepted remote client), carrying
>   the real external IP — trustworthy specifically because it can only ever
>   arrive inside a stream on an already-authenticated backend session.
> - **`auth.go`** — the handshake, reusing the household-passphrase crypto
>   verbatim (no new crypto primitive anywhere in this feature):
>   - `AuthenticateAsBackend(ctx, conn net.Conn, secret string) (*yamux.Session, error)`
>     — Pi's side: `Hello` → read `Challenge` → `crypto.DeriveKey` +
>     `crypto.Proof` → send `Response` → read `Result` → `yamux.Client(conn, cfg)`.
>   - `AuthenticateBackend(ctx, conn net.Conn, verifier crypto.PassphraseVerifier) (*yamux.Session, error)`
>     — cloud box's side: read `Hello` (reject if `Role != "backend"`) →
>     `crypto.NewChallengeNonce` → send `Challenge` → read `Response` →
>     `verifier.CheckResponse` → send `Result` → `yamux.Server(conn, cfg)`.
>   - Reused functions, confirmed present: `crypto.DeriveKey`,
>     `crypto.NewChallengeNonce`, `crypto.Proof`,
>     `crypto.PassphraseVerifier.CheckResponse`, `crypto.NewPassphraseVerifier`
>     (all in `internal/crypto/passphrase.go`).
> - **`listener.go`** — `SessionListener` implements `net.Listener` over a
>   `*yamux.Session`: `Accept()` calls `sess.Accept()`, reads the
>   `StreamPreamble` off the top (short read deadline), and returns a
>   `net.Conn` wrapper whose `RemoteAddr()` reports the parsed real IP. This is
>   the seam that lets tunnel-arriving connections flow into the **unmodified**
>   `servercore` HTTP/WebSocket stack.
> - **`hub.go`** — the cloud-side runtime, exported and independently testable
>   (mirrors how `cmd/lanmsg-server` is a thin wrapper around
>   `servercore.Server`):
>   ```go
>   type Hub struct { verifier crypto.PassphraseVerifier; limiter *ratelimit.Limiter; log *slog.Logger; mu sync.Mutex; sess *yamux.Session }
>   func (h *Hub) AcceptBackends(ctx context.Context, ln net.Listener)
>   func (h *Hub) AcceptPublic(ctx context.Context, ln net.Listener)
>   ```
>   `AcceptBackends`: accept raw conn → `AuthenticateBackend` → on success,
>   lock, close any previous session, install the new one. `AcceptPublic`:
>   accept raw conn → rate-limit by `RemoteAddr()` → if no current session,
>   close immediately (no buffering, no queue — matches "cloud box stays
>   stateless") → else `sess.Open()`, write `StreamPreamble`, pump bytes both
>   ways until either side closes.
>
> ### Changed: `internal/servercore`
> - **`config.go`** — add `Tunnel *TunnelConfig` (nil by default — fully
>   backward compatible with every existing `server.toml`):
>   ```go
>   type TunnelConfig struct {
>       CloudOnionAddr string `toml:"cloud_onion_addr"` // e.g. "abcd...xyz.onion:9443"
>       SOCKSProxy     string `toml:"socks_proxy"`      // default "127.0.0.1:9050"
>       Secret         string `toml:"secret"`           // shared secret, NOT the household passphrase
>   }
>   ```
>   Plus `RateLimit RateLimitConfig` with defaults applied in `applyDefaults()`.
> - **`server.go`** — the one genuinely tricky structural change. Today
>   `serve()` does three things in one function: `defer s.store.Close()`,
>   `go s.purgeLoop(ctx)`, and the `httpSrv.ServeTLS` loop. Calling `serve()` a
>   second time concurrently for the tunnel listener (as the naive "just reuse
>   RunListener" idea would) **double-closes the shared store** the first time
>   either listener returns — and the tunnel listener *will* return
>   repeatedly, every time the cloud connection drops and retries. Verified
>   directly in `internal/servercore/server.go:97-134`: `defer s.store.Close()`
>   and `go s.purgeLoop(ctx)` both live inside `serve()`. Fix — split into:
>   ```go
>   func (s *Server) serve(ctx context.Context, ln net.Listener) error {
>       defer s.store.Close()
>       go s.purgeLoop(ctx)
>       if s.cfg.Tunnel != nil {
>           go s.runTunnel(ctx)
>       }
>       return s.serveHTTP(ctx, ln)
>   }
>   // serveHTTP is today's serve() body minus the store-close/purgeLoop lines.
>   // Called once for the LAN listener (from serve) and once per tunnel
>   // session (from runTunnel).
>   func (s *Server) serveHTTP(ctx context.Context, ln net.Listener) error { ... }
>   ```
>   `RunListener` is unchanged. Add the dial-out loop, modeled directly on
>   `clientcore`'s existing reconnect loop (`internal/clientcore/client.go:220-254`,
>   1s→30s exponential backoff — same shape, reused pattern not reinvented):
>   ```go
>   func (s *Server) runTunnel(ctx context.Context) {
>       backoff := time.Second
>       for {
>           if ctx.Err() != nil { return }
>           sess, err := s.dialTunnel(ctx)
>           if err == nil {
>               backoff = time.Second
>               ln := tunnel.NewSessionListener(sess, s.log)
>               err = s.serveHTTP(ctx, ln)
>               _ = sess.Close()
>               if ctx.Err() != nil { return }
>           }
>           s.log.Warn("tunnel session ended, retrying", "err", err)
>           select {
>           case <-ctx.Done(): return
>           case <-time.After(backoff):
>           }
>           if backoff < 30*time.Second { backoff *= 2 }
>       }
>   }
>
>   func (s *Server) dialTunnel(ctx context.Context) (*yamux.Session, error) {
>       dialer, err := proxy.SOCKS5("tcp", s.cfg.Tunnel.SOCKSProxy, nil, proxy.Direct)
>       if err != nil { return nil, err }
>       raw, err := dialer.Dial("tcp", s.cfg.Tunnel.CloudOnionAddr)
>       if err != nil { return nil, err }
>       sess, err := tunnel.AuthenticateAsBackend(ctx, raw, s.cfg.Tunnel.Secret)
>       if err != nil { raw.Close(); return nil, err }
>       return sess, nil
>   }
>   ```
>   (`golang.org/x/net/proxy` provides `proxy.SOCKS5`, used to reach the
>   `.onion` address through the Pi's local Tor daemon.)
> - **`ratelimit.go`** (new, thin glue): connection-attempt limiter applied in
>   `handleWS` before the WebSocket upgrade (keyed by `r.RemoteAddr`, which is
>   accurate for both LAN and tunnel-arriving connections since
>   `SessionListener` already corrects it via the preamble); frame-rate
>   limiter applied once per inbound frame in the read loop, keyed by device
>   ID.
>
> ### Changed: `internal/clientcore`
> - **`config.go`** — add one optional field: `SOCKSProxy string` (empty =
>   today's behavior, unchanged). Existing GUI and `lanmsg-cli` never set it —
>   zero behavior change for LAN users.
> - **`conn.go`** (`dial`) — when `cfg.SOCKSProxy != ""`, build the
>   `http.Client.Transport`'s `DialContext` through
>   `proxy.SOCKS5("tcp", cfg.SOCKSProxy, nil, proxy.Direct)` instead of the
>   default dialer; everything else (TLS pinning, handshake, enrollment,
>   reconnect loop) is untouched and shared.
>
> ### New binary: `cmd/lanmsg-tunnel` (the AWS-side component)
> Mirrors `cmd/lanmsg-server/main.go`'s `setup` / `run` / `fingerprint`
> subcommand structure:
> ```
> lanmsg-tunnel setup [-config path] [-secret ...]
> lanmsg-tunnel run   [-config path]
> ```
> No `fingerprint` subcommand needed (no TLS cert on this leg anymore — see
> architecture section). `run` loads config, builds a `tunnel.Hub`, opens two
> **loopback-only** listeners (`net.Listen("tcp", "127.0.0.1:8443")` and
> `"127.0.0.1:9443"`), calls `hub.AcceptPublic` / `hub.AcceptBackends` in
> goroutines, blocks on `signal.NotifyContext`.
>
> Config (`lanmsg-tunnel.toml`, minimal — no `data_dir`, no DB path, the box is
> stateless):
> ```toml
> public_listen_addr  = "127.0.0.1:8443"
> backend_listen_addr = "127.0.0.1:9443"
>
> [backend_secret]      # crypto.PassphraseVerifier — generated by `setup`, never the raw secret
> salt = "..."
> key  = "..."
>
> [rate_limit]
> max_connects_per_window = 20
> connect_window_seconds  = 60
> ```
>
> ### New minimal binary: `cmd/lanmsg-remote-cli`
> The "point it at a key location and a message" tool. Thin wrapper reusing
> `internal/clientcore` end to end (enrollment, `SendText`, crypto — nothing
> new): loads a config/identity directory given as a flag, sets
> `SOCKSProxy` (default `127.0.0.1:9050`), connects, sends one message,
> waits for ack, exits. No roster browsing, no presence, no daemon.
>
> ---
>
> ## Config schema additions
>
> `server.toml`:
> ```toml
> [tunnel]                                  # optional; absent = feature disabled
> cloud_onion_addr = "abcd...xyz.onion:9443"
> socks_proxy      = "127.0.0.1:9050"       # the Pi's local Tor SOCKS proxy
> secret           = "long random shared secret, NOT the household passphrase"
>
> [rate_limit]
> max_frames_per_window   = 20
> frame_window_seconds    = 10
> max_connects_per_window = 10
> connect_window_seconds  = 60
> ```
>
> Remote client's `config.json` (`internal/clientcore`): identical to any LAN
> client's, plus `server_addr` = the cloud box's `.onion` public address and
> `socks_proxy` = wherever Tor's SOCKS proxy runs on that machine. Same
> `cert_fingerprint` every LAN client already has — TLS still terminates only
> at the Pi.
>
> ---
>
> ## Deployment walkthrough (AWS box)
>
> 1. Provision a small always-on VM (e.g. AWS EC2 `t4g.nano` or similar).
>    **Security group: no inbound rules at all** (or only SSH from your own
>    admin IP — outside this feature's scope).
> 2. Install Tor: `apt install tor` (Debian/Ubuntu).
> 3. Edit `/etc/tor/torrc`, add:
>    ```
>    HiddenServiceDir /var/lib/tor/lanmsg_tunnel/
>    HiddenServicePort 8443 127.0.0.1:8443
>    HiddenServicePort 9443 127.0.0.1:9443
>    ```
> 4. `systemctl restart tor`. After it starts, read the generated address:
>    `cat /var/lib/tor/lanmsg_tunnel/hostname` → this is the `.onion` address,
>    stable across restarts as long as `HiddenServiceDir` isn't deleted (the
>    private key lives there — back it up).
> 5. Build/copy `lanmsg-tunnel` to the box (same cross-compile pattern already
>    documented for `lanmsg-server`). Run `lanmsg-tunnel setup -secret ...` to
>    generate `lanmsg-tunnel.toml`. Run it under a new `deploy/lanmsg-tunnel.service`
>    systemd unit (tighter than `lanmsg-server.service` — no database, so
>    `ReadWritePaths` covers only its own config directory).
> 6. On the Pi: `apt install tor` (client-only use, no `HiddenServiceDir`
>    needed there), add the `[tunnel]` block to `server.toml` with the
>    `.onion` address from step 4 and the same secret from step 5, restart
>    `lanmsg-server`.
> 7. For each remote family member: install `tor` locally (or Tor Browser,
>    which also exposes a local SOCKS proxy), give them `lanmsg-remote-cli`
>    plus a config pointing `server_addr` at the `.onion` public address
>    (port 8443) and the Pi's existing certificate fingerprint.
>
> `docs/SETUP.md` gets a new section with these exact steps written out in
> full; `docs/NETWORK.md` gets a new "Case D — reachable from outside the LAN"
> section with the topology diagram above.
>
> ---
>
> ## Testing strategy
>
> - `internal/ratelimit`: table-driven — burst to `max`, next blocked,
>   distinct key unaffected, recovers after the window elapses.
> - `internal/tunnel/frame_test.go`, `auth_test.go`: round-trip over
>   `net.Pipe()`; wrong-secret rejection (mirrors the existing
>   `TestPassphraseChallengeResponse`-style test already in
>   `internal/crypto`); malformed `Hello.Role` rejected.
> - `internal/tunnel/listener_test.go`: preamble stripped and `RemoteAddr()`
>   reported correctly; missing/malformed preamble times out rather than
>   hanging.
> - `internal/servercore/tunnel_integration_test.go` — three-role loopback
>   test using **real** production code on every side (not re-implementations):
>   a real `*Server` with `cfg.Tunnel` pointing at a real `tunnel.Hub` bound to
>   loopback listeners (standing in for Tor, which isn't needed in tests —
>   SOCKS proxying is the only Tor-specific bit, and it's isolated behind the
>   `proxy.SOCKS5` dial call, easily swapped for a direct dial in tests), a
>   "remote" `clientcore.Client` pointed at the fake cloud's loopback address.
>   Assert a message from the tunnel-arriving client reaches a normal
>   LAN-arriving client and vice versa. Negative test: wrong secret is
>   rejected and `runTunnel` never obtains a usable session. Rate-limit test:
>   rapid attempts from one synthetic source IP (via the preamble) are
>   throttled, a second IP is unaffected.
> - Existing `internal/clientcore/integration_test.go` must keep passing
>   unchanged — confirms the `serve()`/`serveHTTP()` split is behavior-preserving.
>
> ---
>
> ## Build order
>
> 0. **Create `DEVLOG.md`** (project root, doesn't exist yet in LANmessenger)
>    and archive this plan's full text into it, dated, before touching any
>    code — per the standing devlog convention already used in HoneyPot and
>    PortKnocks (narrative "why" companion to `CHANGELOG.md`'s terse "what
>    shipped" list; plans approved through plan mode get archived here first
>    since the plan-mode file itself is overwritten by the next planning
>    session).
> 1. `internal/ratelimit` + wire into the existing LAN listener only. Ships
>    independently, reduces exposure risk before anything is internet-reachable.
> 2. Refactor `serve()` → `serve()` + `serveHTTP()`. Zero behavior change,
>    covered by existing tests.
> 3. `internal/tunnel`: `frame.go`, `protocol.go`, `auth.go` — pure library,
>    unit-tested via `net.Pipe()`.
> 4. `internal/tunnel`: `listener.go`, `hub.go` — still library-only, tested
>    with loopback listeners.
> 5. `cmd/lanmsg-tunnel` — inert until a Pi is configured to use it; safe to
>    merge/deploy with no effect on the existing product.
> 6. `internal/servercore`: `TunnelConfig`, `runTunnel`/`dialTunnel`, wired
>    into `serve()`, gated behind `cfg.Tunnel == nil`.
> 7. `internal/clientcore`: `SOCKSProxy` field + dial change (opt-in, LAN
>    clients unaffected).
> 8. `cmd/lanmsg-remote-cli`.
> 9. Three-role loopback integration test — the strongest correctness gate
>    before recommending this to real users.
> 10. Docs: `docs/DESIGN.md` new §13, `docs/NETWORK.md` Case D,
>     `docs/SETUP.md` Tor walkthrough, `deploy/lanmsg-tunnel.service`.
> 11. Live deployment walkthrough on the actual AWS box and Pi, together,
>     following the steps above.
>
> ---
>
> ## New dependencies
>
> - `github.com/hashicorp/yamux` — connection multiplexing (approved).
> - `golang.org/x/net/proxy` — SOCKS5 dialing to reach `.onion` addresses
>   (standard extended-library package maintained by the Go team).
>
> ---
>
> ## Draft language for new DESIGN.md §13
>
> > ## 13. Reaching the relay from outside the LAN: the Tor-tunneled cloud relay
> >
> > The relay (§1) assumes every client can route to it. For family members
> > away from the house, that assumption doesn't hold, and the home router has
> > no public IP and no port-forwarding. The fix keeps the Pi's role
> > unchanged — it still only ever *dials out* — and adds one new, deliberately
> > minimal component: `lanmsg-tunnel`, a small always-on process on a cheap
> > cloud VM that does pure byte-level TCP forwarding, reachable only via a Tor
> > hidden service (`.onion` address) rather than any open inbound port.
> >
> > **What it is not.** It is not a second relay. It has no database, no
> > roster, no message queue, no E2E keys, and no household passphrase. It
> > cannot approve a device, read a message, or impersonate the relay to a
> > client. Its public-facing listener is deliberately never wrapped in the
> > app's TLS, because that TLS must terminate only at the Pi (§1). Its only
> > privilege is deciding whether one specific connection is allowed to call
> > itself "the backend" — narrower and less trusted than anything the Pi
> > itself holds (§12.2: "the relay is distribution, not authority").
> >
> > **How it works.** The Pi dials the cloud box's `.onion` address (through
> > its own local Tor client) and proves it holds a shared secret
> > (Argon2id + HMAC challenge–response — the same primitive as the household
> > passphrase, but a separate secret scoped only to this link). No additional
> > TLS wraps this leg: a `.onion` address is itself a cryptographic proof of
> > identity, so a second layer would be redundant. The resulting connection is
> > multiplexed (`yamux`) into one logical stream per remote client the cloud
> > box accepts. Each stream carries that client's raw TLS bytes untouched
> > straight to the Pi's existing WebSocket server, which handles it exactly
> > like a LAN connection — same certificate, same fingerprint pin, same
> > passphrase auth, same rate limits.
> >
> > **What the cloud box can see if fully compromised:** connection metadata
> > only — timing and byte counts of an already-anonymized Tor circuit; not
> > even the remote client's real IP is guaranteed visible past the `.onion`
> > layer. It can never see message content, the household passphrase, or any
> > device's keys, and can at worst deny service, which clients already
> > handle as an ordinary "relay unreachable" reconnect.
> >
> > Remote clients need no changes to the existing GUI or CLI — a new, minimal
> > `lanmsg-remote-cli` reuses the same client library with one added optional
> > setting (a local SOCKS proxy address) to route through Tor.
>
> ---
>
> ## Verification
>
> - `go build ./... && go vet ./...` after each build-order step.
> - `go test -race ./...` — must stay green throughout, including the new
>   three-role loopback integration test.
> - Manual live test once deployed: enroll `lanmsg-remote-cli` from a machine
>   outside the LAN (e.g. phone hotspot), send a message, confirm it's
>   received by a LAN-connected GUI client and vice versa; kill the cloud
>   box's tunnel process mid-session and confirm the Pi's `runTunnel` retries
>   with backoff and recovers when it's restarted.

## 2026-09-29 — Live receiving over the tunnel confirmed; approved plan: moving the resident relay from the Pi onto the OpenWRT router

Closed the last open item from the 2026-09-20 tunnel deployment: a message
sent to the `.onion` link was confirmed to actually show up on the remote
side. Both directions of the tunnel (remote→LAN and LAN→remote) are now
live-verified, not just built.

Separately, discussed consolidating hardware: could the resident relay move
off the Pi and onto the household's OpenWRT router (Linksys MR8300,
`ipq40xx/generic`, `arm_cortex-a7_neon-vfpv4`)? Confirmed a side question
first — installing Tor directly on a box really does let it be reached from
outside with no port-forwarding/public IP needed, since hidden services only
ever dial *outbound* to introduction points. That meant the original
`docs/DESIGN.md` §13 justification for the separate AWS `lanmsg-tunnel` box
("the home router has no public IP and no port-forwarding") wasn't actually
the load-bearing reason a cloud box was needed — a home-run hidden service
would work fine behind CGNAT too. The real reason to keep it, and the reason
kept: **isolation**. `lanmsg-tunnel` on AWS is a deliberately dumb,
stateless byte-forwarder with no database, roster, keys, or household
passphrase — the only thing actually Tor-facing. Collapsing Tor onto the
router itself would put Tor's own attack surface directly on the box that
also holds the TLS cert, roster, and (post-move) the message queue, *and*
that's also doing the household's NAT/wifi/routing. Decided to keep the
AWS split and move only the relay + the Pi's tunnel-*dialing* role onto the
router.

Router specs gathered live from the box itself: OpenWRT 23.05.5, quad-core
ARMv7 Cortex-A7 ~717MHz, 507MB RAM (330MB available, no swap), but only
**42.3MB free** on the internal overlay (`/dev/ubi0_1`, UBI-backed squashfs+
overlay root) — that's the real binding constraint, not RAM or CPU. User is
adding a dedicated USB flash drive, formatted f2fs, to host the binary, the
relay's data dir, and (primary path) Tor's own state dir, keeping the tiny
internal overlay for just the opkg-installed packages themselves.

A Plan agent pulled live OpenWRT 23.05.5 package-index data for this exact
target/arch rather than estimating: the full USB-mount stack (`block-mount`,
`kmod-usb-storage`, `kmod-usb3`, `kmod-fs-f2fs`, `f2fs-tools`) plus `tor` and
its dependencies (`libevent2-7`, `libopenssl3`, `libcap`, `zlib`) comes to
**≈3.5MB worst case** against the 42.3MB budget — comfortably fits, so
installing Tor directly on the router is the primary plan, not a maybe. Kept
a documented fallback anyway (run Tor client-only on another LAN box —
naturally the freed-up Pi — and point the router's `[tunnel].socks_proxy` at
its LAN IP instead of `127.0.0.1:9050`), since `internal/servercore/tunnel.go`'s
`dialViaSOCKS5` is fully config-driven either way — zero code changes for
that fallback.

Full approved plan (saved at
`~/.claude/plans/keep-the-isolation-spec-delightful-giraffe.md`):

> # Move the resident relay (`lanmsg-server`) from the Pi onto the OpenWRT router
>
> ## Decisions locked in with the user
>
> 1. Keep the AWS box's Tor-hidden-service isolation design unchanged; only
>    the relay + its tunnel-dial role move.
> 2. USB drive: flash/thumb drive, f2fs.
> 3. Migration **preserves identity** — copy the Pi's existing
>    `server.db`/`server.crt`/`server.key`/`server.toml` to the router; do
>    **not** run `lanmsg-server setup` on the router. Regenerating the TLS
>    cert would break every client's pinned fingerprint (TOFU) and re-running
>    setup risks silently creating a second, wrong identity.
> 4. Once verified working, fully retire the Pi's relay role (stop+disable
>    `lanmsg-server` and its local Tor client there).
>
> ## Implementation plan
>
> 1. **Pre-flight check on the router**: `opkg update && opkg list
>    block-mount kmod-fs-f2fs f2fs-tools kmod-usb-storage kmod-usb3
>    kmod-usb-core tor libevent2-7 libopenssl3 libcap zlib` and `df -h
>    /overlay`. If post-install free overlay drops below ~10MB headroom,
>    switch to the fallback in step 5 instead of pushing further.
> 2. **Mount the USB drive** (plain mount, not extroot — extroot would
>    replatform the router's entire overlay onto the drive, which is more
>    invasive than needed): install the USB+f2fs packages, `mkf2fs -l lanmsg
>    /dev/sda` (whole device, no partitioning — skips pulling in
>    `fdisk`/`parted`), `block info` for the UUID, add a `uci add fstab
>    mount` entry targeting `/mnt/lanmsg`, `/etc/init.d/fstab boot`, then
>    reboot once and confirm it remounts automatically.
> 3. **Cross-compile + deploy the binary** — no code changes needed, reuses
>    the exact `CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build
>    -trimpath -ldflags="-s -w"` command `docs/SETUP.md` already documents
>    for "32-bit Raspberry Pi OS" (identical target triple), `scp` to
>    `/mnt/lanmsg/bin/lanmsg-server`.
> 4. **Migrate state from the Pi**: stop `lanmsg-server` on the Pi, record
>    its TLS fingerprint via `lanmsg-server fingerprint -config
>    /etc/lanmsg/server.toml` as ground truth, check for
>    `server.db-wal`/`-shm`/`-journal` sidecars, tar up `/etc/lanmsg` +
>    `/var/lib/lanmsg`, copy to the router's `/mnt/lanmsg/{etc,data}`, edit
>    only the path fields in the copied `server.toml` (`data_dir` becomes the
>    absolute `/mnt/lanmsg/data`; passphrase verifier, `admin_devices`,
>    `[tunnel].secret`/`cloud_onion_addr` stay byte-identical), fix
>    permissions, then **verify the fingerprint matches the recorded value
>    exactly before going any further** — a mismatch means stop, don't start
>    the service or point any client at the router. Never run `setup` on the
>    router.
> 5. **Tor client on the router** (primary): `opkg install tor`, client-only
>    `torrc` (`SocksPort 127.0.0.1:9050`, `DataDirectory /mnt/lanmsg/tor-data`
>    so its consensus cache doesn't eat the internal overlay over time).
>    Fallback if step 1's live check comes back tighter than expected: Tor
>    client-only on another LAN box (the freed-up Pi is the natural choice),
>    bound to its LAN IP, and just change `[tunnel].socks_proxy` in the
>    router's config to that IP — no code change either way.
> 6. **procd init script** replacing `deploy/lanmsg-server.service` (OpenWRT
>    uses procd, not systemd) — `/etc/init.d/lanmsg-server`, `USE_PROCD=1`,
>    `procd_open_instance` running `lanmsg-server run -config
>    /mnt/lanmsg/etc/server.toml`, `GOMEMLIMIT=96MiB` env (bounds the Go heap
>    given no swap and RAM shared with routing/wifi), `respawn 3600 5 0`,
>    `procd_set_param file` to auto-restart on config edits. Runs as root,
>    matching OpenWRT's own convention (no `useradd`/shadow-utils by default)
>    rather than spending overlay budget replicating the Pi's dedicated
>    service account.
> 7. **Firewall check** (verification, not expected to need a change):
>    confirm the `lan` zone's default `input='ACCEPT'` already covers LAN
>    clients reaching the router's own `listen_addr:8443`, and the `wan`
>    zone still rejects/drops — remote access stays Tor-only by design, never
>    inbound to the router directly.
> 8. **Cutover verification**, with the Pi's service kept stopped-but-
>    installed as rollback until all of these pass: fingerprint match, the
>    `"backend authenticated"` log line, a real LAN round-trip with **no**
>    fingerprint re-confirmation prompt, and a real remote-over-Tor
>    round-trip reproducing the already-confirmed live path on the new
>    topology. Only then disable the Pi's `lanmsg-server` and `tor`, leaving
>    its data dir untouched for a few days as a cold rollback. Copy the
>    init script and the exact `opkg install` command lists onto the USB
>    drive itself (`/mnt/lanmsg/router-setup/`), since `sysupgrade` wipes
>    `/overlay` — the init script and opkg packages — but not the USB mount.
>
> ## Operational caveats flagged, not fixed
>
> Blast radius changes (a relay crash/leak can now compete with the
> household's actual routing/wifi/NAT, not just chat); Argon2id passphrase
> verification during enrollment briefly competes with wifi/NAT for CPU;
> 330MB available RAM with no swap is shared with Tor and normal router
> services; firmware upgrades wipe `/overlay` (mitigated by the USB backup
> in step 8); and rebooting the router to fix a relay hang now also drops
> wifi/routing for the household, so prefer `ssh` + `/etc/init.d/lanmsg-server
> restart` over a full reboot when possible.

Next: work through the plan's steps live. Steps 1-2 (pre-flight check,
mounting the USB drive) and steps 4-8 (data migration, Tor setup, cutover)
all require running commands directly on the router and the Pi over SSH —
per standing policy this needs the user's explicit go-ahead before any SSH
connection is opened, so that gets asked for separately rather than assumed
from plan approval alone. Step 3 (cross-compile the binary) and drafting
the procd init script as a checked-in `deploy/` artifact are pure local
repo work and can proceed without that.
>   with backoff and recovers when it's restarted.


## 2026-11-17 — Router relay live; second tunnel; lessons

Decisions: fresh relay identity (no Pi data migration), new second tunnel
rather than reusing the old one. Router storage is the ext4 SSD at
/mnt/ssd, not /mnt/lanmsg as planned; OpenWrt 25.12 ships `apk`, not `opkg`.
Pitfalls hit: (1) a secret entered with `ssh -t ... 'read -r S'` came through
empty, giving "backend auth rejected"; (2) pasting `read -r S` together with
the following command makes `read` swallow the command as its input — send
them as separate steps. (3) The second tunnel needs distinct local ports
(8444/9444) because the first already binds 8443/9443; the .onion side can
keep 8443/9443. I wrongly guessed the router had connected to the OLD
tunnel; comparing the two hostname files showed it was the new one.
Not yet done: end-to-end test of a remote client over the new .onion;
retiring the Pi relay and old tunnel.


## 2026-11-17 (later) — self-update proven; two bugs it exposed

Generated the release key (offline), embedded the public half, published a
signed 0.1.1 to the router's updates/ dir and ran a 0.1.0 baseline on the AWS
host. First attempt did nothing and said nothing: the 30 s budget covered
manifest + 11 MB download over Tor (~20 s for the manifest alone), failures
were swallowed on purpose, and the manifest Seq was persisted *before* the
download, so one failed download would have blocked every later retry of that
release. Fixed all three (3 min budget, RestoreSeq on failure, LANMSG_DEBUG
output), rebuilt, re-signed as seq 2: update succeeded. Lesson: a "quiet
best-effort" path needs a way to see why it did nothing. GUI clients still do
not read the manifest (banner only from the relay's version) — see open items.


## 2026-11-18 — Plan (approved): admin mode, key console, device Properties

Decisions made in conversation:
- Single admin identity = a dedicated Ed25519 *admin key*, passphrase-protected
  on disk in `~/.lanmsg-keys/` (mode 0700), NOT `~/.ssh/`. Its public half is
  stored in the relay config (`admin_key_pub`). When set, every admin frame
  (list pending, approve, deny, list devices, remove, force re-auth) must carry
  a fresh signature from that key (timestamp + nonce, replay-checked); the old
  "device has the admin flag" check no longer grants anything.
- Remove = delete the device row and drop its session (it must enroll again).
  Force re-auth = set the device back to `pending` and drop its session.
- Key-checking console in the GUI: all devices with fingerprints, a compare box
  (type what someone read out, see match/mismatch), plus remove / re-auth.
- Properties (context menu, admin-unlocked only): path label (LAN vs tunnel),
  TLS ClientHello hash (JA3-style, built from the fields Go exposes), signed
  client-declared facts with a change log, connect history and round-trip time.
  Recording starts immediately. The real source address (PROXY protocol) is
  explicitly NOT built, and nothing tries to unmask Tor clients.
- Fingerprints are advisory; the device key pair is the identity.
- Next discussion topic (to-do, not built): delta updates; measure first.


## 2026-12-03 — Plan (approved): lost admin passphrase, change household passphrase

Situation: the admin key passphrase was forgotten (unrecoverable by design: the
private key is sealed with an Argon2id-derived key), and the user wants to change
the household passphrase.

Approved steps:
1. **Admin key reset (no new code).** Move the old `~/.lanmsg-keys/admin.key` aside
   (`admin.key.forgotten`, kept in case the passphrase is remembered), run
   `lanmsg-cli admin-keygen`, install the new public half on the router relay with
   `lanmsg-server admin-key set`, restart the relay. Old key stops working.
2. **New `lanmsg-server set-passphrase` command** (user approved a reusable tool).
   Rewrites only the `[passphrase]` verifier in an existing `server.toml`
   (today `setup` refuses to run when the file exists). First read the resume path
   to learn whether already-enrolled devices survive a passphrase change (TODO.md
   says resume proves only the household passphrase, so they may have to re-enroll).
3. Router steps one command at a time, over the user-opened shared ssh socket.


## 2026-12-03 — Plan (approved): attempt console, indicators, file transfer, Android queue and clipboard

Full text: `~/.claude/plans/foamy-riding-dahl.md`. Order approved by the user:
1. Connection-attempt alert console (relay): migration `0005_refused_attempts`, `recordRefusal` at every refusal
   site, signed `admin_attempts` frame, escalating `AdminAlert` (first, then 5/25/100 repeats), GUI Attempts tab,
   `lanmsg-cli admin attempts`. No lockout.
2. Admin-alert desktop notifications and pop-up dialogs expire after 30 s (alerts stay in the Attempts tab).
2b. Android send queue for bad reception (user-reported: 5 sends lost on spotty cell): persistent outbox, QUEUED
   mark, flushed on reconnect, SENT when the relay accepts, dedupe by message id.
3. Typing indicator (relay setting, admin toggle, advisory because typing is sealed inside the Inner) and read
   receipts (`StateRead`, own sending switchable, others always send). Marks: red unread, green read, glyphs differ too.
4. File transfer between clients incl. Android (save link opens the system save dialog), stdlib-only lossless
   metadata stripping for JPEG/PNG/WebP/GIF, chat progress line with size, rate and time left.
   Deferred (TODO.md): metadata in PDF/Office/audio/video/HEIC (needs a library or external tool, needs consent).
5. Android clipboard: long-press copy in the messenger; check why SSH terminal copy fails.


## 2026-12-03 — Built: attempt console, indicators, files, Android queue and clipboard

What changed from the plan, and why:
- **Android "lost messages" root cause.** Android already had an outbox, but a write onto a half-dead socket succeeded
  (kernel buffer) so the message was marked sent and removed. Fix: keep it in the outbox until a ping sent right after
  it is answered (the relay replies in order, so the pong proves it was read). Duplicates after a resend are harmless
  (receivers dedupe by message id). Also retry at once on a network-available callback.
- **Status words instead of check marks** (user request mid-build): queued grey, sent/delivered red "not read yet",
  read green.
- **Read receipt on the admin's own device only** is a local preference shown only in admin mode; the typing switch is a
  relay setting pushed to clients and honoured by them (advisory).
- **Relay frame limit** (20 frames per 10 s per device) would have broken any file over about 9 MB; both clients now
  pace chunks (600 ms). Reading the limit from the relay in the `ready` frame is a possible later refinement.
- **Metadata stripping** is lossless byte-level surgery, not re-encoding; JPEG keeps only EXIF Orientation because phone
  photos are stored sideways. Verified Go to Java and Java to Go against the real relay (interop 33 checks).
- Not done on purpose: stripping of PDF/Office/audio/video/HEIC (needs a library or tool: TODO.md), admin conversation
  tree (TODO.md, needs a privacy decision because content is end-to-end encrypted).
- Not exercised: the GUI pop-ups, tab, status words and typing line on screen; the Android app on a device. Builds
  and unit/interop tests pass.

- Decision (user, 2026-12-03): the typing switch stays an advisory preference (typing remains sealed end to end). Router helper `lanmsg-server.setpass` deleted from the router the same day.

- Deployed 2026-12-03 evening: relay 0.1.6 on the router (old build kept as bin/lanmsg-server.prev), manifest seq 10 staged (GUI 0.1.6, remote CLI 0.1.6, Android 2.1.0). Rollback: mv lanmsg-server.prev over lanmsg-server, then restart.


## 2026-12-03 — Plan (approved): resumable file transfers

Trigger: on a spotty connection a file to the Android phone stalled and stayed stuck. Today any send error fails the sender for good and the receiver waits forever (an out-of-order chunk aborts it).

Design:
- **Receiver keeps what it has.** The partial file stays; progress is "next chunk index" (chunks are fixed size, so it is `partial size / chunk size`, and the partial file is cut back to that boundary on resume). The checksum is computed over the whole file at the end instead of incrementally, so a resume needs no saved hash state.
- **New sealed message `file_resume {transfer_id, next_index}`.** From the receiver it means "continue from this chunk". From the sender with `next_index = -1` it means "I am back, tell me where you are"; the receiver answers with its own `file_resume`. Relay unchanged (it cannot read these).
- **Automatic:** when a client becomes READY again it sends `file_resume` for every paused incoming transfer, and a sender whose transfer is paused pings every few seconds until answered. No new relay version needed.
- **Sender holds its prepared file** (already cleaned and hashed) and a send error now means "paused", not "failed": it waits (up to 30 min) for a `file_resume`, then streams again from the asked index. Stale or duplicate chunks (index below next) are ignored; a gap pauses the transfer and asks for a resume.
- **Manual:** a transfer that stops getting chunks for 30 s, or whose connection dropped, shows as "paused" with a **Resume** button in the same place Accept/Decline appear (desktop and Android). The sender shows "paused, waiting for them to resume".
- **Limit (stated, not hidden):** both apps must stay running. A receiver restart keeps the partial file but the sender's copy is gone if the sender restarted, so the transfer then cannot be completed (it says so). Persisting transfer state across restarts is a possible later step.
- Tests: Go integration test that drops the receiver mid-transfer and resumes; Android interop gets the same case.

## Plan (approved): remote shred (user / profile), automatic shred on the third revoked attempt, same-machine grouping (2026-12-04)

Asked for by the owner; design from TODO.md "Remote shred", extended by the owner's two additions.

- **Queue on the relay** (migration 0006 `shred_orders`: device, kind user|profile, queued by, auto flag, time). One order per device. Survives a relay restart. Queued with a signed admin frame (`admin_shred`, LAN only, admin key password), never for the admin's own device. `kind = cancel` removes it. Revoked/denied/pending devices cannot have one queued (they cannot connect to receive it).
- **Delivery**: the relay sends a `shred` frame right after `ready` (and at once if the device is already connected). The client shreds with no prompt, answers `shred_done`, and the relay then clears the order and sends the admin a loud, non-expiring alert naming the user and kind. If the connection closes before the answer, the order stays queued and the alert says "sent, not confirmed".
- **Shred user**: that user's identity, contacts, history, files and local password overwritten with zeros, then deleted. **Shred profile**: everything on the device (Android: every user slot, saved profiles, knock secret, keys, then `clearApplicationUserData()`; desktop: the whole config folder). The app cannot uninstall itself silently.
- **Trust**: the order comes from the relay the client already trusts through its pinned certificate; a controlling relay could shred anyone (as it can already revoke). An admin-signed order checked by clients is possible later.
- **Pending indicator** (user/profile) in the admin's contact list and Properties; right-click "Cancel pending shred".
- **Automatic**: when a REVOKED registration signs in with its own device ID (match "id" or "key", NOT a mere resemblance) for the third time, the relay does not only refuse it: it sends a profile shred and then the usual refusal, and alerts the admin. Count only those two match kinds since the revocation.
- **Same-machine grouping**: `client_facts` gains a signed `machine` field (Android: a random per-install id shared by all user slots; desktop: hash of the machine id). The admin's contact list groups entries sharing it. Admin-only information.
- Order of work: relay + proto, desktop client, Android client, admin menus/indicators, grouping, tests, then version bumps and signing.

Built 2026-12-04 (relay 0.1.14 / GUI 0.1.14 / Android 2.1.10): everything in the plan above. Tests: `shred_test.go` (queue, pending, cancel, delivery on reconnect, loud alert, third-attempt automatic shred) and the facts-with-machine layout in both Go and Java. Not exercised on screen or a phone. Incident: the disk filled (100%) while a Python edit rewrote `MessengerService.java`; the file was truncated and rebuilt from the cut point plus the notification methods taken from git HEAD (compiles, 173+ Android checks pass); worth a quick look at that file's notification code before release.
