package servercore

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestRefusalReason(t *testing.T) {
	for _, tc := range []struct {
		err    error
		reason string
		ok     bool
	}{
		{errBadPassphrase, reasonBadPassphrase, true},
		{fmt.Errorf("x: %w", errClientTooOld), reasonClientTooOld, true},
		{errUnknownDevice, reasonUnknownDevice, true},
		{errDeniedDevice, reasonDeniedDevice, true},
		{fmt.Errorf("%w: expected hello", errBadHandshake), reasonBadHandshake, true},
		{errRevokedDevice, "", false}, // recorded by revokedAttempt instead
		{errors.New("EOF"), "", false},
	} {
		r, ok := refusalReason(tc.err)
		if r != tc.reason || ok != tc.ok {
			t.Errorf("refusalReason(%v) = %q,%v want %q,%v", tc.err, r, ok, tc.reason, tc.ok)
		}
	}
}

func TestRecordRefusedCountsAndList(t *testing.T) {
	st, err := openServerStore(t.TempDir() + "/s.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Now()
	r := refusal{reason: reasonBadPassphrase, path: "tunnel", remoteHost: "127.0.0.1", claimedID: "abc"}
	for i := 1; i <= 6; i++ {
		n, err := st.recordRefused(r, now)
		if err != nil || n != i {
			t.Fatalf("attempt %d: n=%d err=%v", i, n, err)
		}
	}
	// A different source has its own count.
	other := r
	other.remoteHost = "10.0.0.9"
	if n, _ := st.recordRefused(other, now); n != 1 {
		t.Fatalf("other source count = %d, want 1", n)
	}
	// Old rows fall out of the 24 h window and, past retention, are pruned.
	old := r
	if _, err := st.recordRefused(old, now.Add(-40*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.recordRefused(r, now); n != 7 {
		t.Fatalf("count after old row = %d, want 7", n)
	}
	list, totals, err := st.listAttempts(100)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 8 {
		t.Fatalf("list len = %d, want 8 (the 40-day-old row is pruned)", len(list))
	}
	if totals["tunnel/bad_passphrase"] != 8 {
		t.Fatalf("totals = %v", totals)
	}
	if list[0].ClaimedID == "" && list[len(list)-1].ClaimedID == "" {
		t.Fatalf("claimed id missing: %+v", list[0])
	}
}

func TestAttemptThrottle(t *testing.T) {
	var th attemptThrottle
	now := time.Now()
	if !th.allow("k", now, time.Minute) || th.allow("k", now.Add(time.Second), time.Minute) || !th.allow("k", now.Add(2*time.Minute), time.Minute) {
		t.Fatal("throttle did not behave")
	}
}
