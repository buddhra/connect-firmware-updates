<script lang="ts">
  import {
    describeFault,
    type FaultText,
    formatDate,
  } from '@prusa/connect-ui/i18n';
  import {
    Alert,
    AlertDescription,
    Badge,
    Button,
    Card,
    CardContent,
    CodeBlock,
    Collapsible,
    CollapsibleContent,
    CollapsibleTrigger,
    ConfirmDialog,
    FaultAlert,
    KeyValueList,
    type KeyValueRow,
    Skeleton,
    ToggleGroup,
    ToggleGroupItem,
  } from '@prusa/connect-ui/primitives';

  import type { Channel } from './api';
  import {
    copyGuard,
    follow,
    FOLLOW_MINUTES,
    guardReason,
    type Track,
  } from './bulk.ts';
  import { heldApi, heldHost, heldStatus } from './host';
  import { verdictFor } from './state.svelte';

  interface Props {
    deviceId: string;
  }

  let { deviceId }: Props = $props();

  const host = heldHost();
  const api = heldApi();
  const statusStore = heldStatus();
  const t = host.t;
  const device = $derived(host.fleet.device(deviceId));

  $effect(() => {
    if (device?.model) void statusStore.ensure([device.model]);
  });

  // What the printer reported when this section last read it itself. The
  // fleet's record is not read again after a restart, so once a flash was sent
  // the version shown comes from here.
  let live = $state<string | undefined>(undefined);
  const installed = $derived(live ?? device?.firmware ?? '');

  const status = $derived(statusStore.status);
  const verdict = $derived(
    verdictFor(status, deviceId, device?.model, installed),
  );
  const channelChoice = $derived(status?.channels[deviceId] ?? 'default');

  let busy = $state<'channel' | 'transfer' | 'flash' | undefined>(undefined);
  /** What the last step led to, said in the tone it deserves. */
  let note = $state<
    { tone: 'info' | 'success' | 'warning'; text: string } | undefined
  >(undefined);
  let fault = $state<FaultText | undefined>(undefined);
  let onPrinter = $state<{ path: string; version: string } | undefined>(
    undefined,
  );
  /** A flash this section sent and is still following. */
  let flashed = $state<{ version: string; at: string } | undefined>(undefined);
  let alive = true;
  $effect(() => () => {
    alive = false;
  });
  let confirmTransfer = $state(false);
  let confirmFlash = $state(false);
  let notesOpen = $state(false);

  /** The verb a flash is sent as, as the device record lists it. */
  const FLASH = 'core.command.flash';
  // A record that does not say which verbs this person may send is left to
  // the server, which refuses the flash anyway.
  const mayFlash = $derived(
    device?.verbs == null || device.verbs.includes(FLASH),
  );
  // A copy while a printer prints has caused print defects, so the copy is
  // offered only to a printer at rest. The fleet's record decides what is
  // drawn, and the server is asked again before anything is sent.
  const printerState = $derived.by(() => {
    const reported = device?.state['/state'];

    return typeof reported === 'string' ? reported : undefined;
  });
  const mayCopy = $derived(
    device !== undefined &&
      copyGuard({
        connected: device.connected,
        state: printerState,
        firmware: installed,
      }).ok,
  );
  const loading = $derived(status === undefined && statusStore.loading);

  const facts = $derived.by((): KeyValueRow[] => {
    const rows: KeyValueRow[] = [
      {
        id: 'installed',
        label: t('firmware-updates.section.installed'),
        value: installed === '' ? undefined : installed,
        mono: true,
      },
    ];
    // A printer already on the newest version has one row: the second would
    // say the same version again.
    if (verdict.offer && verdict.kind !== 'current') {
      rows.push({
        id: 'newest',
        label: t('firmware-updates.section.newest'),
        value: verdict.offer.published
          ? t('firmware-updates.section.newestValue', {
              version: verdict.offer.version,
              date: formatDate(verdict.offer.published),
            })
          : verdict.offer.version,
      });
    }

    return rows;
  });

  const chooseChannel = async (value: string) => {
    if (!value || value === channelChoice) return;
    busy = 'channel';
    fault = undefined;
    try {
      await api.setChannel(
        deviceId,
        value === 'default' ? '' : (value as Channel),
      );
      await statusStore.reload();
    } catch (err) {
      fault = describeFault(err);
    } finally {
      busy = undefined;
    }
  };

  const doTransfer = async () => {
    const offer = verdict.offer;
    if (!device?.model || !offer) return;
    busy = 'transfer';
    fault = undefined;
    note = undefined;
    try {
      const guard = copyGuard((await api.seen()).get(deviceId));
      if (!guard.ok) {
        const [why, at] = guardReason(guard).split(':');
        note = {
          tone: 'warning',
          text: t(`firmware-updates.run.skip.${why ?? 'busy'}`, {
            state: at ?? '',
          }),
        };

        return;
      }
      const path = await api.transfer(deviceId, device.model, offer);
      onPrinter = { path, version: offer.version };
      note = {
        tone: 'info',
        text: t('firmware-updates.section.transferred', { path }),
      };
    } catch (err) {
      fault = describeFault(err);
    } finally {
      busy = undefined;
    }
  };

  const doFlash = async () => {
    if (!onPrinter) return;
    busy = 'flash';
    fault = undefined;
    try {
      const version = onPrinter.version;
      await api.flash(deviceId, onPrinter.path);
      note = { tone: 'info', text: t('firmware-updates.section.flashing') };
      onPrinter = undefined;
      flashed = { version, at: new Date().toISOString() };
      void followFlash();
    } catch (err) {
      fault = describeFault(err);
    } finally {
      busy = undefined;
    }
  };

  // Looks at the printer every ten seconds until it is back on the new
  // version, back on the old one, or out of time, and says which.
  const followFlash = async () => {
    const sent = flashed;
    if (sent === undefined) return;
    // Read through a function: both change while this waits.
    const over = (): boolean => !alive || flashed !== sent;
    let track: Track = { wentAway: false };
    while (!over()) {
      await new Promise<void>((resolve) => setTimeout(resolve, 10_000));
      if (over()) return;
      try {
        const seen = (await api.seen()).get(deviceId);
        if (seen?.connected === true) live = seen.firmware;
        const step = follow(
          { version: sent.version, flashed_at: sent.at },
          seen,
          track,
          Date.now(),
        );
        track = step.track;
        if (step.phase !== 'flash_sent') {
          note = {
            tone: step.phase === 'updated' ? 'success' : 'warning',
            text: t(`firmware-updates.run.phase.${step.phase}`, {
              version: sent.version,
              minutes: String(FOLLOW_MINUTES),
            }),
          };
          flashed = undefined;
        }
      } catch {
        // The server did not answer this once. The next look is in ten seconds.
      }
    }
  };
</script>

{#if device}
  <Card>
    {#if loading}
      <!-- The section's own shape while the release list is on its way. -->
      <CardContent
        class="grid grid-cols-1 gap-3"
        role="status"
        aria-label={t('firmware-updates.section.loading')}
      >
        <Skeleton class="h-5 w-32" />
        <Skeleton class="h-4 w-full" />
        <Skeleton class="h-4 w-full" />
      </CardContent>
    {:else}
      <!-- Two columns once the card is wide enough, as the printer's Info tab
           lays out its details: what is installed on one side, what can be
           done about it on the other. One column on a phone or a narrow pane.
           Queried against the card's own container, which `Card` names. -->
      <CardContent class="grid grid-cols-1 gap-6">
        <div
          class="grid grid-cols-1 gap-6 @2xl/card:grid-cols-2 @2xl/card:gap-0"
        >
          <section class="grid grid-cols-1 content-start gap-4 @2xl/card:pe-6">
            <div class="flex flex-wrap items-center gap-2">
              {#if verdict.kind === 'update'}
                <Badge variant="warning"
                  >{t('firmware-updates.badge.update')}</Badge
                >
              {:else if verdict.kind === 'current'}
                <Badge variant="success"
                  >{t('firmware-updates.badge.current')}</Badge
                >
              {:else if verdict.kind === 'unsupported'}
                <Badge variant="outline"
                  >{t('firmware-updates.badge.unsupported')}</Badge
                >
              {/if}
              {#if verdict.offer?.prerelease}
                <Badge variant="info"
                  >{t('firmware-updates.badge.prerelease')}</Badge
                >
              {/if}
            </div>
            <KeyValueList rows={facts} absentText="–" />
            {#if !verdict.offer && status && verdict.kind !== 'unsupported'}
              <p class="text-sm text-muted-foreground">
                {t('firmware-updates.section.noOffer')}
              </p>
            {/if}
          </section>

          <section
            class="grid grid-cols-1 content-start gap-4 border-t border-border pt-6 @2xl/card:border-s @2xl/card:border-t-0 @2xl/card:ps-6 @2xl/card:pt-0"
          >
            <div class="grid grid-cols-1 gap-2">
              <h4 class="text-xs text-muted-foreground">
                {t('firmware-updates.section.channel')}
              </h4>
              <ToggleGroup
                type="single"
                size="sm"
                aria-label={t('firmware-updates.section.channel')}
                value={channelChoice}
                disabled={busy !== undefined}
                onValueChange={(value: string) => void chooseChannel(value)}
              >
                <ToggleGroupItem value="default"
                  >{t('firmware-updates.channel.default', {
                    channel: t(
                      `firmware-updates.channel.${status?.default_channel ?? 'stable'}`,
                    ),
                  })}</ToggleGroupItem
                >
                <ToggleGroupItem value="stable"
                  >{t('firmware-updates.channel.stable')}</ToggleGroupItem
                >
                <ToggleGroupItem value="beta"
                  >{t('firmware-updates.channel.beta')}</ToggleGroupItem
                >
              </ToggleGroup>
              {#if verdict.channel === 'beta'}
                <p class="text-xs text-muted-foreground">
                  {t('firmware-updates.section.betaHint')}
                </p>
              {/if}
            </div>

            {#if !device.connected}
              <Alert variant="warning">
                <AlertDescription
                  >{t('firmware-updates.section.offline')}</AlertDescription
                >
              </Alert>
            {:else if !mayCopy}
              <Alert variant="warning">
                <AlertDescription
                  >{t('firmware-updates.section.busy', {
                    state: printerState ?? '–',
                  })}</AlertDescription
                >
              </Alert>
            {:else if onPrinter && !mayFlash}
              <Alert variant="warning">
                <AlertDescription
                  >{t('firmware-updates.section.forbidden')}</AlertDescription
                >
              </Alert>
            {/if}

            <!-- While a flash is followed there is nothing to press. A printer
                 already on the newest version is offered the copy as a link,
                 not as the section's main action. -->
            {#if flashed === undefined && verdict.offer && verdict.kind !== 'unsupported'}
              <div class="flex flex-wrap items-center gap-2">
                {#if onPrinter}
                  <Button
                    size="sm"
                    variant="destructive"
                    pending={busy === 'flash'}
                    disabled={busy !== undefined ||
                      !device.connected ||
                      !mayFlash}
                    onclick={() => (confirmFlash = true)}
                    >{t('firmware-updates.section.flash', {
                      version: onPrinter.version,
                    })}</Button
                  >
                {/if}
                {#if verdict.kind === 'current'}
                  <Button
                    variant="link"
                    pending={busy === 'transfer'}
                    disabled={busy !== undefined || !mayCopy}
                    onclick={() => (confirmTransfer = true)}
                    >{t('firmware-updates.section.reinstall', {
                      version: verdict.offer.version,
                    })}</Button
                  >
                {:else}
                  <Button
                    size="sm"
                    variant={onPrinter ? 'secondary' : 'default'}
                    pending={busy === 'transfer'}
                    disabled={busy !== undefined || !mayCopy}
                    onclick={() => (confirmTransfer = true)}
                    >{t('firmware-updates.section.transfer', {
                      version: verdict.offer.version,
                    })}</Button
                  >
                {/if}
              </div>
            {/if}

            {#if note}
              <Alert variant={note.tone}>
                <AlertDescription>{note.text}</AlertDescription>
              </Alert>
            {/if}
            {#if fault}
              <FaultAlert {fault} />
            {/if}
          </section>
        </div>

        <!-- Both are about the release, so they share a line across the card. -->
        {#if verdict.offer}
          <div
            class="flex flex-wrap items-start justify-between gap-2 border-t border-border pt-4"
          >
            {#if verdict.offer.notes}
              <Collapsible class="min-w-0 flex-1" bind:open={notesOpen}>
                <CollapsibleTrigger variant="inline">
                  {t('firmware-updates.section.notes')}
                </CollapsibleTrigger>
                <CollapsibleContent>
                  <CodeBlock
                    class="mt-3"
                    value={verdict.offer.notes.replaceAll('\r\n', '\n')}
                  />
                </CollapsibleContent>
              </Collapsible>
            {/if}
            <Button variant="link">
              {#snippet child({ props })}
                <a
                  {...props}
                  href={verdict.offer?.page}
                  target="_blank"
                  rel="noopener noreferrer"
                  >{t('firmware-updates.section.onGithub')}</a
                >
              {/snippet}
            </Button>
          </div>
        {/if}
      </CardContent>
    {/if}
  </Card>

  <ConfirmDialog
    bind:open={confirmTransfer}
    variant="confirm"
    title={t('firmware-updates.confirmTransfer.title')}
    description={t('firmware-updates.confirmTransfer.body', {
      version: verdict.offer?.version ?? '',
      name: device.name !== '' ? device.name : deviceId,
    })}
    confirmLabel={t('firmware-updates.confirmTransfer.confirm')}
    onConfirm={() => {
      confirmTransfer = false;
      void doTransfer();
    }}
  />

  <ConfirmDialog
    bind:open={confirmFlash}
    title={t('firmware-updates.confirmFlash.title')}
    description={t('firmware-updates.confirmFlash.body', {
      version: onPrinter?.version ?? '',
      name: device.name !== '' ? device.name : deviceId,
    })}
    confirmLabel={t('firmware-updates.confirmFlash.confirm')}
    onConfirm={() => {
      confirmFlash = false;
      void doFlash();
    }}
  />
{/if}
