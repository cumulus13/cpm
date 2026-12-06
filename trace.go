package main

import (
	"fmt"
	"os"
	"time"
)

// trace prints per-stage timings to stderr when CPM_TRACE is set.
type trace struct {
	on bool
	t  time.Time
}

func newTrace() *trace { return &trace{on: os.Getenv("CPM_TRACE") != "", t: time.Now()} }

func (t *trace) mark(stage string) {
	if t == nil || !t.on {
		return
	}
	now := time.Now()
	fmt.Fprintf(os.Stderr, "[trace] %-10s +%v\n", stage, now.Sub(t.t).Round(time.Microsecond))
	t.t = now
}
