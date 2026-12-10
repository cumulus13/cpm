package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

// agent shares this device's clipboard through a cpm server over one WebSocket:
//
//	local copy (monitor) --push--> server --live--> other devices --apply--> their clipboard
//
// Unsent items are kept (up to 1000) and re-sent after a reconnect; the server merges by uid, so
// re-sending is harmless. Items from other devices are applied only when received live, never from
// the replay after a reconnect (history stays available through the server).
type agent struct {
	cfg    *Config
	device string
	wsBase string // ws:// or wss:// base
	token  string
	dialer *websocket.Dialer
	mon    *monitorOpts
	apply  func(string) error
	logf   func(format string, args ...any)

	applyRemote atomic.Bool

	mu         sync.Mutex
	pending    []Entry
	cursor     int64
	savedAt    time.Time
	cursorFile string
	wake       chan struct{}
}

func newAgent(cfg *Config) (*agent, error) {
	if cfg.Remote.URL == "" || cfg.Remote.Token == "" {
		return nil, fmt.Errorf("set remote.url and remote.token first (cpm config set remote.url https://host:8787; cpm config set remote.token cpm_...)")
	}
	u, err := url.Parse(cfg.Remote.URL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("bad remote.url %q", cfg.Remote.URL)
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return nil, fmt.Errorf("remote.url must start with http:// or https://")
	}
	tc, err := clientTLS(cfg)
	if err != nil {
		return nil, err
	}
	a := &agent{
		cfg: cfg, device: cfg.DeviceName(), wsBase: strings.TrimRight(u.String(), "/"), token: cfg.Remote.Token,
		dialer: &websocket.Dialer{TLSClientConfig: tc, HandshakeTimeout: 10 * time.Second, Proxy: http.ProxyFromEnvironment},
		apply:  CopyClipboard,
		logf:   func(string, ...any) {},
		wake:   make(chan struct{}, 1),
	}
	a.applyRemote.Store(cfg.Sync.ApplyRemote)
	sum := sha1.Sum([]byte(cfg.Remote.URL + "|" + a.device))
	a.cursorFile = filepath.Join(ConfigDir(), "sync-"+hex.EncodeToString(sum[:4])+".cursor")
	if b, err := os.ReadFile(a.cursorFile); err == nil {
		a.cursor, _ = strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	}
	a.mon = &monitorOpts{cfg: cfg, add: a.enqueue}
	return a, nil
}

// enqueue is called by the monitor for every new local clipboard item.
func (a *agent) enqueue(e Entry) error {
	e.Device = a.device
	a.mu.Lock()
	a.pending = append(a.pending, e)
	if len(a.pending) > 1000 {
		a.pending = a.pending[len(a.pending)-1000:]
	}
	a.mu.Unlock()
	select {
	case a.wake <- struct{}{}:
	default:
	}
	return nil
}

func (a *agent) takeUnsent(sent map[string]bool, max int) []Entry {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []Entry
	for _, e := range a.pending {
		if !sent[e.UID] {
			out = append(out, e)
			if len(out) == max {
				break
			}
		}
	}
	return out
}

func (a *agent) ack(uids []string) {
	if len(uids) == 0 {
		return
	}
	done := make(map[string]bool, len(uids))
	for _, u := range uids {
		done[u] = true
	}
	a.mu.Lock()
	keep := a.pending[:0]
	for _, e := range a.pending {
		if !done[e.UID] {
			keep = append(keep, e)
		}
	}
	a.pending = keep
	a.mu.Unlock()
}

func (a *agent) advance(rev int64, force bool) {
	a.mu.Lock()
	if rev > a.cursor {
		a.cursor = rev
	}
	save := force || time.Since(a.savedAt) > 2*time.Second
	cur := a.cursor
	if save {
		a.savedAt = time.Now()
	}
	a.mu.Unlock()
	if save {
		_ = os.MkdirAll(filepath.Dir(a.cursorFile), 0o700)
		_ = os.WriteFile(a.cursorFile, []byte(strconv.FormatInt(cur, 10)), 0o600)
	}
}

func (a *agent) getCursor() int64 { a.mu.Lock(); defer a.mu.Unlock(); return a.cursor }

func (a *agent) onEntry(m syncMsg) {
	if m.Entry == nil {
		return
	}
	e := *m.Entry
	a.advance(e.Rev, false)
	if e.Device == a.device || e.Deleted || !m.Live || !a.applyRemote.Load() || e.Text == "" {
		return
	}
	if max := a.cfg.Sync.MaxBytes; max > 0 && len(e.Text) > max {
		return
	}
	a.mon.suppress(e.Text) // do not echo it back to the network
	if err := a.apply(e.Text); err != nil {
		a.logf("apply from %s failed: %v", e.Device, err)
		return
	}
	a.logf("received from %s (%d chars)", e.Device, len([]rune(e.Text)))
}

// session runs one WebSocket connection until it fails or ctx ends.
func (a *agent) session(ctx context.Context) (time.Duration, error) {
	start := time.Now()
	q := url.Values{"since": {strconv.FormatInt(a.getCursor(), 10)}, "device": {a.device}}
	hdr := http.Header{"Authorization": {"Bearer " + a.token}}
	conn, resp, err := a.dialer.DialContext(ctx, a.wsBase+"/api/ws?"+q.Encode(), hdr)
	if err != nil {
		if resp != nil {
			return 0, fmt.Errorf("%v (HTTP %d)", err, resp.StatusCode)
		}
		return 0, err
	}
	defer conn.Close()
	conn.SetReadLimit(4 << 20)
	_ = conn.SetReadDeadline(time.Now().Add(wsPongWait))
	conn.SetPingHandler(func(s string) error {
		_ = conn.SetReadDeadline(time.Now().Add(wsPongWait))
		return conn.WriteControl(websocket.PongMessage, []byte(s), time.Now().Add(5*time.Second))
	})

	sessCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	werr := make(chan error, 1)
	go func() { // the only data writer
		sent := map[string]bool{}
		flush := func() error {
			for {
				batch := a.takeUnsent(sent, 20)
				if len(batch) == 0 {
					return nil
				}
				_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if err := conn.WriteJSON(syncMsg{Type: "push", ID: strconv.FormatInt(time.Now().UnixNano(), 36), Entries: batch}); err != nil {
					return err
				}
				for _, e := range batch {
					sent[e.UID] = true
				}
			}
		}
		if err := flush(); err != nil { // resend what an earlier connection did not get acknowledged
			werr <- err
			return
		}
		for {
			select {
			case <-a.wake:
				if err := flush(); err != nil {
					werr <- err
					return
				}
			case <-sessCtx.Done():
				return
			}
		}
	}()
	go func() { // closing the connection unblocks the reader
		select {
		case <-sessCtx.Done():
		case <-werr:
			werr <- fmt.Errorf("write failed")
		}
		_ = conn.Close()
	}()

	connected := false
	for {
		var m syncMsg
		if err := conn.ReadJSON(&m); err != nil {
			a.advance(0, true)
			if ctx.Err() != nil {
				return time.Since(start), nil
			}
			return time.Since(start), err
		}
		_ = conn.SetReadDeadline(time.Now().Add(wsPongWait))
		switch m.Type {
		case "hello":
			if !connected {
				connected = true
				a.logf("connected to server %s as %q", m.Server, a.device)
			}
		case "entry":
			a.onEntry(m)
		case "ack":
			a.ack(m.UIDs)
			if len(m.UIDs) > 0 {
				a.logf("sent %d item(s)", len(m.UIDs))
			}
		case "error":
			a.logf("server error: %s", m.Error)
		}
	}
}

// run starts the clipboard monitor and keeps a connection open, reconnecting with backoff.
func (a *agent) run(ctx context.Context) {
	go a.mon.run(ctx)
	backoff := time.Second
	for ctx.Err() == nil {
		lasted, err := a.session(ctx)
		if ctx.Err() != nil {
			return
		}
		a.logf("disconnected: %v (retry in %v)", err, backoff)
		if lasted > 10*time.Second {
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func cmdSync(ui *UI, cfg *Config, args []string) int {
	for _, a := range args {
		switch a {
		case "--no-apply":
			cfg.Sync.ApplyRemote = false
		case "-h", "--help":
			fmt.Println("usage: cpm sync [--no-apply]\nShares this clipboard with the other devices of the same cpm server (needs remote.url + remote.token).")
			return 0
		default:
			fmt.Fprintf(os.Stderr, "unknown argument %q\n", a)
			return 2
		}
	}
	ag, err := newAgent(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, ui.bad("error:"), err)
		return 1
	}
	ag.logf = func(f string, v ...any) {
		fmt.Printf("%s %s\n", ui.dim(time.Now().Format("15:04:05")), fmt.Sprintf(f, v...))
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	fmt.Printf("%s sharing the clipboard with %s (apply incoming: %v). Ctrl+C to stop.\n",
		ui.icon("🔗", "*"), ui.hi(cfg.Remote.URL), ag.applyRemote.Load())
	ag.run(ctx)
	return 0
}
