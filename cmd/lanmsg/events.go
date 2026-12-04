package main

import (
	"context"
	"fmt"
	"os"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"

	"lanmessenger/internal/clientcore"
	"lanmessenger/internal/proto"
)

// pumpEvents forwards clientcore events onto the Fyne UI goroutine.
func (g *guiApp) pumpEvents(ctx context.Context, client *clientcore.Client) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-client.Events():
			if !ok {
				return
			}
			fyne.Do(func() { g.handleEvent(ev) })
		}
	}
}

func (g *guiApp) handleEvent(ev clientcore.Event) {
	switch ev.Kind {
	case clientcore.EventConnState:
		g.onConnState(ev.State)

	case clientcore.EventRosterChanged:
		g.refreshRoster()

	case clientcore.EventPresence:
		g.refreshRoster()
		if g.convo != nil && ev.PeerID == g.convo.peerID {
			g.convo.refreshHeader()
		}

	case clientcore.EventMessage:
		g.onMessage(ev)

	case clientcore.EventMessageState:
		if g.convo != nil && ev.PeerID == g.convo.peerID {
			g.convo.markState(ev.MsgID, ev.MsgState)
		}

	case clientcore.EventTyping:
		if g.convo != nil && ev.PeerID == g.convo.peerID {
			g.convo.setTyping(ev.Typing)
		}

	case clientcore.EventHistoryCleared:
		g.reloadConversation(ev.PeerID)
		g.refreshRoster()

	case clientcore.EventKeyChanged:
		g.onKeyChanged(ev.PeerID)

	case clientcore.EventFileProgress:
		if g.convo != nil && ev.Progress != nil && ev.PeerID == g.convo.peerID {
			g.convo.showProgress(ev.Progress)
			if ev.Progress.Complete || ev.Progress.Note == "paused" || ev.Progress.Note == "resumed" || ev.Progress.Note == "declined" || ev.Progress.Note == "started" {
				// the row's words and buttons depend on the status: redraw it
				if h, err := g.client.History(ev.PeerID, 500); err == nil {
					g.convo.setPeer(g.convo.peer, h)
				}
			}
		}
		if ev.Progress != nil && ev.Progress.Complete && ev.Progress.Direction == clientcore.DirIn {
			g.notify("File received", fmt.Sprintf("%s from %s is complete and checked (SHA-256). Saved to %s", ev.Progress.Name, g.peerName(ev.PeerID), ev.Progress.Path))
		}

	case clientcore.EventPendingChanged:
		if g.adminReload != nil {
			g.adminReload()
		}

	case clientcore.EventSelfRenamed:
		g.setStatusLine("The admin changed your name to " + ev.Name)
		g.notify("Your name was changed", "You are now shown as \""+ev.Name+"\".")

	case clientcore.EventAdminAlert:
		g.onAdminAlert(ev.Alert)

	case clientcore.EventShredded:
		// The administrator's shred order ran: the data is gone. Leave at once, with no message.
		os.Exit(0)

	case clientcore.EventError:
		if ev.Err != nil {
			g.setStatusLine(ev.Err.Error())
			g.log.Warn("client event error", "err", ev.Err)
		}

	case clientcore.EventUpdateAvailable:
		g.setStatusLine(fmt.Sprintf("Update available: v%s (rebuild to update)", ev.ServerVersion))

	case clientcore.EventUpdateRequired:
		dialog.ShowInformation("Update required",
			"This build is too old for the relay to accept. It will not reconnect "+
				"until you install a newer version.", g.win)
	}
}

func (g *guiApp) onConnState(s clientcore.ConnState) {
	if g.connLabel != nil {
		switch s {
		case clientcore.StateReady:
			g.connLabel.SetText("Connected")
		case clientcore.StateConnecting:
			g.connLabel.SetText("Connecting…")
		case clientcore.StatePendingApproval:
			g.connLabel.SetText("Waiting for admin approval…")
		default:
			g.connLabel.SetText("Offline")
		}
	}
	if s == clientcore.StateReady {
		// We may have been on the "pending approval" screen.
		if g.roster == nil {
			g.showMain()
		}
		g.checkForUpdate()
		// Admin status is known only after the handshake completes.
		if g.adminBtn != nil {
			wantHidden := !g.adminAvailable()
			if g.adminBtn.Hidden != wantHidden {
				g.adminBtn.Hidden = wantHidden
				g.adminBtn.Refresh()
			}
		}
		g.refreshRoster()
	}
	g.refreshTray()
}

func (g *guiApp) onMessage(ev clientcore.Event) {
	if ev.Message == nil {
		return
	}
	g.refreshRoster() // last-message ordering could change

	if g.convo != nil && ev.PeerID == g.convo.peerID {
		g.convo.appendMessage(*ev.Message)
	}

	if ev.Message.Direction == clientcore.DirIn {
		// Red badge on the tray icon unless the message landed in the conversation
		// that is open on screen AND the window has focus (a hidden or unfocused
		// window never counts as "open").
		if !g.focused.Load() || g.trayHidden.Load() || g.convo == nil || ev.PeerID != g.convo.peerID {
			g.markUnreadFrom(ev.PeerID)
		} else {
			g.sendSeen(ev.PeerID)
		}
		name := g.peerName(ev.PeerID)
		if g.shouldNotify(ev.PeerID) {
			body := ev.Message.Body
			if ev.Message.Kind == proto.InnerFileOffer {
				if meta, err := clientcore.DecodeFileMeta(ev.Message.Body); err == nil {
					body = "📎 " + meta.Name
				}
			}
			g.notify(name, body)
		}
	}
}

// shouldNotify suppresses notifications under Do-Not-Disturb or when the toggle
// is off.
func (g *guiApp) shouldNotify(_ string) bool {
	if g.client.DesiredStatus().Status == proto.StatusDND {
		return false
	}
	return g.fapp.Preferences().BoolWithFallback(prefNotify, true)
}

func (g *guiApp) notify(title, body string) {
	g.sendNotification(fyne.NewNotification(title, body))
}
