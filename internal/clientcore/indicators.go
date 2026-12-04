package clientcore

import (
	"context"
	"sync"
	"time"

	"lanmessenger/internal/proto"
)

// Typing indicators and read receipts.
//
// Both travel as sealed inner messages, so the relay cannot see or filter them. The admin's
// "typing indicators off" setting reaches clients in the ready frame and in settings_update;
// an honest client then neither sends nor shows typing. Read receipts have no relay switch:
// every client sends them, except that the person using this device may turn their own off
// (the GUI offers that only inside admin mode).

const (
	typingEvery     = 3 * time.Second  // at most one typing message per peer in this time
	typingShowFor   = 6 * time.Second  // "typing…" disappears if nothing newer arrives
	typingStaleAge  = 15 * time.Second // a typing message older than this (queued offline) is ignored
	receiptWindow   = 7 * 24 * time.Hour
	receiptMaxBatch = 100
)

type indicators struct {
	mu         sync.Mutex
	noTyping   bool
	noReceipts bool
	lastSent   map[string]time.Time
	timers     map[string]*time.Timer
}

func (c *Client) setNoTyping(v bool) {
	c.ind.mu.Lock()
	c.ind.noTyping = v
	c.ind.mu.Unlock()
}

// TypingAllowed reports whether the relay currently allows typing indicators.
func (c *Client) TypingAllowed() bool {
	c.ind.mu.Lock()
	defer c.ind.mu.Unlock()
	return !c.ind.noTyping
}

// SetSendReadReceipts chooses whether this device tells senders their messages were read.
func (c *Client) SetSendReadReceipts(on bool) {
	c.ind.mu.Lock()
	c.ind.noReceipts = !on
	c.ind.mu.Unlock()
}

// SendReadReceipts reports whether this device sends read receipts.
func (c *Client) SendReadReceipts() bool {
	c.ind.mu.Lock()
	defer c.ind.mu.Unlock()
	return !c.ind.noReceipts
}

// NotifyTyping tells peerID that this person is typing. Call it on every keystroke; it
// sends at most one message every few seconds, and only when typing indicators are
// allowed, the relay link is up and the peer is online (a typing message to an offline
// peer would only be queued and arrive stale).
func (c *Client) NotifyTyping(peerID string) {
	if !c.TypingAllowed() || c.State() != StateReady {
		return
	}
	c.mu.RLock()
	pu, known := c.peerPresence[peerID]
	c.mu.RUnlock()
	if !known || !pu.Online {
		return
	}
	peer, err := c.store.getPeer(peerID)
	if err != nil || peer.State != proto.StateActive {
		return
	}
	w := c.currentConn()
	if w == nil {
		return
	}
	now := time.Now()
	c.ind.mu.Lock()
	if c.ind.lastSent == nil {
		c.ind.lastSent = map[string]time.Time{}
	}
	if last, ok := c.ind.lastSent[peerID]; ok && now.Sub(last) < typingEvery {
		c.ind.mu.Unlock()
		return
	}
	c.ind.lastSent[peerID] = now
	c.ind.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := c.sendInnerMsg(ctx, w, peer, proto.InnerTyping, proto.TypingBody{Active: true}); err != nil {
			c.log.Debug("typing send failed", "err", err)
		}
	}()
}

// handleTyping shows "typing" for a peer, unless indicators are off or the message is stale.
func (c *Client) handleTyping(ctx context.Context, w *wsConn, m proto.Msg) {
	c.ack(ctx, w, m.MsgID, m.From)
	if !c.TypingAllowed() {
		return
	}
	if m.TS > 0 && time.Since(time.UnixMilli(m.TS)) > typingStaleAge {
		return
	}
	c.ind.mu.Lock()
	if c.ind.timers == nil {
		c.ind.timers = map[string]*time.Timer{}
	}
	if t := c.ind.timers[m.From]; t != nil {
		t.Stop()
	}
	from := m.From
	c.ind.timers[from] = time.AfterFunc(typingShowFor, func() {
		c.emit(Event{Kind: EventTyping, PeerID: from, Typing: false})
	})
	c.ind.mu.Unlock()
	c.emit(Event{Kind: EventTyping, PeerID: from, Typing: true})
}

// MarkSeen records that the person has now seen the unread messages from peerID and,
// if this device sends read receipts, tells the sender. Call it when the conversation
// is open and the window is in front. Messages older than a week are marked without a
// receipt, so opening an old history does not announce itself.
func (c *Client) MarkSeen(ctx context.Context, peerID string) error {
	ids, err := c.store.unseenFrom(peerID, time.Now().Add(-receiptWindow))
	if err != nil {
		return err
	}
	if err := c.store.markSeen(peerID); err != nil {
		return err
	}
	if len(ids) == 0 || !c.SendReadReceipts() || c.State() != StateReady {
		return nil
	}
	peer, err := c.store.getPeer(peerID)
	if err != nil {
		return nil
	}
	w := c.currentConn()
	if w == nil {
		return nil
	}
	if len(ids) > receiptMaxBatch {
		ids = ids[len(ids)-receiptMaxBatch:]
	}
	return c.sendInnerMsg(ctx, w, peer, proto.InnerReceipt,
		proto.ReceiptBody{MsgID: ids[len(ids)-1], MsgIDs: ids, State: "read"})
}
