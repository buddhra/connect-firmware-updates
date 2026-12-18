import assert from 'node:assert/strict';
import { test } from 'node:test';

import {
  DEFAULT_SORT,
  nextSort,
  parseSort,
  type Sortable,
  sortRows,
  sortText,
} from './sort.ts';

const row = (name: string, over: Partial<Sortable> = {}): Sortable => ({
  name,
  model: 'MK4S',
  state: 'IDLE',
  installed: '8.0.3+17111',
  channel: 'Stable',
  newest: '8.0.3',
  status: 'current',
  phase: undefined,
  ...over,
});
const same = (one: Sortable) => one;
const order = (rows: Sortable[]) => rows.map((one) => one.name);

void test('names sort with their numbers as numbers', () => {
  const rows = ['XL16', '418', 'XL09', '1024', '402', 'XL10', 'xl2'].map((n) =>
    row(n),
  );
  assert.deepEqual(order(sortRows(rows, DEFAULT_SORT, same)), [
    '402',
    '418',
    '1024',
    'xl2',
    'XL09',
    'XL10',
    'XL16',
  ]);
  assert.deepEqual(
    order(
      sortRows(rows, { key: 'printer', direction: 'descending' }, same),
    ).slice(0, 2),
    ['XL16', 'XL10'],
  );
});

void test('versions sort as versions, and equal rows stay in name order', () => {
  const rows = [
    row('c', { installed: '8.0.10' }),
    row('b', { installed: '8.0.2+17092' }),
    row('a', { installed: '8.0.2+17092' }),
    row('d', { installed: '8.0.3-RC1' }),
    row('e', { installed: '8.0.3' }),
  ];
  assert.deepEqual(
    order(sortRows(rows, { key: 'installed', direction: 'ascending' }, same)),
    ['a', 'b', 'd', 'e', 'c'],
  );
  // Turned round, the equal pair is still a before b.
  assert.deepEqual(
    order(sortRows(rows, { key: 'installed', direction: 'descending' }, same)),
    ['c', 'e', 'd', 'a', 'b'],
  );
});

void test('a row with nothing in the column is last both ways', () => {
  const rows = [
    row('klipper', { newest: undefined, installed: '0.12.0' }),
    row('old', { newest: '8.0.2' }),
    row('new', { newest: '8.0.3' }),
    row('blank', { newest: undefined, installed: '' }),
  ];
  for (const direction of ['ascending', 'descending'] as const) {
    const sorted = order(sortRows(rows, { key: 'newest', direction }, same));
    assert.deepEqual(sorted.slice(2), ['blank', 'klipper']);
  }
  assert.deepEqual(
    order(sortRows(rows, { key: 'installed', direction: 'descending' }, same)),
    ['new', 'old', 'klipper', 'blank'],
  );
});

void test('status and run put what needs a person first', () => {
  const rows = [
    row('current'),
    row('unsupported', { status: 'unsupported' }),
    row('update', { status: 'update' }),
  ];
  assert.deepEqual(
    order(sortRows(rows, { key: 'status', direction: 'ascending' }, same)),
    ['update', 'current', 'unsupported'],
  );

  const run = [
    row('not in run'),
    row('updated', { phase: 'updated' }),
    row('skipped', { phase: 'skipped' }),
    row('failed', { phase: 'flash_failed' }),
    row('installing', { phase: 'flash_sent' }),
  ];
  assert.deepEqual(
    order(sortRows(run, { key: 'run', direction: 'ascending' }, same)),
    ['failed', 'skipped', 'installing', 'updated', 'not in run'],
  );
  assert.equal(
    order(sortRows(run, { key: 'run', direction: 'descending' }, same)).at(-1),
    'not in run',
  );
});

void test('sorting leaves the list it was given alone', () => {
  const rows = [row('b'), row('a')];
  sortRows(rows, DEFAULT_SORT, same);
  assert.deepEqual(order(rows), ['b', 'a']);
});

void test('a click starts a column ascending and turns it round', () => {
  const model = nextSort(DEFAULT_SORT, 'model');
  assert.deepEqual(model, { key: 'model', direction: 'ascending' });
  assert.deepEqual(nextSort(model, 'model'), {
    key: 'model',
    direction: 'descending',
  });
  assert.deepEqual(nextSort(nextSort(model, 'model'), 'model'), model);
});

void test('a kept sort is read back, and nonsense is the default', () => {
  const kept = { key: 'run', direction: 'descending' } as const;
  assert.deepEqual(parseSort(sortText(kept)), kept);
  assert.deepEqual(parseSort(undefined), DEFAULT_SORT);
  assert.deepEqual(parseSort('colour:sideways'), DEFAULT_SORT);
  assert.deepEqual(parseSort('model:sideways'), {
    key: 'model',
    direction: 'ascending',
  });
});

void test('printer status puts free printers first and offline ones last', () => {
  const rows = [
    'OFFLINE',
    'PRINTING',
    'ERROR',
    'IDLE',
    'READY',
    'FINISHED',
  ].map((state) => row(state, { state }));
  assert.deepEqual(
    order(sortRows(rows, { key: 'state', direction: 'ascending' }, same)),
    ['IDLE', 'FINISHED', 'READY', 'PRINTING', 'ERROR', 'OFFLINE'],
  );
  assert.equal(
    order(sortRows(rows, { key: 'state', direction: 'descending' }, same))[0],
    'OFFLINE',
  );
});
