// The order of the printers on the Firmware Updates page, apart from the page
// that draws it. It imports only version.ts, so the tests run it under plain
// Node.
import { compareVersions } from './version.ts';

export const SORT_KEYS = [
  'printer',
  'model',
  'state',
  'installed',
  'channel',
  'newest',
  'status',
  'run',
] as const;
export type SortKey = (typeof SORT_KEYS)[number];
export type SortDirection = 'ascending' | 'descending';
export interface Sort {
  key: SortKey;
  direction: SortDirection;
}

export const DEFAULT_SORT: Sort = { key: 'printer', direction: 'ascending' };

/** What a row is ordered by. Each field is the text or the state the page shows. */
export interface Sortable {
  name: string;
  model: string;
  /** What the printer is doing now, as the page shows it. */
  state: string;
  installed: string;
  channel: string;
  /** The newest version on the row's channel, when there is one. */
  newest: string | undefined;
  /** Whether an update is offered: the row's badge. */
  status: string;
  /** What the newest run did with this printer, when it was in the run. */
  phase: string | undefined;
}

// Ascending puts what needs a person first: a printer with an update before
// one that is current, and a failed printer of a run before an updated one.
const STATUS_ORDER = ['update', 'unknown', 'current', 'unsupported'];
// Ascending puts the printers that can be updated now first, then the ones at
// work, then the ones that need a person. A state outside the list is last.
const STATE_ORDER = [
  'IDLE',
  'FINISHED',
  'STOPPED',
  'READY',
  'PRINTING',
  'PAUSED',
  'BUSY',
  'MANIPULATING',
  'ATTENTION',
  'ERROR',
  'OFFLINE',
  'UNKNOWN',
];
const PHASE_ORDER = [
  'copy_failed',
  'flash_failed',
  'failed',
  'same_version',
  'no_return',
  'expired',
  'superseded',
  'skipped',
  'cancelled',
  'queued',
  'waiting',
  'copying',
  'copied',
  'flash_sent',
  'updated',
];

// Numbers inside a name count as numbers: 402 before 1024, XL9 before XL10.
const names = new Intl.Collator(undefined, {
  numeric: true,
  sensitivity: 'base',
});

const rank = (order: readonly string[], value: string | undefined) => {
  const at = value === undefined ? -1 : order.indexOf(value);

  return at === -1 ? undefined : at;
};

/**
 * -1, 0 or 1 for two rows by one column, ascending. `undefined` on a side
 * means that row has nothing in the column.
 */
const byKey = (
  key: SortKey,
  a: Sortable,
  b: Sortable,
): { order: number; missingA: boolean; missingB: boolean } => {
  const numbers = (x: number | undefined, y: number | undefined) => ({
    order: x === undefined || y === undefined ? 0 : Math.sign(x - y),
    missingA: x === undefined,
    missingB: y === undefined,
  });
  const texts = (x: string | undefined, y: string | undefined) => {
    const noX = x === undefined || x === '';
    const noY = y === undefined || y === '';

    return {
      order: noX || noY ? 0 : Math.sign(names.compare(x, y)),
      missingA: noX,
      missingB: noY,
    };
  };
  const versions = (x: string | undefined, y: string | undefined) => {
    const noX = compareVersions(x, x) === undefined;
    const noY = compareVersions(y, y) === undefined;

    return {
      order: noX || noY ? 0 : (compareVersions(x, y) ?? 0),
      missingA: noX,
      missingB: noY,
    };
  };

  switch (key) {
    case 'printer':
      return texts(a.name, b.name);
    case 'model':
      return texts(a.model, b.model);
    case 'state':
      return numbers(rank(STATE_ORDER, a.state), rank(STATE_ORDER, b.state));
    case 'installed':
      return versions(a.installed, b.installed);
    case 'channel':
      return texts(a.channel, b.channel);
    case 'newest':
      return versions(a.newest, b.newest);
    case 'status':
      return numbers(
        rank(STATUS_ORDER, a.status),
        rank(STATUS_ORDER, b.status),
      );
    case 'run':
      return numbers(rank(PHASE_ORDER, a.phase), rank(PHASE_ORDER, b.phase));
  }
};

/**
 * The rows in the order asked for, as a new list.
 *
 * A row with nothing in the sorted column comes last in both directions, so
 * turning the order round never buries the rows that have a value. Rows equal
 * in the column are in name order, ascending, whichever way the column runs.
 */
export const sortRows = <T>(
  rows: readonly T[],
  sort: Sort,
  read: (row: T) => Sortable,
): T[] => {
  const turn = sort.direction === 'descending' ? -1 : 1;

  return rows
    .map((row) => ({ row, by: read(row) }))
    .sort((a, b) => {
      const { order, missingA, missingB } = byKey(sort.key, a.by, b.by);
      if (missingA !== missingB) return missingA ? 1 : -1;
      if (order !== 0) return order * turn;

      return names.compare(a.by.name, b.by.name);
    })
    .map(({ row }) => row);
};

/** The sort a click on a column's head leads to. A new column starts ascending. */
export const nextSort = (current: Sort, key: SortKey): Sort =>
  current.key === key
    ? {
        key,
        direction:
          current.direction === 'ascending' ? 'descending' : 'ascending',
      }
    : { key, direction: 'ascending' };

/** Reads a sort kept as text. Anything else is the default. */
export const parseSort = (text: string | undefined): Sort => {
  const [key, direction] = (text ?? '').split(':');
  const known = SORT_KEYS.find((one) => one === key);
  if (known === undefined) return DEFAULT_SORT;

  return {
    key: known,
    direction: direction === 'descending' ? 'descending' : 'ascending',
  };
};

export const sortText = (sort: Sort): string => `${sort.key}:${sort.direction}`;
