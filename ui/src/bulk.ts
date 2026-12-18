// The rules of a bulk run, apart from the page that draws it: which printers
// may be flashed now, how many copies run at once, and what a printer that was
// flashed turned into. Nothing here sends anything. It imports only
// version.ts, so the tests run it under plain Node.
import type { components } from 'firmware-updates-client';

import { compareVersions } from './version.ts';

export type RunItem = components['schemas']['RunItem'];
export type Run = components['schemas']['Run'];
export type RunState = Run['state'];
export type Phase = RunItem['phase'];

/** The verb a flash is sent as, as the device record lists it. */
const FLASH = 'core.command.flash';

/** How many printers are copied to at once. Each fetches over its own connection. */
export const COPIES_AT_ONCE = 8;

/** How long a flashed printer is followed before it is given up on. */
export const FOLLOW_MINUTES = 15;

/**
 * How long a printer that came back may still report its old version before
 * that is taken as the result. The firmware field follows the connection.
 */
export const SETTLE_MS = 90_000;

/**
 * The only states a file is copied to a printer in, and a flash is sent in. A
 * printer that is printing, paused, busy, in an error or in any state not
 * listed here is skipped: a copy during a print has caused print defects, and
 * a flash restarts the printer and cannot be undone.
 */
export const RESTING_STATES: readonly string[] = [
  'IDLE',
  'READY',
  'FINISHED',
  'STOPPED',
];

/** What is read from a printer's record to decide about it. */
export interface Seen {
  connected: boolean;
  state: string | undefined;
  firmware: string;
  /** The verbs the printer accepts. `null` when the record does not say. */
  capabilities?: readonly string[] | null;
  /** The verbs this person may send. `null` when the record does not say. */
  verbs?: readonly string[] | null;
}

export type Guard =
  | { ok: true }
  | {
      ok: false;
      why: 'offline' | 'busy' | 'unknown' | 'forbidden' | 'unsupported';
      state?: string;
    };

/**
 * Whether a flash may be sent to this printer now. `accepting` is the states
 * the server says take a flash, when it says; they can only narrow the
 * resting states, never widen them.
 */
export const flashGuard = (
  seen: Seen | undefined,
  accepting?: readonly string[],
): Guard => {
  if (seen?.connected !== true) return { ok: false, why: 'offline' };
  if (seen.capabilities != null && !seen.capabilities.includes(FLASH)) {
    return { ok: false, why: 'unsupported' };
  }
  if (seen.verbs != null && !seen.verbs.includes(FLASH)) {
    return { ok: false, why: 'forbidden' };
  }
  if (seen.state === undefined || seen.state === '') {
    return { ok: false, why: 'unknown' };
  }
  if (!RESTING_STATES.includes(seen.state)) {
    return { ok: false, why: 'busy', state: seen.state };
  }
  if (
    accepting !== undefined &&
    accepting.length > 0 &&
    !accepting.includes(seen.state)
  ) {
    return { ok: false, why: 'busy', state: seen.state };
  }

  return { ok: true };
};

/**
 * Whether a file may be copied to this printer now. A copy while a printer
 * prints has caused print defects, so it is held to the same resting states
 * as a flash. It asks for no flash permission: a copy takes operate alone.
 */
export const copyGuard = (seen: Seen | undefined): Guard => {
  if (seen?.connected !== true) return { ok: false, why: 'offline' };
  if (seen.state === undefined || seen.state === '') {
    return { ok: false, why: 'unknown' };
  }
  if (!RESTING_STATES.includes(seen.state)) {
    return { ok: false, why: 'busy', state: seen.state };
  }

  return { ok: true };
};

/** The reason a skipped printer carries, read back by `skipText` keys. */
export const guardReason = (guard: Guard): string => {
  if (guard.ok) return '';

  return guard.why === 'busy' ? `busy:${guard.state ?? ''}` : guard.why;
};

/** Runs `work` over every item, at most `limit` at a time. It never rejects: `work` reports its own failures. */
export const pool = async <T>(
  items: readonly T[],
  limit: number,
  work: (item: T) => Promise<void>,
): Promise<void> => {
  let next = 0;
  const lane = async (): Promise<void> => {
    while (next < items.length) {
      const item = items[next++] as T;
      try {
        await work(item);
      } catch {
        // `work` records its own failure. One printer never stops the others.
      }
    }
  };

  await Promise.all(
    Array.from({ length: Math.max(1, Math.min(limit, items.length)) }, lane),
  );
};

/** What following one flashed printer remembers between two looks. */
export interface Track {
  /** The printer was seen disconnected after the flash was sent. */
  wentAway: boolean;
  /** When it was first seen connected again after that. */
  backAt?: number;
}

/**
 * What a printer that was sent a flash has turned into, from one look at its
 * record. `flash_sent` means keep looking.
 *
 * - `updated`: it is connected and reports the version the run installed.
 * - `same_version`: it went away, came back and still reports another
 *   version after `SETTLE_MS`, or it never went away within the time allowed.
 * - `no_return`: it is not connected when the time allowed runs out.
 */
export const follow = (
  item: Pick<RunItem, 'version' | 'flashed_at'>,
  seen: Seen | undefined,
  track: Track,
  now: number,
): { phase: Phase; track: Track } => {
  const connected = seen?.connected === true;

  if (connected && compareVersions(seen.firmware, item.version) === 0) {
    return { phase: 'updated', track };
  }

  let after = track;
  if (!connected) after = { wentAway: true };
  else if (track.wentAway && track.backAt === undefined) {
    after = { wentAway: true, backAt: now };
  }

  if (after.backAt !== undefined && now - after.backAt >= SETTLE_MS) {
    return { phase: 'same_version', track: after };
  }

  const sent =
    item.flashed_at === undefined ? NaN : Date.parse(item.flashed_at);
  const waited = Number.isNaN(sent) ? Infinity : now - sent;
  if (waited >= FOLLOW_MINUTES * 60_000) {
    return { phase: connected ? 'same_version' : 'no_return', track: after };
  }

  return { phase: 'flash_sent', track: after };
};

/**
 * A run read back after its page was closed, as the next page takes it over.
 * A copy that was under way is unknown, so it counts as failed. A printer
 * that was waiting was never touched. A flash already sent still runs on the
 * printer, so those are followed. Nothing is flashed by taking a run over.
 */
export const adopt = (run: Run, reason: string): Run => {
  const items = run.items.map((item): RunItem =>
    item.phase === 'copying' ? { ...item, phase: 'copy_failed', reason } : item,
  );
  const following = items.some((item) => item.phase === 'flash_sent');

  return { ...run, items, state: following ? 'following' : 'done' };
};

/** How many printers of a run are in each phase. */
export const tally = (items: readonly RunItem[]): Record<Phase, number> => {
  const counts: Record<Phase, number> = {
    waiting: 0,
    copying: 0,
    copied: 0,
    copy_failed: 0,
    skipped: 0,
    flash_sent: 0,
    flash_failed: 0,
    updated: 0,
    same_version: 0,
    no_return: 0,
  };
  for (const item of items) counts[item.phase] += 1;

  return counts;
};
