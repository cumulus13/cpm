package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"regexp"
	"runtime"
	"strings"
	"sync"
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

	readFn func() (string, bool, error) // nil = platform reader (tests inject fakes)
	seqFn  func() (uint64, bool)

	supMu   sync.Mutex
	supText string
	supTill time.Time
}

func (o *monitorOpts) readClipboard() (string, bool, error) {
	if o.readFn != nil {
		return o.readFn()
	}
	return readClip()
}

func (o *monitorOpts) clipSequence() (uint64, bool) {
	if o.seqFn != nil {
		return o.seqFn()
	}
	return clipSeq()
}

// suppress marks text as set by cpm itself (applied from another device) so the monitor does
// not record it again and bounce it back to the network.
func (o *monitorOpts) suppress(text string) {
	o.supMu.Lock()
	o.supText, o.supTill = text, time.Now().Add(10*time.Second)
	o.supMu.Unlock()
}

func (o *monitorOpts) suppressed(text string) bool {
	o.supMu.Lock()
	defer o.supMu.Unlock()
	return text == o.supText && time.Now().Before(o.supTill)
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
	if os.Getenv("TERMUX_VERSION") != "" && ms < 3000 {
		ms = 3000 // every poll goes through the Termux:API app
	}
	return time.Duration(ms) * time.Millisecond
}

// step performs one poll. It records text copied by any application since the last poll.
func (o *monitorOpts) step(s *monState, enabled bool, ignore *regexp.Regexp) {
	if !enabled {
		s.primed = false
		return
	}
	seq, hasSeq := o.clipSequence()
	if hasSeq && s.primed && seq == s.lastSeq {
		return
	}
	text, skip, err := o.readClipboard()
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
	if o.suppressed(text) {
		s.primed, s.lastText = true, text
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
		add: func(e Entry) error {
			_, err := st.Insert(e)
			if err == nil {
				srv.hub.Kick()
			}
			return err
		},
		recent: func() (string, int64, bool) {
			e, ok := st.Latest()
			return e.Text, e.CreatedAt, ok
		},
		enabled: func() bool { return st.MonitorEnabled(cfg) },
		onRecorded: func(e Entry) {
			srv.invalidate()
			srv.notify(e) // every newly recorded (de-duplicated) clipboard item
		},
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
		c, err := NewClientTLS(cfg, cfg.Remote.URL, cfg.Remote.Token)
		if err != nil {
			fmt.Fprintln(os.Stderr, ui.bad("error:"), err)
			return 1
		}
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
