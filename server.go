package main

import (
	"context"
	"crypto/tls"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed web/index.html
var indexHTML []byte

type Server struct {
	cfg    *Config
	st     *Store
	queue  chan Entry
	hub    *Hub
	notify func(Entry) // Growl for items that arrive through the server; replaced in serveMain

	mu       sync.Mutex
	stats    Stats
	statsAt  time.Time
	failures map[string][]time.Time
}

func NewServer(cfg *Config, st *Store) *Server {
	return &Server{cfg: cfg, st: st, queue: make(chan Entry, 1024), hub: NewHub(st), notify: func(Entry) {}, failures: map[string][]time.Time{}}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func httpErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func tokenFrom(r *http.Request) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return strings.TrimSpace(h[7:])
	}
	if c, err := r.Cookie("cpm_session"); err == nil {
		return c.Value
	}
	return ""
}

func (s *Server) auth(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name, ok := s.st.CheckToken(tokenFrom(r))
		if !ok {
			httpErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r, name)
	}
}

func clientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func (s *Server) tooManyFailures(ip string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cut := time.Now().Add(-5 * time.Minute)
	keep := s.failures[ip][:0]
	for _, t := range s.failures[ip] {
		if t.After(cut) {
			keep = append(keep, t)
		}
	}
	s.failures[ip] = keep
	return len(keep) >= 10
}

func (s *Server) noteFailure(ip string) {
	s.mu.Lock()
	s.failures[ip] = append(s.failures[ip], time.Now())
	s.mu.Unlock()
}

func (s *Server) routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		_, _ = w.Write(indexHTML)
	})
	m.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]string{"status": "ok", "version": version})
	})
	m.HandleFunc("POST /api/login", s.login)
	m.HandleFunc("POST /api/logout", s.auth(func(w http.ResponseWriter, r *http.Request, _ string) {
		http.SetCookie(w, &http.Cookie{Name: "cpm_session", Path: "/", MaxAge: -1})
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	m.HandleFunc("GET /api/me", s.auth(func(w http.ResponseWriter, r *http.Request, name string) {
		writeJSON(w, 200, map[string]string{"user": strings.TrimPrefix(name, "session:")})
	}))
	m.HandleFunc("GET /api/entries", s.auth(s.listEntries))
	m.HandleFunc("POST /api/entries", s.auth(s.addEntry))
	m.HandleFunc("DELETE /api/entries/{id}", s.auth(func(w http.ResponseWriter, r *http.Request, _ string) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			httpErr(w, 400, "bad id")
			return
		}
		if err := s.st.Delete(id); err != nil {
			httpErr(w, 500, err.Error())
			return
		}
		s.invalidate()
		s.hub.Kick()
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	m.HandleFunc("POST /api/entries/{id}/pin", s.auth(func(w http.ResponseWriter, r *http.Request, _ string) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			httpErr(w, 400, "bad id")
			return
		}
		var b struct {
			Pinned bool `json:"pinned"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if err := s.st.SetPinned(id, b.Pinned); err != nil {
			httpErr(w, 500, err.Error())
			return
		}
		s.hub.Kick()
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	m.HandleFunc("GET /api/stats", s.auth(s.getStats))
	m.HandleFunc("GET /api/sync", s.auth(s.syncPull))
	m.HandleFunc("POST /api/sync", s.auth(s.syncPush))
	m.HandleFunc("GET /api/ws", s.wsHandler)
	m.HandleFunc("GET /api/settings", s.auth(func(w http.ResponseWriter, r *http.Request, _ string) {
		writeJSON(w, 200, s.st.LoadSettings(s.cfg))
	}))
	m.HandleFunc("PUT /api/settings", s.auth(func(w http.ResponseWriter, r *http.Request, _ string) {
		var in Settings
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
			httpErr(w, 400, "bad json")
			return
		}
		if in.RetentionDays < 0 || in.MaxEntries < 0 {
			httpErr(w, 400, "retention values must be >= 0")
			return
		}
		if err := s.st.SaveSettings(in); err != nil {
			httpErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, in)
	}))
	m.HandleFunc("GET /api/tokens", s.auth(func(w http.ResponseWriter, r *http.Request, _ string) {
		t, err := s.st.ListTokens()
		if err != nil {
			httpErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, t)
	}))
	m.HandleFunc("POST /api/tokens", s.auth(func(w http.ResponseWriter, r *http.Request, _ string) {
		var b struct {
			Name string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		if b.Name == "" {
			b.Name = "token"
		}
		raw, err := s.st.NewToken(b.Name, 0)
		if err != nil {
			httpErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]string{"token": raw})
	}))
	m.HandleFunc("DELETE /api/tokens/{id}", s.auth(func(w http.ResponseWriter, r *http.Request, _ string) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			httpErr(w, 400, "bad id")
			return
		}
		if err := s.st.DeleteToken(id); err != nil {
			httpErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
	}))
	return m
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if s.tooManyFailures(ip) {
		httpErr(w, http.StatusTooManyRequests, "too many failed logins, retry in 5 minutes")
		return
	}
	var b struct{ User, Password string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<14)).Decode(&b); err != nil {
		httpErr(w, 400, "bad json")
		return
	}
	if !s.st.VerifyUser(b.User, b.Password) {
		s.noteFailure(ip)
		httpErr(w, 401, "invalid credentials")
		return
	}
	raw, err := s.st.NewToken("session:"+b.User, 7*24*time.Hour)
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "cpm_session", Value: raw, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil, MaxAge: 7 * 24 * 3600})
	writeJSON(w, 200, map[string]string{"token": raw})
}

func intParam(r *http.Request, k string, def int) int {
	if n, err := strconv.Atoi(r.URL.Query().Get(k)); err == nil {
		return n
	}
	return def
}

func parseDay(v string, end bool) int64 {
	t, err := time.ParseInLocation("2006-01-02", v, time.Local)
	if err != nil {
		return 0
	}
	if end {
		t = t.Add(24*time.Hour - time.Second)
	}
	return t.Unix()
}

func (s *Server) listEntries(w http.ResponseWriter, r *http.Request, _ string) {
	v := r.URL.Query()
	q := Query{Q: v.Get("q"), Source: v.Get("source"), Host: v.Get("host"), Kind: v.Get("kind"), Device: v.Get("device"),
		From: parseDay(v.Get("from"), false), To: parseDay(v.Get("to"), true),
		Pinned: v.Get("pinned") == "1", Page: intParam(r, "page", 1), Per: intParam(r, "per", 25)}
	items, total, err := s.st.List(q)
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"items": items, "total": total, "page": q.Page, "per": q.Per})
}

func (s *Server) addEntry(w http.ResponseWriter, r *http.Request, _ string) {
	var e Entry
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&e); err != nil || e.Text == "" {
		httpErr(w, 400, "body must be JSON with non-empty text (max 1 MiB)")
		return
	}
	e.ID, e.Pinned, e.Deleted, e.CreatedAt = 0, false, false, time.Now().Unix()
	select {
	case s.queue <- e:
		writeJSON(w, http.StatusAccepted, map[string]bool{"queued": true})
	default:
		httpErr(w, http.StatusServiceUnavailable, "queue full")
	}
}

func (s *Server) invalidate() { s.mu.Lock(); s.statsAt = time.Time{}; s.mu.Unlock() }

func (s *Server) getStats(w http.ResponseWriter, r *http.Request, _ string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Since(s.statsAt) > 5*time.Second {
		st, err := s.st.Stats()
		if err != nil {
			httpErr(w, 500, err.Error())
			return
		}
		s.stats, s.statsAt = st, time.Now()
	}
	writeJSON(w, 200, s.stats)
}

// worker drains the ingest queue: persist, then notify Growl.
func (s *Server) worker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-s.queue:
			stored, err := s.st.Insert(e)
			if err != nil {
				log.Printf("queue: store: %v", err)
				continue
			}
			s.invalidate()
			s.hub.Kick()
			s.notify(stored)
		}
	}
}

func (s *Server) pruner(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		set := s.st.LoadSettings(s.cfg)
		if n, err := s.st.Prune(set.RetentionDays, set.MaxEntries); err != nil {
			log.Printf("prune: %v", err)
		} else if n > 0 {
			log.Printf("prune: removed %d entries", n)
			s.invalidate()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ensureAdmin creates the first "admin" user and returns its generated password.
func ensureAdmin(st *Store) (string, error) {
	if st.UserCount() > 0 {
		return "", nil
	}
	pw := randHex(8)
	return pw, st.SetUser("admin", pw)
}

// serveMain runs the HTTP server, ingest worker and pruner until ctx is done.
func serveMain(ctx context.Context, cfg *Config, listen string, st *Store) error {
	if err := checkListenSafety(cfg, listen); err != nil {
		return err
	}
	srv := NewServer(cfg, st)
	srv.notify = asyncNotifier(ctx, growlSender(cfg, st))
	go srv.hub.Run(ctx)
	go srv.worker(ctx)
	go srv.pruner(ctx)
	startLocalMonitor(ctx, cfg, st, srv)
	hs := &http.Server{Addr: listen, Handler: srv.routes(), ReadHeaderTimeout: 10 * time.Second,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
	go func() {
		<-ctx.Done()
		sc, c := context.WithTimeout(context.Background(), 5*time.Second)
		defer c()
		_ = hs.Shutdown(sc)
	}()
	var err error
	if cfg.Server.TLSCert != "" && cfg.Server.TLSKey != "" {
		err = hs.ListenAndServeTLS(cfg.Server.TLSCert, cfg.Server.TLSKey)
	} else {
		err = hs.ListenAndServe()
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func cmdServe(ui *UI, cfg *Config, args []string) int {
	listen := cfg.Server.Listen
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-l", "--listen":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "--listen needs a value")
				return 2
			}
			i++
			listen = args[i]
		case "-h", "--help":
			fmt.Println("usage: cpm serve [--listen host:port]")
			return 0
		default:
			fmt.Fprintf(os.Stderr, "unknown argument %q\n", args[i])
			return 2
		}
	}
	st, err := OpenStore(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, ui.bad("db error:"), err)
		return 1
	}
	defer st.Close()
	pw, err := ensureAdmin(st)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if pw != "" {
		fmt.Printf("%s first run: created user %s with password %s (change: cpm user set admin NEWPASS)\n",
			ui.icon("🔑", "*"), ui.hi("admin"), ui.warn(pw))
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	fmt.Printf("%s cpm server on %s (db: %s)\n", ui.icon("🚀", ">"), ui.hi("http://"+listen), st.kind)
	if err := serveMain(ctx, cfg, listen, st); err != nil {
		fmt.Fprintln(os.Stderr, ui.bad("server error:"), err)
		return 1
	}
	return 0
}
