package clientcore

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
)

// machineID is a stable, anonymous id of this computer, reported in the signed client facts so the admin
// can see which users share one machine. It is a hash, so the real machine id is never sent.
func machineID() string {
	raw := ""
	for _, p := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		if b, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(b))) > 8 {
			raw = strings.TrimSpace(string(b))
			break
		}
	}
	if raw == "" {
		raw, _ = os.Hostname()
	}
	if raw == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("lanmsg-machine|" + raw))
	return hex.EncodeToString(sum[:8])
}
