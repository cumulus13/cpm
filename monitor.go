package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// Swappable for tests.
var (
	clipSeq  = platformClipSeq
	readClip = platformReadClipboard
)

type monitorOpts struct {
	cfg        *Config
	add        func(Entry) error
	recent     func() (text string, ts int64, ok bool) // newest stored entry; nil = skip check
	enabled    func() bool                             // nil = always on
	onRecorded func(Entry)
	every      time.Duration // 0 = derive from config
}

type monState struct {
	lastSeq  uint64
	lastText string
	primed   bool
	lastErr  string
}

func (o *monitorOpts) interval() time.Duration {
	if o.every > 0 {
		return o.every
	}
	ms := o.cfg.Monitor.IntervalMS
	if ms < 200 {
		ms = 200
	}
	if runtime.GOOS != "windows" && ms < 1000 {
		ms = 1000 // each poll spawns the platform's clipboard reader
	}
	return time.Duration(ms) * time.Millisecond
}

// step performs one poll. It records text copied by any application since the last poll.
func (o *monitorOpts) step(s *monState, enabled bool, ignore *regexp.Regexp) {
	if !enabled {
		s.primed = false
		return
	}
	seq, hasSeq := clipSeq()
	if hasSeq && s.primed && seq == s.lastSeq {
		return
	}
	text, skip, err := readClip()
	if err != nil {
		if msg := err.Error(); msg != s.lastErr {
			s.lastErr = msg
			logRecordErr(fmt.Errorf("monitor: %w", err))
		}
		return
	}
	s.lastErr, s.lastSeq = "", seq
	if skip { // the source asked not to be recorded (password managers)
		s.primed, s.lastText = true, ""
		return
	}
	if !s.primed { // what was already on the clipboard when monitoring began is not recorded
		s.primed, s.lastText = true, text
		return
	}
	if strings.TrimSpace(text) == "" || text == s.lastText {
		s.lastText = text
		return
	}
	s.lastText = text
	if max := o.cfg.Monitor.MaxBytes; max > 0 && len(text) > max {
		return
	}
	if ignore != nil && ignore.MatchString(text) {
		return
	}
	if o.recent != nil { // cpm's own copies are already recorded by the CLI
		if t, ts, ok := o.recent(); ok && t == text && time.Now().Unix()-ts < 10 {
			return
		}
	}
	e := newEntry(text)
	e.Kind, e.Source = "clip", "monitor"
	if err := o.add(e); err != nil {
		logRecordErr(fmt.Errorf("monitor: store: %w", err))
		return
	}
	if o.onRecorded != nil {
		o.onRecorded(e)
	}
}

func (o *monitorOpts) run(ctx context.Context) {
	var ignore *regexp.Regexp
	if p := o.cfg.Monitor.IgnoreRegex; p != "" {
		re, err := regexp.Compile(p)
		if err != nil {
			logRecordErr(fmt.Errorf("monitor.ignore_regex: %w", err))
		} else {
			ignore = re
		}
	}
	var s monState
	enabled := o.enabled == nil || o.enabled()
	lastCheck := time.Now()
	t := time.NewTicker(o.interval())
	defer t.Stop()
	for {
		if o.enabled != nil && time.Since(lastCheck) > 3*time.Second {
			enabled, lastCheck = o.enabled(), time.Now()
		}
		o.step(&s, enabled, ignore)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// asyncNotifier returns a function that queues notifications for a background worker, so a
// slow or unreachable Growl host can never stall clipboard polling. Drops when the queue is full.
func asyncNotifier(ctx context.Context, send func(Entry)) func(Entry) {
	q := make(chan Entry, 64)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case e := <-q:
				send(e)
			}
		}
	}()
	return func(e Entry) {
		select {
		case q <- e:
		default:
		}
	}
}

// growlSender notifies through Growl when the (runtime) growl setting is on.
func growlSender(cfg *Config, st *Store) func(Entry) {
	return func(e Entry) {
		set := st.LoadSettings(cfg)
		if !set.GrowlEnabled {
			return
		}
		if err := NewGrowl(cfg, set.GrowlHost).Notify("cpm: clipboard", e.Text); err != nil {
			logRecordErr(fmt.Errorf("growl: %w", err))
		}
	}
}

// startLocalMonitor runs the monitor inside a server/tray process, switchable at runtime.
func startLocalMonitor(ctx context.Context, cfg *Config, st *Store, srv *Server) {
	o := &monitorOpts{
		cfg: cfg,
		add: st.Add,
		recent: func() (string, int64, bool) {
			e, ok := st.Latest()
			return e.Text, e.CreatedAt, ok
		},
		enabled:    func() bool { return st.MonitorEnabled(cfg) },
		onRecorded: nil,
	}
	notify := asyncNotifier(ctx, growlSender(cfg, st))
	o.onRecorded = func(e Entry) {
		srv.invalidate()
		notify(e) // every newly recorded (de-duplicated) clipboard item
	}
	go o.run(ctx)
}

// cmdMonitor runs the monitor in the foreground (local DB, or the remote server if configured).
func cmdMonitor(ui *UI, cfg *Config, args []string) int {
	if len(args) > 0 {
		fmt.Println("usage: cpm monitor     (foreground; Ctrl+C to stop; records everything copied)")
		return 2
	}
	o := &monitorOpts{cfg: cfg}
	if cfg.Remote.URL != "" {
		c := NewClient(cfg.Remote.URL, cfg.Remote.Token)
		o.add = c.Add
	} else {
		st, err := OpenStore(cfg)
		if err != nil {
			fmt.Fprintln(os.Stderr, ui.bad("db error:"), err)
			return 1
		}
		defer st.Close()
		o.add = st.Add
		o.recent = func() (string, int64, bool) {
			e, ok := st.Latest()
			return e.Text, e.CreatedAt, ok
		}
	}
	var notify func(Entry)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if cfg.Remote.URL == "" { // remote mode: the server sends the notification
		st2, err := OpenStore(cfg)
		if err == nil {
			defer st2.Close()
			notify = asyncNotifier(ctx, growlSender(cfg, st2))
		}
	}
	n := 0
	o.onRecorded = func(e Entry) {
		if notify != nil {
			notify(e)
		}
		n++
		fmt.Printf("%s %s #%d recorded (%d chars)\n", ui.dim(time.Now().Format("15:04:05")), ui.icon("📋", "+"), n, len([]rune(e.Text)))
	}
	fmt.Printf("%s monitoring the clipboard (every %v). Ctrl+C to stop.\n", ui.icon("👁", "*"), o.interval())
	o.run(ctx)
	return 0
}
