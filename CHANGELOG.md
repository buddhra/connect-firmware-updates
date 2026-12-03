# Changelog

What an operator sees change when they upgrade this module, newest release
first. `version:` in `module.yaml` is the newest heading below.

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
