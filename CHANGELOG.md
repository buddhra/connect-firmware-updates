# Changelog

What an operator sees change when they upgrade this module, newest release
first. `version:` in `module.yaml` is the newest heading below.

## 0.3.2 - 2026-12-18

### Fixed

- A queued printer shows that it is queued. When the printer had also been in the last manual
  run, the last column went on showing that run's result, such as *Skipped: busy*, and hid the
  queue status and its *Cancel*.

### Changed

- The last column is headed *Progress*, since it shows both the last run and the queue.

## 0.3.1 - 2026-12-18

### Added

- A *Status* column on the Firmware Updates page shows what each printer is doing now: idle,
  ready, printing, paused, finished, needing attention, in an error or offline. It uses the same
  words and colours as the printers listing and follows the printer as it changes. Sorting by it
  puts the printers that can be updated now first.

### Changed

- The column with the *Update available* and *Up to date* badges is now headed *Update*.
- The highlighted button follows what is ticked. With a busy printer among them it is *Update when
  free*, which handles every ticked printer; with only printers at rest it is *Copy to selected*.

## 0.3.0 - 2026-12-17

Needs Prusa Connect 0.1.0-beta.2 or newer. Installing it asks for more than before, because the
queue works as the extension itself: see "What it asks for" in the README.

### Added

- *Update when free* on the Firmware Updates page. Tick printers, whatever they are doing, and
  confirm once. Each one is then updated by the server the next time it has finished a print or
  is idle, without the page open. Nothing is sent to a printer while it prints: the firmware is
  copied and installed back to back once the printer is free. Each row shows where its update
  stands, and a queued update can be cancelled until it starts.
- A queued printer that is marked ready is left alone until its next print has ended, since a
  job may be sent to it at any moment.
- A queued update is dropped when the printer was not free in 7 days, when a newer firmware came
  out in the meantime, and after three failed attempts. A printer that was updated another way
  in the meantime counts as updated.
- *Select idle* ticks the out-of-date printers that can be updated right now: connected, and
  idle, ready, finished or stopped.

### Changed

- Updating a printer that is marked ready now first tells it that it is not ready, so no job
  starts while the firmware is copied and installed. It stays not ready afterwards; mark it
  ready again once you have looked at it.

## 0.2.5 - 2026-12-17

### Fixed

- Firmware is no longer copied to a printer that is printing. A file sent to a printer during a
  print can cause print defects, and until now only the installation waited for the printer to
  be free. *Copy to selected* skips a printer that is printing, paused, busy or in an error, and
  says why, and *Copy to the printer* on a printer's Status tab is switched off with the reason.
  A copy goes only to a printer that is idle, ready, finished or stopped.

## 0.2.4 - 2026-12-07

### Added

- The table on the Firmware Updates page sorts by any column: press a column's head to sort by
  it, and again to turn the order round. Names sort with their numbers as numbers (402 before
  1024, XL9 before XL10), versions as versions. *Status* puts printers with an update first, and
  *This run* puts printers that failed or were skipped first. A printer with nothing in the
  sorted column is always last. The page remembers the order you chose.

### Changed

- Printers are in name order when the page opens. Before, they were in the order the server
  listed them.

## 0.2.3 - 2026-12-07

### Fixed

- The XL+ is offered its firmware. It reports its model as XLP, which the module did not know,
  so it found no image for it and refused to check one. It now takes the XL_XL+ file, and the
  file's header may name either the XL (3.1.0) or the XL+ (3.1.1).

## 0.2.2 - 2026-12-03

### Changed

- The Firmware Updates section on a printer's Status tab uses the card's width: what is installed
  on the left, the channel and the buttons on the right, the release notes across the bottom. On
  a phone or in a narrow pane it is one column as before.
- Fewer rows: the release date stands beside the newest version, and a printer already on the
  newest version shows one version row, not two that say the same.
- *Release on GitHub* sits on the line of the release notes.

## 0.2.1 - 2026-12-03

### Changed

- The Firmware Updates section on a printer's Status tab looks like the sections around it: it
  sits in a card, lists installed and newest version the way the printer's details are listed,
  and says what happened in the same notices and error boxes as the rest of Prusa Connect.
- A printer that is already on the newest version no longer offers the copy as its main button.
  The copy is still there as a link, to install the same version again.
- *Install now* is switched off, with the reason, for a person who may not install firmware on
  that printer. Before, it failed only after it was pressed.
- The release notes open in place under *Release notes*, and dates follow the language chosen in
  Prusa Connect.
- The Firmware Updates page says how a run is going in the same notices.

## 0.2.0 - 2026-12-02

### Added

- Update many printers from the Firmware Updates page. Tick printers, or press *Select all out of
  date* (optionally for one model), then *Copy to selected*. Up to 8 printers are copied to at
  once, and each row shows waiting, copying, copied or why the copy failed. Printers of different
  models can be in one run; each gets the image for its own model.
- *Install on copied* asks once, listing every printer and the version going to it, then starts
  the installation on each printer whose copy landed. A printer that is printing, paused, busy,
  in an error, not connected, or that you may not flash is skipped and says why. Skipped printers
  are not retried; start another run for them.
- After the installation starts, each printer is followed until it reconnects: *Updated*, *Same
  version (flash failed?)*, or *Didn't come back in 15 minutes*.
- One run at a time. The result for each printer is kept on the server, so the page shows the
  last run when it is opened again. If the page is closed during a run, nothing more is installed
  and the page says so when it is reopened; an installation a printer had already started goes on
  by itself.

### Fixed

- After *Install now* on a printer's Status tab, the section follows the printer and says whether
  it came back on the new version. Before, it went on showing the old version and *Update
  available* until the page was reloaded, and offered *Copy to the printer* again at once.

### Changed

- The README says that a server switching from the original module has to delete the original's
  data folder before this one starts.
- Only a printer whose firmware is older than the newest of its channel can be ticked, so a run
  never installs an older or an equal version.

## 0.1.2 - 2026-12-02

The first release of the fork at `github.com/buddhra/connect-firmware-updates`. It installs
under its own namespace, `com.github.aux.buddhra.connect-firmware-updates`, so it is a different
module from the original. Uninstall the original first (see the README), or two Firmware Updates
pages show side by side. The channel chosen for each printer is not carried over.

### Fixed

- *Install now* starts the flash. Before, it sent a command name Prusa Connect does not know
  (`FLASH`), and every attempt was refused with "this build has no such capability verb". It now
  sends `core.command.flash`.

### Changed

- The README says what a person needs for each step: operate to copy, and for the flash either
  ownership of the printer or a grant for the flash on that printer.
- A GitHub release now carries the module as one `.tar.gz` with its SHA-256, to install through
  Prusa Connect's API.

## 0.1.1 - 2026-11-26

### Fixed

- A printer whose model is spelled in another case than expected, such as a CORE One reporting
  `COREONE`, can now copy its update to the printer. Before, the update was offered, but the
  image check refused it as an unknown model.
- A CORE One INDX that Prusa Connect reports as `COREONEINDX`, without the underscore, is offered
  its INDX firmware. Before, no update was offered at all. A model is now recognized in every
  spelling Prusa Connect accepts for it.

## 0.1.0 - 2026-11-18

### Added

- Reads the releases of [Prusa-Firmware-Buddy](https://github.com/prusa3d/Prusa-Firmware-Buddy/releases)
  every `check_hours` hours and finds the newest firmware for every printer model.
- Each printer follows the stable channel or, when chosen on its Status tab, the beta channel
  (alpha, beta and release-candidate firmware). The setting `default_channel` sets the channel of
  a printer nobody chose one for.
- A line on every printer card when an update is available, a section on the printer's Status tab,
  and a Firmware Updates page listing every printer.
- Installs only on request: "Copy to the printer" downloads the image and puts it on the
  printer's USB drive, and "Install now" starts the flash. Both ask for confirmation.
- Every downloaded image is held to the size and SHA-256 GitHub publishes for it, and to the
  printer code and version in its own header. A file that does not fit the printer is never sent.
