package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type memClip struct {
	mu   sync.Mutex
	text string
	seq  uint64
}

func (m *memClip) set(t string) { m.mu.Lock(); m.text = t; m.seq++; m.mu.Unlock() }
func (m *memClip) get() string  { m.mu.Lock(); defer m.mu.Unlock(); return m.text }
func (m *memClip) read() (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.text, false, nil
}
func (m *memClip) sequence() (uint64, bool) { m.mu.Lock(); defer m.mu.Unlock(); return m.seq, true }

func waitFor(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if ok() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

type testEnv struct {
	srv   *Server
	st    *Store
	ts    *httptest.Server
	token string
	ctx   context.Context
}

func newEnv(t *testing.T, tlsServer bool) *testEnv {
	t.Helper()
	t.Setenv("CPM_HOME", t.TempDir())
	st := openTestStore(t)
	cfg := DefaultConfig()
	srv := NewServer(cfg, st)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go srv.hub.Run(ctx)
	go srv.worker(ctx)
	var ts *httptest.Server
	if tlsServer {
		ts = httptest.NewTLSServer(srv.routes())
	} else {
		ts = httptest.NewServer(srv.routes())
	}
	t.Cleanup(ts.Close)
	tok, err := st.NewToken("test-device", 0)
	if err != nil {
		t.Fatal(err)
	}
	return &testEnv{srv: srv, st: st, ts: ts, token: tok, ctx: ctx}
}

func (e *testEnv) do(t *testing.T, method, path string, body any, token string) (int, map[string]any) {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, e.ts.URL+path, rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := e.ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestRESTSync(t *testing.T) {
	env := newEnv(t, false)
	if code, _ := env.do(t, "GET", "/api/sync", nil, ""); code != 401 {
		t.Fatalf("unauthenticated sync: %d", code)
	}
	push := map[string]any{"device": "phone", "entries": []Entry{
		{UID: "p1", Text: "one", Source: "mobile"}, {UID: "p2", Text: "two", Source: "mobile"},
	}}
	code, out := env.do(t, "POST", "/api/sync", push, env.token)
	if code != 200 || out["accepted"].(float64) != 2 {
		t.Fatalf("push: %d %v", code, out)
	}
	env.do(t, "POST", "/api/sync", push, env.token) // idempotent
	code, out = env.do(t, "GET", "/api/sync?since=0", nil, env.token)
	es := out["entries"].([]any)
	if code != 200 || len(es) != 2 || es[0].(map[string]any)["device"] != "phone" {
		t.Fatalf("pull: %d %v", code, out)
	}
	cur := out["cursor"].(float64)
	if _, out = env.do(t, "GET", "/api/sync?since="+strings.TrimSuffix(strings.TrimSuffix(jsonNum(cur), ".0"), "."), nil, env.token); len(out["entries"].([]any)) != 0 {
		t.Fatalf("nothing new expected: %v", out)
	}
	push["entries"] = []Entry{{UID: "p1", Text: "one", Pinned: true}, {UID: "p2", Deleted: true}}
	env.do(t, "POST", "/api/sync", push, env.token)
	_, out = env.do(t, "GET", "/api/sync?since="+jsonNum(cur), nil, env.token)
	changes := out["entries"].([]any)
	if len(changes) != 2 {
		t.Fatalf("pin+delete changes: %v", changes)
	}
	// The web list hides tombstones.
	_, list := env.do(t, "GET", "/api/entries", nil, env.token)
	if list["total"].(float64) != 1 {
		t.Fatalf("list total %v", list["total"])
	}
}

func jsonNum(f float64) string { b, _ := json.Marshal(int64(f)); return string(b) }

func wsDial(t *testing.T, env *testEnv, query string, token string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	u := "ws" + strings.TrimPrefix(env.ts.URL, "http") + "/api/ws?" + query
	h := http.Header{}
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	}
	d := websocket.Dialer{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, HandshakeTimeout: 3 * time.Second}
	return d.Dial(u, h)
}

func readMsg(t *testing.T, c *websocket.Conn) syncMsg {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(4 * time.Second))
	var m syncMsg
	if err := c.ReadJSON(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestWebSocketReplayAndLive(t *testing.T) {
	env := newEnv(t, false)
	if _, resp, err := wsDial(t, env, "device=pc", ""); err == nil || resp == nil || resp.StatusCode != 401 {
		t.Fatalf("ws without token must be refused with 401: %v %v", err, resp)
	}
	c, _, err := wsDial(t, env, "device=pc", env.token)
	if err != nil {
		t.Fatal(err)
	}
	hello := readMsg(t, c)
	if hello.Type != "hello" {
		t.Fatalf("first message %+v", hello)
	}
	env.do(t, "POST", "/api/sync", map[string]any{"device": "phone", "entries": []Entry{{UID: "w1", Text: "live one"}}}, env.token)
	m := readMsg(t, c)
	if m.Type != "entry" || !m.Live || m.Entry.Text != "live one" || m.Entry.Device != "phone" {
		t.Fatalf("live entry: %+v", m)
	}
	cursor := m.Entry.Rev
	c.Close()

	env.do(t, "POST", "/api/sync", map[string]any{"device": "phone", "entries": []Entry{{UID: "w2", Text: "while offline"}}}, env.token)
	c2, _, err := wsDial(t, env, "device=pc&since="+jsonNum(float64(cursor)), env.token)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	readMsg(t, c2) // hello
	m = readMsg(t, c2)
	if m.Type != "entry" || m.Live || m.Entry.Text != "while offline" {
		t.Fatalf("replay entry (must be live=false): %+v", m)
	}
	// push over the socket is acknowledged with the uids
	c2.WriteJSON(syncMsg{Type: "push", ID: "x", Entries: []Entry{{UID: "w3", Text: "from socket"}}})
	for i := 0; i < 5; i++ {
		m = readMsg(t, c2)
		if m.Type == "ack" {
			break
		}
	}
	if m.Type != "ack" || m.ID != "x" || len(m.UIDs) != 1 || m.UIDs[0] != "w3" {
		t.Fatalf("ack: %+v", m)
	}
}

func startAgent(t *testing.T, env *testEnv, device string, apply bool) (*agent, *memClip) {
	t.Helper()
	cfg := DefaultConfig()
	cfg.Remote.URL, cfg.Remote.Token = env.ts.URL, env.token
	cfg.Sync.Device, cfg.Sync.ApplyRemote = device, apply
	a, err := newAgent(cfg)
	if err != nil {
		t.Fatal(err)
	}
	clip := &memClip{}
	a.apply = func(s string) error { clip.set(s); return nil }
	a.mon.readFn, a.mon.seqFn, a.mon.every = clip.read, clip.sequence, 20*time.Millisecond
	if env.ts.TLS != nil { // pinned self-signed certificate
		cfg.Remote.Fingerprint = certFingerprint(env.ts.Certificate().Raw)
		tc, err := clientTLS(cfg)
		if err != nil {
			t.Fatal(err)
		}
		a.dialer.TLSClientConfig = tc
	}
	ctx, cancel := context.WithCancel(env.ctx)
	t.Cleanup(cancel)
	go a.run(ctx)
	return a, clip
}

func serverEntries(env *testEnv) []Entry {
	es, _ := env.st.Since(0, 1000)
	return es
}

func TestAgentsShareClipboardWithoutEcho(t *testing.T) {
	env := newEnv(t, false)
	a, clipA := startAgent(t, env, "laptop", true)
	_, clipB := startAgent(t, env, "desktop", true)
	c, clipC := startAgent(t, env, "readonly", false)
	_ = c
	time.Sleep(300 * time.Millisecond) // let monitors prime and sockets connect

	clipA.set("hello from laptop")
	waitFor(t, 5*time.Second, "desktop to receive", func() bool { return clipB.get() == "hello from laptop" })
	time.Sleep(600 * time.Millisecond) // an echo would show up now
	if n := len(serverEntries(env)); n != 1 {
		t.Fatalf("expected exactly 1 stored entry (no echo loop), got %d: %+v", n, serverEntries(env))
	}
	if clipC.get() != "" {
		t.Fatal("apply_remote=false device must not touch its clipboard")
	}
	if clipA.get() != "hello from laptop" {
		t.Fatal("sender clipboard changed")
	}

	clipB.set("reply from desktop")
	waitFor(t, 5*time.Second, "laptop to receive", func() bool { return clipA.get() == "reply from desktop" })
	time.Sleep(600 * time.Millisecond)
	es := serverEntries(env)
	if len(es) != 2 || es[0].Device != "laptop" || es[1].Device != "desktop" {
		t.Fatalf("stored: %+v", es)
	}
	// identical consecutive copy is deduplicated end to end
	clipB.set("reply from desktop")
	time.Sleep(400 * time.Millisecond)
	if n := len(serverEntries(env)); n != 2 {
		t.Fatalf("duplicate stored: %d", n)
	}
	if a.getCursor() == 0 {
		t.Fatal("cursor not advanced")
	}
}

func TestAgentReconnectsAndResends(t *testing.T) {
	env := newEnv(t, false)
	_, clip := startAgent(t, env, "laptop", true)
	time.Sleep(300 * time.Millisecond)
	clip.set("before drop")
	waitFor(t, 4*time.Second, "first entry", func() bool { return len(serverEntries(env)) == 1 })
	env.ts.CloseClientConnections() // kill the websocket
	clip.set("after drop")
	waitFor(t, 8*time.Second, "entry after reconnect", func() bool { return len(serverEntries(env)) == 2 })
}

func TestTLSPinningAndWSS(t *testing.T) {
	env := newEnv(t, true)
	cfg := DefaultConfig()
	cfg.Remote.URL, cfg.Remote.Token = env.ts.URL, env.token

	c, _ := NewClientTLS(cfg, env.ts.URL, env.token)
	if _, _, err := c.List(Query{}); err == nil {
		t.Fatal("self-signed certificate must be rejected without a pin")
	}
	cfg.Remote.Fingerprint = "00:11:22"
	c, _ = NewClientTLS(cfg, env.ts.URL, env.token)
	if _, _, err := c.List(Query{}); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("wrong pin must fail with a mismatch, got %v", err)
	}
	cfg.Remote.Fingerprint = strings.ToUpper(certFingerprint(env.ts.Certificate().Raw)) // case/colon tolerant
	c, _ = NewClientTLS(cfg, env.ts.URL, env.token)
	if _, _, err := c.List(Query{}); err != nil {
		t.Fatalf("correct pin rejected: %v", err)
	}
	// sync over wss with the pin
	_, clip := startAgent(t, env, "laptop", true)
	time.Sleep(300 * time.Millisecond)
	clip.set("over wss")
	waitFor(t, 5*time.Second, "wss push", func() bool { return len(serverEntries(env)) == 1 })
}

func TestGeneratedCertificate(t *testing.T) {
	dir := t.TempDir()
	crt, key := filepath.Join(dir, "s.crt"), filepath.Join(dir, "s.key")
	fp, err := generateSelfSigned([]string{"localhost", "127.0.0.1"}, 30, crt, key)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := pemFingerprint(crt); err != nil || got != fp {
		t.Fatalf("fingerprint mismatch: %v %s %s", err, got, fp)
	}
	pair, err := tls.LoadX509KeyPair(crt, key)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
	ts.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	ts.StartTLS()
	defer ts.Close()
	get := func(cfg *Config) error {
		c, err := NewClientTLS(cfg, ts.URL, "")
		if err != nil {
			return err
		}
		resp, err := c.http.Get(ts.URL)
		if err == nil {
			resp.Body.Close()
		}
		return err
	}
	cfg := DefaultConfig()
	if get(cfg) == nil {
		t.Fatal("untrusted self-signed cert accepted")
	}
	cfg.Remote.Fingerprint = fp
	if err := get(cfg); err != nil {
		t.Fatalf("pin: %v", err)
	}
	cfg = DefaultConfig()
	cfg.Remote.CAFile = crt // normal verification incl. hostname (127.0.0.1 is in the SAN list)
	if err := get(cfg); err != nil {
		t.Fatalf("ca_file: %v", err)
	}
}

func TestListenSafety(t *testing.T) {
	cfg := DefaultConfig()
	for addr, ok := range map[string]bool{"127.0.0.1:8787": true, "localhost:8787": true, "[::1]:8787": true,
		"0.0.0.0:8787": false, ":8787": false, "192.168.1.5:8787": false} {
		if got := checkListenSafety(cfg, addr) == nil; got != ok {
			t.Errorf("%s: allowed=%v want %v", addr, got, ok)
		}
	}
	cfg.Server.AllowPlainHTTP = true
	if checkListenSafety(cfg, "0.0.0.0:8787") != nil {
		t.Error("allow_plain_http ignored")
	}
	cfg = DefaultConfig()
	cfg.Server.TLSCert, cfg.Server.TLSKey = "c", "k"
	if checkListenSafety(cfg, "0.0.0.0:8787") != nil {
		t.Error("TLS configured but refused")
	}
	st := openTestStore(t)
	if err := serveMain(context.Background(), DefaultConfig(), "0.0.0.0:0", st); err == nil {
		t.Error("serveMain must refuse a public plain-HTTP listener")
	}
}
