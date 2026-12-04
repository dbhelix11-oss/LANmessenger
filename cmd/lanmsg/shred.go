package main

import (
	"context"
	"fmt"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"

	"lanmessenger/internal/clientcore"
	"lanmessenger/internal/proto"
)

// shredPending says whether a shred order waits for this person: "user", "profile" or "" (admin mode only).
func (g *guiApp) shredPending(deviceID string) (kind string, auto bool) {
	g.adminMu.Lock()
	defer g.adminMu.Unlock()
	r, ok := g.adminInfo[deviceID]
	if !ok {
		return "", false
	}
	return r.ShredPending, r.ShredAuto
}

// shredBadge is the roster mark for a person with a shred waiting.
func (g *guiApp) shredBadge(deviceID string) string {
	switch kind, _ := g.shredPending(deviceID); kind {
	case proto.ShredUser:
		return "  ⚠ USER SHRED PENDING"
	case proto.ShredProfile:
		return "  ⚠ FULL PROFILE SHRED PENDING"
	}
	return ""
}

// confirmShred queues a shred after a plain-words confirmation. It does not run at once.
func (g *guiApp) confirmShred(e clientcore.RosterEntry, kind string) {
	name := g.labelFor(e)
	title, what := "Shred user", fmt.Sprintf("%s's own data on their device: their identity, contacts, message history, received files and local password. Other users on the same phone are not touched.", e.DisplayName)
	if kind == proto.ShredProfile {
		title = "Shred profile"
		what = fmt.Sprintf("EVERYTHING the messenger holds on %s's device: all users registered on that phone or computer, their histories, files, saved profiles and the knock secret. Other users who share the device lose their data too, the moment %s connects, even if you queued nothing for them.", e.DisplayName, e.DisplayName)
	}
	g.withAdmin(func() {
		g.adminConfirm(title,
			fmt.Sprintf("Queue a %s shred for %s?\n\nIt destroys %s\n\n"+
				"It does not run now. It runs the next time %s's app connects (at once if they are connected now), "+
				"with NO warning or question on their screen, and it cannot be undone. You will get a pop-up that stays until you close it when it has run.\n\n"+
				"Until then you can cancel it from the same menu.", kind, name, what, e.DisplayName),
			func(ctx context.Context) error { return g.client.QueueShred(ctx, e.DeviceID, kind) },
			"shred queued for "+name, nil)
	})
}

// confirmCancelShred removes a queued shred.
func (g *guiApp) confirmCancelShred(e clientcore.RosterEntry) {
	name := g.labelFor(e)
	g.withAdmin(func() {
		g.adminConfirm("Cancel pending shred", fmt.Sprintf("Cancel the shred waiting for %s?", name),
			func(ctx context.Context) error { return g.client.QueueShred(ctx, e.DeviceID, proto.ShredCancel) },
			"shred cancelled for "+name, nil)
	})
}

// onShredAlert handles the relay's shred reports. They are loud: the notification and the pop-up stay until you
// dismiss them, unlike ordinary alerts.
func (g *guiApp) onShredAlert(a *proto.AdminAlert) {
	kind := "user data"
	if a.Match == proto.ShredProfile {
		kind = "the FULL PROFILE (every user on that device)"
	}
	var title, msg string
	switch a.Kind {
	case "failed_attempts":
		who := a.Name
		if who == "" {
			who = "device " + a.DeviceID
		}
		why := clientcore.ReasonText(a.Match)
		if a.Signals == "shred" {
			title = "AUTOMATIC SHRED SENT: " + who
			msg = fmt.Sprintf("%s has now failed %d connection attempts in a row (%s; entrance: %s). This is the third warning, so the relay sent an automatic full-profile shred with the refusal. "+
				"If that copy of the app is version 0.1.14 / Android 2.1.10 or newer, it wiped itself; an older one ignores the order. The relay cannot confirm it.", who, a.Count, why, orDash(a.Path))
			break
		}
		n := a.Count
		title = fmt.Sprintf("Warning: %d failed attempts by %s", n, who)
		msg = fmt.Sprintf("%s has failed %d connection attempts in a row (%s; entrance: %s).\n\nThe THIRD warning sends an automatic full-profile shred "+
			"(warnings come at 5, 10 and 15 failed attempts). A good sign-in, or you restoring the device, starts the count again.", who, n, why, orDash(a.Path))
	case "shred_done":
		title = "SHRED CARRIED OUT: " + a.Name
		msg = fmt.Sprintf("The shred you queued for %s has run. %s was destroyed on their device.\n\nTheir registration is now revoked, so that identity cannot connect again. Any later attempt is recorded, and the third one is answered with a full shred.", a.Name, kind)
		if a.Path == "auto" {
			msg = fmt.Sprintf("%s's device carried out an automatic shred.", a.Name)
		}
	case "shred_auto":
		title = "AUTOMATIC SHRED SENT: " + a.Name
		msg = fmt.Sprintf("%s, whose registration you revoked, tried to sign in a third time. The relay answered with a full profile shred (entrance: %s). "+
			"It is not confirmed because the registration is refused; a copy of the app that still holds it should have wiped itself.", a.Name, orDash(a.Path))
	case "shred_unconfirmed":
		title = "Shred sent, not confirmed: " + a.Name
		msg = fmt.Sprintf("The shred for %s was sent but their device did not confirm it. It stays queued and is sent again when they next connect.", a.Name)
	default:
		return
	}
	if a.Kind == "failed_attempts" && a.Signals != "shred" {
		g.showAlert(title, msg) // an ordinary warning: the usual 30 seconds
		g.adminMu.Lock()
		g.adminInfoAt = time.Time{}
		g.adminMu.Unlock()
		return
	}
	n := fyne.NewNotification(title, msg)
	g.sendNotificationTTL(n, 0) // 0: stays until clicked or dismissed, not the usual 30 seconds
	dialog.ShowInformation(title, msg, g.win)
	g.setStatusLine("⚠ " + title)
	g.adminMu.Lock()
	g.adminInfoAt = time.Time{}
	g.adminMu.Unlock()
	g.refreshRoster()
}

// groupByMachine puts people on the same machine next to each other and marks the group with a bracket in the
// contact list (┏ ┣ ┗). The machine ids come from the relay's admin report and are remembered, so this keeps working
// after admin mode locks and after a restart.
func (g *guiApp) groupByMachine(entries []clientcore.RosterEntry) []clientcore.RosterEntry {
	machine := make([]string, len(entries))
	groups := map[string][]int{}
	for i, e := range entries {
		machine[i] = g.machineFor(e.DeviceID)
		if machine[i] != "" {
			groups[machine[i]] = append(groups[machine[i]], i)
		}
	}
	marks := map[string]string{}
	out := make([]clientcore.RosterEntry, 0, len(entries))
	done := make([]bool, len(entries))
	for i, e := range entries {
		if done[i] {
			continue
		}
		if m := machine[i]; m != "" && len(groups[m]) > 1 {
			idx := groups[m]
			for k, j := range idx {
				mark := "┣ "
				if k == 0 {
					mark = "┏ "
				} else if k == len(idx)-1 {
					mark = "┗ "
				}
				marks[entries[j].DeviceID] = mark
				out = append(out, entries[j])
				done[j] = true
			}
			continue
		}
		out = append(out, e)
		done[i] = true
	}
	g.adminMu.Lock()
	g.groupMarks = marks
	g.adminMu.Unlock()
	return out
}

// groupMark is the bracket piece drawn before a name in a same-machine group ("" for people on their own).
func (g *guiApp) groupMark(deviceID string) string {
	g.adminMu.Lock()
	defer g.adminMu.Unlock()
	return g.groupMarks[deviceID]
}

// sameMachineAs lists the other people on the same machine.
func (g *guiApp) sameMachineAs(deviceID string) []string {
	m := g.machineFor(deviceID)
	if m == "" || g.roster == nil {
		return nil
	}
	var out []string
	for _, e := range g.roster.entries {
		if e.DeviceID != deviceID && g.machineFor(e.DeviceID) == m {
			out = append(out, g.labelFor(e))
		}
	}
	return out
}
