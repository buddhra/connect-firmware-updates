package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// A bulk run is driven by the browser of the person who started it: that page
// copies the images and sends every flash, as that person. This process only
// keeps the record of the newest run in the data directory, so a page that is
// opened again can say what happened to each printer, and so two pages do not
// run at once. It never sends anything to a printer.

// runLease is how long a run counts as driven after its page last wrote it.
// The page writes at least every ten seconds while it works.
const runLease = 45 * time.Second

const (
	maxRunItems = 512
	maxRunText  = 512
)

// The states of a run. Every state but done means a page is, or was, at work.
const (
	RunCopying    = "copying"
	RunCopied     = "copied"
	RunInstalling = "installing"
	RunFollowing  = "following"
	RunDone       = "done"
)

//nolint:gochecknoglobals // lookup tables.
var (
	runStates = map[string]bool{
		RunCopying: true, RunCopied: true, RunInstalling: true, RunFollowing: true, RunDone: true,
	}
	// What can be said about one printer of a run.
	runPhases = map[string]bool{
		"waiting": true, "copying": true, "copied": true, "copy_failed": true,
		"skipped": true, "flash_sent": true, "flash_failed": true,
		"updated": true, "same_version": true, "no_return": true,
	}
)

// RunItem is one printer of a run.
type RunItem struct {
	Device string `json:"device"`
	Name   string `json:"name"`
	Model  string `json:"model"`
	// From is the firmware the printer reported when the run began.
	From string `json:"from"`
	// Version and Tag name the firmware the run installs.
	Version string `json:"version"`
	Tag     string `json:"tag"`
	Phase   string `json:"phase"`
	// Reason says why a copy or a flash failed, or why a printer was skipped.
	Reason string `json:"reason,omitempty"`
	// Path is where the image landed on the printer, once it was copied.
	Path string `json:"path,omitempty"`
	// FlashedAt is when the flash was sent.
	FlashedAt *time.Time `json:"flashed_at,omitempty"`
}

// Run is the newest bulk run and what became of each printer in it.
type Run struct {
	ID      string    `json:"id"`
	State   string    `json:"state"`
	Started time.Time `json:"started"`
	Updated time.Time `json:"updated"`
	// By is the principal whose page wrote the run last.
	By    string    `json:"by"`
	Items []RunItem `json:"items"`
}

// active says whether a page is still driving the run.
func (r *Run) active(now time.Time) bool {
	return r != nil && r.State != RunDone && now.Sub(r.Updated) < runLease
}

var errRunActive = errors.New("another bulk run is in progress")

// RunStore keeps the newest run, in memory and in run.json.
type RunStore struct {
	mu  sync.Mutex
	dir string
	run *Run
	now func() time.Time
}

// NewRunStore reads the run the data directory holds. dir may be empty: then
// the run lives only as long as the process.
func NewRunStore(dir string) *RunStore {
	s := &RunStore{dir: dir, now: time.Now}

	if dir != "" {
		if raw, err := os.ReadFile(filepath.Join(dir, "run.json")); err == nil {
			var held Run
			if json.Unmarshal(raw, &held) == nil && held.ID != "" {
				s.run = &held
			}
		}
	}

	return s
}

// Get answers the newest run, or nil, and whether a page is driving it.
func (s *RunStore) Get() (*Run, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.run == nil {
		return nil, false
	}

	held := *s.run
	held.Items = append([]RunItem(nil), s.run.Items...)

	return &held, s.run.active(s.now())
}

// Put records a run as its page reports it. A run with another id is refused
// with errRunActive while a page is driving the held one. Any other error
// says what is wrong with the run sent.
func (s *RunStore) Put(sent Run, by string) (*Run, error) {
	if err := checkRun(sent); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now().UTC()

	if s.run != nil && s.run.ID != sent.ID && s.run.active(now) {
		return nil, errRunActive
	}

	sent.Started = now
	if s.run != nil && s.run.ID == sent.ID {
		sent.Started = s.run.Started
	}

	sent.Updated = now
	sent.By = by
	s.run = &sent

	if s.dir != "" {
		raw, err := json.MarshalIndent(sent, "", "  ")
		if err != nil {
			return nil, err
		}

		tmp := filepath.Join(s.dir, "run.json.tmp")
		if err = os.WriteFile(tmp, raw, 0o600); err != nil {
			return nil, err
		}

		if err = os.Rename(tmp, filepath.Join(s.dir, "run.json")); err != nil {
			return nil, err
		}
	}

	held := sent
	held.Items = append([]RunItem(nil), sent.Items...)

	return &held, nil
}

func checkRun(r Run) error {
	switch {
	case r.ID == "" || len(r.ID) > 64:
		return errors.New("the run needs an id of at most 64 bytes")
	case !runStates[r.State]:
		return errors.New("the run's state is " + r.State + ", expected copying, copied, installing, following or done")
	case len(r.Items) == 0 || len(r.Items) > maxRunItems:
		return errors.New("a run holds between 1 and 512 printers")
	}

	seen := map[string]bool{}

	for _, item := range r.Items {
		switch {
		case item.Device == "" || seen[item.Device]:
			return errors.New("every printer of a run is named once")
		case !runPhases[item.Phase]:
			return errors.New("the phase " + item.Phase + " of " + item.Device + " is not one a run has")
		}

		for _, text := range []string{item.Device, item.Name, item.Model, item.From, item.Version, item.Tag, item.Reason, item.Path} {
			if len(text) > maxRunText {
				return errors.New("a text of " + item.Device + " is longer than 512 bytes")
			}
		}

		seen[item.Device] = true
	}

	return nil
}
