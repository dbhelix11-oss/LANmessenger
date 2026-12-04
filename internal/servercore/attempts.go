package servercore

import (
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"lanmessenger/internal/proto"
)

// Reasons a connection can be refused, as stored and shown to the admin.
const (
	reasonBadPassphrase = "bad_passphrase"
	reasonClientTooOld  = "client_too_old"
	reasonUnknownDevice = "unknown_device"
	reasonDeniedDevice  = "denied_device"
	reasonRevokedDevice = "revoked_device"
	reasonRateLimited   = "rate_limited"
	reasonBadHandshake  = "bad_handshake"
)

// Handshake refusals carry a sentinel so handleWS can record why, in one place.
var (
	errBadPassphrase = errors.New("bad passphrase")
	errClientTooOld  = errors.New("client too old")
	errUnknownDevice = errors.New("resume: unknown device")
	errDeniedDevice  = errors.New("denied device")
	errRevokedDevice = errors.New("revoked device")
	errBadHandshake  = errors.New("bad handshake")
)

// refusalReason maps a handshake error to a stored reason. ok is false for errors that
// say nothing about the caller (a dropped connection, a timeout), which are not recorded.
// Revoked devices are recorded by revokedAttempt, with richer detail, so they are
// skipped here.
func refusalReason(err error) (reason string, ok bool) {
	switch {
	case errors.Is(err, errBadPassphrase):
		return reasonBadPassphrase, true
	case errors.Is(err, errClientTooOld):
		return reasonClientTooOld, true
	case errors.Is(err, errUnknownDevice):
		return reasonUnknownDevice, true
	case errors.Is(err, errDeniedDevice):
		return reasonDeniedDevice, true
	case errors.Is(err, errBadHandshake):
		return reasonBadHandshake, true
	}
	return "", false
}

// refusal is what is known about a refused attempt.
type refusal struct {
	reason, path, remoteHost, tlsHash   string
	claimedID, claimedName              string
	clientKind, clientOS, clientVersion string
}

func refusalFromConn(c *conn, reason string) refusal {
	return refusal{reason: reason, path: c.path, remoteHost: c.remoteHost, tlsHash: c.tlsHash,
		claimedID: c.claimedID, claimedName: c.claimedName,
		clientKind: c.clientKind, clientOS: c.clientOS, clientVersion: c.clientVersion}
}

const (
	attemptRetention = 30 * 24 * time.Hour
	attemptMaxRows   = 5000
	attemptDefault   = 200
	// Alerts fire when a source's count in the last 24 hours reaches one of these.
	attemptWindow = 24 * time.Hour
)

var attemptAlertAt = map[int]bool{1: true, 5: true, 25: true, 100: true}

// attemptThrottle keeps a connection flood from writing a database row per request.
type attemptThrottle struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func (t *attemptThrottle) allow(key string, now time.Time, every time.Duration) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.last == nil {
		t.last = map[string]time.Time{}
	}
	if prev, ok := t.last[key]; ok && now.Sub(prev) < every {
		return false
	}
	if len(t.last) > 4096 {
		t.last = map[string]time.Time{}
	}
	t.last[key] = now
	return true
}

// recordRefusal stores a refused attempt, logs it, and tells the LAN admins at the
// escalation points (first, then 5th, 25th, 100th from the same source in 24 hours).
func (s *Server) recordRefusal(r refusal) {
	now := time.Now()
	if r.reason == reasonRateLimited && !s.attemptThrottle.allow(r.path+"|"+r.remoteHost, now, time.Minute) {
		return
	}
	n, err := s.store.recordRefused(r, now)
	if err != nil {
		s.log.Warn("could not record refused attempt", "reason", r.reason, "err", err)
	}
	s.log.Warn("connection refused", "reason", r.reason, "path", r.path, "remote", r.remoteHost,
		"claimed", r.claimedID, "count24h", n)
	if !attemptAlertAt[n] {
		return
	}
	if r.claimedID != "" && n != 1 && (r.reason == reasonBadPassphrase || r.reason == reasonUnknownDevice || r.reason == reasonDeniedDevice) {
		return // the failed-attempt warnings (see strike) cover these
	}
	alert := proto.AdminAlert{Kind: "refused_attempt", DeviceID: r.claimedID, Name: r.claimedName,
		Match: r.reason, Path: r.path, Count: n, TS: now.Unix()}
	for _, oc := range s.readyConns(nil) {
		if oc.admin && adminPathOK(oc.path) {
			oc.trySend(proto.TypeAdminAlert, "", alert)
		}
	}
}

// recordRefused inserts a row, prunes old ones and returns how many attempts from the
// same path, reason and source are on record in the last 24 hours (this one included).
func (s *serverStore) recordRefused(r refusal, now time.Time) (int, error) {
	if _, err := s.db.Exec(`
INSERT INTO refused_attempts (ts, reason, path, remote_host, tls_hash, claimed_id, claimed_name, client_kind, client_os, client_ver)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, now.Unix(), r.reason, r.path, r.remoteHost, r.tlsHash,
		r.claimedID, r.claimedName, r.clientKind, r.clientOS, r.clientVersion); err != nil {
		return 0, fmt.Errorf("servercore: record refused attempt: %w", err)
	}
	_, _ = s.db.Exec(`DELETE FROM refused_attempts WHERE ts < ?`, now.Add(-attemptRetention).Unix())
	_, _ = s.db.Exec(`DELETE FROM refused_attempts WHERE id <= (SELECT MAX(id) FROM refused_attempts) - ?`, attemptMaxRows)
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM refused_attempts WHERE reason = ? AND path = ? AND remote_host = ? AND ts >= ?`,
		r.reason, r.path, r.remoteHost, now.Add(-attemptWindow).Unix()).Scan(&n)
	return n, err
}

// listAttempts returns the newest refused attempts (revoked-device attempts included)
// and the number kept per "path/reason".
func (s *serverStore) listAttempts(limit int) ([]proto.AttemptRecord, map[string]int, error) {
	rows, err := s.db.Query(`
SELECT ts, reason, path, remote_host, tls_hash, claimed_id, claimed_name, client_kind, client_os, client_ver FROM refused_attempts
UNION ALL
SELECT ts, 'revoked_device', path, remote_host, tls_hash, COALESCE(NULLIF(new_id, ''), device_id), new_name, client_kind, client_os, ''
FROM revoked_attempts
ORDER BY ts DESC LIMIT ?`, limit)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := []proto.AttemptRecord{}
	for rows.Next() {
		var a proto.AttemptRecord
		if err := rows.Scan(&a.TS, &a.Reason, &a.Path, &a.RemoteHost, &a.TLSHash, &a.ClaimedID, &a.ClaimedName,
			&a.ClientKind, &a.ClientOS, &a.ClientVersion); err != nil {
			return nil, nil, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	totals := map[string]int{}
	trows, err := s.db.Query(`
SELECT path, reason, COUNT(*) FROM (
	SELECT path, reason FROM refused_attempts UNION ALL SELECT path, 'revoked_device' FROM revoked_attempts)
GROUP BY path, reason`)
	if err != nil {
		return out, nil, err
	}
	defer trows.Close()
	for trows.Next() {
		var p, r string
		var n int
		if err := trows.Scan(&p, &r, &n); err != nil {
			return out, nil, err
		}
		totals[p+"/"+r] = n
	}
	return out, totals, trows.Err()
}

// handleAdminAttempts returns the refused-attempt history to a signed admin request.
func (s *Server) handleAdminAttempts(c *conn, env *proto.Envelope) {
	if !s.requireReady(c, env.ID) {
		return
	}
	var req proto.AdminAttempts
	if len(env.Data) > 0 {
		_ = env.Unmarshal(&req)
	}
	if !s.adminAllowed(c, env, proto.TypeAdminAttempts, "", req.Auth, false) {
		return
	}
	limit := req.Limit
	if limit <= 0 || limit > attemptMaxRows {
		limit = attemptDefault
	}
	list, totals, err := s.store.listAttempts(limit)
	if err != nil {
		c.sendError(env.ID, proto.ErrInternal, err.Error())
		return
	}
	c.trySend(proto.TypeAdminAttemptList, env.ID, proto.AdminAttemptList{Attempts: list, Totals: totals})
}

// rateLimitedRefusal records a connection turned away before any handshake.
func (s *Server) rateLimitedRefusal(r *http.Request) {
	s.recordRefusal(refusal{reason: reasonRateLimited, path: pathLabel(r), remoteHost: hostOnly(r.RemoteAddr)})
}
