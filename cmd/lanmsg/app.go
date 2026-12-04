// Command lanmsg is the lanmessenger desktop client: a Fyne GUI on top of
// internal/clientcore. It provides first-run setup, a roster with presence, 1:1
// chat with file transfer, a system-tray status switcher, notifications, and an
// admin panel for approving new devices.
package main

import (
	"context"
	"image/color"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"lanmessenger/internal/clientcore"
	"lanmessenger/internal/proto"
	"lanmessenger/internal/version"
)

// versionLabel is a short, always-visible build identifier — shown in the
// window title and the main toolbar — for confirming at a glance that a
// running instance is actually the build you think it is, since Version
// alone (bumped only for releases) doesn't change between two local
// rebuilds of the same commit. See internal/version.BuildInfo.
func versionLabel() string {
	label := "v" + version.Version
	if b := version.BuildInfo(); b != "" {
		label += " (" + b + ")"
	}
	return label
}

// guiApp holds the running application: the Fyne handles, the client core, and
// references to the widgets the event pump needs to refresh.
type guiApp struct {
	fapp   fyne.App
	win    fyne.Window
	log    *slog.Logger
	ctx    context.Context
	cancel context.CancelFunc

	cfg    *clientcore.Config
	client *clientcore.Client

	hasTray bool
	// trayHidden is true while the window is hidden to the tray (via the close
	// button or a minimize redirected by startMinimizeToTray).
	trayHidden atomic.Bool
	// hasUnread is true when a message arrived while the window was hidden to
	// the tray and hasn't been shown again since — drives the tray icon badge.
	hasUnread atomic.Bool
	// unreadFrom tracks who the unseen messages are from, so the tray badge
	// stays up until each of them has been opened (guarded by unreadMu).
	unreadMu   sync.Mutex
	unreadFrom map[string]bool

	// main view widgets
	roster    *rosterView
	convo     *conversationView
	connLabel *widget.Label
	statusSel *widget.Select
	adminBtn  *widget.Button

	pumpStarted bool

	// focused is true while the app's window has keyboard focus, driven by the
	// OS's own focus events (see watchFocus).
	focused atomic.Bool

	// update check state (see update.go)
	updateChecking  atomic.Bool
	lastUpdateCheck time.Time
	offeredVersion  string
	pumpCancel      context.CancelFunc

	// admin mode idle-lock timer (see admin.go)
	adminMu        sync.Mutex
	adminLockTimer *time.Timer
	adminLockAt    time.Time // when the idle lock fires; zero while locked
	adminWatchOnce sync.Once
	adminInfo      map[string]proto.DeviceReport // admin-only extras for the roster
	groupMarks     map[string]string             // ┏ ┣ ┗ bracket piece per person in a same-machine group
	machines       map[string]string             // remembered machine id per person (machines.json), for grouping
	pendingSeen    map[string]proto.AdminAlert   // registrations waiting for approval, learned from relay alerts (shown in the roster)
	adminInfoAt    time.Time
	adminCountdown *widget.Label // in the open console, nil otherwise
	alertDlg       dialog.Dialog // the pop-up for the latest admin alert (replaced, and hidden after alertTTL)

	// adminReload, when set, refreshes the open admin panel.
	adminReload func()
}

// presenceColor maps a status to the colour of its roster dot.
func presenceColor(s proto.Status, online bool) color.Color {
	if !online && s != proto.StatusOffline {
		// Known status but the relay reports the device as not connected.
		return color.NRGBA{R: 0x88, G: 0x88, B: 0x88, A: 0xff}
	}
	switch s {
	case proto.StatusAvailable:
		return color.NRGBA{R: 0x2e, G: 0xb8, B: 0x59, A: 0xff}
	case proto.StatusAway:
		return color.NRGBA{R: 0xd6, G: 0x9a, B: 0x2d, A: 0xff}
	case proto.StatusBusy, proto.StatusDND:
		return color.NRGBA{R: 0xcc, G: 0x3a, B: 0x3a, A: 0xff}
	default:
		return color.NRGBA{R: 0x88, G: 0x88, B: 0x88, A: 0xff}
	}
}

// statusLabel is the human name for a status.
func statusLabel(s proto.Status) string {
	switch s {
	case proto.StatusAvailable:
		return "Available"
	case proto.StatusAway:
		return "Away"
	case proto.StatusBusy:
		return "Busy"
	case proto.StatusDND:
		return "Do not disturb"
	case proto.StatusInvisible:
		return "Invisible"
	default:
		return "Offline"
	}
}

var selectableStatuses = []proto.Status{
	proto.StatusAvailable,
	proto.StatusAway,
	proto.StatusBusy,
	proto.StatusDND,
	proto.StatusInvisible,
}

func newLogger() *slog.Logger {
	level := slog.LevelInfo
	if os.Getenv("LANMSG_DEBUG") != "" {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
}

// watchFocus keeps g.focused in step with the window. Fyne's desktop driver
// raises these two callbacks from the windowing library's own focus event on
// Windows, macOS and Linux (X11 and Wayland), so one hook covers every OS
// without per-platform code. Gaining focus counts as "seen" for the
// conversation that is open.
func (g *guiApp) watchFocus() {
	lc := g.fapp.Lifecycle()
	lc.SetOnEnteredForeground(func() {
		g.focused.Store(true)
		fyne.Do(func() {
			if g.convo != nil && g.convo.peerID != "" && !g.trayHidden.Load() {
				g.clearUnreadFrom(g.convo.peerID)
			}
		})
	})
	lc.SetOnExitedForeground(func() { g.focused.Store(false) })
}
