package main

import (
	"net/url"
	"os"
	"path/filepath"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/widget"
)

// secondaryRow wraps a chat row so a right click on it can open a menu.
type secondaryRow struct {
	widget.BaseWidget
	content     fyne.CanvasObject
	onSecondary func(pos fyne.Position)
}

func newSecondaryRow(content fyne.CanvasObject, onSecondary func(pos fyne.Position)) *secondaryRow {
	r := &secondaryRow{content: content, onSecondary: onSecondary}
	r.ExtendBaseWidget(r)
	return r
}

func (r *secondaryRow) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(r.content)
}

// TappedSecondary implements fyne.SecondaryTappable.
func (r *secondaryRow) TappedSecondary(e *fyne.PointEvent) {
	if r.onSecondary != nil {
		r.onSecondary(e.AbsolutePosition)
	}
}

// showFileMenu offers "Open containing folder" for a finished transfer, in the person's file manager.
func (g *guiApp) showFileMenu(path string, pos fyne.Position) {
	open := fyne.NewMenuItem("Open containing folder", func() {
		dir := filepath.Dir(path)
		if _, err := os.Stat(path); err != nil {
			dialog.ShowInformation("File not found", "This file is no longer at\n"+path+"\n(it was moved or deleted).", g.win)
			return
		}
		u, err := url.Parse(storage.NewFileURI(dir).String())
		if err == nil {
			err = fyne.CurrentApp().OpenURL(u)
		}
		if err != nil {
			dialog.ShowError(err, g.win)
		}
	})
	widget.ShowPopUpMenuAtPosition(fyne.NewMenu("", open), g.win.Canvas(), pos)
}
