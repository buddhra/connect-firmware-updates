import assert from 'node:assert/strict';
import { test } from 'node:test';

import {
  adopt,
  copyGuard,
  flashGuard,
  follow,
  FOLLOW_MINUTES,
  guardReason,
  pool,
  type Run,
  type Seen,
  SETTLE_MS,
  tally,
} from './bulk.ts';

const idle: Seen = { connected: true, state: 'IDLE', firmware: '6.4.0' };

void test('only a resting, connected printer is flashed', () => {
  assert.deepEqual(flashGuard(idle), { ok: true });
  assert.deepEqual(flashGuard({ ...idle, state: 'FINISHED' }), { ok: true });

  for (const state of ['PRINTING', 'PAUSED', 'BUSY', 'ERROR', 'ATTENTION']) {
    const guard = flashGuard({ ...idle, state });
    assert.deepEqual(guard, { ok: false, why: 'busy', state });
    assert.equal(guardReason(guard), `busy:${state}`);
  }

  // A state this module has never heard of is not a resting one.
  assert.equal(flashGuard({ ...idle, state: 'SELFTEST' }).ok, false);
  assert.deepEqual(flashGuard({ ...idle, state: undefined }), {
    ok: false,
    why: 'unknown',
  });
  assert.deepEqual(flashGuard({ ...idle, connected: false }), {
    ok: false,
    why: 'offline',
  });
  assert.deepEqual(flashGuard(undefined), { ok: false, why: 'offline' });
});

void test('the record and the server can only narrow what is flashed', () => {
  const flash = 'core.command.flash';
  assert.equal(flashGuard({ ...idle, capabilities: [flash] }).ok, true);
  assert.deepEqual(
    flashGuard({ ...idle, capabilities: ['core.command.pause'] }),
    {
      ok: false,
      why: 'unsupported',
    },
  );
  assert.deepEqual(flashGuard({ ...idle, verbs: [] }), {
    ok: false,
    why: 'forbidden',
  });
  // `null` is a record that does not say: left to the server.
  assert.equal(
    flashGuard({ ...idle, capabilities: null, verbs: null }).ok,
    true,
  );

  assert.equal(flashGuard(idle, ['IDLE', 'READY']).ok, true);
  assert.equal(flashGuard({ ...idle, state: 'FINISHED' }, ['IDLE']).ok, false);
  // The server cannot widen: PRINTING stays refused.
  assert.equal(
    flashGuard({ ...idle, state: 'PRINTING' }, ['PRINTING']).ok,
    false,
  );
});

void test('a pool runs at most its limit at once and survives a failure', async () => {
  let running = 0;
  let most = 0;
  const done: number[] = [];
  await pool([1, 2, 3, 4, 5, 6, 7], 3, async (n) => {
    running += 1;
    most = Math.max(most, running);
    await new Promise((resolve) => setTimeout(resolve, 5));
    running -= 1;
    if (n === 4) throw new Error('one printer fails');
    done.push(n);
  });
  assert.equal(most, 3);
  assert.deepEqual(done.sort(), [1, 2, 3, 5, 6, 7]);
  await pool([], 8, () => Promise.reject(new Error('never called')));
});

void test('a flashed printer is followed to one of three ends', () => {
  const t0 = Date.parse('2026-12-02T12:00:00Z');
  const item = { version: '8.0.3', flashed_at: '2026-12-02T12:00:00Z' };
  const old: Seen = { connected: true, state: 'IDLE', firmware: '6.4.0-0' };
  const gone: Seen = { ...old, connected: false };

  // Still up and on the old version just after the flash: keep looking.
  let step = follow(item, old, { wentAway: false }, t0 + 5_000);
  assert.equal(step.phase, 'flash_sent');

  // It restarts, and comes back on the new version, with build metadata.
  step = follow(item, gone, step.track, t0 + 20_000);
  assert.deepEqual(step, { phase: 'flash_sent', track: { wentAway: true } });
  step = follow(
    item,
    { connected: true, state: 'IDLE', firmware: '8.0.3+17263' },
    step.track,
    t0 + 200_000,
  );
  assert.equal(step.phase, 'updated');

  // It comes back on the old version and stays there: the flash failed.
  step = follow(item, old, { wentAway: true }, t0 + 200_000);
  assert.deepEqual(step, {
    phase: 'flash_sent',
    track: { wentAway: true, backAt: t0 + 200_000 },
  });
  step = follow(item, old, step.track, t0 + 200_000 + SETTLE_MS);
  assert.equal(step.phase, 'same_version');

  // It never restarts at all.
  const late = t0 + FOLLOW_MINUTES * 60_000;
  assert.equal(
    follow(item, old, { wentAway: false }, late - 1).phase,
    'flash_sent',
  );
  assert.equal(
    follow(item, old, { wentAway: false }, late).phase,
    'same_version',
  );

  // It goes away and does not come back in time.
  assert.equal(
    follow(item, gone, { wentAway: true }, late - 1).phase,
    'flash_sent',
  );
  assert.equal(follow(item, gone, { wentAway: true }, late).phase, 'no_return');
  assert.equal(
    follow(item, undefined, { wentAway: true }, late).phase,
    'no_return',
  );

  // A newer version than the one installed is not this run's doing.
  assert.equal(
    follow(item, { ...old, firmware: '8.1.0' }, { wentAway: false }, late)
      .phase,
    'same_version',
  );
});

void test('taking over a run whose page was closed flashes nothing', () => {
  const base = {
    name: '',
    model: 'XL',
    from: '6.4.0',
    version: '8.0.3',
    tag: 'v8.0.3',
  };
  const run: Run = {
    id: 'r',
    state: 'installing',
    started: '2026-12-02T12:00:00Z',
    updated: '2026-12-02T12:01:00Z',
    by: 'user:ada',
    items: [
      {
        ...base,
        device: 'a',
        phase: 'flash_sent',
        flashed_at: '2026-12-02T12:01:00Z',
      },
      { ...base, device: 'b', phase: 'copied', path: '/usb/FW803.BBF' },
      { ...base, device: 'c', phase: 'copying' },
      { ...base, device: 'd', phase: 'waiting' },
    ],
  };

  const taken = adopt(run, 'closed');
  assert.equal(taken.state, 'following');
  assert.deepEqual(
    taken.items.map((item) => item.phase),
    ['flash_sent', 'copied', 'copy_failed', 'waiting'],
  );
  assert.equal(taken.items[2]?.reason, 'closed');
  assert.equal(tally(taken.items).flash_sent, 1);

  // With no flash under way there is nothing to follow.
  const copying = adopt(
    { ...run, state: 'copying', items: run.items.slice(1) },
    'closed',
  );
  assert.equal(copying.state, 'done');
});

void test('a file is copied only to a resting, connected printer', () => {
  for (const state of ['IDLE', 'READY', 'FINISHED', 'STOPPED']) {
    assert.deepEqual(copyGuard({ ...idle, state }), { ok: true });
  }
  for (const state of ['PRINTING', 'PAUSED', 'BUSY', 'ATTENTION', 'ERROR']) {
    assert.deepEqual(copyGuard({ ...idle, state }), {
      ok: false,
      why: 'busy',
      state,
    });
  }
  assert.equal(copyGuard({ ...idle, connected: false }).ok, false);
  assert.equal(copyGuard({ ...idle, state: undefined }).ok, false);
  assert.equal(copyGuard(undefined).ok, false);
  // A copy takes no flash permission.
  assert.equal(copyGuard({ ...idle, verbs: [], capabilities: [] }).ok, true);
});
