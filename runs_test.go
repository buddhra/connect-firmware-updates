package main

import (
	"errors"
	"testing"
	"time"
)

func runOf(id, state string) Run {
	return Run{ID: id, State: state, Items: []RunItem{
		{Device: "a", Model: "XL", Version: "8.0.3", Tag: "v8.0.3", Phase: "waiting"},
	}}
}

func TestOneRunAtATime(t *testing.T) {
	clock := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	s := NewRunStore(t.TempDir())
	s.now = func() time.Time { return clock }

	if _, err := s.Put(runOf("first", RunCopying), "user:ada"); err != nil {
		t.Fatal(err)
	}

	// Another page cannot start while the first one is writing.
	clock = clock.Add(10 * time.Second)
	if _, err := s.Put(runOf("second", RunCopying), "user:bob"); !errors.Is(err, errRunActive) {
		t.Fatalf("a second run beside a driven one: %v", err)
	}

	// The same run goes on, and keeps when it started.
	held, err := s.Put(runOf("first", RunInstalling), "user:ada")
	if err != nil || !held.Started.Equal(clock.Add(-10*time.Second)) {
		t.Fatalf("the run's own page: %v, started %v", err, held)
	}

	// Its page closed: after the lease the run is no longer driven, it is
	// still read as it was left, and a new run may begin.
	clock = clock.Add(runLease + time.Second)
	left, active := s.Get()
	if active || left == nil || left.State != RunInstalling {
		t.Fatalf("after the lease: active %v, run %+v", active, left)
	}
	if _, err = s.Put(runOf("second", RunCopying), "user:bob"); err != nil {
		t.Fatalf("a new run after an abandoned one: %v", err)
	}

	// A finished run never blocks the next.
	if _, err = s.Put(runOf("second", RunDone), "user:bob"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Put(runOf("third", RunCopying), "user:ada"); err != nil {
		t.Fatalf("a new run after a finished one: %v", err)
	}
}

func TestRunSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	first := NewRunStore(dir)

	sent := runOf("kept", RunFollowing)
	sent.Items[0].Phase = "flash_sent"
	if _, err := first.Put(sent, "user:ada"); err != nil {
		t.Fatal(err)
	}

	held, _ := NewRunStore(dir).Get()
	if held == nil || held.ID != "kept" || held.Items[0].Phase != "flash_sent" || held.By != "user:ada" {
		t.Fatalf("read back %+v", held)
	}
}

func TestRunsAreChecked(t *testing.T) {
	s := NewRunStore("")

	bad := []Run{
		{},
		runOf("", RunCopying),
		runOf("x", "flashing"),
		{ID: "x", State: RunCopying},
		{ID: "x", State: RunCopying, Items: []RunItem{{Device: "a", Phase: "exploded"}}},
		{ID: "x", State: RunCopying, Items: []RunItem{{Device: "a", Phase: "waiting"}, {Device: "a", Phase: "waiting"}}},
	}
	for i, run := range bad {
		if _, err := s.Put(run, ""); err == nil || errors.Is(err, errRunActive) {
			t.Errorf("run %d was taken: %v", i, err)
		}
	}
}
