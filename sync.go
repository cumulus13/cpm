package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// syncMsg is the one JSON envelope used on the WebSocket (see docs/SYNC.md).
type syncMsg struct {
	Type     string   `json:"type"`
	ID       string   `json:"id,omitempty"`
	Entries  []Entry  `json:"entries,omitempty"`
	Entry    *Entry   `json:"entry,omitempty"`
	Live     bool     `json:"live,omitempty"`
	Cursor   int64    `json:"cursor"`
	Accepted int      `json:"accepted,omitempty"`
	UIDs     []string `json:"uids,omitempty"`
	Server   string   `json:"server,omitempty"`
	Error    string   `json:"error,omitempty"`
}

// ---- Hub: fans out every change (new, pinned, deleted) to connected devices ----

// Hub watches the revision counter. In-process writers call Kick for immediate delivery;
// other processes writing the same database (e.g. the CLI) are picked up by the 1 s poll.
type Hub struct {
	st     *Store
	mu     sync.Mutex
	subs   map[chan Entry]struct{}
	kickCh chan struct{}
}

func NewHub(st *Store) *Hub {
	return &Hub{st: st, subs: map[chan Entry]struct{}{}, kickCh: make(chan struct{}, 1)}
}

func (h *Hub) Kick() {
	select {
	case h.kickCh <- struct{}{}:
	default:
	}
}

func (h *Hub) Subscribe() chan Entry {
	ch := make(chan Entry, 256)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch
}

func (h *Hub) Unsubscribe(ch chan Entry) {
	h.mu.Lock()
	if _, ok := h.subs[ch]; ok {
		delete(h.subs, ch)
		close(ch)
	}
	h.mu.Unlock()
}

func (h *Hub) broadcast(e Entry) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- e:
		default: // too slow: drop it; the device reconnects and replays from its cursor
			delete(h.subs, ch)
			close(ch)
		}
	}
}

func (h *Hub) Run(ctx context.Context) {
	last := h.st.CurrentRev()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-h.kickCh:
		}
		for {
			es, err := h.st.Since(last, 500)
			if err != nil || len(es) == 0 {
				break
			}
			for _, e := range es {
				h.broadcast(e)
				last = e.Rev
			}
			if len(es) < 500 {
				break
			}
		}
	}
}

// ---- push / pull shared by REST and WebSocket ----

func (s *Server) applyPush(es []Entry, device string) (uids []string, cursor int64, err error) {
	if len(es) > 500 {
		es = es[:500]
	}
	inserted, err := s.st.Upsert(es, device)
	if err != nil {
		return nil, 0, err
	}
	for _, e := range inserted {
		s.notify(e)
	}
	s.invalidate()
	s.hub.Kick()
	for _, e := range es {
		if e.UID != "" {
			uids = append(uids, e.UID)
		}
	}
	return uids, s.st.CurrentRev(), nil
}

// GET /api/sync?since=REV&limit=N  -> changes after REV, tombstones included.
func (s *Server) syncPull(w http.ResponseWriter, r *http.Request, _ string) {
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	limit := intParam(r, "limit", 500)
	if limit < 1 || limit > 1000 {
		limit = 500
	}
	es, err := s.st.Since(since, limit)
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	cur := since
	if len(es) > 0 {
		cur = es[len(es)-1].Rev
	}
	writeJSON(w, 200, map[string]any{"entries": es, "cursor": cur, "more": len(es) == limit, "head": s.st.CurrentRev()})
}

// POST /api/sync {device, entries:[...]} -> idempotent merge by uid.
func (s *Server) syncPush(w http.ResponseWriter, r *http.Request, name string) {
	var b struct {
		Device  string  `json:"device"`
		Entries []Entry `json:"entries"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&b); err != nil {
		httpErr(w, 400, "bad json")
		return
	}
	if b.Device == "" {
		b.Device = strings.TrimPrefix(name, "session:")
	}
	uids, cur, err := s.applyPush(b.Entries, b.Device)
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"accepted": len(uids), "uids": uids, "cursor": cur})
}

// ---- WebSocket ----

var upgrader = websocket.Upgrader{ReadBufferSize: 8192, WriteBufferSize: 8192}

const (
	wsPingEvery = 25 * time.Second
	wsPongWait  = 70 * time.Second
)

// GET /api/ws?since=REV&device=NAME  (Authorization: Bearer TOKEN, or ?token= for clients that
// cannot set headers). Replays changes after `since` (flagged live=false), then streams live.
func (s *Server) wsHandler(w http.ResponseWriter, r *http.Request) {
	tok := tokenFrom(r)
	if tok == "" {
		tok = r.URL.Query().Get("token")
	}
	name, ok := s.st.CheckToken(tok)
	if !ok {
		httpErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	device := r.URL.Query().Get("device")
	if device == "" {
		device = strings.TrimPrefix(name, "session:")
	}
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade already answered
	}
	defer conn.Close()
	conn.SetReadLimit(4 << 20)
	_ = conn.SetReadDeadline(time.Now().Add(wsPongWait))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(wsPongWait)) })

	out := make(chan syncMsg, 64)
	quit := make(chan struct{})
	var once sync.Once
	stop := func() { once.Do(func() { close(quit) }) }
	send := func(m syncMsg) bool {
		select {
		case out <- m:
			return true
		case <-quit:
			return false
		}
	}
	sub := s.hub.Subscribe()
	defer s.hub.Unsubscribe(sub)

	wdone := make(chan struct{})
	go func() { // the only writer
		defer close(wdone)
		ping := time.NewTicker(wsPingEvery)
		defer ping.Stop()
		for {
			select {
			case m := <-out:
				_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if err := conn.WriteJSON(m); err != nil {
					stop()
					return
				}
			case <-ping.C:
				_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
					stop()
					return
				}
			case <-quit:
				return
			}
		}
	}()

	go func() { // replay, then live
		head := s.st.CurrentRev()
		sent := since
		if since <= 0 {
			sent = head // a device with no cursor starts from now; history comes from GET /api/sync
		}
		if !send(syncMsg{Type: "hello", Server: version, Cursor: head}) {
			return
		}
		for {
			es, err := s.st.Since(sent, 500)
			if err != nil {
				send(syncMsg{Type: "error", Error: err.Error()})
				stop()
				return
			}
			for i := range es {
				if !send(syncMsg{Type: "entry", Entry: &es[i], Cursor: es[i].Rev}) {
					return
				}
				sent = es[i].Rev
			}
			if len(es) < 500 {
				break
			}
		}
		for {
			select {
			case e, ok := <-sub:
				if !ok {
					stop()
					return
				}
				if e.Rev <= sent {
					continue
				}
				sent = e.Rev
				if !send(syncMsg{Type: "entry", Entry: &e, Live: true, Cursor: e.Rev}) {
					return
				}
			case <-quit:
				return
			}
		}
	}()

	for { // reader
		var m syncMsg
		if err := conn.ReadJSON(&m); err != nil {
			break
		}
		_ = conn.SetReadDeadline(time.Now().Add(wsPongWait))
		switch m.Type {
		case "ping":
			send(syncMsg{Type: "pong", Cursor: s.st.CurrentRev()})
		case "push":
			uids, cur, err := s.applyPush(m.Entries, device)
			if err != nil {
				send(syncMsg{Type: "error", ID: m.ID, Error: err.Error()})
				continue
			}
			send(syncMsg{Type: "ack", ID: m.ID, Accepted: len(uids), UIDs: uids, Cursor: cur})
		}
	}
	stop()
	<-wdone
}
