// Command firmware-updates is a Prusa Connect module that watches the Buddy
// firmware releases on GitHub and says, for every printer, whether a newer
// firmware is out on the channel the printer follows: stable, or beta for a
// printer an operator chose to run pre-releases on.
//
// It never installs anything by itself. The browser half offers to copy the
// image onto the printer's USB drive and to start the flash, and both happen
// only when a person presses the button and confirms.
//
// # Routes
//
//	GET  /status?models=MK4S,XL   the offers for those models, the channels, when GitHub was read
//	PUT  /devices/{id}/channel    {"channel": "stable" | "beta" | ""}, "" is the default channel
//	POST /refresh                 read GitHub now
//	POST /stage                   {"model", "tag"}: download the image into a storage of this server
//
// Paths are relative to /api/v1/modules/com.github.aux.buddhra.connect-firmware-updates.
package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prusa3d/prusa-connect/sdk/accessapi"
	"github.com/prusa3d/prusa-connect/sdk/busapi"
	"github.com/prusa3d/prusa-connect/sdk/deviceapi"
	"github.com/prusa3d/prusa-connect/sdk/event"
	"github.com/prusa3d/prusa-connect/sdk/extension"
	"github.com/prusa3d/prusa-connect/sdk/fault"
	"github.com/prusa3d/prusa-connect/sdk/routesapi"
	"github.com/prusa3d/prusa-connect/sdk/storageapi"
	"github.com/prusa3d/prusa-connect/sdk/wire"
	"github.com/prusa3d/prusa-connect/sdk/wirerpc"
)

const (
	name    = "firmware-updates"
	release = extension.Version("0.3.0")
)

// Settings is the module's configuration. Every key and its default is in
// module.yaml, and an operator edits them on the module's Settings tab.
type Settings struct {
	DefaultChannel string `json:"default_channel"`
	MiniLanguage   string `json:"mini_language"`
	CheckHours     int    `json:"check_hours"`
	Storage        string `json:"storage"`
	GithubToken    string `json:"github_token"`
}

func defaults() Settings {
	return Settings{DefaultChannel: ChannelStable, MiniLanguage: "german", CheckHours: 6, Storage: "local"}
}

//nolint:gochecknoglobals // set on plugin.configure, read by the routes.
var (
	held    atomic.Pointer[Settings]
	catalog atomic.Pointer[Catalog]
	runs    atomic.Pointer[RunStore]
	wake    = make(chan struct{}, 1)
)

func settings() Settings {
	if s := held.Load(); s != nil {
		return *s
	}

	return defaults()
}

func cat() *Catalog {
	if c := catalog.Load(); c != nil {
		return c
	}

	c := NewCatalog("")
	catalog.CompareAndSwap(nil, c)

	return catalog.Load()
}

// The queue and the goroutine that works it. The data directory arrives on
// plugin.configure, so the queue is built there and not at start.
//
//nolint:gochecknoglobals // set on plugin.configure, read by the routes.
var (
	queue     atomic.Pointer[Queue]
	queueMu   sync.Mutex
	queueDir  string
	queueStop context.CancelFunc
	// queueWork is what starts the worker: the session's context and the
	// queue's way onto the host. It is set once, in run.
	queueWork func(*Queue) context.CancelFunc
)

func theQueue() *Queue {
	if q := queue.Load(); q != nil {
		return q
	}

	startQueue("")

	return queue.Load()
}

// startQueue builds the queue over dir and starts its worker. A second call
// with the same directory changes nothing.
func startQueue(dir string) {
	queueMu.Lock()
	defer queueMu.Unlock()

	if queue.Load() != nil && (dir == "" || dir == queueDir) {
		return
	}

	if queueStop != nil {
		queueStop()
	}

	q := NewQueue(dir)
	queueDir = dir
	queue.Store(q)

	if queueWork != nil {
		queueStop = queueWork(q)
	}
}

// liveHost is the queue's way onto the host: the fleet as this module's own
// principal, and this module's own staging.
type liveHost struct {
	devices *deviceapi.Client
	files   *storageapi.Client
}

func (h liveHost) Device(ctx context.Context, id string) (deviceapi.Device, error) {
	return h.devices.Get(ctx, deviceapi.GetParams{ID: id})
}

func (h liveHost) Stage(ctx context.Context, model, tag string) (stagedImage, error) {
	held, raised := stageFirmware(ctx, h.files, "", model, tag)
	if raised != nil {
		return stagedImage{}, raised
	}

	return stagedImage{Storage: held.Storage, Path: held.Path, PrinterFile: held.PrinterFile}, nil
}

func (h liveHost) Send(ctx context.Context, id string, image stagedImage) (string, string, error) {
	sent, err := h.devices.Send(ctx, deviceapi.SendParams{
		ID: id, Storage: image.Storage, Source: image.Path, Path: "usb/" + image.PrinterFile,
	})

	return sent.TransferID, sent.Path, err
}

func (h liveHost) Command(ctx context.Context, id, verb string, args map[string]string) error {
	result, err := h.devices.Command(ctx, deviceapi.CommandParams{ID: id, Verb: verb, Args: args})
	if err != nil {
		return err
	}

	if !result.OK {
		return errors.New("the printer refused " + verb + ": " + result.MachineReason)
	}

	return nil
}

func (liveHost) Newest(model, channel string) string {
	if offer := offerOn(model, channel); offer != nil {
		return offer.Tag
	}

	return ""
}

// offerOn is the newest firmware for a model on a channel, or nil.
func offerOn(model, channel string) *Offer {
	stable, beta := cat().Offers(model, settings().MiniLanguage)
	if channel == ChannelBeta {
		return beta
	}

	return stable
}

// followTransfers tells the queue how each copy ended. The host says so on
// its event stream, and the stream is opened again when it ends.
func followTransfers(ctx context.Context, conn busapi.Opener) {
	for ctx.Err() == nil {
		_ = busapi.Subscribe(ctx, conn, busapi.SubscribeParams{
			Types: []string{event.TypeDeviceTransferSettled},
		}, func(window busapi.Window) error {
			for _, raw := range window.Events {
				var envelope event.Envelope
				if json.Unmarshal(raw, &envelope) != nil || envelope.Type != event.TypeDeviceTransferSettled {
					continue
				}

				var settled event.TransferSettled
				if json.Unmarshal(envelope.Data, &settled) != nil {
					continue
				}

				reason := settled.Reason
				if reason == "" {
					reason = settled.State
				}

				theQueue().Settled(settled.TransferID, settled.State == event.TransferDone, reason)
			}

			return nil
		})

		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

func runStore() *RunStore {
	if s := runs.Load(); s != nil {
		return s
	}

	runs.CompareAndSwap(nil, NewRunStore(""))

	return runs.Load()
}

//go:embed openapi.json
var openAPI []byte

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", name, err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	line, err := wire.Handshake{
		Protocol: wire.ProtocolMajor,
		MinMinor: wire.MinMinor,
		MaxMinor: wire.MaxMinor,
		Address:  wire.StdioAddress,
	}.Line()
	if err != nil {
		return fmt.Errorf("render the handshake: %w", err)
	}

	if _, err = os.Stdout.WriteString(line); err != nil {
		return fmt.Errorf("write the handshake: %w", err)
	}

	serves := wirerpc.Methods{}

	conn, err := wirerpc.NewConn(stdio{}, wirerpc.Options{Role: wirerpc.RoleChild, Methods: serves})
	if err != nil {
		return fmt.Errorf("build the session: %w", err)
	}

	files := storageapi.NewClient(conn)
	devices := deviceapi.NewClient(conn)

	queueMu.Lock()
	queueWork = func(q *Queue) context.CancelFunc {
		working, stop := context.WithCancel(ctx)

		go q.Run(working, liveHost{devices: devices, files: files})

		return stop
	}
	queueMu.Unlock()

	for method, handler := range methods(files, devices, accessapi.NewClient(conn)) {
		serves[method] = handler
	}

	go poll(ctx)
	go followTransfers(ctx, conn)

	fmt.Fprintf(os.Stderr, "%s %s is serving on stdio as pid %d\n", name, release, os.Getpid())

	if err = conn.Serve(ctx); err != nil {
		return fmt.Errorf("serve: %w", err)
	}

	return nil
}

func methods(files *storageapi.Client, devices *deviceapi.Client, access *accessapi.Client) wirerpc.Methods {
	return wirerpc.Methods{
		wirerpc.MethodInfo: func(context.Context, wirerpc.Call) (any, error) {
			return routesapi.Describe(wirerpc.Info{
				Name: name, Version: release, Contract: wirerpc.Contract,
				Serves: []wirerpc.Method{wirerpc.MethodConfigure},
			}, openAPI)
		},
		wirerpc.MethodConfigure: wirerpc.ConfigureGranted(func(_ context.Context, sent Settings, grants wirerpc.Grants) error {
			sent.DefaultChannel = strings.ToLower(strings.TrimSpace(sent.DefaultChannel))
			if sent.DefaultChannel != ChannelStable && sent.DefaultChannel != ChannelBeta {
				return fmt.Errorf("default_channel is %q, expected stable or beta", sent.DefaultChannel)
			}

			if sent.CheckHours < 1 {
				sent.CheckHours = 1
			}

			if sent.Storage == "" {
				sent.Storage = "local"
			}

			sent.MiniLanguage = strings.ToLower(strings.TrimSpace(sent.MiniLanguage))
			held.Store(&sent)

			if catalog.Load() == nil || grants.Data != "" {
				catalog.Store(NewCatalog(grants.Data))
			}

			if runs.Load() == nil || grants.Data != "" {
				runs.Store(NewRunStore(grants.Data))
			}

			startQueue(grants.Data)

			select {
			case wake <- struct{}{}:
			default:
			}

			return nil
		}),
		wirerpc.MethodShutdown: func(context.Context, wirerpc.Call) (any, error) {
			return nil, nil
		},
		routesapi.MethodServe: routesapi.Serve(routes(files, devices, access)),
	}
}

// poll reads GitHub at start and then every check_hours.
func poll(ctx context.Context) {
	// Wait for the settings, which name the data directory.
	select {
	case <-ctx.Done():
		return
	case <-wake:
	case <-time.After(10 * time.Second):
	}

	for {
		fetchCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		if err := cat().Refresh(fetchCtx, settings().GithubToken); err != nil {
			fmt.Fprintf(os.Stderr, "%s: reading the firmware releases failed: %v\n", name, err)
		}

		cancel()

		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-time.After(time.Duration(settings().CheckHours) * time.Hour):
		}
	}
}

// statusAnswer is GET /status.
type statusAnswer struct {
	DefaultChannel string                       `json:"default_channel"`
	Checked        *time.Time                   `json:"checked,omitempty"`
	Error          string                       `json:"error,omitempty"`
	Channels       map[string]string            `json:"channels"`
	Models         map[string]map[string]*Offer `json:"models"`
	Storage        string                       `json:"storage"`
}

func routes(files *storageapi.Client, devices *deviceapi.Client, access *accessapi.Client) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		s := settings()
		c := cat()
		checked, lastErr := c.Checked()

		out := statusAnswer{
			DefaultChannel: s.DefaultChannel,
			Error:          lastErr,
			Channels:       c.Channels(),
			Models:         map[string]map[string]*Offer{},
			Storage:        s.Storage,
		}

		if !checked.IsZero() {
			out.Checked = &checked
		}

		for _, model := range strings.Split(r.URL.Query().Get("models"), ",") {
			model = strings.TrimSpace(model)
			if model == "" || len(out.Models) >= 64 {
				continue
			}

			stable, beta := c.Offers(model, s.MiniLanguage)
			out.Models[model] = map[string]*Offer{ChannelStable: stable, ChannelBeta: beta}
		}

		answer(w, http.StatusOK, out)
	})

	mux.HandleFunc("PUT /devices/{id}/channel", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Channel string `json:"channel"`
		}

		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
			refuse(w, r, BadRequest.New("the body is not JSON: "+err.Error()))

			return
		}

		if err := cat().SetChannel(r.PathValue("id"), body.Channel); err != nil {
			refuse(w, r, BadRequest.New(err.Error()))

			return
		}

		answer(w, http.StatusOK, map[string]any{"device": r.PathValue("id"), "channel": body.Channel})
	})

	mux.HandleFunc("POST /refresh", func(w http.ResponseWriter, r *http.Request) {
		if err := cat().Refresh(r.Context(), settings().GithubToken); err != nil {
			refuse(w, r, GithubFailed.New(err.Error()))

			return
		}

		checked, _ := cat().Checked()
		answer(w, http.StatusOK, map[string]any{"checked": checked})
	})

	mux.HandleFunc("POST /stage", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
			Tag   string `json:"tag"`
		}

		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
			refuse(w, r, BadRequest.New("the body is not JSON: "+err.Error()))

			return
		}

		staged, raised := stageFirmware(r.Context(), files, routesapi.PrincipalOf(r), body.Model, body.Tag)
		if raised != nil {
			refuse(w, r, raised)

			return
		}

		answer(w, http.StatusOK, staged)
	})

	// The record of the newest bulk run. The page that drives a run writes it
	// as it goes; nothing here reaches a printer.
	mux.HandleFunc("GET /run", func(w http.ResponseWriter, _ *http.Request) {
		run, active := runStore().Get()
		answer(w, http.StatusOK, map[string]any{"run": run, "active": active})
	})

	mux.HandleFunc("PUT /run", func(w http.ResponseWriter, r *http.Request) {
		var sent Run

		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&sent); err != nil {
			refuse(w, r, BadRequest.New("the body is not JSON: "+err.Error()))

			return
		}

		run, err := runStore().Put(sent, routesapi.PrincipalOf(r))

		switch {
		case errors.Is(err, errRunActive):
			refuse(w, r, RunActive.New("another bulk run is in progress, wait for it to end"))
		case err != nil:
			refuse(w, r, BadRequest.New(err.Error()))
		default:
			answer(w, http.StatusOK, map[string]any{"run": run, "active": run.State != RunDone})
		}
	})

	// The queue: printers that are updated the next time they have finished
	// a print or are idle. Queueing is done for a person, who must reach the
	// printer and hold configure on it. The flash itself still needs the
	// grant that person's page writes for this module on that printer.
	queueAnswer := func(w http.ResponseWriter, rejected []queueRejection) {
		if rejected == nil {
			rejected = []queueRejection{}
		}

		answer(w, http.StatusOK, map[string]any{
			"entries": theQueue().List(), "subject": "sink:" + name, "rejected": rejected,
		})
	}

	mux.HandleFunc("GET /queue", func(w http.ResponseWriter, _ *http.Request) {
		queueAnswer(w, nil)
	})

	mux.HandleFunc("POST /queue", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Devices []string `json:"devices"`
		}

		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil {
			refuse(w, r, BadRequest.New("the body is not JSON: "+err.Error()))

			return
		}

		if len(body.Devices) == 0 || len(body.Devices) > maxQueue {
			refuse(w, r, BadRequest.New("a request queues between 1 and 512 printers"))

			return
		}

		person := routesapi.PrincipalOf(r)
		channels := cat().Channels()

		var rejected []queueRejection

		for _, id := range body.Devices {
			entry, why := queueEntryFor(r.Context(), devices, access, person, id, channels[id])
			if why == "" {
				if err := theQueue().Add(entry); err != nil {
					why = err.Error()
				}
			}

			if why != "" {
				rejected = append(rejected, queueRejection{Device: id, Reason: why})
			}
		}

		queueAnswer(w, rejected)
	})

	mux.HandleFunc("DELETE /queue/{device}", func(w http.ResponseWriter, r *http.Request) {
		if raised := queueFault(theQueue().Remove(r.PathValue("device"))); raised != nil {
			refuse(w, r, raised)

			return
		}

		queueAnswer(w, nil)
	})

	mux.HandleFunc("POST /queue/{device}/released", func(w http.ResponseWriter, r *http.Request) {
		if raised := queueFault(theQueue().Released(r.PathValue("device"))); raised != nil {
			refuse(w, r, raised)

			return
		}

		queueAnswer(w, nil)
	})

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		refuse(w, r, RouteNotFound.
			New("this module serves no route at "+r.URL.Path).
			With(fault.StringParam("path", r.URL.Path)))
	})

	return mux
}

// queueRejection is a printer that was not queued, and why.
type queueRejection struct {
	Device string `json:"device"`
	Reason string `json:"reason"`
}

func queueFault(err error) *fault.Fault {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errQueueBusy):
		return QueueBusy.New(err.Error())
	case errors.Is(err, errQueueAbsent):
		return NotQueued.New(err.Error())
	default:
		return BadRequest.New(err.Error())
	}
}

// queueEntryFor builds the entry for one printer as the person asking sees
// it, or says why it is not queued: unknown, forbidden, no_firmware or
// current.
func queueEntryFor(
	ctx context.Context, devices *deviceapi.Client, access *accessapi.Client, person, id, chosen string,
) (QueueEntry, string) {
	device, err := devices.Get(ctx, deviceapi.GetParams{Principal: person, ID: id})
	if err != nil || device.Retired {
		return QueueEntry{}, "unknown"
	}

	// Flashing is a verb of the configure class. A person who does not hold
	// that class on the printer could not flash it at their own page.
	decision, err := access.Check(ctx, accessapi.CheckParams{
		Subject: person, Action: "configure", ObjectType: "device", ObjectID: id,
	})
	if err != nil || !decision.Allowed {
		return QueueEntry{}, "forbidden"
	}

	channel := chosen
	if channel == "" {
		channel = settings().DefaultChannel
	}

	offer := offerOn(device.Model, channel)
	if offer == nil {
		return QueueEntry{}, "no_firmware"
	}

	installed, known := ParseVersion(device.Firmware)
	newest, _ := ParseVersion(offer.Version)

	if known && installed.Compare(newest) >= 0 {
		return QueueEntry{}, "current"
	}

	label := device.Name
	if label == "" {
		label = id
	}

	return QueueEntry{
		Device: id, Name: label, Model: device.Model, From: device.Firmware,
		Version: offer.Version, Tag: offer.Tag, Channel: channel, By: person,
	}, ""
}

// staged is one checked firmware image in a storage of this server.
type staged struct {
	Storage     string `json:"storage"`
	Path        string `json:"path"`
	Size        int64  `json:"size"`
	SHA256      string `json:"sha256"`
	Version     string `json:"version"`
	PrinterFile string `json:"printer_file"`
	BuiltFor    string `json:"built_for"`
}

// stageFirmware downloads the image of one release for one model, holds it
// to every check, and writes it into the storage. principal is the person it
// is done for, and empty for the queue's own work. A file that fails a check
// is refused here, so nothing that reaches a printer skipped one.
func stageFirmware(
	ctx context.Context, files *storageapi.Client, principal, model, tag string,
) (staged, *fault.Fault) {
	s := settings()

	rel, asset, ok := cat().Find(tag, model, s.MiniLanguage)
	if !ok {
		return staged{}, NoFirmware.New("release " + tag + " holds no firmware for " + model)
	}

	image, err := downloadAsset(ctx, asset)
	if err != nil {
		return staged{}, GithubFailed.New(err.Error())
	}

	// The file's own header has the last word: it must name this printer and
	// the release's version, whatever the file is called.
	header, err := checkImage(image, model, rel.Version)
	if err != nil {
		return staged{}, WrongFirmware.New("refused " + asset.Name + ": " + err.Error())
	}

	path := "firmware-updates/" + asset.Name

	written, err := files.Write(ctx, storageapi.WriteParams{
		Principal: principal,
		Storage:   s.Storage,
		Path:      path,
		Size:      int64(len(image)),
	}, bytes.NewReader(image))
	if err != nil {
		return staged{}, StorageFailed.New("write " + path + " into the storage " + s.Storage + ": " + err.Error())
	}

	return staged{
		Storage: s.Storage, Path: path, Size: written.Size, SHA256: written.SHA256,
		Version: rel.Version, PrinterFile: printerFileName(rel.Version), BuiltFor: header.Code(),
	}, nil
}

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	_ = json.NewEncoder(w).Encode(body)
}

type stdio struct{}

func (stdio) Read(p []byte) (int, error)  { return os.Stdin.Read(p) }
func (stdio) Write(p []byte) (int, error) { return os.Stdout.Write(p) }
func (stdio) Close() error                { return os.Stdin.Close() }
