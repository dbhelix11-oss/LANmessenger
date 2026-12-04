package clientcore

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"lanmessenger/internal/proto"
	"lanmessenger/internal/stripmeta"
)

// chunkSize is the plaintext size of each file chunk. Sealed and base64-encoded
// it stays comfortably under the relay's default 2 MiB frame limit.
const chunkSize = 512 * 1024

// chunkEvery paces a sender: the relay allows each device only a few frames per window
// (20 per 10 s by default), so chunks go out at under two per second or the relay starts
// refusing them and the transfer breaks. About 0.9 MB/s at best.
const chunkEvery = 600 * time.Millisecond

// offerWait is how long a sender waits for the recipient to accept or decline.
const offerWait = 15 * time.Minute

var (
	// ErrFileDeclined: the recipient declined the file; nothing but the offer was sent.
	ErrFileDeclined = errors.New("clientcore: the recipient declined the file")
	// ErrFileUnanswered: no answer to the offer (their app may be offline or too old to ask).
	ErrFileUnanswered = errors.New("clientcore: the recipient did not answer the file offer")
)

// pendingOffer is an incoming file offer waiting for the person to accept or decline it.
type pendingOffer struct {
	offer  proto.FileOfferBody
	peerID string
	ts     int64
}

// FileMeta is the JSON body stored in a history [Message] of kind
// proto.InnerFileOffer. It describes a file transfer and its outcome.
type FileMeta struct {
	TransferID string `json:"transfer_id"`
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	MIME       string `json:"mime,omitempty"`
	SHA256     string `json:"sha256"`
	Status     string `json:"status"` // sending | receiving | received | failed
	Path       string `json:"path,omitempty"`
	// Note says what was done about hidden metadata: "metadata removed", or a warning that
	// this kind of file may still carry some.
	Note string `json:"note,omitempty"`
}

// DecodeFileMeta parses the body of a file-transfer history message.
func DecodeFileMeta(body string) (FileMeta, error) {
	var m FileMeta
	err := json.Unmarshal([]byte(body), &m)
	return m, err
}

func encodeFileMeta(m FileMeta) string {
	b, _ := json.Marshal(m)
	return string(b)
}

// inboundTransfer tracks a file being received.
type inboundTransfer struct {
	meta      proto.FileOfferBody
	peerID    string
	partPath  string
	finalPath string
	file      *os.File
	nextIndex int
	done      int64
	msgID     string // history message id (== transfer id)

	mu     sync.Mutex  // guards the fields below and the file (chunks and resumes come from different goroutines)
	paused bool        // no data is arriving: the connection dropped or the sender went quiet
	timer  *time.Timer // fires when no chunk has arrived for stallAfter
}

// stallAfter is how long a download may receive nothing before it is shown as paused.
const stallAfter = 30 * time.Second

// sendSession is an outgoing transfer that can still be asked to resume.
type sendSession struct{ resume chan int }

// resumeWindow is how long a sender keeps a finished-or-paused transfer ready to resume.
const resumeWindow = 30 * time.Minute

// SendFile encrypts and sends a file to peerID: a file_offer describing it,
// then the file split into sealed chunks. The client must be connected.
// It returns the transfer ID; progress arrives as EventFileProgress events.
func (c *Client) SendFile(ctx context.Context, peerID, path string) (string, error) {
	peer, err := c.store.getPeer(peerID)
	if err != nil {
		return "", ErrUnknownPeer
	}
	w := c.currentConn()
	if w == nil || c.State() != StateReady {
		return "", ErrNotReady
	}

	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("clientcore: stat file: %w", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("clientcore: %s is a directory", path)
	}
	if info.Size() > c.cfg.MaxFile() {
		return "", fmt.Errorf("clientcore: file is %d bytes, over the %d byte limit", info.Size(), c.cfg.MaxFile())
	}

	// Pictures lose their metadata (camera, GPS, time, author...) before anything is hashed or
	// sent; the original file is never touched. Other kinds are sent as they are, with a note.
	origPath := path
	sendPath, note, cleanup, err := c.prepareOutgoing(path, info.Size())
	if err != nil {
		return "", err
	}
	lingering := false
	defer func() {
		if !lingering {
			cleanup()
		}
	}()
	if st, err := os.Stat(sendPath); err == nil {
		info = st
	}

	sum, err := hashFile(sendPath)
	if err != nil {
		return "", err
	}

	path = origPath
	name := filepath.Base(path)
	mimeType := mime.TypeByExtension(filepath.Ext(path))
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	chunks := int((info.Size() + chunkSize - 1) / chunkSize)
	if chunks == 0 {
		chunks = 1 // a zero-byte file still sends one empty chunk
	}
	transferID := randID()

	offer := proto.FileOfferBody{
		TransferID:  transferID,
		Name:        name,
		Size:        info.Size(),
		MIME:        mimeType,
		SHA256:      sum,
		ChunkSize:   chunkSize,
		Chunks:      chunks,
		NeedsAccept: true,
	}

	// Record it in history up front so the UI can show a progress row.
	meta := FileMeta{
		TransferID: transferID, Name: name, Size: info.Size(), MIME: mimeType,
		SHA256: sum, Status: "waiting", Path: path, Note: note,
	}
	histMsg := Message{
		MsgID: transferID, PeerID: peerID, Direction: DirOut,
		Kind: proto.InnerFileOffer, Body: encodeFileMeta(meta),
		TS: nowMillis(), State: StateSent,
	}
	if _, err := c.store.insertMessage(histMsg); err != nil {
		return "", err
	}
	hm := histMsg
	c.emit(Event{Kind: EventMessage, PeerID: peerID, Message: &hm})

	// Nothing but the offer leaves this device until the recipient accepts.
	answer := make(chan bool, 1)
	c.transfersMu.Lock()
	c.replies[transferID] = answer
	c.transfersMu.Unlock()
	defer func() { c.transfersMu.Lock(); delete(c.replies, transferID); c.transfersMu.Unlock() }()

	if err := c.sendInnerMsg(ctx, w, peer, proto.InnerFileOffer, offer); err != nil {
		c.failOutboundTransfer(peerID, meta, err)
		return "", err
	}
	select {
	case ok := <-answer:
		if !ok {
			meta.Status = "declined"
			_ = c.updateFileMeta(peerID, DirOut, meta)
			c.emit(Event{Kind: EventFileProgress, PeerID: peerID, Progress: &FileProgress{
				TransferID: transferID, Name: name, Direction: DirOut, Done: 0, Total: info.Size(), Note: "declined",
			}})
			return "", ErrFileDeclined
		}
	case <-ctx.Done():
		c.failOutboundTransfer(peerID, meta, ctx.Err())
		return "", ctx.Err()
	case <-time.After(offerWait):
		meta.Status = "failed"
		_ = c.updateFileMeta(peerID, DirOut, meta)
		return "", ErrFileUnanswered
	}
	meta.Status = "sending"
	_ = c.updateFileMeta(peerID, DirOut, meta)
	c.emit(Event{Kind: EventFileProgress, PeerID: peerID, Progress: &FileProgress{
		TransferID: transferID, Name: name, Direction: DirOut, Done: 0, Total: info.Size(), Note: "started",
	}}) // lets the chat row change from "Waiting" to "Transferring"

	f, err := os.Open(sendPath)
	if err != nil {
		c.failOutboundTransfer(peerID, meta, err)
		return "", err
	}
	sess := &sendSession{resume: make(chan int, 1)}
	c.transfersMu.Lock()
	c.sends[transferID] = sess
	c.transfersMu.Unlock()
	keepOpen := false
	defer func() {
		if !keepOpen {
			f.Close()
			c.transfersMu.Lock()
			delete(c.sends, transferID)
			c.transfersMu.Unlock()
		}
	}()

	// A broken connection pauses the transfer; it carries on from where the receiver is when they ask.
	idx := 0
	for {
		serr := c.streamFrom(ctx, peer, f, &idx, chunks, transferID, name, info.Size(), note)
		if serr == nil {
			break
		}
		if ctx.Err() != nil {
			c.failOutboundTransfer(peerID, meta, ctx.Err())
			return "", ctx.Err()
		}
		meta.Status = "paused"
		_ = c.updateFileMeta(peerID, DirOut, meta)
		c.emit(Event{Kind: EventFileProgress, PeerID: peerID, Progress: &FileProgress{
			TransferID: transferID, Name: name, Direction: DirOut, Done: int64(idx) * chunkSize, Total: info.Size(), Note: "paused",
		}})
		next, ok := c.awaitResume(ctx, peer, sess, transferID)
		if !ok {
			c.failOutboundTransfer(peerID, meta, fmt.Errorf("the transfer stalled and was not resumed in time: %w", serr))
			return "", serr
		}
		idx = next
		meta.Status = "sending"
		_ = c.updateFileMeta(peerID, DirOut, meta)
		c.emit(Event{Kind: EventFileProgress, PeerID: peerID, Progress: &FileProgress{
			TransferID: transferID, Name: name, Direction: DirOut, Done: int64(idx) * chunkSize, Total: info.Size(), Note: "resumed",
		}})
	}

	meta.Status = "received" // fully handed to the relay; peer-side verified separately
	_ = c.updateFileMeta(peerID, DirOut, meta)
	c.emit(Event{Kind: EventFileProgress, PeerID: peerID, Progress: &FileProgress{
		TransferID: transferID, Name: name, Direction: DirOut, Done: info.Size(), Total: info.Size(), Complete: true, Note: note,
	}})
	// The last chunks may not have reached them; stay ready to resend until they say they have everything.
	keepOpen = true
	go c.lingerSend(peer, sess, f, chunks, transferID, name, info.Size(), note, cleanup)
	return transferID, nil
}

// streamFrom sends chunks idx..chunks-1, pacing them for the relay's frame limit. It stops at the first
// error with *idx at the next chunk still to send.
func (c *Client) streamFrom(ctx context.Context, peer Peer, f *os.File, idx *int, chunks int, transferID, name string, total int64, note string) error {
	if _, err := f.Seek(int64(*idx)*chunkSize, io.SeekStart); err != nil {
		return err
	}
	buf := make([]byte, chunkSize)
	next := time.Now()
	for *idx < chunks {
		if d := time.Until(next); d > 0 {
			select {
			case <-time.After(d):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		next = time.Now().Add(chunkEvery)
		n, readErr := io.ReadFull(f, buf)
		if readErr == io.ErrUnexpectedEOF || readErr == io.EOF {
			readErr = nil // last (short) chunk
		}
		if readErr != nil {
			return readErr
		}
		w := c.currentConn()
		if w == nil || c.State() != StateReady {
			return ErrNotReady
		}
		chunk := proto.FileChunkBody{TransferID: transferID, Index: *idx, Bytes: base64.StdEncoding.EncodeToString(buf[:n])}
		if err := c.sendInnerMsg(ctx, w, peer, proto.InnerFileChunk, chunk); err != nil {
			return err
		}
		*idx++
		done := int64(*idx) * chunkSize
		if done > total {
			done = total
		}
		c.emit(Event{Kind: EventFileProgress, PeerID: peer.DeviceID, Progress: &FileProgress{
			TransferID: transferID, Name: name, Direction: DirOut, Done: done, Total: total, Note: note,
		}})
	}
	return nil
}

// awaitResume waits for the receiver to ask for the transfer to continue, and meanwhile tells them (every few
// seconds, while connected) that this side is back. It returns the chunk to continue from.
func (c *Client) awaitResume(ctx context.Context, peer Peer, sess *sendSession, transferID string) (int, bool) {
	deadline := time.NewTimer(resumeWindow)
	defer deadline.Stop()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case n := <-sess.resume:
			return n, true
		case <-tick.C:
			if w := c.currentConn(); w != nil && c.State() == StateReady {
				pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				_ = c.sendInnerMsg(pctx, w, peer, proto.InnerFileResume, proto.FileResumeBody{TransferID: transferID, NextIndex: -1})
				cancel()
			}
		case <-ctx.Done():
			return 0, false
		case <-deadline.C:
			return 0, false
		}
	}
}

// lingerSend keeps a finished upload available for a while so a receiver that missed the end can ask for it again.
func (c *Client) lingerSend(peer Peer, sess *sendSession, f *os.File, chunks int, transferID, name string, total int64, note string, cleanup func()) {
	defer func() {
		f.Close()
		cleanup()
		c.transfersMu.Lock()
		delete(c.sends, transferID)
		c.transfersMu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), resumeWindow)
	defer cancel()
	for {
		select {
		case n := <-sess.resume:
			if n >= chunks {
				return // they have everything
			}
			idx := n
			for err := c.streamFrom(ctx, peer, f, &idx, chunks, transferID, name, total, note); err != nil; err = c.streamFrom(ctx, peer, f, &idx, chunks, transferID, name, total, note) {
				next, ok := c.awaitResume(ctx, peer, sess, transferID)
				if !ok {
					return
				}
				idx = next
			}
		case <-ctx.Done():
			return
		}
	}
}

// sendInnerMsg seals an inner payload for peer and sends it as one relay msg.
func (c *Client) sendInnerMsg(ctx context.Context, w *wsConn, peer Peer, kind proto.InnerKind, payload any) error {
	inner, err := proto.NewInner(kind, payload)
	if err != nil {
		return err
	}
	nonceB64, ctB64, err := c.sealInner(peer, inner)
	if err != nil {
		return err
	}
	return w.send(ctx, proto.TypeMsg, "", proto.Msg{
		To: peer.DeviceID, MsgID: randID(), Nonce: nonceB64, Ciphertext: ctB64, TS: nowMillis(),
	})
}

func (c *Client) failOutboundTransfer(peerID string, meta FileMeta, cause error) {
	meta.Status = "failed"
	_ = c.updateFileMeta(peerID, DirOut, meta)
	c.emitError(fmt.Errorf("file transfer %q failed: %w", meta.Name, cause))
}

// --- receiving --------------------------------------------------------

func (c *Client) handleFileOffer(ctx context.Context, w *wsConn, peer Peer, m proto.Msg, inner *proto.Inner) {
	var offer proto.FileOfferBody
	if err := inner.Unmarshal(&offer); err != nil {
		c.emitError(err)
		c.ack(ctx, w, m.MsgID, m.From)
		return
	}
	c.ack(ctx, w, m.MsgID, m.From)

	if offer.Size > c.cfg.MaxFile() {
		c.emitError(fmt.Errorf("declining %q from %s: %d bytes exceeds the limit", offer.Name, peer.DisplayName, offer.Size))
		_ = c.sendInnerMsg(ctx, w, peer, proto.InnerFileReply, proto.FileReplyBody{TransferID: offer.TransferID, Accepted: false})
		return
	}

	// Nothing is created on disk and the sender sends nothing more until the person accepts.
	c.transfersMu.Lock()
	c.offers[offer.TransferID] = pendingOffer{offer: offer, peerID: m.From, ts: m.TS}
	c.transfersMu.Unlock()

	meta := FileMeta{
		TransferID: offer.TransferID, Name: offer.Name, Size: offer.Size, MIME: offer.MIME,
		SHA256: offer.SHA256, Status: "offered",
	}
	hist := Message{
		MsgID: offer.TransferID, PeerID: m.From, Direction: DirIn,
		Kind: proto.InnerFileOffer, Body: encodeFileMeta(meta), TS: m.TS, State: StateReceived,
	}
	if _, err := c.store.insertMessage(hist); err == nil {
		hm := hist
		c.emit(Event{Kind: EventMessage, PeerID: m.From, Message: &hm})
	}
}

// AcceptFile accepts an offered file: it starts a download and tells the sender to go ahead.
func (c *Client) AcceptFile(ctx context.Context, peerID, transferID string) error {
	return c.AcceptFileAs(ctx, peerID, transferID, "")
}

// AcceptFileAs is AcceptFile with a chosen place to save: destPath is the full path of the file to
// write (the person picked it in a save dialog). Empty means the downloads folder under a fresh name.
func (c *Client) AcceptFileAs(ctx context.Context, peerID, transferID, destPath string) error {
	c.transfersMu.Lock()
	po, ok := c.offers[transferID]
	if ok && po.peerID == peerID {
		delete(c.offers, transferID)
	} else {
		ok = false
	}
	c.transfersMu.Unlock()
	if !ok {
		return errors.New("clientcore: that offer is no longer waiting (the app was restarted, or it was already answered)")
	}
	peer, err := c.store.getPeer(peerID)
	if err != nil {
		return ErrUnknownPeer
	}
	w := c.currentConn()
	if w == nil || c.State() != StateReady {
		c.transfersMu.Lock()
		c.offers[transferID] = po // still waiting: try again once connected
		c.transfersMu.Unlock()
		return ErrNotReady
	}
	offer := po.offer
	finalPath := destPath
	if finalPath == "" {
		downloads, derr := c.cfg.ResolvedDownloadsDir()
		if derr != nil {
			c.transfersMu.Lock()
			c.offers[transferID] = po
			c.transfersMu.Unlock()
			return derr
		}
		finalPath = uniquePath(filepath.Join(downloads, sanitizeName(offer.Name)))
	}
	partPath := finalPath + ".part"
	f, err := os.Create(partPath)
	if err != nil {
		c.transfersMu.Lock()
		c.offers[transferID] = po // nothing was started: let the person choose another place
		c.transfersMu.Unlock()
		return fmt.Errorf("clientcore: create download file: %w", err)
	}
	tr := &inboundTransfer{
		meta: offer, peerID: peerID, partPath: partPath, finalPath: finalPath,
		file: f, msgID: offer.TransferID,
	}
	c.transfersMu.Lock()
	c.transfers[offer.TransferID] = tr
	c.transfersMu.Unlock()
	tr.mu.Lock()
	tr.timer = time.AfterFunc(stallAfter, func() { c.markInboundPaused(tr) }) // nothing arriving at all also counts as stalled
	tr.mu.Unlock()
	meta := FileMeta{
		TransferID: offer.TransferID, Name: offer.Name, Size: offer.Size, MIME: offer.MIME,
		SHA256: offer.SHA256, Status: "receiving", Path: finalPath,
	}
	_ = c.updateFileMeta(peerID, DirIn, meta)
	if err := c.sendInnerMsg(ctx, w, peer, proto.InnerFileReply, proto.FileReplyBody{TransferID: offer.TransferID, Accepted: true}); err != nil {
		c.abortInbound(tr, err)
		return err
	}
	c.emit(Event{Kind: EventFileProgress, PeerID: peerID, Progress: &FileProgress{
		TransferID: offer.TransferID, Name: offer.Name, Direction: DirIn, Done: 0, Total: offer.Size,
	}})
	return nil
}

// DeclineFile refuses an offered file; the sender is told and nothing is downloaded.
func (c *Client) DeclineFile(ctx context.Context, peerID, transferID string) error {
	c.transfersMu.Lock()
	po, ok := c.offers[transferID]
	if ok && po.peerID == peerID {
		delete(c.offers, transferID)
	} else {
		ok = false
	}
	c.transfersMu.Unlock()
	offer := po.offer
	stale := false
	if ok {
		meta := FileMeta{TransferID: offer.TransferID, Name: offer.Name, Size: offer.Size, MIME: offer.MIME, SHA256: offer.SHA256, Status: "declined"}
		_ = c.updateFileMeta(peerID, DirIn, meta)
		c.emit(Event{Kind: EventFileProgress, PeerID: peerID, Progress: &FileProgress{
			TransferID: offer.TransferID, Name: offer.Name, Direction: DirIn, Total: offer.Size, Note: "declined",
		}})
	} else {
		// An old request (the app was restarted since, so the offer is no longer kept): still mark it declined in the history.
		var body string
		if c.store.db.QueryRow(`SELECT body FROM messages WHERE msg_id = ? AND peer_id = ? AND direction = ?`, transferID, peerID, string(DirIn)).Scan(&body) == nil {
			if meta, err := DecodeFileMeta(body); err == nil && meta.Status == "offered" {
				meta.Status = "declined"
				_ = c.updateFileMeta(peerID, DirIn, meta)
				stale = true
				c.emit(Event{Kind: EventFileProgress, PeerID: peerID, Progress: &FileProgress{
					TransferID: transferID, Name: meta.Name, Direction: DirIn, Total: meta.Size, Note: "declined",
				}})
			}
		}
	}
	peer, err := c.store.getPeer(peerID)
	if err != nil {
		return ErrUnknownPeer
	}
	if w := c.currentConn(); w != nil && c.State() == StateReady {
		err := c.sendInnerMsg(ctx, w, peer, proto.InnerFileReply, proto.FileReplyBody{TransferID: transferID, Accepted: false})
		if stale {
			return nil // the sender probably gave up long ago; the row is already marked, no error to show
		}
		return err
	}
	if stale {
		return nil
	}
	return ErrNotReady
}

// handleFileReply delivers the recipient's answer to the SendFile call waiting for it.
func (c *Client) handleFileReply(ctx context.Context, w *wsConn, m proto.Msg, inner *proto.Inner) {
	c.ack(ctx, w, m.MsgID, m.From)
	var r proto.FileReplyBody
	if err := inner.Unmarshal(&r); err != nil {
		return
	}
	// Answering the offer (accept or decline) counts as having read it.
	if err := c.store.setMessageState(r.TransferID, m.From, DirOut, StateRead); err == nil {
		c.emit(Event{Kind: EventMessageState, PeerID: m.From, MsgID: r.TransferID, MsgState: StateRead})
	}
	c.transfersMu.Lock()
	ch := c.replies[r.TransferID]
	c.transfersMu.Unlock()
	if ch != nil {
		select {
		case ch <- r.Accepted:
		default:
		}
	}
}

func (c *Client) handleFileChunk(ctx context.Context, w *wsConn, m proto.Msg, inner *proto.Inner) {
	var chunk proto.FileChunkBody
	if err := inner.Unmarshal(&chunk); err != nil {
		c.emitError(err)
		c.ack(ctx, w, m.MsgID, m.From)
		return
	}
	c.ack(ctx, w, m.MsgID, m.From)

	c.transfersMu.Lock()
	tr := c.transfers[chunk.TransferID]
	c.transfersMu.Unlock()
	if tr == nil {
		c.transfersMu.Lock()
		_, waiting := c.offers[chunk.TransferID]
		c.transfersMu.Unlock()
		if waiting {
			return // an older sender that did not wait for the answer: ignore until the person accepts
		}
		c.emitError(fmt.Errorf("clientcore: file chunk for unknown transfer %s", chunk.TransferID))
		return
	}

	tr.mu.Lock()
	switch {
	case chunk.Index < tr.nextIndex:
		tr.mu.Unlock()
		return // a repeat of a chunk already written (the sender started over): harmless
	case chunk.Index > tr.nextIndex:
		next := tr.nextIndex
		tr.mu.Unlock()
		c.markInboundPaused(tr) // a chunk went missing: ask for the gap again instead of giving up
		go c.sendResume(tr, next)
		return
	}
	raw, err := base64.StdEncoding.DecodeString(chunk.Bytes)
	if err != nil {
		tr.mu.Unlock()
		c.abortInbound(tr, fmt.Errorf("bad chunk encoding: %w", err))
		return
	}
	if _, err := tr.file.Write(raw); err != nil {
		tr.mu.Unlock()
		c.abortInbound(tr, err)
		return
	}
	tr.nextIndex++
	tr.done += int64(len(raw))
	wasPaused := tr.paused
	tr.paused = false
	finished := tr.nextIndex >= tr.meta.Chunks
	if tr.timer != nil {
		tr.timer.Stop()
	}
	if !finished {
		tr.timer = time.AfterFunc(stallAfter, func() { c.markInboundPaused(tr) })
	}
	done := tr.done
	tr.mu.Unlock()

	if wasPaused {
		meta := FileMeta{TransferID: tr.meta.TransferID, Name: tr.meta.Name, Size: tr.meta.Size, MIME: tr.meta.MIME, SHA256: tr.meta.SHA256, Status: "receiving", Path: tr.finalPath}
		_ = c.updateFileMeta(tr.peerID, DirIn, meta)
	}
	c.emit(Event{Kind: EventFileProgress, PeerID: tr.peerID, Progress: &FileProgress{
		TransferID: tr.meta.TransferID, Name: tr.meta.Name, Direction: DirIn,
		Done: done, Total: tr.meta.Size, Note: map[bool]string{true: "resumed"}[wasPaused],
	}})
	if !finished {
		return
	}

	// All chunks in: finalize.
	c.transfersMu.Lock()
	delete(c.transfers, chunk.TransferID)
	c.transfersMu.Unlock()
	tr.mu.Lock()
	_ = tr.file.Close()
	tr.mu.Unlock()

	got, herr := hashFile(tr.partPath)
	meta := FileMeta{
		TransferID: tr.meta.TransferID, Name: tr.meta.Name, Size: tr.meta.Size,
		MIME: tr.meta.MIME, SHA256: tr.meta.SHA256, Path: tr.finalPath,
	}
	if herr != nil || got != tr.meta.SHA256 {
		_ = os.Remove(tr.partPath)
		meta.Status = "failed"
		_ = c.updateFileMeta(tr.peerID, DirIn, meta)
		c.emitError(fmt.Errorf("clientcore: %q failed integrity check (sha256 mismatch)", tr.meta.Name))
		return
	}
	if err := os.Rename(tr.partPath, tr.finalPath); err != nil {
		meta.Status = "failed"
		_ = c.updateFileMeta(tr.peerID, DirIn, meta)
		c.emitError(fmt.Errorf("clientcore: could not move completed download: %w", err))
		return
	}
	meta.Status = "received"
	_ = c.updateFileMeta(tr.peerID, DirIn, meta)
	c.emit(Event{Kind: EventFileProgress, PeerID: tr.peerID, Progress: &FileProgress{
		TransferID: tr.meta.TransferID, Name: tr.meta.Name, Direction: DirIn,
		Done: tr.meta.Size, Total: tr.meta.Size, Complete: true, Path: tr.finalPath,
	}})
	go c.sendResume(tr, tr.meta.Chunks) // tell the sender we have everything, so it can let go
}

// markInboundPaused shows a download as paused (no data arriving). It resumes by itself when chunks flow again.
func (c *Client) markInboundPaused(tr *inboundTransfer) {
	tr.mu.Lock()
	if tr.paused {
		tr.mu.Unlock()
		return
	}
	tr.paused = true
	done := tr.done
	if tr.timer != nil {
		tr.timer.Stop()
	}
	tr.mu.Unlock()
	meta := FileMeta{TransferID: tr.meta.TransferID, Name: tr.meta.Name, Size: tr.meta.Size, MIME: tr.meta.MIME, SHA256: tr.meta.SHA256, Status: "paused", Path: tr.finalPath}
	_ = c.updateFileMeta(tr.peerID, DirIn, meta)
	c.emit(Event{Kind: EventFileProgress, PeerID: tr.peerID, Progress: &FileProgress{
		TransferID: tr.meta.TransferID, Name: tr.meta.Name, Direction: DirIn, Done: done, Total: tr.meta.Size, Note: "paused",
	}})
}

// pauseAllInbound is called when the connection is lost.
func (c *Client) pauseAllInbound() {
	c.transfersMu.Lock()
	var all []*inboundTransfer
	for _, tr := range c.transfers {
		all = append(all, tr)
	}
	c.transfersMu.Unlock()
	for _, tr := range all {
		c.markInboundPaused(tr)
	}
}

// resumeAllInbound runs when the connection is back: every unfinished download asks its sender to carry on.
func (c *Client) resumeAllInbound(ctx context.Context) {
	c.transfersMu.Lock()
	var all []*inboundTransfer
	for _, tr := range c.transfers {
		all = append(all, tr)
	}
	c.transfersMu.Unlock()
	for _, tr := range all {
		tr.mu.Lock()
		next := tr.nextIndex
		tr.mu.Unlock()
		c.sendResume(tr, next)
	}
}

// sendResume tells the sender which chunk this side needs next.
func (c *Client) sendResume(tr *inboundTransfer, next int) {
	peer, err := c.store.getPeer(tr.peerID)
	if err != nil {
		return
	}
	w := c.currentConn()
	if w == nil || c.State() != StateReady {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = c.sendInnerMsg(ctx, w, peer, proto.InnerFileResume, proto.FileResumeBody{TransferID: tr.meta.TransferID, NextIndex: next})
}

// ResumeFile is the manual "Resume" for a paused download. It also restores a download that was interrupted
// by a restart of this app, if the partly downloaded file is still there.
func (c *Client) ResumeFile(ctx context.Context, peerID, transferID string) error {
	c.transfersMu.Lock()
	tr := c.transfers[transferID]
	c.transfersMu.Unlock()
	if tr == nil {
		var err error
		if tr, err = c.inboundFromHistory(peerID, transferID); err != nil {
			return err
		}
	}
	if tr.peerID != peerID {
		return errors.New("clientcore: that transfer belongs to someone else")
	}
	if w := c.currentConn(); w == nil || c.State() != StateReady {
		return ErrNotReady
	}
	tr.mu.Lock()
	next := tr.nextIndex
	tr.mu.Unlock()
	c.sendResume(tr, next)
	return nil
}

// inboundFromHistory rebuilds a download from its history row and the partly written file.
func (c *Client) inboundFromHistory(peerID, transferID string) (*inboundTransfer, error) {
	var body string
	err := c.store.db.QueryRow(`SELECT body FROM messages WHERE msg_id = ? AND peer_id = ? AND direction = ?`, transferID, peerID, string(DirIn)).Scan(&body)
	if err != nil {
		return nil, errors.New("clientcore: no such download")
	}
	meta, err := DecodeFileMeta(body)
	if err != nil || (meta.Status != "paused" && meta.Status != "receiving") || meta.Path == "" {
		return nil, errors.New("clientcore: that download cannot be resumed")
	}
	part := meta.Path + ".part"
	st, err := os.Stat(part)
	if err != nil {
		return nil, errors.New("clientcore: the partly downloaded file is gone, so it cannot be resumed")
	}
	chunks := int((meta.Size + chunkSize - 1) / chunkSize)
	if chunks == 0 {
		chunks = 1
	}
	next := int(st.Size() / chunkSize)
	if next > chunks {
		next = chunks
	}
	f, err := os.OpenFile(part, os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Truncate(int64(next) * chunkSize); err != nil { // cut back to a whole chunk
		f.Close()
		return nil, err
	}
	if _, err := f.Seek(int64(next)*chunkSize, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	tr := &inboundTransfer{
		meta:   proto.FileOfferBody{TransferID: transferID, Name: meta.Name, Size: meta.Size, MIME: meta.MIME, SHA256: meta.SHA256, ChunkSize: chunkSize, Chunks: chunks},
		peerID: peerID, partPath: part, finalPath: meta.Path, file: f, msgID: transferID,
		nextIndex: next, done: int64(next) * chunkSize, paused: true,
	}
	c.transfersMu.Lock()
	c.transfers[transferID] = tr
	c.transfersMu.Unlock()
	return tr, nil
}

// handleFileResume: from a receiver it restarts our upload at the chunk they need; from a sender (-1) it makes
// us say where our download stands.
func (c *Client) handleFileResume(ctx context.Context, w *wsConn, m proto.Msg, inner *proto.Inner) {
	c.ack(ctx, w, m.MsgID, m.From)
	var r proto.FileResumeBody
	if err := inner.Unmarshal(&r); err != nil {
		return
	}
	if r.NextIndex >= 0 {
		c.transfersMu.Lock()
		sess := c.sends[r.TransferID]
		c.transfersMu.Unlock()
		if sess != nil {
			select { // keep only the newest request
			case <-sess.resume:
			default:
			}
			select {
			case sess.resume <- r.NextIndex:
			default:
			}
		}
		return
	}
	c.transfersMu.Lock()
	tr := c.transfers[r.TransferID]
	c.transfersMu.Unlock()
	if tr == nil {
		if t, err := c.inboundFromHistory(m.From, r.TransferID); err == nil {
			tr = t
		}
	}
	if tr != nil && tr.peerID == m.From {
		tr.mu.Lock()
		next := tr.nextIndex
		tr.mu.Unlock()
		go c.sendResume(tr, next)
	}
}

func (c *Client) abortInbound(tr *inboundTransfer, cause error) {
	c.transfersMu.Lock()
	delete(c.transfers, tr.meta.TransferID)
	c.transfersMu.Unlock()
	tr.mu.Lock()
	if tr.timer != nil {
		tr.timer.Stop()
	}
	_ = tr.file.Close()
	tr.mu.Unlock()
	_ = os.Remove(tr.partPath)

	meta := FileMeta{
		TransferID: tr.meta.TransferID, Name: tr.meta.Name, Size: tr.meta.Size,
		MIME: tr.meta.MIME, SHA256: tr.meta.SHA256, Status: "failed", Path: tr.finalPath,
	}
	_ = c.updateFileMeta(tr.peerID, DirIn, meta)
	c.emitError(fmt.Errorf("clientcore: incoming file %q aborted: %w", tr.meta.Name, cause))
}

// updateFileMeta rewrites the body of a file-transfer history message.
func (c *Client) updateFileMeta(peerID string, dir Direction, meta FileMeta) error {
	_, err := c.store.db.Exec(
		`UPDATE messages SET body = ? WHERE msg_id = ? AND peer_id = ? AND direction = ?`,
		encodeFileMeta(meta), meta.TransferID, peerID, string(dir))
	return err
}

// --- helpers ---------------------------------------------------------

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("clientcore: open for hashing: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("clientcore: hash file: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// sanitizeName strips any directory components and control characters from a
// sender-supplied filename so it can't escape the downloads directory.
func sanitizeName(name string) string {
	name = filepath.Base(filepath.FromSlash(name))
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "download"
	}
	return name
}

// uniquePath returns path if free, otherwise "name (2).ext", "name (3).ext", ...
func uniquePath(path string) string {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return path
	}
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	for i := 2; ; i++ {
		cand := fmt.Sprintf("%s (%d)%s", base, i, ext)
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand
		}
	}
}

// plainTextExt are file types that carry no hidden metadata worth warning about.
var plainTextExt = map[string]bool{".txt": true, ".md": true, ".csv": true, ".json": true, ".log": true}

// prepareOutgoing returns the path to send, a note about metadata, and a cleanup function.
// A recognised picture is rewritten without its metadata into a private temporary file;
// a damaged picture is refused rather than sent unchecked.
func (c *Client) prepareOutgoing(path string, size int64) (sendPath, note string, cleanup func(), err error) {
	cleanup = func() {}
	head := make([]byte, 16)
	f, err := os.Open(path)
	if err != nil {
		return "", "", cleanup, fmt.Errorf("clientcore: open file: %w", err)
	}
	n, _ := io.ReadFull(f, head)
	f.Close()
	if _, ok := stripmeta.Detect(head[:n]); !ok {
		if plainTextExt[strings.ToLower(filepath.Ext(path))] {
			return path, "", cleanup, nil
		}
		return path, "sent as is: this kind of file can carry hidden metadata (author, location, device)", cleanup, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", cleanup, fmt.Errorf("clientcore: read picture: %w", err)
	}
	clean, _, removed, err := stripmeta.Clean(data)
	if err != nil {
		return "", "", cleanup, fmt.Errorf("clientcore: not sent, because its metadata could not be removed safely: %w", err)
	}
	if !removed {
		return path, "no metadata found", cleanup, nil
	}
	tmp, err := os.CreateTemp(c.cfg.Dir(), "outgoing-*"+filepath.Ext(path)) // 0600
	if err != nil {
		return "", "", cleanup, err
	}
	cleanup = func() { _ = os.Remove(tmp.Name()) }
	if _, err := tmp.Write(clean); err != nil {
		tmp.Close()
		cleanup()
		return "", "", func() {}, err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return "", "", func() {}, err
	}
	return tmp.Name(), fmt.Sprintf("metadata removed (%d bytes of hidden data left out)", len(data)-len(clean)), cleanup, nil
}
