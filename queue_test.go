package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/prusa3d/prusa-connect/sdk/deviceapi"
)

// fakeHost is a fleet of one printer and a record of what was sent to it.
type fakeHost struct {
	device   deviceapi.Device
	gone     bool
	newest   string
	transfer string
	sendErr  []error
	flashErr error
	sent     []string
	commands []string
}

func (h *fakeHost) set(state, firmware string, connected bool) {
	raw, _ := json.Marshal(state)
	h.device.State = map[string]json.RawMessage{"/state": raw}
	h.device.Firmware, h.device.Connected = firmware, connected
}

func (h *fakeHost) Device(context.Context, string) (deviceapi.Device, error) {
	if h.gone {
		return deviceapi.Device{}, deviceapi.ErrNoDevice
	}

	return h.device, nil
}

func (h *fakeHost) Stage(_ context.Context, model, tag string) (stagedImage, error) {
	return stagedImage{Storage: "local", Path: "firmware-updates/" + model + tag, PrinterFile: "FW920.BBF"}, nil
}

func (h *fakeHost) Send(_ context.Context, id string, image stagedImage) (string, string, error) {
	h.sent = append(h.sent, id+" "+image.Path)

	if len(h.sendErr) > 0 {
		err := h.sendErr[0]
		h.sendErr = h.sendErr[1:]

		if err != nil {
			return "", "", err
		}
	}

	return h.transfer, "usb/" + image.PrinterFile, nil
}

func (h *fakeHost) Command(_ context.Context, _ string, verb string, args map[string]string) error {
	h.commands = append(h.commands, verb+" "+args["path"])

	if verb == verbFlash {
		return h.flashErr
	}

	return nil
}

func (h *fakeHost) Newest(string, string) string { return h.newest }

func newQueue(t *testing.T) (*Queue, *fakeHost, *time.Time) {
	t.Helper()

	clock := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	q := NewQueue(t.TempDir())
	q.now = func() time.Time { return clock }

	host := &fakeHost{newest: "v9.2.0", transfer: "t1"}
	host.device = deviceapi.Device{ID: "xl09", Model: "XL"}
	host.set("PRINTING", "8.0.3+17111", true)

	if err := q.Add(QueueEntry{Device: "xl09", Name: "XL09", Model: "XL", From: "8.0.3", Version: "9.2.0", Tag: "v9.2.0", Channel: "stable"}); err != nil {
		t.Fatal(err)
	}

	return q, host, &clock
}

func phaseOf(q *Queue) string { return q.List()[0].Phase }

func TestQueueTouchesNothingWhileThePrinterPrints(t *testing.T) {
	q, host, clock := newQueue(t)

	// Printing, paused, busy, in an error, waiting for a person, and ready
	// for a job that may start at any second: nothing is sent in any of them.
	for _, state := range []string{"PRINTING", "PAUSED", "BUSY", "ERROR", "ATTENTION", "READY", ""} {
		host.set(state, "8.0.3", true)
		*clock = clock.Add(queueTick)

		if !q.Tick(context.Background(), host) {
			t.Fatalf("%s: the queue says nothing is left", state)
		}

		if len(host.sent) != 0 || len(host.commands) != 0 || phaseOf(q) != QueueWaiting {
			t.Fatalf("%s: sent %v, commands %v, phase %s", state, host.sent, host.commands, phaseOf(q))
		}
	}

	// Not connected is not at rest either.
	host.set("IDLE", "8.0.3", false)
	q.Tick(context.Background(), host)

	if len(host.sent) != 0 {
		t.Fatalf("copied to a printer that is away: %v", host.sent)
	}
}

func TestQueueCopiesThenFlashesWhenThePrintIsOver(t *testing.T) {
	for _, state := range []string{"FINISHED", "IDLE", "STOPPED"} {
		q, host, clock := newQueue(t)
		ctx := context.Background()

		host.set(state, "8.0.3", true)
		q.Tick(ctx, host)

		if len(host.sent) != 1 || phaseOf(q) != QueueCopying || len(host.commands) != 0 {
			t.Fatalf("%s: sent %v, phase %s, commands %v", state, host.sent, phaseOf(q), host.commands)
		}

		// No flash before the host says the copy landed.
		*clock = clock.Add(queueTick)
		q.Tick(ctx, host)

		if len(host.commands) != 0 {
			t.Fatalf("%s: flashed before the copy ended", state)
		}

		q.Settled("t1", true, "")
		q.Tick(ctx, host) // copying -> copied
		q.Tick(ctx, host) // copied -> flash sent

		if len(host.commands) != 1 || host.commands[0] != verbFlash+" /usb/FW920.BBF" || phaseOf(q) != QueueFlashSent {
			t.Fatalf("%s: commands %v, phase %s", state, host.commands, phaseOf(q))
		}

		// It restarts, and comes back on the new version.
		host.set(state, "8.0.3", false)
		*clock = clock.Add(queueTick)
		q.Tick(ctx, host)
		host.set("IDLE", "9.2.0+18000", true)
		*clock = clock.Add(2 * time.Minute)

		if q.Tick(ctx, host) || phaseOf(q) != QueueUpdated {
			t.Fatalf("%s: phase %s", state, phaseOf(q))
		}

		if len(host.sent) != 1 || len(host.commands) != 1 {
			t.Fatalf("%s: sent again: %v %v", state, host.sent, host.commands)
		}
	}
}

func TestQueueHoldsTheFlashWhenAPrintStartedAfterTheCopy(t *testing.T) {
	q, host, _ := newQueue(t)
	ctx := context.Background()

	host.set("FINISHED", "8.0.3", true)
	q.Tick(ctx, host)
	q.Settled("t1", true, "")
	q.Tick(ctx, host)

	host.set("PRINTING", "8.0.3", true)
	q.Tick(ctx, host)
	q.Tick(ctx, host)

	if len(host.commands) != 0 || phaseOf(q) != QueueCopied {
		t.Fatalf("flashed a printing printer: %v, phase %s", host.commands, phaseOf(q))
	}

	// The print ends: the flash goes out, and the file is not sent again.
	host.set("FINISHED", "8.0.3", true)
	q.Tick(ctx, host)

	if len(host.commands) != 1 || len(host.sent) != 1 {
		t.Fatalf("commands %v, sent %v", host.commands, host.sent)
	}
}

func TestQueueWithoutAGrantFailsAndDoesNotRetry(t *testing.T) {
	q, host, clock := newQueue(t)
	ctx := context.Background()

	host.transfer = "" // the printer already holds the file
	host.flashErr = deviceapi.ErrDenied
	host.set("IDLE", "8.0.3", true)
	q.Tick(ctx, host)
	q.Tick(ctx, host)

	if phaseOf(q) != QueueFailed {
		t.Fatalf("phase %s", phaseOf(q))
	}

	*clock = clock.Add(time.Hour)
	if q.Tick(ctx, host) || len(host.commands) != 1 {
		t.Fatalf("tried again: %v", host.commands)
	}
}

func TestQueueRefusedCopyFailsAndDoesNotRetry(t *testing.T) {
	q, host, clock := newQueue(t)
	ctx := context.Background()

	host.sendErr = []error{deviceapi.ErrDenied}
	host.set("IDLE", "8.0.3", true)
	q.Tick(ctx, host)

	if e := q.List()[0]; e.Phase != QueueFailed || e.Reason != notGranted {
		t.Fatalf("after a refused copy: %+v", e)
	}

	*clock = clock.Add(time.Hour)
	if q.Tick(ctx, host) || len(host.sent) != 1 {
		t.Fatalf("tried again: %v", host.sent)
	}
}

func TestQueueRetriesAFailedCopyThreeTimes(t *testing.T) {
	q, host, clock := newQueue(t)
	ctx := context.Background()
	boom := errors.New("the printer did not take the file")

	host.sendErr = []error{boom, boom, boom}
	host.set("IDLE", "8.0.3", true)

	q.Tick(ctx, host)

	if e := q.List()[0]; e.Phase != QueueWaiting || e.Attempts != 1 || e.RetryAfter == nil {
		t.Fatalf("after one failure: %+v", e)
	}

	// Not again before the pause is over.
	q.Tick(ctx, host)

	if len(host.sent) != 1 {
		t.Fatalf("retried at once: %v", host.sent)
	}

	*clock = clock.Add(retryWait + time.Second)
	q.Tick(ctx, host)
	*clock = clock.Add(retryWait + time.Second)
	q.Tick(ctx, host)

	if e := q.List()[0]; e.Phase != QueueFailed || e.Attempts != 3 || len(host.sent) != 3 {
		t.Fatalf("after three failures: %+v, sent %d", e, len(host.sent))
	}
}

func TestQueueReplacesAStaleFileOfTheSameName(t *testing.T) {
	q, host, _ := newQueue(t)

	host.sendErr = []error{deviceapi.ErrNameTaken}
	host.set("IDLE", "8.0.3", true)
	q.Tick(context.Background(), host)

	if len(host.commands) != 1 || host.commands[0] != verbDeleteFile+" /usb/FW920.BBF" || len(host.sent) != 2 || phaseOf(q) != QueueCopying {
		t.Fatalf("commands %v, sent %v, phase %s", host.commands, host.sent, phaseOf(q))
	}
}

func TestQueueEndsWithoutSendingAnything(t *testing.T) {
	ctx := context.Background()

	// A newer firmware came out while the printer was busy.
	q, host, _ := newQueue(t)
	host.newest = "v9.3.0"
	host.set("IDLE", "8.0.3", true)
	q.Tick(ctx, host)

	if phaseOf(q) != QueueSuperseded || len(host.sent) != 0 {
		t.Fatalf("superseded: %s %v", phaseOf(q), host.sent)
	}

	// Somebody updated it another way.
	q, host, _ = newQueue(t)
	host.set("PRINTING", "9.2.0+18000", true)
	q.Tick(ctx, host)

	if phaseOf(q) != QueueUpdated || len(host.sent) != 0 {
		t.Fatalf("already updated: %s %v", phaseOf(q), host.sent)
	}

	// It never came free.
	q, host, clock := newQueue(t)
	*clock = clock.Add(queueLife + time.Minute)
	q.Tick(ctx, host)

	if phaseOf(q) != QueueExpired || len(host.sent) != 0 {
		t.Fatalf("expired: %s %v", phaseOf(q), host.sent)
	}
}

func TestQueueFollowsAFlashThatDidNotTake(t *testing.T) {
	ctx := context.Background()

	flashed := func(t *testing.T) (*Queue, *fakeHost, *time.Time) {
		q, host, clock := newQueue(t)
		host.transfer = ""
		host.set("IDLE", "8.0.3", true)
		q.Tick(ctx, host)
		q.Tick(ctx, host)

		if phaseOf(q) != QueueFlashSent {
			t.Fatalf("phase %s", phaseOf(q))
		}

		return q, host, clock
	}

	// Back on the old version, and still there after the settle time.
	q, host, clock := flashed(t)
	host.set("IDLE", "8.0.3", false)
	q.Tick(ctx, host)
	host.set("IDLE", "8.0.3", true)
	*clock = clock.Add(time.Minute)
	q.Tick(ctx, host)
	*clock = clock.Add(settleLimit)
	q.Tick(ctx, host)

	if phaseOf(q) != QueueSameVersion {
		t.Fatalf("same version: %s", phaseOf(q))
	}

	// Away, and not back in time.
	q, host, clock = flashed(t)
	host.gone = true
	*clock = clock.Add(followLimit)
	q.Tick(ctx, host)

	if phaseOf(q) != QueueNoReturn {
		t.Fatalf("no return: %s", phaseOf(q))
	}
}

func TestQueueCancelAndRestart(t *testing.T) {
	q, host, _ := newQueue(t)
	ctx := context.Background()

	// Kept across a restart.
	if again := NewQueue(q.dir); len(again.List()) != 1 || again.List()[0].Phase != QueueWaiting {
		t.Fatalf("read back %+v", again.List())
	}

	// A copy under way cannot be cancelled, a waiting entry can.
	host.set("IDLE", "8.0.3", true)
	q.Tick(ctx, host)

	if err := q.Remove("xl09"); !errors.Is(err, errQueueBusy) {
		t.Fatalf("cancelled a copy under way: %v", err)
	}

	q, host, _ = newQueue(t)
	if err := q.Remove("xl09"); err != nil || phaseOf(q) != QueueCancelled {
		t.Fatalf("cancel: %v, %s", err, phaseOf(q))
	}

	host.set("IDLE", "8.0.3", true)
	if q.Tick(ctx, host) || len(host.sent) != 0 {
		t.Fatalf("a cancelled entry was worked: %v", host.sent)
	}

	// A second remove forgets the ended entry, and it can be queued again.
	if err := q.Remove("xl09"); err != nil || len(q.List()) != 0 {
		t.Fatalf("forget: %v, %d left", err, len(q.List()))
	}
}
