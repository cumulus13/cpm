package main

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"
)

type fakeClip struct {
	text string
	skip bool
	seq  uint64
}

func setup(t *testing.T, f *fakeClip, hasSeq bool) (*monitorOpts, *[]Entry) {
	t.Helper()
	oldSeq, oldRead := clipSeq, readClip
	t.Cleanup(func() { clipSeq, readClip = oldSeq, oldRead })
	clipSeq = func() (uint64, bool) { return f.seq, hasSeq }
	readClip = func() (string, bool, error) { return f.text, f.skip, nil }
	var got []Entry
	cfg := DefaultConfig()
	cfg.Monitor.MaxBytes = 20
	return &monitorOpts{cfg: cfg, add: func(e Entry) error { got = append(got, e); return nil }}, &got
}

func TestMonitorStep(t *testing.T) {
	f := &fakeClip{text: "already here", seq: 1}
	o, got := setup(t, f, true)
	var s monState
	ign := regexp.MustCompile(`^secret-`)

	o.step(&s, false, ign) // disabled: nothing, not primed
	o.step(&s, true, ign)  // primes with existing content, records nothing
	if len(*got) != 0 {
		t.Fatalf("existing clipboard recorded: %v", *got)
	}
	f.text, f.seq = "hello", 2
	o.step(&s, true, ign)
	o.step(&s, true, ign) // same seq: no re-read, no duplicate
	f.seq = 3             // same text again, new seq: still deduped
	o.step(&s, true, ign)
	f.text, f.seq = "secret-token", 4 // ignore_regex
	o.step(&s, true, ign)
	f.text, f.seq = strings.Repeat("x", 21), 5 // over max_bytes
	o.step(&s, true, ign)
	f.text, f.seq = "   \n", 6 // blank
	o.step(&s, true, ign)
	f.text, f.skip, f.seq = "from-password-manager", true, 7 // excluded by source
	o.step(&s, true, ign)
	f.text, f.skip, f.seq = "after", false, 8
	o.step(&s, true, ign)
	if len(*got) != 2 || (*got)[0].Text != "hello" || (*got)[1].Text != "after" {
		t.Fatalf("got %+v", *got)
	}
	if e := (*got)[0]; e.Source != "monitor" || e.Kind != "clip" {
		t.Fatalf("bad tags: %+v", e)
	}
}

func TestMonitorNoSeqComparesContent(t *testing.T) {
	f := &fakeClip{text: "a"}
	o, got := setup(t, f, false)
	var s monState
	o.step(&s, true, nil) // prime
	o.step(&s, true, nil) // unchanged
	f.text = "b"
	o.step(&s, true, nil)
	o.step(&s, true, nil)
	if len(*got) != 1 || (*got)[0].Text != "b" {
		t.Fatalf("got %+v", *got)
	}
}

func TestMonitorSkipsOwnRecentCopy(t *testing.T) {
	f := &fakeClip{text: "init", seq: 1}
	o, got := setup(t, f, true)
	o.recent = func() (string, int64, bool) { return "/home/u/p", time.Now().Unix(), true }
	var s monState
	o.step(&s, true, nil)
	f.text, f.seq = "/home/u/p", 2 // cpm CLI copied it and already recorded it
	o.step(&s, true, nil)
	if len(*got) != 0 {
		t.Fatalf("duplicate recorded: %+v", *got)
	}
}

// Every newly recorded item is notified exactly once; duplicates are not.
func TestMonitorNotifiesOncePerNewItem(t *testing.T) {
	f := &fakeClip{text: "init", seq: 1}
	o, _ := setup(t, f, true)
	o.cfg.Monitor.MaxBytes = 0
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan string, 16)
	notify := asyncNotifier(ctx, func(e Entry) { got <- e.Text })
	o.onRecorded = notify
	var s monState
	o.step(&s, true, nil) // prime
	for i, txt := range []string{"one", "one", "two", "two", "one"} {
		f.text, f.seq = txt, uint64(10+i)
		o.step(&s, true, nil)
	}
	var texts []string
	for len(texts) < 3 {
		select {
		case x := <-got:
			texts = append(texts, x)
		case <-time.After(2 * time.Second):
			t.Fatalf("missing notifications, got %v", texts)
		}
	}
	select {
	case x := <-got:
		t.Fatalf("unexpected extra notification %q", x)
	case <-time.After(150 * time.Millisecond):
	}
	if strings.Join(texts, ",") != "one,two,one" {
		t.Fatalf("got %v", texts)
	}
}

// A slow notifier must not stall the poll loop.
func TestNotifierDoesNotBlock(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	block := make(chan struct{})
	n := asyncNotifier(ctx, func(Entry) { <-block })
	start := time.Now()
	for i := 0; i < 200; i++ {
		n(Entry{Text: "x"})
	}
	close(block)
	if time.Since(start) > 500*time.Millisecond {
		t.Fatal("notifier blocked the caller")
	}
}
