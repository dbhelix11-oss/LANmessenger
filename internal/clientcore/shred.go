package clientcore

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"lanmessenger/internal/proto"
)

// ErrShredded ends the connection loop: this client's data was destroyed on the relay's order.
var ErrShredded = errors.New("clientcore: local data was shredded on the administrator's order")

// handleShred carries out a relay shred order: it answers "done" first (the connection is about to
// become useless), then destroys the local data. There is no prompt and no notice before it runs.
func (c *Client) handleShred(ctx context.Context, w *wsConn, o proto.ShredOrder) {
	if o.OrderID != "" {
		sctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_ = w.send(sctx, proto.TypeShredDone, "", proto.ShredDone{OrderID: o.OrderID})
		cancel()
	}
	c.shredLocal(o.Kind)
	c.emit(Event{Kind: EventShredded, Name: o.Kind})
}

func (c *Client) isShredded() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.shredded
}

// shredLocal overwrites with zeros and deletes this device's messenger data: the identity, the saved
// passphrase, the settings, the message database and the files received (for a profile shred, also
// the whole default downloads folder). On the desktop a user and a profile are the same thing.
func (c *Client) shredLocal(kind string) {
	c.mu.Lock()
	c.shredded = true
	cancel := c.runCancel
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}

	// Files received or sent are named in the history; collect them before the database goes.
	var files []string
	if rows, err := c.store.db.Query(`SELECT body FROM messages WHERE kind = ?`, string(proto.InnerFileOffer)); err == nil {
		for rows.Next() {
			var body string
			if rows.Scan(&body) == nil {
				if m, err := DecodeFileMeta(body); err == nil && m.Path != "" && m.Status != "" {
					files = append(files, m.Path, m.Path+".part")
				}
			}
		}
		rows.Close()
	}
	_ = c.store.Close()

	dir := c.cfg.Dir()
	for _, f := range files {
		shredFile(f)
	}
	if kind == proto.ShredProfile {
		if dl := c.cfg.DownloadsDir; dl == "" || filepath.Base(dl) == "lanmessenger" {
			if d, err := c.cfg.ResolvedDownloadsDir(); err == nil && filepath.Base(d) == "lanmessenger" {
				shredTree(d)
			}
		}
	}
	if dir != "" {
		shredTree(dir)
	}
}

// shredTree shreds every file under dir and removes the directories.
func shredTree(dir string) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			shredFile(p)
		}
		return nil
	})
	_ = os.RemoveAll(dir)
}

// shredFile overwrites a file with zeros, flushes it, then deletes it. (On journaling or flash storage an
// overwrite is not a guarantee against forensic recovery; it removes the data from ordinary reach.)
func shredFile(path string) {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err == nil {
		if st, serr := f.Stat(); serr == nil {
			zero := make([]byte, 64*1024)
			for left := st.Size(); left > 0; {
				n := int64(len(zero))
				if left < n {
					n = left
				}
				if _, werr := f.Write(zero[:n]); werr != nil {
					break
				}
				left -= n
			}
			_ = f.Sync()
		}
		_ = f.Close()
	}
	_ = os.Remove(path)
}
