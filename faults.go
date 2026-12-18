// The codes this module refuses a caller with.
//
// A refusal a person or a client can see is a registered code, never a bare
// English sentence. The code is what a browser half switches on to choose a
// translation, and the English sentence travels beside it so a log line and an
// untranslated screen still read.
//
// Registering a code takes its documentation with it: what went wrong, what the
// caller should do, whether sending the same request again can work, and the
// parameters the sentence names. The sdk refuses a registration without them.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/prusa3d/prusa-connect/sdk/fault"
)

// faultDomain is the first half of every code below. It is this module's
// namespace, which the host derived from the Go module path github.com/buddhra/connect-firmware-updates, so no
// other author can register a code under it. The sdk refuses the core
// namespace, which is what keeps this module's codes apart from the server's.
//
//nolint:gochecknoglobals // a domain built once at start-up; a const cannot hold one.
var faultDomain = mustDomain("com.github.aux.buddhra.connect-firmware-updates")

// The codes this module raises. Add a code here, and nowhere else, so the list
// a client branches on is one file.
//
//nolint:gochecknoglobals // definitions built once at start-up.
var (
	// RouteNotFound is a path this module does not serve.
	RouteNotFound = fault.Register(faultDomain, "ROUTE_NOT_FOUND", http.StatusNotFound, fault.Document(
		"This module does not serve that path",
		"Read openapi.json. Every path in it is relative to the mount the operator gave this module.",
		fault.RetryNever,
		fault.ShowDetail,
		"path",
	))

	// BadRequest is a body or a value this module cannot read.
	BadRequest = fault.Register(faultDomain, "BAD_REQUEST", http.StatusBadRequest, fault.Document(
		"The request is not one this module can read",
		"Read the message, correct the request and send it again.",
		fault.RetryNever,
		fault.ShowDetail,
	))

	// GithubFailed is GitHub not answering, or answering with an error.
	GithubFailed = fault.Register(faultDomain, "GITHUB_FAILED", http.StatusBadGateway, fault.Document(
		"GitHub could not be read",
		"Check that this server reaches github.com, then try again. Without a github_token GitHub allows 60 requests an hour.",
		fault.RetryAllowed,
		fault.ShowDetail,
	))

	// NoFirmware is a release that holds no image for the printer's model.
	NoFirmware = fault.Register(faultDomain, "NO_FIRMWARE", http.StatusNotFound, fault.Document(
		"That release holds no firmware for this printer",
		"Check for updates again; the release list may have changed.",
		fault.RetryNever,
		fault.ShowDetail,
	))

	// WrongFirmware is a downloaded file whose header names another printer
	// or another version. Nothing is sent to the printer.
	WrongFirmware = fault.Register(faultDomain, "WRONG_FIRMWARE", http.StatusConflict, fault.Document(
		"The downloaded file is not the firmware for this printer",
		"Nothing was sent to the printer. Report the release; do not install this file by hand.",
		fault.RetryNever,
		fault.ShowDetail,
	))

	// RunActive is a bulk run started while another page is driving one.
	RunActive = fault.Register(faultDomain, "RUN_ACTIVE", http.StatusConflict, fault.Document(
		"Another bulk run is in progress",
		"Wait until the run in the other window ends. A run whose page was closed frees itself within a minute.",
		fault.RetryAllowed,
		fault.ShowDetail,
	))

	// QueueBusy is a queued update that is copying or installing right now.
	QueueBusy = fault.Register(faultDomain, "QUEUE_BUSY", http.StatusConflict, fault.Document(
		"That printer's update is under way",
		"Wait until the copy or the installation has ended. It cannot be cancelled in between.",
		fault.RetryAllowed,
		fault.ShowDetail,
	))

	// NotQueued is a printer the queue does not hold.
	NotQueued = fault.Register(faultDomain, "NOT_QUEUED", http.StatusNotFound, fault.Document(
		"That printer is not in the queue",
		"Read the queue again; the entry may have ended or been removed.",
		fault.RetryNever,
		fault.ShowDetail,
	))

	// StorageFailed is a storage of this server refusing the image.
	StorageFailed = fault.Register(faultDomain, "STORAGE_FAILED", http.StatusBadGateway, fault.Document(
		"The firmware could not be written into the server's storage",
		"Check the storage setting of this module and that you may upload files.",
		fault.RetryAllowed,
		fault.ShowDetail,
	))
)

// mustDomain builds this module's fault domain. A name the sdk refuses is a
// mistake in this file, so it stops the process at start-up rather than
// answering a caller with an empty code.
func mustDomain(name string) fault.Domain {
	domain, err := fault.NewDomain(name)
	if err != nil {
		panic(fmt.Sprintf("firmware-updates: %s is not a fault domain: %v", name, err))
	}

	return domain
}

// refuse writes one refusal as RFC 9457 frames it, which is the shape the
// generated client reads and the shape describeFault reads in the browser half:
// the code, the English sentence, the values that sentence names, and where the
// code is documented.
func refuse(w http.ResponseWriter, r *http.Request, raised *fault.Fault) {
	problem := raised.ProblemJSON(r.URL.Path)

	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(problem.Status)

	_ = json.NewEncoder(w).Encode(problem)
}
