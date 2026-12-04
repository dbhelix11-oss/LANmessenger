package clientcore_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"lanmessenger/internal/proto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lanmessenger/internal/clientcore"
)

// A photo with a GPS position and phone model in its EXIF arrives without them, still a
// valid picture, and the sender is told what was done.
func TestPhotoMetadataStrippedInTransfer(t *testing.T) {
	addr, fp := startRelay(t, false)
	dad := startReady(t, addr, fp, "Dad")
	momDownloads := t.TempDir()
	mom := newClientWithDownloads(t, addr, fp, momDownloads)
	if _, err := mom.Enroll(context.Background(), "Mom", relayPassphrase); err != nil {
		t.Fatal(err)
	}
	if err := mom.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitState(t, dad, clientcore.StateReady, 5*time.Second)
	waitState(t, mom, clientcore.StateReady, 5*time.Second)
	waitFor(t, "Dad sees Mom", 5*time.Second, func() bool {
		r, _ := dad.Roster()
		for _, e := range r {
			if e.DeviceID == mom.DeviceID() {
				return true
			}
		}
		return false
	})

	im := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for i := 0; i < 32; i++ {
		im.Set(i, i, color.White)
	}
	var enc bytes.Buffer
	_ = jpeg.Encode(&enc, im, nil)
	p := enc.Bytes()
	exif := []byte("Exif\x00\x00GPS 51.5074N 0.1278W Pixel 9 Pro")
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(exif)+2))
	dirty := append(append(append([]byte{}, p[:2]...), append(seg, exif...)...), p[2:]...)
	src := filepath.Join(t.TempDir(), "holiday.jpg")
	if err := os.WriteFile(src, dirty, 0o644); err != nil {
		t.Fatal(err)
	}

	sendErr := make(chan error, 1)
	go func() { _, err := dad.SendFile(context.Background(), mom.DeviceID(), src); sendErr <- err }()
	var got string
	var note string
	deadline := time.After(10 * time.Second)
	for got == "" {
		select {
		case ev := <-mom.Events():
			if ev.Kind == clientcore.EventMessage && ev.Message != nil && ev.Message.Kind == proto.InnerFileOffer && ev.Message.Direction == clientcore.DirIn {
				if meta, err := clientcore.DecodeFileMeta(ev.Message.Body); err == nil {
					if err := mom.AcceptFile(context.Background(), ev.PeerID, meta.TransferID); err != nil {
						t.Fatalf("AcceptFile: %v", err)
					}
				}
			}
			if ev.Kind == clientcore.EventFileProgress && ev.Progress != nil && ev.Progress.Complete && ev.Progress.Direction == clientcore.DirIn {
				got = ev.Progress.Path
			}
		case ev := <-dad.Events():
			if ev.Kind == clientcore.EventFileProgress && ev.Progress != nil && ev.Progress.Note != "" {
				note = ev.Progress.Note
			}
		case <-deadline:
			t.Fatal("timed out waiting for the file")
		}
	}
	b, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("GPS")) || bytes.Contains(b, []byte("Pixel")) {
		t.Fatal("received photo still carries the EXIF text")
	}
	if _, err := jpeg.Decode(bytes.NewReader(b)); err != nil {
		t.Fatalf("received photo is not a valid JPEG: %v", err)
	}
	if orig, _ := os.ReadFile(src); !bytes.Equal(orig, dirty) {
		t.Fatal("the original file was modified")
	}
	if note != "" && !strings.Contains(note, "metadata removed") {
		t.Fatalf("note = %q", note)
	}
}
