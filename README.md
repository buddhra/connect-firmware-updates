# Firmware Updates for Prusa Connect

A [Prusa Connect](https://github.com/prusa3d/prusa-connect) extension that tells you when new
firmware is out for your Prusa printers, and installs it only when you ask.

This is a fork of [ldr8/connect-firmware-updates](https://github.com/LDR8/connect-firmware-updates).
It installs as its own module, `com.github.aux.buddhra.connect-firmware-updates`, so remove the
original before you install this one (see [Install](#install)).

- Reads the releases of [Prusa-Firmware-Buddy](https://github.com/prusa3d/Prusa-Firmware-Buddy/releases)
  every few hours.
- Finds the right image for every printer: CORE One, CORE One L, their INDX variants, MK4, MK4S,
  MK3.9, MK3.9S, MK3.5, MK3.5S, XL and MINI (in the language you choose).
- Each printer follows the **stable** channel, or the **beta** channel if you choose it for that
  printer. Beta offers alpha, beta and release-candidate firmware.
- **Nothing is installed by itself.** Updating takes two steps, each confirmed: copy the image to
  the printer's USB drive, then start the installation.

## Where it shows

| place | what |
| --- | --- |
| printer listing | one line on each printer's card when an update is available |
| printer → Status tab | installed and newest version, channel (Default / Stable / Beta), release notes, *Copy to the printer* and *Install now* |
| sidebar → Firmware Updates | every printer with its channel and newest version, *Check now*, and updating many printers at once |
| Settings → Extensions → Firmware Updates | the settings below |

## Settings

| key | default | what |
| --- | --- | --- |
| `default_channel` | `stable` | the channel of a printer nobody chose one for: `stable` or `beta` |
| `mini_language` | `german` | every MINI image holds English and one more language; this picks it |
| `check_hours` | `6` | how often GitHub is read |
| `storage` | `local` | the storage of this server an image is downloaded into before it goes to the printer |
| `github_token` | none | optional, only when 60 GitHub requests an hour from your server are not enough |

## How a file is checked

Before anything reaches a printer, the downloaded image must

1. be listed in the release for the printer's model, by its file name;
2. match the size and the SHA-256 GitHub publishes for it (where GitHub publishes one);
3. carry, in its own header, the printer code of that model and the release's version.

A file that fails any check is refused and never sent. The image is copied to the printer's USB
drive under an 8.3 name such as `FW802.BBF`, and the flash is the printer's own `M997`, sent only
when you press *Install now* and confirm. Install only while the printer is not printing, and do
not switch it off while it flashes.

## Updating many printers at once

On the Firmware Updates page:

1. Tick the printers, or press *Select all out of date*. With more than one model out of date
   you can narrow that to one model. Only a printer whose firmware is older than the newest of
   its channel can be ticked. One run may mix models: each printer gets the image for its own.
2. *Copy to selected* downloads each image once, checks it as described above, and copies it to
   up to 8 printers at a time. Each row shows waiting, copying, copied, or why the copy failed.
   A printer that is printing, paused, busy or in an error is skipped: nothing is copied to a
   printer during a print, because that can cause print defects.
3. *Install on copied* asks once, with a list of every printer and the version going to it. It
   then starts the installation on every printer whose copy landed.
4. Each printer is followed until it reconnects, and ends as *Updated*, *Same version (flash
   failed?)* or *Didn't come back in 15 minutes*.

A printer is skipped, and says why, when it is printing, paused, busy, in an error or in any
state other than idle, ready, finished or stopped; when it is not connected; or when you may
not flash it. Prusa Connect refuses a flash in a state it does not allow as well. A skipped
printer is not retried: start another run once it is free.

Keep the page open during a run. The page sends every copy and every flash as you, so when it
is closed nothing more is installed. An installation a printer had already started goes on by
itself. One run happens at a time, and the server keeps the result for each printer, so the
page shows the last run, and says if it was cut short, when you open it again.

Nothing here installs an older version or changes a channel.

## Updating printers when they are next free

A print farm rarely has every printer free at once. *Update when free* queues printers, and the
server updates each one the next time it has finished a print or is idle. The page need not stay
open.

1. Tick the printers, whatever they are doing, and press *Update when free*.
2. Confirm once. The dialog lists every printer and the version going to it.
3. Each row shows where its update stands: queued, copying, installing, then *Updated*, *Same
   version (flash failed?)* or *Didn't come back in 15 minutes*. *Cancel* takes a printer out of
   the queue until its copy starts.

What the queue does and does not do:

- It sends nothing to a printer that is printing, paused, busy or in an error. The image is
  copied and installed back to back once the printer reports idle, finished or stopped.
- It leaves a printer that is marked ready alone until its next print has ended, because a job
  may be sent to a ready printer at any moment.
- It reads the printer's state again right before the flash. If a print started after the copy,
  the flash waits for that print to end.
- It checks every image exactly as a manual copy does, and uses the printer's own model as the
  server reports it.
- It drops an update when the printer was not free in 7 days, when a newer firmware came out
  meanwhile, and after three failed attempts.

**How the queue is allowed to flash.** Queueing is the one case where firmware is installed with
nobody at a page, so it is tied to the printers you chose. Installing this extension gives it no
right to act on any printer. When you confirm a queue, the page writes two grants as you, for
this extension on each queued printer and on no other: the *manager* role, which lets it copy a
file and send commands, and `core.command.flash`. Only the printer's owner or an administrator
can write them. When an update has ended, the page of any administrator takes both back. Until
then they stay: an extension cannot withdraw its own grants.

## What it asks for

| request | why |
| --- | --- |
| `write_storage` | the image is written into a storage of your server, so it can be sent to the printer from there |
| `observe`, `read_storage` | the queue reads the printers' states and the staged image. Granted at install, as the viewer role on the organization |
| `operate`, `configure` | the queue copies the image and starts the installation. **Not granted at install.** They reach a printer only through the two grants written when you queue it |
| a data directory | the release list, the channel chosen for each printer and the record of the newest bulk run |
| `api.github.com`, `github.com`, `*.githubusercontent.com` | the release list and the images; nothing else is sent |

Copying to the printer and starting the flash run in the browser, as the person who pressed the
button. The module itself can do neither. What that person needs:

| step | needs |
| --- | --- |
| *Copy to the printer*, *Copy to selected* | *operate* on the printer |
| *Install now*, *Install on copied* | to own the printer, or to hold *configure* on it together with a grant for `core.command.flash` on that printer |

Flashing is a dangerous verb in Prusa Connect (it is marked `irreversible`), and no role gives a
dangerous verb. The owner of a printer has it without a grant. Anyone else needs a grant that
names the person, the printer and the verb, which an administrator writes under the printer's
access settings or with the grants API. An API token sending the flash needs the `administer`
scope, and its person needs the same.

## Install

Releases of this fork are not in the marketplace. Install one through Prusa Connect's API as an
administrator of the organization, from the `/docs` page of your server or with curl and a token
that has the `administer` scope. This also works where there is no shell for `module add`, such
as the Home Assistant add-on.

1. Remove the original module if it is installed, so two Firmware Updates pages do not compete:

   ```bash
   curl -X DELETE -H "Authorization: Bearer $TOKEN" \
     https://connect.example.com/api/v1/modules/com.github.aux.ldr8.connect-firmware-updates
   ```

   Removing a module keeps its data folder, and both modules are named `firmware-updates`, so
   they share one. Prusa Connect will not start this module on a folder made for the original
   (`RESOURCE_MODULE_DATA_OWNED`). After removing the original, delete
   `config.d/module-data/firmware-updates` beside the server's modules directory. It holds the
   original's cached release list and the channel chosen for each printer. A server that never
   had the original needs neither step.

2. Take the `.tar.gz` address and the SHA-256 from the
   [release](https://github.com/buddhra/connect-firmware-updates/releases) (the digest is in the
   `.sha256` file beside the archive). Ask first without `approve`, to read what the module
   requests:

   ```bash
   curl -X POST -H "Authorization: Bearer $TOKEN" -H "Content-Type: application/json" \
     https://connect.example.com/api/v1/modules -d '{
       "module": "github.com/buddhra/connect-firmware-updates",
       "version": "0.3.1",
       "from": "https://github.com/buddhra/connect-firmware-updates/releases/download/v0.3.1/firmware-updates_0.3.1.tar.gz",
       "sha256": "<the 64 hex digits>"
     }'
   ```

3. Send the same request with `"approve": true` added. The answer's `state` says whether the
   module started.

## Build

Needs Go (the version in `go.mod`), Node 22.12+ and pnpm (`corepack enable`).

```bash
make check     # Go vet and tests, the client is current, the UI's lint, types and build
make release   # release/: module.yaml, ui/, one binary per platform in module.yaml
make archive   # dist/: release/ as one .tar.gz, and its SHA-256
make install   # installs release/ into bin/try with Prusa Connect's own `module add`
```

Until the Prusa Connect SDK and the `@prusa` npm packages are published, both halves build
against a checkout of Prusa Connect at `CORE_REF` (Makefile), which `make` clones into `.core/`.

## Publish

1. Raise `version` in `module.yaml` and add its heading to `CHANGELOG.md`.
2. Publish a GitHub release tagged `v<version>`. `release.yml` runs the checks, builds the
   release and attaches `firmware-updates_<version>.tar.gz` and its `.sha256` to it.

This fork does not publish to the Prusa Connect marketplace.

## Disclaimer

This is not an official Prusa Research product. Firmware is downloaded from Prusa's public
GitHub releases and installed only on your confirmation; you install it at your own risk.

## License

MIT, see `LICENSE`.
