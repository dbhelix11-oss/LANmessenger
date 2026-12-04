package main

import (
	"context"
	"fmt"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"lanmessenger/internal/clientcore"
	"lanmessenger/internal/proto"
)

// showMain builds and installs the primary two-pane view.
func (g *guiApp) showMain() {
	g.roster = newRosterView(g)
	g.convo = newConversationView(g)

	g.connLabel = widget.NewLabel("Connecting…")

	g.statusSel = widget.NewSelect(statusNames(), func(name string) {
		g.setStatus(statusFromName(name))
	})
	g.statusSel.SetSelected(statusLabel(g.client.DesiredStatus().Status))

	toolbar := container.NewHBox(
		widget.NewLabel("Status:"),
		g.statusSel,
		widget.NewSeparator(),
		g.connLabel,
	)

	// The admin button is always built but only shown for admin devices. Admin
	// status is learned asynchronously during the handshake, so onConnState
	// toggles its visibility when the connection becomes ready.
	g.adminBtn = widget.NewButtonWithIcon("Admin", theme.ConfirmIcon(), g.showAdminPanel)
	g.adminBtn.Hidden = !g.adminAvailable()

	versionLbl := widget.NewLabel(versionLabel())
	versionLbl.TextStyle = fyne.TextStyle{Italic: true}

	right := container.NewHBox(
		g.adminBtn,
		widget.NewButtonWithIcon("Settings", theme.SettingsIcon(), g.showSettings),
		widget.NewSeparator(),
		versionLbl,
	)

	top := container.NewBorder(nil, nil, toolbar, right)

	split := container.NewHSplit(g.roster.object(), g.convo.object())
	split.Offset = 0.3

	g.win.SetContent(container.NewBorder(container.NewVBox(top, widget.NewSeparator()), nil, nil, nil, split))
	g.refreshRoster()
}

func statusNames() []string {
	out := make([]string, len(selectableStatuses))
	for i, s := range selectableStatuses {
		out[i] = statusLabel(s)
	}
	return out
}

func statusFromName(name string) proto.Status {
	for _, s := range selectableStatuses {
		if statusLabel(s) == name {
			return s
		}
	}
	return proto.StatusAvailable
}

// setStatus publishes a new presence and updates the tray.
func (g *guiApp) setStatus(s proto.Status) {
	ctx, cancel := context.WithTimeout(g.ctx, 5*time.Second)
	defer cancel()
	if err := g.client.SetStatus(ctx, s, ""); err != nil {
		g.setStatusLine(err.Error())
	}
	if g.statusSel != nil && g.statusSel.Selected != statusLabel(s) {
		g.statusSel.SetSelected(statusLabel(s))
	}
	g.refreshTray()
}

// refreshRoster reloads the roster list from the client.
func (g *guiApp) refreshRoster() {
	if g.roster == nil {
		return
	}
	entries, err := g.client.Roster()
	if err != nil {
		g.setStatusLine(err.Error())
		return
	}
	g.roster.setEntries(g.groupByMachine(g.withRevoked(entries)))
	if g.convo != nil && g.convo.peerID != "" {
		g.convo.updateAvailability()
	}
}

func (g *guiApp) peerName(id string) string {
	entries, _ := g.client.Roster()
	for _, e := range entries {
		if e.DeviceID == id {
			return e.DisplayName
		}
	}
	return id[:8]
}

// setStatusLine shows a short transient message in the conversation header area.
func (g *guiApp) setStatusLine(msg string) {
	if g.convo != nil {
		g.convo.setNote(msg)
	} else {
		g.log.Info("status", "msg", msg)
	}
}

// onKeyChanged warns that a peer's keys rotated and offers to open verification.
func (g *guiApp) onKeyChanged(peerID string) {
	name := g.peerName(peerID)
	dialog.ShowCustomConfirm(
		"Security key changed",
		"Verify now", "Later",
		widget.NewLabel(fmt.Sprintf(
			"%s's security keys have changed.\n\nThis is expected if they reinstalled or set up a\nnew device. If you did not expect it, confirm the\nnew fingerprint with them over another channel\nbefore sending anything sensitive.", name)),
		func(verify bool) {
			if verify {
				g.showVerifyDialog(peerID)
			}
		}, g.win)
}

// selectPeer loads a conversation into the right pane.
func (g *guiApp) selectPeer(e clientcore.RosterEntry) {
	history, err := g.client.History(e.DeviceID, 500)
	if err != nil {
		g.setStatusLine(err.Error())
		return
	}
	g.convo.setPeer(e, history)
	g.clearUnreadFrom(e.DeviceID)
}

// showPeerMenu pops up the right-click menu for one person in the roster.
func (g *guiApp) showPeerMenu(e clientcore.RosterEntry, pos fyne.Position) {
	if e.State == proto.StatePending {
		g.showPendingMenu(e, pos)
		return
	}
	var items []*fyne.MenuItem
	if e.State != proto.StateRevoked { // a revoked registration is only an admin record
		items = append(items,
			fyne.NewMenuItem("Verify fingerprint…", func() { g.showVerifyDialog(e.DeviceID) }),
			fyne.NewMenuItemSeparator(),
			fyne.NewMenuItem("Delete history (for me only)…", func() { g.confirmClearHistory(e, false) }),
			fyne.NewMenuItem("Delete history (for me and "+g.labelFor(e)+")…", func() { g.confirmClearHistory(e, true) }))
	}
	if g.adminAvailable() {
		if len(items) > 0 {
			items = append(items, fyne.NewMenuItemSeparator())
		}
		items = append(items, fyne.NewMenuItem("Properties… (admin)", func() { g.showPropertiesFor(e.DeviceID, g.labelFor(e)) }),
			fyne.NewMenuItem("Rename… (admin)", func() { g.promptRename(e.DeviceID, g.labelFor(e), nil) }))
		if e.State == proto.StateRevoked {
			items = append(items, fyne.NewMenuItem("Re-authorize… (admin)", func() { g.confirmReauth(e.DeviceID, g.labelFor(e), nil) }))
		} else {
			items = append(items, fyne.NewMenuItem("Revoke registration… (admin)", func() { g.confirmRevoke(e.DeviceID, g.labelFor(e), nil) }))
			if kind, _ := g.shredPending(e.DeviceID); kind != "" {
				items = append(items, fyne.NewMenuItem("Cancel pending shred… (admin)", func() { g.confirmCancelShred(e) }))
			} else {
				items = append(items,
					fyne.NewMenuItem("Shred user… (admin)", func() { g.confirmShred(e, proto.ShredUser) }),
					fyne.NewMenuItem("Shred profile… (admin)", func() { g.confirmShred(e, proto.ShredProfile) }))
			}
		}
		items = append(items, fyne.NewMenuItem("Delete from household… (admin)", func() { g.confirmDelete(e.DeviceID, g.labelFor(e), nil) }))
	}
	if len(items) == 0 {
		return
	}
	menu := fyne.NewMenu("", items...)
	widget.ShowPopUpMenuAtPosition(menu, g.win.Canvas(), pos)
}

// showPendingMenu is the right-click menu for someone still waiting for approval. Until admin mode is
// open it offers only "Admin mode…" (which asks for the admin password); once open it offers
// Authorize, Info and Ban. Ban is a placeholder until banning is designed (see TODO.md).
func (g *guiApp) showPendingMenu(e clientcore.RosterEntry, pos fyne.Position) {
	if !g.adminAvailable() {
		return // not an admin device: nothing to offer
	}
	show := func(items ...*fyne.MenuItem) {
		widget.ShowPopUpMenuAtPosition(fyne.NewMenu("", items...), g.win.Canvas(), pos)
	}
	full := func() {
		show(
			fyne.NewMenuItem("Authorize…", func() {
				dialog.ShowConfirm("Authorize",
					fmt.Sprintf("Let %s (fingerprint %s) join the household?\n\nCheck the fingerprint with them first if you can.", e.DisplayName, e.Fingerprint),
					func(ok bool) {
						if ok {
							g.withAdmin(func() { g.adminDecide(proto.DirectoryEntry{DeviceID: e.DeviceID, DisplayName: e.DisplayName}, true) })
						}
					}, g.win)
			}),
			fyne.NewMenuItem("Info…", func() { g.showPropertiesFor(e.DeviceID, g.labelFor(e)) }),
			fyne.NewMenuItem("Ban…", func() {
				dialog.ShowInformation("Ban", "Banning is not built yet. It needs its own design: an IP address means nothing through Tor, so it will have to rest on other signals.", g.win)
			}),
		)
	}
	if g.client.HasAdminKey() {
		g.touchAdmin()
		full()
		return
	}
	show(fyne.NewMenuItem("Admin mode…", func() { g.withAdmin(full) }))
}

// confirmClearHistory asks before deleting a conversation, then does it.
func (g *guiApp) confirmClearHistory(e clientcore.RosterEntry, both bool) {
	nm := g.labelFor(e)
	msg := fmt.Sprintf("Delete your copy of the conversation with %s?\n\n%s's copy is not touched.", nm, nm)
	title := "Delete history for me"
	if both {
		title = "Delete history for both"
		msg = fmt.Sprintf("Delete the conversation with %s on this device AND ask %s's device to delete it too?\n\n"+
			"Their app performs the deletion when it receives the request (immediately if they are online,\n"+
			"otherwise the next time they connect). A device running an older version, or one that is\n"+
			"modified, may ignore the request. This cannot be undone.", e.DisplayName, e.DisplayName)
	}
	dialog.ShowConfirm(title, msg, func(ok bool) {
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(g.ctx, 5*time.Second)
		defer cancel()
		if err := g.client.ClearHistory(ctx, e.DeviceID, both); err != nil {
			dialog.ShowError(err, g.win)
			return
		}
		g.reloadConversation(e.DeviceID)
		g.refreshRoster()
	}, g.win)
}

// reloadConversation redraws the open conversation if it is with peerID.
func (g *guiApp) reloadConversation(peerID string) {
	if g.convo == nil || g.convo.peerID != peerID {
		return
	}
	history, err := g.client.History(peerID, 500)
	if err != nil {
		g.setStatusLine(err.Error())
		return
	}
	g.convo.setPeer(g.convo.peer, history)
}
