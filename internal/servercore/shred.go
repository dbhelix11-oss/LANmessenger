package servercore

import (
	"crypto/rand"
	"encoding/hex"
	"time"

	"lanmessenger/internal/proto"
)

// shredConfirmWait is how long the relay waits for "shred_done" before it tells the admin the
// order was sent but not confirmed.
const shredConfirmWait = 30 * time.Second

type shredOrder struct {
	DeviceID, OrderID, Kind, QueuedBy, Name string
	Auto                                    bool
	QueuedAt                                int64
}

func newOrderID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// putShred queues (replacing any earlier) a shred order for a device.
func (s *serverStore) putShred(o shredOrder) error {
	_, err := s.db.Exec(`INSERT INTO shred_orders (device_id, order_id, kind, auto, queued_by, queued_at, device_name)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(device_id) DO UPDATE SET order_id=excluded.order_id, kind=excluded.kind, auto=excluded.auto,
	queued_by=excluded.queued_by, queued_at=excluded.queued_at, device_name=excluded.device_name`,
		o.DeviceID, o.OrderID, o.Kind, boolInt(o.Auto), o.QueuedBy, o.QueuedAt, o.Name)
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *serverStore) getShred(deviceID string) (shredOrder, bool) {
	var o shredOrder
	var auto int
	err := s.db.QueryRow(`SELECT device_id, order_id, kind, auto, queued_by, queued_at, device_name FROM shred_orders WHERE device_id = ?`, deviceID).
		Scan(&o.DeviceID, &o.OrderID, &o.Kind, &auto, &o.QueuedBy, &o.QueuedAt, &o.Name)
	if err != nil {
		return shredOrder{}, false
	}
	o.Auto = auto == 1
	return o, true
}

func (s *serverStore) deleteShred(deviceID string) {
	_, _ = s.db.Exec(`DELETE FROM shred_orders WHERE device_id = ?`, deviceID)
}

// addStrike counts one more failed attempt in a row for a device id and returns the new total.
func (s *serverStore) addStrike(deviceID string, now int64) int {
	_, _ = s.db.Exec(`INSERT INTO strikes (device_id, n, last_ts) VALUES (?, 1, ?)
ON CONFLICT(device_id) DO UPDATE SET n = n + 1, last_ts = excluded.last_ts`, deviceID, now)
	var n int
	_ = s.db.QueryRow(`SELECT n FROM strikes WHERE device_id = ?`, deviceID).Scan(&n)
	return n
}

func (s *serverStore) clearStrikes(deviceID string) {
	_, _ = s.db.Exec(`DELETE FROM strikes WHERE device_id = ?`, deviceID)
}

// alertAdmins pushes an alert to every admin device connected over the LAN.
func (s *Server) alertAdmins(a proto.AdminAlert) {
	if a.TS == 0 {
		a.TS = time.Now().Unix()
	}
	for _, oc := range s.readyConns(nil) {
		if oc.admin && adminPathOK(oc.path) {
			oc.trySend(proto.TypeAdminAlert, "", a)
		}
	}
}

// handleAdminShred queues (kind user or profile) or cancels (kind cancel) a shred order.
func (s *Server) handleAdminShred(c *conn, env *proto.Envelope) {
	if !s.requireReady(c, env.ID) {
		return
	}
	var req proto.AdminShred
	if err := env.Unmarshal(&req); err != nil {
		c.sendError(env.ID, proto.ErrBadRequest, err.Error())
		return
	}
	if !s.adminAllowed(c, env, proto.TypeAdminShred, req.Kind+"|"+req.DeviceID, req.Auth, false) {
		return
	}
	switch req.Kind {
	case proto.ShredUser, proto.ShredProfile, proto.ShredCancel:
	default:
		c.sendError(env.ID, proto.ErrBadRequest, "unknown shred kind")
		return
	}
	target, err := s.store.getDevice(req.DeviceID)
	if err != nil {
		c.sendError(env.ID, proto.ErrNotFound, "no such device")
		return
	}
	if req.Kind == proto.ShredCancel {
		s.store.deleteShred(req.DeviceID)
		s.log.Info("admin cancelled a shred order", "via", c.deviceID, "device", req.DeviceID, "name", target.DisplayName)
		c.trySend(proto.TypeAdminOK, env.ID, nil)
		return
	}
	if req.DeviceID == c.deviceID {
		c.sendError(env.ID, proto.ErrBadRequest, "you cannot shred the device you are using")
		return
	}
	if target.State != proto.StateActive {
		c.sendError(env.ID, proto.ErrBadRequest, "only an active user can receive a shred (a revoked or waiting one cannot connect to get it)")
		return
	}
	o := shredOrder{DeviceID: req.DeviceID, OrderID: newOrderID(), Kind: req.Kind, QueuedBy: c.deviceID, Name: target.DisplayName, QueuedAt: time.Now().Unix()}
	if err := s.store.putShred(o); err != nil {
		c.sendError(env.ID, proto.ErrInternal, err.Error())
		return
	}
	s.log.Warn("admin queued a shred order", "via", c.deviceID, "device", req.DeviceID, "name", target.DisplayName, "kind", req.Kind)
	if tc, ok := s.lookupConn(req.DeviceID); ok && tc.isReady() {
		s.deliverShred(tc)
	}
	c.trySend(proto.TypeAdminOK, env.ID, nil)
}

// deliverShred sends a waiting order (if any) to a ready connection and watches for the answer.
func (s *Server) deliverShred(c *conn) {
	o, ok := s.store.getShred(c.deviceID)
	if !ok {
		return
	}
	c.trySend(proto.TypeShred, "", proto.ShredOrder{OrderID: o.OrderID, Kind: o.Kind, Auto: o.Auto})
	s.log.Warn("shred order sent", "device", o.DeviceID, "name", o.Name, "kind", o.Kind)
	time.AfterFunc(shredConfirmWait, func() {
		if cur, still := s.store.getShred(o.DeviceID); still && cur.OrderID == o.OrderID {
			s.alertAdmins(proto.AdminAlert{Kind: "shred_unconfirmed", DeviceID: o.DeviceID, Name: o.Name, Match: o.Kind})
		}
	})
}

// handleShredDone: the device carried the order out. The order is cleared and the admin is told, loudly.
func (s *Server) handleShredDone(c *conn, env *proto.Envelope) {
	if c.deviceID == "" {
		return
	}
	var d proto.ShredDone
	if err := env.Unmarshal(&d); err != nil {
		return
	}
	o, ok := s.store.getShred(c.deviceID)
	if !ok || o.OrderID != d.OrderID {
		return
	}
	s.store.deleteShred(c.deviceID)
	s.log.Warn("shred carried out", "device", o.DeviceID, "name", o.Name, "kind", o.Kind)
	// The identity that was just destroyed must never work again: revoke the registration. If a copy of it ever turns up,
	// each attempt is recorded and reported, and the third one is answered with a full shred.
	if target, err := s.store.getDevice(o.DeviceID); err == nil {
		if err := s.store.setDeviceState(o.DeviceID, proto.StateRevoked); err != nil {
			s.log.Warn("could not revoke a shredded registration", "device", o.DeviceID, "err", err)
		} else {
			s.broadcastDirectoryUpdate(target, true)
			c.close(proto.ErrForbidden, "shredded")
		}
	}
	a := proto.AdminAlert{Kind: "shred_done", DeviceID: o.DeviceID, Name: o.Name, Match: o.Kind}
	if o.Auto {
		a.Path = "auto"
	}
	s.alertAdmins(a)
}

// attemptStep is the spacing of the failed-attempt warnings (default 5: warnings at 5, 10 and 15).
func (s *Server) attemptStep() int {
	if s.cfg.AttemptWarnStep > 0 {
		return s.cfg.AttemptWarnStep
	}
	return 5
}

// strike counts a failed attempt that named a device id. It warns the admin at the 1st, 2nd and 3rd step and, from the
// third warning on, answers the connection with an automatic full-profile shred before the refusal (so call it BEFORE
// the error frame is sent). Nothing is proven about the caller: a copy of the app whose passphrase merely went out of
// date wipes itself too, which is accepted. A successful sign-in or an admin restore resets the count.
func (s *Server) strike(c *conn, deviceID, reason string) {
	if deviceID == "" {
		return
	}
	n := s.store.addStrike(deviceID, time.Now().Unix())
	step := s.attemptStep()
	name := c.claimedName
	if e, err := s.store.getDevice(deviceID); err == nil {
		name = e.DisplayName
	}
	shred := n >= 3*step
	if shred {
		_ = c.send(proto.TypeShred, "", proto.ShredOrder{OrderID: newOrderID(), Kind: proto.ShredProfile, Auto: true})
		s.log.Warn("automatic profile shred sent after repeated failed attempts", "device", deviceID, "name", name, "attempts", n)
	}
	if n == step || n == 2*step || n == 3*step {
		a := proto.AdminAlert{Kind: "failed_attempts", DeviceID: deviceID, Name: name, Match: reason, Path: c.path, Count: n}
		if n == 3*step {
			a.Signals = "shred"
		}
		s.alertAdmins(a)
	}
}
