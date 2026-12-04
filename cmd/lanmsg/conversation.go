package main

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"lanmessenger/internal/clientcore"
	"lanmessenger/internal/proto"
)

// conversationView is the right-hand chat pane for one peer.
type conversationView struct {
	g *guiApp

	peerID string
	peer   clientcore.RosterEntry

	header  *widget.Label
	note    *widget.Label
	prog    *widget.Label
	msgBox  *fyne.Container
	scroll  *container.Scroll
	rows    map[string]*canvas.Text // the delivery-status word under each outgoing message
	input   *sendEntry
	sendBtn *widget.Button
	attach  *widget.Button
	root    *fyne.Container
}

func newConversationView(g *guiApp) *conversationView {
	c := &conversationView{g: g, rows: map[string]*canvas.Text{}}

	c.header = widget.NewLabelWithStyle("Select someone to start chatting", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	c.note = widget.NewLabel("")
	c.prog = widget.NewLabel("")

	c.msgBox = container.NewVBox()
	c.scroll = container.NewVScroll(c.msgBox)

	c.input = newSendEntry(func() { c.send() })
	c.input.SetPlaceHolder("Write a message…")
	c.input.Wrapping = fyne.TextWrapWord
	c.input.Disable()
	c.input.OnChanged = func(s string) {
		if s != "" && c.peerID != "" {
			c.g.client.NotifyTyping(c.peerID)
		}
	}

	c.sendBtn = widget.NewButtonWithIcon("Send", theme.MailComposeIcon(), c.send)
	c.sendBtn.Disable()
	c.attach = widget.NewButtonWithIcon("", theme.FolderOpenIcon(), c.attachFile)
	c.attach.Disable()

	inputBar := container.NewBorder(nil, nil, c.attach, c.sendBtn, c.input)

	head := container.NewVBox(c.header, c.note, c.prog, widget.NewSeparator())
	c.root = container.NewBorder(head, inputBar, nil, nil, c.scroll)
	return c
}

func (c *conversationView) object() fyne.CanvasObject { return c.root }

func (c *conversationView) setPeer(e clientcore.RosterEntry, history []clientcore.Message) {
	c.peerID = e.DeviceID
	c.peer = e
	c.rows = map[string]*canvas.Text{}
	c.msgBox.RemoveAll()
	for _, m := range history {
		c.msgBox.Add(c.makeRow(m))
	}
	c.msgBox.Refresh()
	c.refreshHeader()
	c.note.SetText("")
	c.prog.SetText("")
	c.updateAvailability()
	c.scroll.ScrollToBottom()
	// The rows have no size until the next layout pass, so the first scroll can stop short: repeat it once they have.
	for _, d := range []time.Duration{30 * time.Millisecond, 200 * time.Millisecond} {
		time.AfterFunc(d, func() { fyne.Do(func() { c.scroll.ScrollToBottom() }) })
	}
}

// updateAvailability turns sending off while this person is not in the relay's directory: revoked, shredded,
// removed or waiting for approval. A person who re-registered has a NEW id, so the old conversation can no
// longer reach them and sending would only fail with "unknown peer".
func (c *conversationView) updateAvailability() {
	if c.peerID == "" {
		return
	}
	here := false
	entries, _ := c.g.client.Roster()
	for _, e := range entries {
		if e.DeviceID == c.peerID {
			here = true
		}
	}
	if here {
		c.input.Enable()
		c.sendBtn.Enable()
		c.attach.Enable()
		if strings.HasPrefix(c.note.Text, "Cannot send:") {
			c.note.SetText("")
		}
		return
	}
	c.input.Disable()
	c.sendBtn.Disable()
	c.attach.Disable()
	c.note.SetText("Cannot send: " + c.peer.DisplayName + " is not approved on the relay (revoked, removed or waiting). If they registered again they have a new entry in the list; pick that one.")
}

func (c *conversationView) refreshHeader() {
	if c.peerID == "" {
		return
	}
	c.updateAvailability()
	// Pull the freshest presence for this peer.
	entries, _ := c.g.client.Roster()
	for _, e := range entries {
		if e.DeviceID == c.peerID {
			c.peer = e
		}
	}
	title := c.peer.DisplayName + " — " + statusLabel(c.peer.Status)
	fp := c.g.client.PeerFingerprint(c.peerID)
	if c.peer.Verified {
		title += "   ✓ verified"
	} else {
		title += "   (unverified: " + fp + ")"
	}
	c.header.SetText(title)
}

func (c *conversationView) setNote(s string) { c.note.SetText(s) }

// setTyping shows or clears "<name> is typing…" in the note line.
func (c *conversationView) setTyping(on bool) {
	if on {
		c.note.SetText(c.peer.DisplayName + " is typing…")
	} else if c.note.Text == c.peer.DisplayName+" is typing…" {
		c.note.SetText("")
	}
}

// xferRate smooths the speed of one transfer so the time-left estimate does not jump.
type xferRate struct {
	lastT    time.Time
	lastDone int64
	rate     float64 // bytes per second, smoothed
}

var xferRates = map[string]*xferRate{}

// progressLine is the one-line status of a transfer: size, bytes done, speed, time left.
func progressLine(p *clientcore.FileProgress, now time.Time) string {
	verb := "Sending"
	if p.Direction == clientcore.DirIn {
		verb = "Receiving"
	}
	if p.Complete {
		delete(xferRates, p.TransferID)
		done := "Sent"
		if p.Direction == clientcore.DirIn {
			done = "Received"
		}
		line := fmt.Sprintf("%s %s (%s)", done, p.Name, humanBytes(p.Total))
		if p.Note != "" {
			line += " · " + p.Note
		}
		return line
	}
	r := xferRates[p.TransferID]
	if r == nil {
		r = &xferRate{lastT: now}
		xferRates[p.TransferID] = r
	}
	if dt := now.Sub(r.lastT).Seconds(); dt >= 0.25 {
		inst := float64(p.Done-r.lastDone) / dt
		if r.rate == 0 {
			r.rate = inst
		} else {
			r.rate = 0.7*r.rate + 0.3*inst
		}
		r.lastT, r.lastDone = now, p.Done
	}
	pct := 0
	if p.Total > 0 {
		pct = int(p.Done * 100 / p.Total)
	}
	line := fmt.Sprintf("%s %s: %s of %s (%d%%)", verb, p.Name, humanBytes(p.Done), humanBytes(p.Total), pct)
	if r.rate > 1 {
		left := time.Duration(float64(p.Total-p.Done)/r.rate) * time.Second
		line += fmt.Sprintf(", %s/s, about %s left", humanBytes(int64(r.rate)), left.Round(time.Second))
	} else {
		line += ", estimating…"
	}
	if p.Note != "" {
		line += " · " + p.Note
	}
	return line
}

func (c *conversationView) showProgress(p *clientcore.FileProgress) {
	c.prog.SetText(progressLine(p, time.Now()))
}

func (c *conversationView) appendMessage(m clientcore.Message) {
	c.msgBox.Add(c.makeRow(m))
	c.msgBox.Refresh()
	c.scroll.ScrollToBottom()
}

func (c *conversationView) markState(msgID string, st clientcore.MessageState) {
	if t, ok := c.rows[msgID]; ok {
		setStatusWord(t, st)
		t.Refresh()
	}
}

func (c *conversationView) makeRow(m clientcore.Message) fyne.CanvasObject {
	who := c.peer.DisplayName
	if m.Direction == clientcore.DirOut {
		who = "You"
	}
	ts := time.UnixMilli(m.TS).Format("Mon 15:04")

	var body string
	var offerButtons fyne.CanvasObject
	var donePath string // set on a finished transfer: right click offers "Open containing folder"
	switch m.Kind {
	case proto.InnerFileOffer:
		if meta, err := clientcore.DecodeFileMeta(m.Body); err == nil {
			body = fmt.Sprintf("📎 %s  (%s, %s)", meta.Name, humanBytes(meta.Size), fileStatusWords(m.Direction, meta.Status))
			if meta.Status == "received" && meta.Path != "" {
				donePath = meta.Path
			}
			if m.Direction == clientcore.DirIn && meta.Status == "offered" {
				peerID, tid := c.peerID, meta.TransferID
				answer := func(accept bool, dest string) {
					go func() {
						ctx, cancel := context.WithTimeout(c.g.ctx, 15*time.Second)
						defer cancel()
						var err error
						if accept {
							err = c.g.client.AcceptFileAs(ctx, peerID, tid, dest)
						} else {
							err = c.g.client.DeclineFile(ctx, peerID, tid)
						}
						fyne.Do(func() {
							if err != nil {
								dialog.ShowError(err, c.g.win)
							}
							if h, herr := c.g.client.History(peerID, 500); herr == nil && c.peerID == peerID {
								c.setPeer(c.peer, h)
							}
						})
					}()
				}
				offerButtons = container.NewHBox(
					widget.NewButton("Accept", func() {
						// Ask where to save it; closing the dialog leaves the offer waiting.
						fd := dialog.NewFileSave(func(wc fyne.URIWriteCloser, err error) {
							if err != nil {
								dialog.ShowError(err, c.g.win)
								return
							}
							if wc == nil {
								return
							}
							dest := wc.URI().Path()
							_ = wc.Close()
							answer(true, dest)
						}, c.g.win)
						fd.SetFileName(meta.Name)
						if dl, derr := c.g.cfg.ResolvedDownloadsDir(); derr == nil {
							if lu, lerr := storage.ListerForURI(storage.NewFileURI(dl)); lerr == nil {
								fd.SetLocation(lu)
							}
						}
						fd.Show()
						fd.Resize(fyne.NewSize(800, 520)) // only after Show: the dialog has no window to size before that
					}),
					widget.NewButton("Decline", func() { answer(false, "") }))
			}
			if m.Direction == clientcore.DirIn && meta.Status == "paused" {
				// Same place as Accept / Decline: a stalled download offers Resume.
				peerID, tid := c.peerID, meta.TransferID
				offerButtons = container.NewHBox(widget.NewButton("Resume", func() {
					go func() {
						ctx, cancel := context.WithTimeout(c.g.ctx, 15*time.Second)
						defer cancel()
						if err := c.g.client.ResumeFile(ctx, peerID, tid); err != nil {
							fyne.Do(func() { dialog.ShowError(err, c.g.win) })
						}
					}()
				}))
			}
		} else {
			body = "📎 file"
		}
	default:
		body = m.Body
	}

	lbl := widget.NewLabel(fmt.Sprintf("%s · %s\n%s", who, ts, body))
	lbl.Wrapping = fyne.TextWrapWord
	var main fyne.CanvasObject = lbl
	if donePath != "" {
		path := donePath
		main = newSecondaryRow(lbl, func(pos fyne.Position) { c.g.showFileMenu(path, pos) })
	}
	if m.Direction != clientcore.DirOut {
		if offerButtons != nil {
			return container.NewVBox(main, offerButtons)
		}
		return main
	}
	status := canvas.NewText("", color.Black)
	status.TextSize = theme.TextSize() * 0.9
	setStatusWord(status, m.State)
	c.rows[m.MsgID] = status
	return container.NewVBox(main, container.NewHBox(layout.NewSpacer(), status))
}

func (c *conversationView) send() {
	text := c.input.Text
	if text == "" || c.peerID == "" {
		return
	}
	c.input.SetText("")
	ctx, cancel := context.WithTimeout(c.g.ctx, 10*time.Second)
	defer cancel()
	if _, err := c.g.client.SendText(ctx, c.peerID, text); err != nil {
		if errors.Is(err, clientcore.ErrUnknownPeer) {
			c.input.SetText(text) // keep what was typed
			c.updateAvailability()
			return
		}
		dialog.ShowError(err, c.g.win)
	}
}

func (c *conversationView) attachFile() {
	if c.peerID == "" {
		return
	}
	d := dialog.NewFileOpen(func(rc fyne.URIReadCloser, err error) {
		if err != nil || rc == nil {
			return
		}
		path := rc.URI().Path()
		_ = rc.Close()
		go func() {
			ctx, cancel := context.WithTimeout(c.g.ctx, 40*time.Minute)
			defer cancel()
			if _, err := c.g.client.SendFile(ctx, c.peerID, path); err != nil {
				if errors.Is(err, clientcore.ErrFileDeclined) {
					fyne.Do(func() {
						dialog.ShowInformation("File declined", c.peer.DisplayName+" declined the file. Nothing was sent.", c.g.win)
					})
					return
				}
				fyne.Do(func() { dialog.ShowError(err, c.g.win) })
			}
		}()
	}, c.g.win)
	d.Show()
}

// Delivery status is spelled out in words. Red means the person has not read it yet
// (it may not even have arrived), green means they have.
var (
	colourUnread = color.NRGBA{R: 0xd3, G: 0x2f, B: 0x2f, A: 0xff}
	colourRead   = color.NRGBA{R: 0x2e, G: 0x9e, B: 0x4a, A: 0xff}
)

func setStatusWord(t *canvas.Text, st clientcore.MessageState) {
	grey := theme.Color(theme.ColorNameDisabled)
	switch st {
	case clientcore.StateRead:
		t.Text, t.Color = "read", colourRead
	case clientcore.StateDelivered:
		t.Text, t.Color = "delivered, not read yet", colourUnread
	case clientcore.StateSent:
		t.Text, t.Color = "sent, not read yet", colourUnread
	case clientcore.StateQueued:
		t.Text, t.Color = "queued, will send when connected", grey
	case clientcore.StateFailed:
		t.Text, t.Color = "failed to send", colourUnread
	default:
		t.Text, t.Color = "", grey
	}
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for x := n / unit; x >= unit; x /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

// fileStatusWords says in words where a file transfer stands, from this side's point of view:
// Waiting, Transferring, Complete (plus paused, declined, failed).
func fileStatusWords(dir clientcore.Direction, status string) string {
	switch status {
	case "offered":
		return "Waiting: for you to accept or decline"
	case "waiting":
		return "Waiting: for them to accept"
	case "sending", "receiving":
		return "Transferring"
	case "paused":
		if dir == clientcore.DirOut {
			return "Paused: waiting for them to resume"
		}
		return "Paused: connection lost or stalled"
	case "declined":
		if dir == clientcore.DirOut {
			return "They declined; nothing was sent"
		}
		return "You declined"
	case "received":
		return "Complete"
	case "failed":
		return "Failed"
	default:
		return status
	}
}
