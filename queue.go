package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/prusa3d/prusa-connect/sdk/deviceapi"
)

// The queue updates a printer the next time it has finished a print or is
// idle, with nobody at a page. Until then nothing is sent to it: a file
// copied to a printer during a print has caused print defects.
//
// This is the one place the module acts on a printer as itself. It can copy a
// file with the operate permission an operator approved at install. It can
// flash only a printer whose owner wrote a grant for core.command.flash to
// this module's own principal, which the page does when a person queues that
// printer and confirms. Without that row the host refuses the flash and the
// entry fails.

// The verbs the queue sends.
const (
	verbFlash      = "core.command.flash"
	verbDeleteFile = "core.command.delete_file"
)

// How the queue paces itself.
const (
	// queueTick is how often the queued printers are looked at.
	queueTick = 20 * time.Second
	// queueLife is how long an update waits for its printer before it is
	// given up on.
	queueLife = 7 * 24 * time.Hour
	// copyLimit is how long one copy may take.
	copyLimit = 20 * time.Minute
	// followLimit is how long a flashed printer is followed.
	followLimit = 15 * time.Minute
	// settleLimit is how long a printer that came back may still report its
	// old version before that is taken as the result.
	settleLimit = 90 * time.Second
	// retryWait is the pause after a failed attempt.
	retryWait = 5 * time.Minute
	// maxAttempts is how many times one update is tried.
	maxAttempts = 3
	// copiesAtOnce is how many printers are copied to at a time.
	copiesAtOnce = 8
	maxQueue     = 512
)

// The phases of a queued update. The first four are still at work.
const (
	QueueWaiting   = "queued"
	QueueCopying   = "copying"
	QueueCopied    = "copied"
	QueueFlashSent = "flash_sent"

	QueueUpdated     = "updated"
	QueueSameVersion = "same_version"
	QueueNoReturn    = "no_return"
	QueueFailed      = "failed"
	QueueCancelled   = "cancelled"
	QueueExpired     = "expired"
	QueueSuperseded  = "superseded"
)

// notGranted is why an entry fails when the host refuses the module on a
// printer. Trying again would be refused again, so it is not retried.
const notGranted = "the extension is not allowed to update this printer: the grants written when it was queued are missing or were withdrawn"

// restingStates are the states the queue copies and flashes in: the printer
// has finished or stopped a print, or is idle. READY is left out on purpose.
// A printer marked ready is waiting for a job that may start at any second,
// so its update waits until that job is over.
//
//nolint:gochecknoglobals // a fixed table.
var restingStates = map[string]bool{"IDLE": true, "FINISHED": true, "STOPPED": true}

// QueueEntry is one printer waiting for, or through, its update.
type QueueEntry struct {
	Device string `json:"device"`
	Name   string `json:"name"`
	Model  string `json:"model"`
	// From is the firmware the printer reported when it was queued.
	From string `json:"from"`
	// Version, Tag and Channel name the firmware the entry installs and the
	// channel it was the newest of.
	Version string `json:"version"`
	Tag     string `json:"tag"`
	Channel string `json:"channel"`
	Phase   string `json:"phase"`
	// Reason says why the entry failed, or why its last attempt did.
	Reason string `json:"reason,omitempty"`
	// By is the principal who queued it.
	By       string    `json:"by"`
	QueuedAt time.Time `json:"queued_at"`
	Updated  time.Time `json:"updated"`
	Attempts int       `json:"attempts"`

	RetryAfter  *time.Time `json:"retry_after,omitempty"`
	TransferID  string     `json:"transfer_id,omitempty"`
	CopyStarted *time.Time `json:"copy_started,omitempty"`
	// Path is where the image is on the printer.
	Path      string     `json:"path,omitempty"`
	FlashedAt *time.Time `json:"flashed_at,omitempty"`
	WentAway  bool       `json:"went_away,omitempty"`
	BackAt    *time.Time `json:"back_at,omitempty"`
	// GrantReleased is set once a page withdrew the flash grant the entry
	// was queued with.
	GrantReleased bool `json:"grant_released"`
}

func (e *QueueEntry) active() bool {
	switch e.Phase {
	case QueueWaiting, QueueCopying, QueueCopied, QueueFlashSent:
		return true
	}

	return false
}

// stagedImage is a checked image in one of the server's storages.
type stagedImage struct {
	Storage     string
	Path        string
	PrinterFile string
}

// queueHost is what the queue needs of the host and of this module.
type queueHost interface {
	// Device reads one printer, as the module itself.
	Device(ctx context.Context, id string) (deviceapi.Device, error)
	// Stage downloads and checks the image of one release for one model.
	Stage(ctx context.Context, model, tag string) (stagedImage, error)
	// Send copies a staged image to a printer. It answers an empty transfer
	// id when the printer already holds that file.
	Send(ctx context.Context, id string, image stagedImage) (transferID string, path string, err error)
	// Command sends one verb.
	Command(ctx context.Context, id, verb string, args map[string]string) error
	// Newest is the tag of the newest firmware for a model on a channel, and
	// empty when the catalog holds none.
	Newest(model, channel string) string
}

type settlement struct {
	done   bool
	reason string
}

// Queue keeps the queued updates, in memory and in queue.json.
type Queue struct {
	mu      sync.Mutex
	dir     string
	entries map[string]*QueueEntry
	settled map[string]settlement
	now     func() time.Time
	wake    chan struct{}
}

// NewQueue reads the queue the data directory holds.
func NewQueue(dir string) *Queue {
	q := &Queue{
		dir: dir, entries: map[string]*QueueEntry{}, settled: map[string]settlement{},
		now: time.Now, wake: make(chan struct{}, 1),
	}

	if dir != "" {
		if raw, err := os.ReadFile(filepath.Join(dir, "queue.json")); err == nil {
			var held []*QueueEntry
			if json.Unmarshal(raw, &held) == nil {
				for _, e := range held {
					if e != nil && e.Device != "" {
						q.entries[e.Device] = e
					}
				}
			}
		}
	}

	return q
}

// List answers every entry, the ones at work first, then by name.
func (q *Queue) List() []QueueEntry {
	q.mu.Lock()
	defer q.mu.Unlock()

	out := make([]QueueEntry, 0, len(q.entries))
	for _, e := range q.entries {
		out = append(out, *e)
	}

	sort.Slice(out, func(i, j int) bool {
		if a, b := out[i].active(), out[j].active(); a != b {
			return a
		}

		return out[i].Name < out[j].Name
	})

	return out
}

var (
	errQueueFull   = errors.New("the queue is full")
	errQueueBusy   = errors.New("that printer's update is under way and cannot be changed now")
	errQueueAbsent = errors.New("that printer is not in the queue")
)

// Add queues one printer. An entry that has ended is replaced. One still at
// work is left as it is.
func (q *Queue) Add(e QueueEntry) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	if held, ok := q.entries[e.Device]; ok && held.active() {
		return nil
	}

	if len(q.entries) >= maxQueue {
		return errQueueFull
	}

	now := q.now().UTC()
	e.Phase, e.QueuedAt, e.Updated = QueueWaiting, now, now
	e.Attempts, e.Reason, e.GrantReleased = 0, "", false
	q.entries[e.Device] = &e

	q.save()
	q.poke()

	return nil
}

// Remove cancels an entry that has not started copying or flashing, and
// forgets one that has ended.
func (q *Queue) Remove(device string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	e, ok := q.entries[device]

	switch {
	case !ok:
		return errQueueAbsent
	case e.Phase == QueueCopying || e.Phase == QueueFlashSent:
		return errQueueBusy
	case e.active():
		q.end(e, QueueCancelled, "")
	default:
		delete(q.entries, device)
	}

	q.save()

	return nil
}

// Released records that a page withdrew the flash grant of an ended entry.
func (q *Queue) Released(device string) error {
	q.mu.Lock()
	defer q.mu.Unlock()

	e, ok := q.entries[device]
	if !ok {
		return errQueueAbsent
	}

	if e.active() {
		return errQueueBusy
	}

	e.GrantReleased = true
	q.save()

	return nil
}

// Settled records how one copy ended. The host says so on its event stream.
func (q *Queue) Settled(transferID string, done bool, reason string) {
	if transferID == "" {
		return
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	for _, e := range q.entries {
		if e.Phase == QueueCopying && e.TransferID == transferID {
			q.settled[transferID] = settlement{done: done, reason: reason}
			q.poke()

			return
		}
	}
}

func (q *Queue) poke() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// Run looks at the queue until ctx ends: every tick while an entry is at
// work, and otherwise when something is added.
func (q *Queue) Run(ctx context.Context, host queueHost) {
	for {
		wait := time.Hour
		if q.Tick(ctx, host) {
			wait = queueTick
		}

		select {
		case <-ctx.Done():
			return
		case <-q.wake:
		case <-time.After(wait):
		}
	}
}

// Tick takes every entry at work one step, and says whether any is left.
func (q *Queue) Tick(ctx context.Context, host queueHost) bool {
	q.mu.Lock()
	devices := make([]string, 0, len(q.entries))

	for id, e := range q.entries {
		if e.active() {
			devices = append(devices, id)
		}
	}
	q.mu.Unlock()

	sort.Strings(devices)

	for _, id := range devices {
		if ctx.Err() != nil {
			break
		}

		q.step(ctx, host, id)
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	q.save()

	for _, e := range q.entries {
		if e.active() {
			return true
		}
	}

	return false
}

// step moves one entry on. The lock is not held across a call to the host:
// the entry is read, the call is made, and the result is written back if the
// entry is still in the phase it was read in.
func (q *Queue) step(ctx context.Context, host queueHost, id string) {
	q.mu.Lock()
	e, ok := q.entries[id]
	if !ok || !e.active() {
		q.mu.Unlock()

		return
	}

	held := *e
	q.mu.Unlock()

	now := q.now().UTC()
	device, err := host.Device(ctx, id)
	seen := err == nil && !device.Retired
	state := stateOf(device)
	resting := seen && device.Connected && restingStates[state]

	switch held.Phase {
	case QueueWaiting:
		q.stepWaiting(ctx, host, held, device, seen, resting, now)
	case QueueCopying:
		q.stepCopying(held, now)
	case QueueCopied:
		q.stepCopied(ctx, host, held, device, seen, resting, now)
	case QueueFlashSent:
		q.stepFollow(held, device, seen, now)
	}
}

func (q *Queue) stepWaiting(
	ctx context.Context, host queueHost, held QueueEntry, device deviceapi.Device, seen, resting bool, now time.Time,
) {
	switch {
	case now.Sub(held.QueuedAt) > queueLife:
		q.finish(held, QueueWaiting, QueueExpired, "")

		return
	case seen && device.Connected && sameVersion(device.Firmware, held.Version):
		q.finish(held, QueueWaiting, QueueUpdated, "")

		return
	}

	if seen {
		if newest := host.Newest(device.Model, held.Channel); newest != "" && newest != held.Tag {
			q.finish(held, QueueWaiting, QueueSuperseded, "")

			return
		}
	}

	if !resting || (held.RetryAfter != nil && now.Before(*held.RetryAfter)) || q.copying() >= copiesAtOnce {
		return
	}

	// The model is the printer's own, read now, not the one the page named.
	image, err := host.Stage(ctx, device.Model, held.Tag)
	if err != nil {
		q.attemptFailed(held, QueueWaiting, "the image: "+err.Error(), now)

		return
	}

	transfer, path, err := host.Send(ctx, held.Device, image)
	if errors.Is(err, deviceapi.ErrNameTaken) {
		// A file of that name from an earlier attempt. It is this module's
		// own 8.3 name, so it is removed and the checked image sent again.
		if err = host.Command(ctx, held.Device, verbDeleteFile, map[string]string{"path": "/usb/" + image.PrinterFile}); err == nil {
			transfer, path, err = host.Send(ctx, held.Device, image)
		}
	}

	if errors.Is(err, deviceapi.ErrDenied) {
		q.finish(held, QueueWaiting, QueueFailed, notGranted)

		return
	}

	if err != nil {
		q.attemptFailed(held, QueueWaiting, "the copy: "+err.Error(), now)

		return
	}

	if path == "" {
		path = "usb/" + image.PrinterFile
	}

	q.change(held, QueueWaiting, func(e *QueueEntry) {
		e.Path, e.TransferID, e.CopyStarted, e.RetryAfter = path, transfer, &now, nil
		e.Phase = QueueCopying

		if transfer == "" {
			e.Phase = QueueCopied
		}
	})
}

func (q *Queue) stepCopying(held QueueEntry, now time.Time) {
	q.mu.Lock()
	result, ok := q.settled[held.TransferID]
	delete(q.settled, held.TransferID)
	q.mu.Unlock()

	switch {
	case ok && result.done:
		q.change(held, QueueCopying, func(e *QueueEntry) { e.Phase = QueueCopied })
		// The flash follows at once, not a tick later.
		q.poke()
	case ok:
		q.attemptFailed(held, QueueCopying, "the copy ended: "+result.reason, now)
	case held.CopyStarted != nil && now.Sub(*held.CopyStarted) > copyLimit:
		q.attemptFailed(held, QueueCopying, "the copy did not end in 20 minutes", now)
	}
}

func (q *Queue) stepCopied(
	ctx context.Context, host queueHost, held QueueEntry, device deviceapi.Device, seen, resting bool, now time.Time,
) {
	switch {
	case now.Sub(held.QueuedAt) > queueLife:
		q.finish(held, QueueCopied, QueueExpired, "")

		return
	case seen && device.Connected && sameVersion(device.Firmware, held.Version):
		q.finish(held, QueueCopied, QueueUpdated, "")

		return
	case !resting:
		// A print started after the copy. The image stays on the printer and
		// the flash waits for the next time the printer is free.
		return
	}

	path := held.Path
	if len(path) == 0 || path[0] != '/' {
		path = "/" + path
	}

	err := host.Command(ctx, held.Device, verbFlash, map[string]string{"path": path})

	switch {
	case errors.Is(err, deviceapi.ErrDenied):
		q.finish(held, QueueCopied, QueueFailed, notGranted)
	case err != nil:
		q.attemptFailed(held, QueueCopied, "the flash: "+err.Error(), now)
	default:
		q.change(held, QueueCopied, func(e *QueueEntry) {
			e.Phase, e.FlashedAt, e.WentAway, e.BackAt = QueueFlashSent, &now, false, nil
		})
	}
}

// stepFollow is what the page's own follow does: updated when the printer is
// back on the new version, same version when it came back on another and
// stayed there, no return when it is away at the end of the time allowed.
func (q *Queue) stepFollow(held QueueEntry, device deviceapi.Device, seen bool, now time.Time) {
	connected := seen && device.Connected

	if connected && sameVersion(device.Firmware, held.Version) {
		q.finish(held, QueueFlashSent, QueueUpdated, "")

		return
	}

	went, back := held.WentAway, held.BackAt
	if !connected {
		went, back = true, nil
	} else if went && back == nil {
		back = &now
	}

	waited := followLimit
	if held.FlashedAt != nil {
		waited = now.Sub(*held.FlashedAt)
	}

	switch {
	case back != nil && now.Sub(*back) >= settleLimit:
		q.finish(held, QueueFlashSent, QueueSameVersion, "")
	case waited >= followLimit && connected:
		q.finish(held, QueueFlashSent, QueueSameVersion, "")
	case waited >= followLimit:
		q.finish(held, QueueFlashSent, QueueNoReturn, "")
	default:
		q.change(held, QueueFlashSent, func(e *QueueEntry) { e.WentAway, e.BackAt = went, back })
	}
}

func (q *Queue) copying() int {
	q.mu.Lock()
	defer q.mu.Unlock()

	n := 0

	for _, e := range q.entries {
		if e.Phase == QueueCopying {
			n++
		}
	}

	return n
}

// change applies edit to the entry if it is still in the phase it was read in.
func (q *Queue) change(held QueueEntry, from string, edit func(*QueueEntry)) {
	q.mu.Lock()
	defer q.mu.Unlock()

	e, ok := q.entries[held.Device]
	if !ok || e.Phase != from {
		return
	}

	edit(e)
	e.Updated = q.now().UTC()
}

func (q *Queue) finish(held QueueEntry, from, phase, reason string) {
	q.change(held, from, func(e *QueueEntry) { q.end(e, phase, reason) })
}

// end closes an entry; q.mu is held.
func (q *Queue) end(e *QueueEntry, phase, reason string) {
	e.Phase, e.Updated = phase, q.now().UTC()
	e.RetryAfter, e.TransferID = nil, ""

	if reason != "" {
		e.Reason = reason
	}
}

// attemptFailed sends the entry back to wait for another try, or ends it
// after the last one.
func (q *Queue) attemptFailed(held QueueEntry, from, reason string, now time.Time) {
	q.change(held, from, func(e *QueueEntry) {
		e.Attempts++
		e.Reason = reason

		if e.Attempts >= maxAttempts {
			q.end(e, QueueFailed, reason)

			return
		}

		after := now.Add(retryWait)
		e.Phase, e.RetryAfter, e.TransferID, e.CopyStarted = QueueWaiting, &after, "", nil
	})
}

// save writes queue.json; q.mu is held.
func (q *Queue) save() {
	if q.dir == "" {
		return
	}

	list := make([]*QueueEntry, 0, len(q.entries))
	for _, e := range q.entries {
		list = append(list, e)
	}

	sort.Slice(list, func(i, j int) bool { return list[i].Device < list[j].Device })

	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return
	}

	tmp := filepath.Join(q.dir, "queue.json.tmp")
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, filepath.Join(q.dir, "queue.json"))
	}
}

// stateOf reads the state machine value of a device record.
func stateOf(device deviceapi.Device) string {
	var state string

	_ = json.Unmarshal(device.State["/state"], &state)

	return state
}

// sameVersion compares two firmware versions without their build metadata.
func sameVersion(a, b string) bool {
	va, ok1 := ParseVersion(a)
	vb, ok2 := ParseVersion(b)

	return ok1 && ok2 && va.Compare(vb) == 0
}
