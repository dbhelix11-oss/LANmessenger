package clientcore_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lanmessenger/internal/clientcore"
	"lanmessenger/internal/crypto"
	"lanmessenger/internal/proto"
)

// newShreddable is a started, enrolled client whose config folder we can look at afterwards.
func newShreddable(t *testing.T, addr, fp, name string) (*clientcore.Client, string) {
	t.Helper()
	dir := t.TempDir()
	cfg := &clientcore.Config{ServerAddr: addr, CertFingerprint: fp, DownloadsDir: t.TempDir()}
	cfg.SetDir(dir)
	cl, err := clientcore.New(cfg, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Stop(); cl.Close() })
	if _, err := cl.Enroll(context.Background(), name, relayPassphrase); err != nil {
		t.Fatal(err)
	}
	if err := cl.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return cl, dir
}

func waitShredded(t *testing.T, cl *clientcore.Client, within time.Duration) string {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case ev := <-cl.Events():
			if ev.Kind == clientcore.EventShredded {
				return ev.Name
			}
		case <-deadline:
			t.Fatal("no shred happened")
		}
	}
}

func TestQueuedShredRunsWhenTheUserReconnects(t *testing.T) {
	addr, fp, cfg := startRelayCfg(t, false)
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	cfg.AdminKeyPub = crypto.EncodeSignPub(pub)

	dad := startReady(t, addr, fp, "Dad")
	waitState(t, dad, clientcore.StateReady, 5*time.Second)
	dad.SetAdminKey(priv)
	kid, kidDir := newShreddable(t, addr, fp, "Kid")
	waitState(t, kid, clientcore.StateReady, 5*time.Second)
	ctx := context.Background()

	// The admin's own device cannot be shredded.
	if err := dad.QueueShred(ctx, dad.DeviceID(), proto.ShredProfile); err == nil {
		t.Fatal("shredding the device in use was allowed")
	}

	// Offline: the order waits, shows as pending, and can be cancelled.
	kid.Stop()
	if err := dad.QueueShred(ctx, kid.DeviceID(), proto.ShredUser); err != nil {
		t.Fatalf("QueueShred: %v", err)
	}
	pending := func() string {
		devs, err := dad.AdminDevices(ctx)
		if err != nil {
			return "?"
		}
		for _, d := range devs {
			if d.Entry.DeviceID == kid.DeviceID() {
				return d.ShredPending
			}
		}
		return "?"
	}
	if got := pending(); got != "user" {
		t.Fatalf("pending = %q, want user", got)
	}
	if err := dad.QueueShred(ctx, kid.DeviceID(), proto.ShredCancel); err != nil {
		t.Fatal(err)
	}
	if got := pending(); got != "" {
		t.Fatalf("pending after cancel = %q", got)
	}

	// Queue a full profile shred and let the kid come back: it is wiped without a prompt.
	if err := dad.QueueShred(ctx, kid.DeviceID(), proto.ShredProfile); err != nil {
		t.Fatal(err)
	}
	if got := pending(); got != "profile" {
		t.Fatalf("pending = %q, want profile", got)
	}
	if err := os.WriteFile(filepath.Join(kidDir, "extra.txt"), []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := kid.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if kind := waitShredded(t, kid, 10*time.Second); kind != proto.ShredProfile {
		t.Fatalf("shredded kind = %q", kind)
	}
	if _, err := os.Stat(kidDir); !os.IsNotExist(err) {
		t.Fatalf("the kid's data folder still exists: %v", err)
	}

	// The admin is told loudly, and the order is gone.
	var done *proto.AdminAlert
	deadline := time.After(5 * time.Second)
wait:
	for {
		select {
		case ev := <-dad.Events():
			if ev.Kind == clientcore.EventAdminAlert && ev.Alert.Kind == "shred_done" {
				done = ev.Alert
				break wait
			}
		case <-deadline:
			break wait
		}
	}
	if done == nil || done.DeviceID != kid.DeviceID() || done.Match != proto.ShredProfile || done.Name != "Kid" {
		t.Fatalf("no shred_done alert: %+v", done)
	}
	if got := pending(); got != "" {
		t.Fatalf("order still pending after it ran: %q", got)
	}
	// The destroyed identity is locked out: its registration is revoked.
	devs, err := dad.AdminDevices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range devs {
		if d.Entry.DeviceID == kid.DeviceID() && d.Entry.State != proto.StateRevoked {
			t.Fatalf("shredded user is still %q, want revoked", d.Entry.State)
		}
	}
}

func TestThirdWarningOnRepeatedFailedAttemptsShredsAutomatically(t *testing.T) {
	addr, fp, cfg := startRelayCfg(t, false)
	cfg.AttemptWarnStep = 1 // warnings at attempts 1, 2 and 3 instead of 5, 10 and 15
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	cfg.AdminKeyPub = crypto.EncodeSignPub(pub)

	dad := startReady(t, addr, fp, "Dad")
	waitState(t, dad, clientcore.StateReady, 5*time.Second)
	dad.SetAdminKey(priv)
	kid, kidDir := newShreddable(t, addr, fp, "Kid")
	waitState(t, kid, clientcore.StateReady, 5*time.Second)
	ctx := context.Background()

	if err := dad.RevokeDevice(ctx, kid.DeviceID()); err != nil {
		t.Fatal(err)
	}
	// Attempt 1 is the automatic reconnect after the drop; attempts 2 and 3 are the app being started again.
	// Only the third is answered with a shred.
	for attempt := 2; attempt <= 3; attempt++ {
		time.Sleep(1500 * time.Millisecond) // the first refusal must have landed before the next try
		kid.Stop()
		if _, err := os.Stat(kidDir); err != nil {
			t.Fatalf("data folder lost before the third attempt (attempt %d): %v", attempt, err)
		}
		if err := kid.Start(ctx); err != nil {
			t.Fatal(err)
		}
		if attempt == 3 {
			break
		}
	}
	if kind := waitShredded(t, kid, 10*time.Second); kind != proto.ShredProfile {
		t.Fatalf("auto shred kind = %q", kind)
	}
	if _, err := os.Stat(kidDir); !os.IsNotExist(err) {
		t.Fatal("data folder survived the automatic shred")
	}
}
