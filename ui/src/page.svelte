<script lang="ts">
  import { onDestroy, onMount } from 'svelte';

  import {
    PRINTER_STATE_LABEL_KEY,
    type PrinterState,
    printerStateOf,
  } from '@prusa/connect-ui/domain';
  import { formatDateTime } from '@prusa/connect-ui/i18n';
  import {
    Alert,
    AlertDescription,
    Badge,
    Button,
    Card,
    CardContent,
    Checkbox,
    ConfirmDialog,
    EmptyState,
    Table,
    TableBody,
    TableCell,
    SortableTableHead,
    TableHead,
    TableHeader,
    TableRow,
    ToggleGroup,
    ToggleGroupItem,
    PageHeader,
  } from '@prusa/connect-ui/primitives';
  import { stateBadgeVariant } from '@prusa/connect-ui/shell';

  import type { QueueEntry, Staged } from './api';
  import {
    adopt,
    COPIES_AT_ONCE,
    copyGuard,
    flashGuard,
    follow,
    FOLLOW_MINUTES,
    guardReason,
    pool,
    type Run,
    type RunItem,
    type Seen,
    tally,
    type Track,
  } from './bulk.ts';
  import { heldApi, heldHost, heldStatus } from './host';
  import {
    nextSort,
    parseSort,
    type SortKey,
    sortRows,
    sortText,
  } from './sort.ts';
  import { verdictFor } from './state.svelte';

  const host = heldHost();
  const api = heldApi();
  const statusStore = heldStatus();
  const t = host.t;
  const devices = $derived(host.fleet.devices);

  $effect(() => {
    const models = devices.map((d) => d.model).filter((m) => m !== '');
    void statusStore.ensure(models);
  });

  const status = $derived(statusStore.status);
  let checking = $state(false);
  let failure = $state<string | undefined>(undefined);
  const problem = $derived(failure ?? status?.error ?? statusStore.error);

  const said = (err: unknown): string =>
    err instanceof Error ? err.message : String(err);

  const checkNow = async () => {
    checking = true;
    failure = undefined;
    try {
      await api.refresh();
      await statusStore.reload();
    } catch (err) {
      failure = said(err);
    } finally {
      checking = false;
    }
  };

  const when = (iso: string | undefined) =>
    iso ? formatDateTime(iso) : t('firmware-updates.page.never');

  // The firmware a printer reported when this page last read it itself while
  // following a run. The fleet's record is not read again after a restart, so
  // a printer that was just flashed shows its version from here.
  let fresh = $state<Record<string, string>>({});
  // What a printer is doing now, as the printers listing reads it: the
  // state it last reported, and offline when it is not connected. The fleet
  // follows the server's event stream, so this moves as the printer does.
  const printerState = (device: (typeof devices)[number]): PrinterState => {
    if (!device.connected) return 'OFFLINE';
    const reported = device.state['/state'];

    return printerStateOf(typeof reported === 'string' ? reported : 'UNKNOWN');
  };

  const rows = $derived(
    devices.map((device) => {
      const firmware = fresh[device.id] ?? device.firmware;

      return {
        device,
        firmware,
        state: printerState(device),
        v: verdictFor(status, device.id, device.model, firmware),
      };
    }),
  );

  // The queued updates, read from the module. A printer whose queued update is
  // at work belongs to the queue: it cannot be ticked for anything else, so
  // nothing is copied to it or flashed on it twice.
  let queued = $state<QueueEntry[]>([]);
  const QUEUE_AT_WORK = ['queued', 'copying', 'copied', 'flash_sent'];
  const byQueue = $derived(
    new Map(queued.map((entry) => [entry.device, entry])),
  );
  const inQueue = (deviceId: string): boolean =>
    QUEUE_AT_WORK.includes(byQueue.get(deviceId)?.phase ?? '');

  // ─── Choosing printers ────────────────────────────────────────────────────
  // Only a printer whose installed firmware is older than the newest of its
  // channel can be chosen, so a run never installs an older or an equal one.
  const ALL = 'all';
  // ─── Order ────────────────────────────────────────────────────────────────
  // A click on a column's head sorts by it, a second click turns it round. The
  // choice is kept in the module's own store, so the page opens the way this
  // person left it.
  const SORT_STORE_KEY = 'sort';
  let sort = $state(parseSort(host.store.get(SORT_STORE_KEY)));
  const sortBy = (key: SortKey) => {
    sort = nextSort(sort, key);
    host.store.set(SORT_STORE_KEY, sortText(sort));
  };
  const directionOf = (key: SortKey) =>
    sort.key === key ? sort.direction : undefined;

  const outOfDate = $derived(
    rows.filter(
      (row) =>
        row.v.kind === 'update' &&
        row.v.offer !== undefined &&
        !inQueue(row.device.id),
    ),
  );
  const models = $derived(
    [...new Set(outOfDate.map((row) => row.device.model))].sort(),
  );
  let modelFilter = $state(ALL);
  // A plain list: `svelte/reactivity` is not among the modules the app shares
  // with a bundle, so its sets and maps would bring a second Svelte runtime.
  let selected = $state<string[]>([]);

  const selectOutOfDate = () => {
    selected = outOfDate
      .filter((row) => modelFilter === ALL || row.device.model === modelFilter)
      .map((row) => row.device.id);
  };

  const picked = $derived(
    outOfDate.filter((row) => selected.includes(row.device.id)),
  );

  /** The state the fleet's record holds for a printer. */
  const stateOf = (device: (typeof devices)[number]): string | undefined => {
    const reported = device.state['/state'];

    return typeof reported === 'string' ? reported : undefined;
  };

  // The out-of-date printers that can be updated right now: connected and at
  // rest. Every one is asked again, by the server's own reading, before
  // anything is sent to it.
  const selectIdle = () => {
    selected = outOfDate
      .filter((row) => modelFilter === ALL || row.device.model === modelFilter)
      .filter(
        (row) =>
          copyGuard({
            connected: row.device.connected,
            state: stateOf(row.device),
            firmware: row.firmware,
          }).ok,
      )
      .map((row) => row.device.id);
  };

  // ─── The queue ────────────────────────────────────────────────────────────
  // A queued printer is updated by the module itself the next time it has
  // finished a print or is idle, with no page open. Nothing is sent to it
  // before that. Queueing writes, as this person, what lets the module do so
  // on that one printer, and it is taken back when the update has ended.
  let queueSubject = $state('');
  let queueProblem = $state<string | undefined>(undefined);
  let queueing = $state(false);
  let confirmQueue = $state(false);
  // eslint-disable-next-line svelte/prefer-svelte-reactivity -- which grants this page already tried to take back, never drawn
  const releasing = new Set<string>();

  const waiting = $derived(
    queued.filter((entry) => QUEUE_AT_WORK.includes(entry.phase)),
  );
  // A printer whose queued update is at work is not picked for another.
  const queueable = $derived(picked);
  // Which of the two buttons is the one to press. A copy now skips a printer
  // that is busy, so as soon as one ticked printer is not at rest, updating
  // when free is what does the whole selection.
  const queueFirst = $derived(
    picked.some(
      (row) =>
        !copyGuard({
          connected: row.device.connected,
          state: row.state,
          firmware: row.firmware,
        }).ok,
    ),
  );

  const takeQueue = (answer: { entries: QueueEntry[]; subject: string }) => {
    queued = answer.entries;
    queueSubject = answer.subject;
    const atWork = answer.entries
      .filter((entry) => QUEUE_AT_WORK.includes(entry.phase))
      .map((entry) => entry.device);
    selected = selected.filter((id) => !atWork.includes(id));
    // An update that has ended no longer needs its grants. Taking them back
    // is tried once for each by every page; a person who may not is refused
    // by the server and the next administrator's page does it.
    for (const entry of answer.entries) {
      if (
        QUEUE_AT_WORK.includes(entry.phase) ||
        entry.grant_released ||
        releasing.has(entry.device)
      ) {
        continue;
      }
      releasing.add(entry.device);
      void api
        .revokeQueue(entry.device, answer.subject)
        .then(readQueue)
        .catch(() => undefined);
    }
  };

  const readQueue = async () => {
    try {
      takeQueue(await api.queue());
    } catch (err) {
      queueProblem = said(err);
    }
  };

  const queueSelected = async () => {
    if (queueing || queueable.length === 0) return;
    queueing = true;
    queueProblem = undefined;
    const refused: string[] = [];
    const granted: string[] = [];
    try {
      const subject = queueSubject || (await api.queue()).subject;
      await pool(queueable, COPIES_AT_ONCE, async (row) => {
        const name = row.device.name !== '' ? row.device.name : row.device.id;
        try {
          await api.grantQueue(row.device.id, subject);
          granted.push(row.device.id);
        } catch (err) {
          refused.push(`${name}: ${said(err)}`);
        }
      });
      if (granted.length > 0) {
        const answer = await api.enqueue(granted);
        takeQueue(answer);
        for (const rejection of answer.rejected) {
          const row = rows.find((one) => one.device.id === rejection.device);
          refused.push(
            `${row?.device.name ?? rejection.device}: ${t(
              `firmware-updates.queue.rejected.${rejection.reason}`,
            )}`,
          );
          // Nothing was queued, so what was just written is taken back.
          void api
            .revokeQueue(rejection.device, subject)
            .catch(() => undefined);
        }
      }
      selected = [];
    } catch (err) {
      refused.push(said(err));
    } finally {
      queueing = false;
    }
    if (refused.length > 0) queueProblem = refused.join(' · ');
  };

  const dequeue = async (deviceId: string) => {
    queueProblem = undefined;
    try {
      takeQueue(await api.dequeue(deviceId));
    } catch (err) {
      queueProblem = said(err);
    }
  };

  const queueText = (entry: QueueEntry): string =>
    t(`firmware-updates.queue.phase.${entry.phase}`, {
      version: entry.version,
      reason: entry.reason ?? '',
      minutes: String(FOLLOW_MINUTES),
    });

  const queueVariant = (
    phase: QueueEntry['phase'],
  ): 'outline' | 'info' | 'success' | 'warning' | 'destructive' => {
    switch (phase) {
      case 'updated':
        return 'success';
      case 'queued':
      case 'copying':
      case 'copied':
      case 'flash_sent':
        return 'info';
      case 'cancelled':
      case 'superseded':
        return 'outline';
      case 'expired':
        return 'warning';
      default:
        return 'destructive';
    }
  };

  // ─── The run ──────────────────────────────────────────────────────────────
  // This page drives a run: it copies and it sends every flash, as the person
  // who is signed in. The module only keeps the record. When this page goes
  // away nothing more is sent, and the next page reads what was left.
  let run = $state<Run | undefined>(undefined);
  /** This page started the run, or took it over, and writes its record. */
  let driving = $state(false);
  /** Another page is driving the run shown. */
  let elsewhere = $state(false);
  /** The run shown was left by a page that was closed. */
  let interrupted = $state(false);
  let runProblem = $state<string | undefined>(undefined);
  let confirmInstall = $state(false);
  let alive = true;
  // Read by the follow loop only, never drawn, so it need not be reactive.
  // eslint-disable-next-line svelte/prefer-svelte-reactivity
  const tracks = new Map<string, Track>();

  const runTone = $derived.by((): 'info' | 'warning' | 'default' => {
    if (elsewhere) return 'info';

    return interrupted ? 'warning' : 'default';
  });
  const locked = $derived(run !== undefined && run.state !== 'done');
  const byDevice = $derived(
    new Map((run?.items ?? []).map((item) => [item.device, item])),
  );
  const counts = $derived(tally(run?.items ?? []));
  // What the last column says about a printer comes from two places: the
  // newest manual run, and the queue. A queued update that is at work always
  // shows, whatever an earlier run did with that printer. One that has ended
  // shows when it is newer than the run.
  const queueShown = (deviceId: string): QueueEntry | undefined => {
    const entry = byQueue.get(deviceId);
    if (entry === undefined) return undefined;
    if (QUEUE_AT_WORK.includes(entry.phase)) return entry;
    if (run === undefined || !byDevice.has(deviceId)) return entry;

    return Date.parse(entry.queued_at) > Date.parse(run.started)
      ? entry
      : undefined;
  };
  const sorted = $derived(
    sortRows(rows, sort, ({ device, firmware, state, v }) => ({
      name: device.name !== '' ? device.name : device.id,
      model: device.model,
      state,
      installed: firmware,
      channel: `${v.channel}${v.chosen ? '' : ' default'}`,
      newest: v.offer?.version,
      status: v.kind,
      phase: queueShown(device.id)?.phase ?? byDevice.get(device.id)?.phase,
    })),
  );
  const copied = $derived(
    (run?.items ?? []).filter(
      (item) => item.phase === 'copied' && item.path !== undefined,
    ),
  );

  // One write at a time, in order, so an older record never lands on a newer.
  let writing: Promise<void> = Promise.resolve();
  const save = (): Promise<void> => {
    writing = writing.then(async () => {
      if (run === undefined || !driving) return;
      try {
        await api.saveRun({
          id: run.id,
          state: run.state,
          items: $state.snapshot(run.items),
        });
      } catch (err) {
        runProblem = said(err);
      }
    });

    return writing;
  };

  const pause = (ms: number) =>
    new Promise<void>((resolve) => setTimeout(resolve, ms));

  const newId = (): string =>
    typeof crypto.randomUUID === 'function'
      ? crypto.randomUUID()
      : `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`;

  const startCopy = async () => {
    if (locked || picked.length === 0) return;
    runProblem = undefined;
    const now = new Date().toISOString();
    const items: RunItem[] = picked.map((row) => ({
      device: row.device.id,
      name: row.device.name !== '' ? row.device.name : row.device.id,
      model: row.device.model,
      from: row.firmware,
      version: row.v.offer?.version ?? '',
      tag: row.v.offer?.tag ?? '',
      phase: 'waiting',
    }));
    const fresh: Run = {
      id: newId(),
      state: 'copying',
      started: now,
      updated: now,
      by: '',
      items,
    };

    // The record is written first: the module refuses it while another page
    // drives a run, and then nothing is copied.
    try {
      await api.saveRun({ id: fresh.id, state: fresh.state, items });
    } catch (err) {
      runProblem = said(err);

      return;
    }

    run = fresh;
    driving = true;
    elsewhere = false;
    interrupted = false;
    tracks.clear();
    selected = [];

    // Printers of one model share one image. It is downloaded and checked by
    // the module once, and that same checked file goes to each of them.
    // eslint-disable-next-line svelte/prefer-svelte-reactivity -- local to this run, never drawn
    const staged = new Map<string, Promise<Staged>>();
    // Every printer's state is read from the server just before its copy,
    // and at most every three seconds: nothing is copied to a printer that
    // is printing.
    let seen: Promise<Map<string, Seen>> | undefined;
    let readAt = 0;
    const seenNow = (): Promise<Map<string, Seen>> => {
      if (seen === undefined || Date.now() - readAt > 3_000) {
        readAt = Date.now();
        seen = api.seen();
      }

      return seen;
    };
    await pool(run.items, COPIES_AT_ONCE, async (item) => {
      if (!alive) return;
      try {
        const guard = copyGuard((await seenNow()).get(item.device));
        if (!guard.ok) {
          item.phase = 'skipped';
          item.reason = guardReason(guard);
          void save();

          return;
        }
        // A printer marked ready is waiting for a job. It is told it is not,
        // so none starts while the firmware is copied and installed, and it
        // stays that way: a person marks it ready again.
        if ((await seenNow()).get(item.device)?.state === 'READY') {
          await api.cancelReady(item.device);
        }
        item.phase = 'copying';
        void save();
        const key = `${item.model}|${item.tag}`;
        let image = staged.get(key);
        if (image === undefined) {
          image = api.stage(item.model, item.tag);
          staged.set(key, image);
        }
        item.path = await api.send(item.device, await image);
        item.phase = 'copied';
      } catch (err) {
        item.phase = 'copy_failed';
        item.reason = said(err);
      }
      void save();
    });

    if (!alive) return;
    run.state = run.items.some((item) => item.phase === 'copied')
      ? 'copied'
      : 'done';
    if (run.state === 'done') driving = false;
    await save();
  };

  const install = async () => {
    if (run === undefined || !driving || run.state !== 'copied') return;
    runProblem = undefined;
    run.state = 'installing';
    await save();

    // The states the server says take a flash, when it says. Without them the
    // resting states alone decide.
    const accepting = await api
      .flashStates()
      .catch(() => new Map<string, string[]>());

    let seen = new Map<string, Seen & { kind: string }>();
    let readAt = 0;
    for (const item of run.items) {
      // Only a printer whose copy landed is flashed. Closing the page ends
      // the loop: nothing more is sent.
      if (item.phase !== 'copied' || item.path === undefined) continue;
      if (!alive || host.signal.aborted) return;

      try {
        if (Date.now() - readAt > 3_000) {
          seen = await api.seen();
          readAt = Date.now();
        }
        const now = seen.get(item.device);
        const guard = flashGuard(
          now,
          now === undefined ? undefined : accepting.get(now.kind),
        );
        if (!guard.ok) {
          item.phase = 'skipped';
          item.reason = guardReason(guard);
        } else {
          await api.flash(item.device, item.path);
          item.phase = 'flash_sent';
          item.flashed_at = new Date().toISOString();
        }
      } catch (err) {
        item.phase = 'flash_failed';
        item.reason = said(err);
      }
      void save();
    }

    run.state = 'following';
    await save();
    await followAll();
  };

  // Looks at every flashed printer until each has come back on the new
  // version, come back on the old one, or run out of time.
  const followAll = async () => {
    while (
      alive &&
      driving &&
      run?.items.some((item) => item.phase === 'flash_sent') === true
    ) {
      try {
        const seen = await api.seen();
        const now = Date.now();
        for (const item of run.items) {
          if (item.phase !== 'flash_sent') continue;
          const step = follow(
            item,
            seen.get(item.device),
            tracks.get(item.device) ?? { wentAway: false },
            now,
          );
          tracks.set(item.device, step.track);
          const after = seen.get(item.device);
          if (after?.connected === true) fresh[item.device] = after.firmware;
          if (step.phase !== item.phase) item.phase = step.phase;
        }
      } catch {
        // The server did not answer this once. The next look is in ten seconds.
      }
      await save();
      if (run.items.some((item) => item.phase === 'flash_sent')) {
        await pause(10_000);
      }
    }

    if (!alive || run === undefined || !driving) return;
    run.state = 'done';
    await save();
    driving = false;
  };

  /** Ends a run whose copies are on the printers without installing them. */
  const discard = async () => {
    if (run === undefined || !driving || run.state !== 'copied') return;
    run.state = 'done';
    await save();
    driving = false;
  };

  // Reads the record another page left. A run nobody drives any more is taken
  // over: that sends nothing, it only follows the flashes already sent.
  // Read through a function: the answer can arrive after this page began a
  // run of its own or was closed, which a narrowed variable would not show.
  const notMine = (): boolean => driving || !alive;
  const readRun = async () => {
    if (notMine()) return;
    try {
      const answer = await api.run();
      if (notMine()) return;
      if (answer.run === null) return;
      if (answer.run.state === 'done') {
        run = answer.run;
        elsewhere = false;
      } else if (answer.active) {
        run = answer.run;
        elsewhere = true;
      } else {
        run = adopt(answer.run, t('firmware-updates.run.closed'));
        elsewhere = false;
        interrupted = true;
        driving = true;
        await save();
        if (run.state === 'following') await followAll();
        else driving = false;
      }
    } catch (err) {
      runProblem = said(err);
    }
  };

  let beat: ReturnType<typeof setInterval> | undefined;
  onMount(() => {
    void readRun();
    void readQueue();
    // While this page drives, the record is written every ten seconds, which
    // is how the module knows the page is still open. While another page
    // drives, the record is read to show its progress.
    beat = setInterval(() => {
      if (driving && run !== undefined && run.state !== 'done') void save();
      else if (elsewhere) void readRun();
      if (waiting.length > 0) void readQueue();
    }, 10_000);
  });
  onDestroy(() => {
    alive = false;
    if (beat !== undefined) clearInterval(beat);
  });

  const phaseText = (item: RunItem): string => {
    if (item.phase === 'skipped') {
      const [why, state] = (item.reason ?? '').split(':');

      return t(`firmware-updates.run.skip.${why ?? 'busy'}`, {
        state: state ?? '',
      });
    }

    return t(`firmware-updates.run.phase.${item.phase}`, {
      reason: item.reason ?? '',
      version: item.version,
      minutes: String(FOLLOW_MINUTES),
    });
  };

  const phaseVariant = (
    phase: RunItem['phase'],
  ): 'outline' | 'info' | 'success' | 'warning' | 'destructive' => {
    switch (phase) {
      case 'updated':
        return 'success';
      case 'skipped':
        return 'warning';
      case 'copy_failed':
      case 'flash_failed':
      case 'same_version':
      case 'no_return':
        return 'destructive';
      case 'copying':
      case 'flash_sent':
        return 'info';
      default:
        return 'outline';
    }
  };
</script>

<div class="grid grid-cols-1 gap-4">
  <PageHeader title={t('firmware-updates.page.title')}>
    {#snippet actions()}
      <Button
        size="sm"
        variant="secondary"
        disabled={checking}
        onclick={() => void checkNow()}
        >{checking
          ? t('firmware-updates.page.checking')
          : t('firmware-updates.page.check')}</Button
      >
    {/snippet}
  </PageHeader>

  <p class="text-sm text-muted-foreground">
    {t('firmware-updates.page.intro', {
      channel: t(
        `firmware-updates.channel.${status?.default_channel ?? 'stable'}`,
      ),
    })}
  </p>
  <p class="text-sm text-muted-foreground">
    {t('firmware-updates.page.checked', { when: when(status?.checked) })}
  </p>
  {#if problem !== undefined}
    <Alert variant="destructive">
      <AlertDescription
        >{t('firmware-updates.section.failed', {
          reason: problem,
        })}</AlertDescription
      >
    </Alert>
  {/if}

  {#if devices.length > 0}
    <Card>
      <CardContent>
        <div class="grid grid-cols-1 gap-3">
          {#if run !== undefined}
            <Alert variant={runTone}>
              <AlertDescription>
                <p class="font-medium">
                  {#if elsewhere}
                    {t('firmware-updates.run.elsewhere')}
                  {:else if interrupted}
                    {t('firmware-updates.run.interrupted')}
                  {:else}
                    {t(`firmware-updates.run.state.${run.state}`)}
                  {/if}
                </p>
                <p>
                  {t('firmware-updates.run.summary', {
                    when: when(run.started),
                    total: String(run.items.length),
                    updated: String(counts.updated),
                    skipped: String(counts.skipped),
                    failed: String(
                      counts.copy_failed +
                        counts.flash_failed +
                        counts.same_version +
                        counts.no_return,
                    ),
                    working: String(
                      counts.waiting +
                        counts.copying +
                        counts.copied +
                        counts.flash_sent,
                    ),
                  })}
                </p>
              </AlertDescription>
            </Alert>
          {/if}
          {#if waiting.length > 0}
            <Alert variant="info">
              <AlertDescription
                >{t('firmware-updates.queue.summary', {
                  count: String(waiting.length),
                })}</AlertDescription
              >
            </Alert>
          {/if}
          {#if queueProblem !== undefined}
            <Alert variant="destructive">
              <AlertDescription
                >{t('firmware-updates.section.failed', {
                  reason: queueProblem,
                })}</AlertDescription
              >
            </Alert>
          {/if}
          {#if runProblem !== undefined}
            <Alert variant="destructive">
              <AlertDescription
                >{t('firmware-updates.section.failed', {
                  reason: runProblem,
                })}</AlertDescription
              >
            </Alert>
          {/if}

          <div class="flex flex-wrap items-center gap-2">
            {#if !locked}
              {#if models.length > 1}
                <ToggleGroup
                  type="single"
                  size="sm"
                  aria-label={t('firmware-updates.page.model')}
                  value={modelFilter}
                  onValueChange={(value: string) =>
                    (modelFilter = value === '' ? ALL : value)}
                >
                  <ToggleGroupItem value={ALL}
                    >{t('firmware-updates.bulk.allModels')}</ToggleGroupItem
                  >
                  {#each models as model (model)}
                    <ToggleGroupItem value={model}>{model}</ToggleGroupItem>
                  {/each}
                </ToggleGroup>
              {/if}
              <Button
                size="sm"
                variant="secondary"
                disabled={outOfDate.length === 0}
                onclick={selectOutOfDate}
                >{t('firmware-updates.bulk.selectOutOfDate')}</Button
              >
              <Button
                size="sm"
                variant="secondary"
                disabled={outOfDate.length === 0}
                onclick={selectIdle}
                >{t('firmware-updates.bulk.selectIdle')}</Button
              >
              {#if selected.length > 0}
                <Button
                  size="sm"
                  variant="ghost"
                  onclick={() => (selected = [])}
                  >{t('firmware-updates.bulk.clear')}</Button
                >
              {/if}
              <Button
                size="sm"
                variant={queueFirst ? 'secondary' : 'default'}
                disabled={picked.length === 0}
                onclick={() => void startCopy()}
                >{t('firmware-updates.bulk.copy', {
                  count: String(picked.length),
                })}</Button
              >
              <Button
                size="sm"
                variant={queueFirst ? 'default' : 'secondary'}
                pending={queueing}
                disabled={queueing || queueable.length === 0}
                onclick={() => (confirmQueue = true)}
                >{t('firmware-updates.bulk.queue', {
                  count: String(queueable.length),
                })}</Button
              >
            {:else if driving && run?.state === 'copied'}
              <Button
                size="sm"
                disabled={copied.length === 0}
                onclick={() => (confirmInstall = true)}
                >{t('firmware-updates.bulk.install', {
                  count: String(copied.length),
                })}</Button
              >
              <Button size="sm" variant="ghost" onclick={() => void discard()}
                >{t('firmware-updates.bulk.discard')}</Button
              >
            {/if}
          </div>
        </div>
      </CardContent>
    </Card>
  {/if}

  <Card>
    <CardContent>
      {#if devices.length === 0}
        <EmptyState
          size="sm"
          heading={t('firmware-updates.page.empty')}
          description={t('firmware-updates.page.emptyNote')}
        />
      {:else}
        <Table>
          <TableHeader>
            <TableRow>
              <TableHead></TableHead>
              <SortableTableHead
                label={t('firmware-updates.page.printer')}
                direction={directionOf('printer')}
                onSort={() => {
                  sortBy('printer');
                }}
              />
              <SortableTableHead
                label={t('firmware-updates.page.model')}
                direction={directionOf('model')}
                onSort={() => {
                  sortBy('model');
                }}
              />
              <SortableTableHead
                label={t('firmware-updates.page.printerStatus')}
                direction={directionOf('state')}
                onSort={() => {
                  sortBy('state');
                }}
              />
              <SortableTableHead
                label={t('firmware-updates.section.installed')}
                direction={directionOf('installed')}
                onSort={() => {
                  sortBy('installed');
                }}
              />
              <SortableTableHead
                label={t('firmware-updates.section.channel')}
                direction={directionOf('channel')}
                onSort={() => {
                  sortBy('channel');
                }}
              />
              <SortableTableHead
                label={t('firmware-updates.section.newest')}
                direction={directionOf('newest')}
                onSort={() => {
                  sortBy('newest');
                }}
              />
              <SortableTableHead
                label={t('firmware-updates.page.status')}
                direction={directionOf('status')}
                onSort={() => {
                  sortBy('status');
                }}
              />
              <SortableTableHead
                label={t('firmware-updates.run.column')}
                direction={directionOf('run')}
                onSort={() => {
                  sortBy('run');
                }}
              />
            </TableRow>
          </TableHeader>
          <TableBody>
            {#each sorted as { device, firmware, state, v } (device.id)}
              {@const item = byDevice.get(device.id)}
              {@const name = device.name !== '' ? device.name : device.id}
              <TableRow>
                <TableCell>
                  <Checkbox
                    aria-label={t('firmware-updates.bulk.select', { name })}
                    checked={selected.includes(device.id)}
                    disabled={locked ||
                      v.kind !== 'update' ||
                      v.offer === undefined ||
                      inQueue(device.id)}
                    onCheckedChange={(checked: boolean) => {
                      selected = checked
                        ? [
                            ...selected.filter((id) => id !== device.id),
                            device.id,
                          ]
                        : selected.filter((id) => id !== device.id);
                    }}
                  />
                </TableCell>
                <TableCell>
                  <Button variant="link">
                    {#snippet child({ props })}
                      <a
                        {...props}
                        href={`/printers/${encodeURIComponent(device.id)}`}
                        >{name}</a
                      >
                    {/snippet}
                  </Button>
                </TableCell>
                <TableCell>{device.model}</TableCell>
                <TableCell>
                  <Badge variant={stateBadgeVariant(state)}
                    >{t(PRINTER_STATE_LABEL_KEY[state])}</Badge
                  >
                </TableCell>
                <TableCell>{firmware !== '' ? firmware : '–'}</TableCell>
                <TableCell>
                  {t(`firmware-updates.channel.${v.channel}`)}{v.chosen
                    ? ''
                    : ` (${t('firmware-updates.page.byDefault')})`}
                </TableCell>
                <TableCell>{v.offer?.version ?? '–'}</TableCell>
                <TableCell>
                  {#if v.kind === 'update'}
                    <Badge variant="warning"
                      >{t('firmware-updates.badge.update')}</Badge
                    >
                  {:else if v.kind === 'current'}
                    <Badge variant="success"
                      >{t('firmware-updates.badge.current')}</Badge
                    >
                  {:else if v.kind === 'unsupported'}
                    <Badge variant="outline"
                      >{t('firmware-updates.badge.unsupported')}</Badge
                    >
                  {/if}
                </TableCell>
                <TableCell>
                  {@const entry = queueShown(device.id)}
                  {#if item !== undefined && entry === undefined}
                    <Badge variant={phaseVariant(item.phase)}
                      >{phaseText(item)}</Badge
                    >
                  {:else if entry !== undefined}
                    <div class="flex flex-wrap items-center gap-2">
                      <Badge variant={queueVariant(entry.phase)}
                        >{queueText(entry)}</Badge
                      >
                      {#if entry.phase !== 'copying' && entry.phase !== 'flash_sent'}
                        <Button
                          variant="link"
                          onclick={() => void dequeue(device.id)}
                          >{QUEUE_AT_WORK.includes(entry.phase)
                            ? t('firmware-updates.queue.cancel')
                            : t('firmware-updates.queue.dismiss')}</Button
                        >
                      {/if}
                    </div>
                  {/if}
                </TableCell>
              </TableRow>
            {/each}
          </TableBody>
        </Table>
      {/if}
    </CardContent>
  </Card>
  <p class="text-xs text-muted-foreground">{t('firmware-updates.page.how')}</p>

  <ConfirmDialog
    bind:open={confirmQueue}
    title={t('firmware-updates.confirmQueue.title', {
      count: String(queueable.length),
    })}
    description={t('firmware-updates.confirmQueue.body')}
    confirmLabel={t('firmware-updates.confirmQueue.confirm', {
      count: String(queueable.length),
    })}
    onConfirm={() => {
      confirmQueue = false;
      void queueSelected();
    }}
  >
    <ul class="grid max-h-64 grid-cols-1 gap-1 overflow-y-auto text-sm">
      {#each queueable as row (row.device.id)}
        <li>
          {t('firmware-updates.confirmBulk.line', {
            name: row.device.name !== '' ? row.device.name : row.device.id,
            model: row.device.model,
            from: row.firmware !== '' ? row.firmware : '–',
            version: row.v.offer?.version ?? '',
          })}
        </li>
      {/each}
    </ul>
  </ConfirmDialog>

  <ConfirmDialog
    bind:open={confirmInstall}
    title={t('firmware-updates.confirmBulk.title', {
      count: String(copied.length),
    })}
    description={t('firmware-updates.confirmBulk.body')}
    confirmLabel={t('firmware-updates.confirmBulk.confirm', {
      count: String(copied.length),
    })}
    onConfirm={() => {
      confirmInstall = false;
      void install();
    }}
  >
    <ul class="grid max-h-64 grid-cols-1 gap-1 overflow-y-auto text-sm">
      {#each copied as item (item.device)}
        <li>
          {t('firmware-updates.confirmBulk.line', {
            name: item.name,
            model: item.model,
            from: item.from !== '' ? item.from : '–',
            version: item.version,
          })}
        </li>
      {/each}
    </ul>
  </ConfirmDialog>
</div>
