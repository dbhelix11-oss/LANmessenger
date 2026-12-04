//go:build !linux && !freebsd && !openbsd && !netbsd

package main

import (
	"time"

	"fyne.io/fyne/v2"
)

// sendNotification shows a desktop notification. On macOS and Windows Fyne's
// own implementation already uses the platform's native, self-expiring
// notification centre, so there's nothing to work around here.
func (g *guiApp) sendNotification(n *fyne.Notification) {
	g.fapp.SendNotification(n)
}

// sendNotificationTTL: the platform notification centre expires banners itself, so
// the lifetime is not set here.
func (g *guiApp) sendNotificationTTL(n *fyne.Notification, _ time.Duration) {
	g.fapp.SendNotification(n)
}
