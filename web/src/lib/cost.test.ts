import { describe, expect, it } from 'vitest';
import finalPartial from '../../../contract/v1/examples/RunCost/final-partial.json';
import notFinal from '../../../contract/v1/examples/RunCost/not-final-unknown.json';
import type { ApiFailure } from './api';
import type { RunCost } from './contract';
import {
  amount,
  categoryLines,
  costState,
  coverageText,
  dollars,
  fetchAgain,
  finished,
  lowerBound,
  totalText,
} from './cost';

// The examples are valid RunCost documents (contract.test.ts checks them against the schema).
const FINAL = finalPartial as RunCost;
const NOT_FINAL = notFinal as RunCost;

const failure = (status: number, code?: string, signIn?: true): ApiFailure => ({
  ok: false,
  status,
  message: 'm',
  ...(code === undefined ? {} : { code }),
  ...(signIn ? { signIn } : {}),
});

describe('dollars', () => {
  it.each([
    ['12.345678', '$12.35'],
    ['1.244999', '$1.24'],
    ['1.245', '$1.25'],
    ['0.995', '$1.00'],
    ['4', '$4.00'],
    ['4.5', '$4.50'],
    ['0.004999', 'UNDER $0.01'],
    ['0.000001', 'UNDER $0.01'],
    ['0.005', '$0.01'],
    ['0', '$0.00'],
    ['0.000000', '$0.00'],
    ['9007199254740993.995', '$9007199254740994.00'],
  ])('%s is %s', (decimal, want) => {
    expect(dollars(decimal)).toBe(want);
  });

  it.each(['-1', '1e3', '', '1.', '.5', '$1'])('refuses %j', (decimal) => {
    expect(dollars(decimal)).toBeNull();
  });
});

describe('lowerBound', () => {
  it.each([
    ['4.261875', 'AT LEAST $4.26'],
    ['1.005', 'AT LEAST $1.00'],
    ['0.999999', 'AT LEAST $0.99'],
    ['4', 'AT LEAST $4.00'],
    ['0.004', 'MORE THAN $0.00'],
    ['0.000001', 'MORE THAN $0.00'],
    ['0', 'AT LEAST $0.00'],
  ])('%s is %s, never rounded up', (decimal, want) => {
    expect(lowerBound(decimal)).toBe(want);
  });

  it.each(['-1', '1e3', '', '1.'])('refuses %j', (decimal) => {
    expect(lowerBound(decimal)).toBeNull();
  });
});

describe('amount', () => {
  it('shows a complete estimate as it is', () => {
    expect(amount({ status: 'complete', estimatedUSD: '2.5', notes: [] })).toBe('$2.50');
  });

  it('shows a partial estimate as a lower bound, rounded down', () => {
    expect(amount({ status: 'partial', estimatedUSD: '4.269', notes: [] })).toBe('AT LEAST $4.26');
    expect(amount({ status: 'partial', estimatedUSD: '0.004', notes: [] })).toBe('MORE THAN $0.00');
    expect(amount({ status: 'partial', estimatedUSD: '1e3', notes: [] })).toBe('UNKNOWN');
  });

  it('shows an unknown estimate as unknown, never zero, even with an amount', () => {
    expect(amount({ status: 'unknown', notes: [] })).toBe('UNKNOWN');
    expect(amount({ status: 'unknown', estimatedUSD: '3', notes: [] })).toBe('UNKNOWN');
  });

  it('shows an estimate without an amount, or with one that is not a decimal, as unknown', () => {
    expect(amount({ status: 'complete', notes: [] })).toBe('UNKNOWN');
    expect(amount({ status: 'complete', estimatedUSD: '1e3', notes: [] })).toBe('UNKNOWN');
  });

  it('shows a run that used no model', () => {
    expect(amount({ status: 'none', notes: [] })).toBe('NO MODEL USAGE');
  });
});

describe('the figures of a cost', () => {
  it('shows the task total over its runs', () => {
    expect(totalText(FINAL)).toBe('AT LEAST $11.50 over 3 runs');
    expect(totalText(NOT_FINAL)).toBe('UNKNOWN over 1 run');
  });

  it('names the categories that hold tokens, with their amounts', () => {
    expect(categoryLines(FINAL.categories)).toEqual([
      { name: 'uncached input', tokens: 18250, amount: '$0.09' },
      { name: 'cache reads', tokens: 2400000, amount: '$1.20' },
      { name: 'cache writes (5m TTL)', tokens: 120000, amount: '$0.75' },
      { name: 'cache writes (TTL unknown)', tokens: 4000, amount: 'UNPRICED' },
      { name: 'output', tokens: 88825, amount: '$2.22' },
    ]);
  });

  it('leaves out empty categories, names unknown ones by their code, and bounds partly priced ones', () => {
    expect(
      categoryLines([
        { category: 'cacheRead', tokens: 0 },
        { category: 'audioInput', tokens: 10, estimatedUSD: '0.5' },
        { category: 'cacheWrite1h', tokens: 10, estimatedUSD: '0.5', unpriced: true },
        { category: 'output', tokens: 10 },
      ]),
    ).toEqual([
      { name: 'audioInput', tokens: 10, amount: '$0.50' },
      { name: 'cache writes (1h TTL)', tokens: 10, amount: 'AT LEAST $0.50' },
      { name: 'output', tokens: 10, amount: 'UNKNOWN' },
    ]);
  });

  it('shows the coverage with its notes', () => {
    expect(coverageText(FINAL.run)).toBe('partial (cache-write-ttl-unknown)');
    expect(coverageText({ status: 'complete', notes: [] })).toBe('complete');
  });
});

describe('costState', () => {
  it('shows a cost, and fetches it again until it is final', () => {
    const shown = costState({ ok: true, cost: FINAL });
    expect(shown).toEqual({ kind: 'shown', cost: FINAL });
    expect(fetchAgain(shown)).toBe(false);
    expect(fetchAgain(costState({ ok: true, cost: NOT_FINAL }))).toBe(true);
  });

  it.each([
    ['no Sillage', { ok: true, cost: null } as const],
    ['no cluster', failure(501, 'not_implemented')],
  ])('shows no section when the server reads no cost: %s', (_name, load) => {
    const off = costState(load);
    expect(off).toEqual({ kind: 'off' });
    expect(fetchAgain(off)).toBe(false);
  });

  it.each([
    [
      'Sillage has not seen the run',
      failure(404, 'cost_not_found'),
      'Sillage has no record of this run yet',
    ],
    [
      'Sillage failed',
      { ...failure(503, 'unavailable'), message: "Sillage's cost of this run could not be read" },
      "Sillage's cost of this run could not be read",
    ],
    [
      'the Kubernetes API failed',
      { ...failure(503, 'unavailable'), message: 'the Kubernetes API did not answer' },
      'the Kubernetes API did not answer',
    ],
    ['an answer that is not a cost', failure(200), 'the cost could not be read'],
    ['an internal error', failure(500, 'internal'), 'the cost could not be read'],
    ['a sign-in', failure(401, undefined, true), 'sign-in required'],
    ['no server', null, 'the server could not be reached'],
  ])('says the cost is unavailable when %s, and fetches it again', (_name, load, reason) => {
    const state = costState(load);
    expect(state).toEqual({ kind: 'unavailable', reason, retry: true });
    expect(fetchAgain(state)).toBe(true);
  });

  it('gives up on a run the server does not know', () => {
    const state = costState(failure(404, 'run_not_found'));
    expect(state).toEqual({ kind: 'unavailable', reason: 'the run is not known', retry: false });
    expect(fetchAgain(state)).toBe(false);
  });

  it('offers a cost only for a finished run', () => {
    expect(finished('succeeded')).toBe(true);
    expect(finished('failed')).toBe(true);
    for (const phase of ['pending', 'waiting', 'running', 'unknown'] as const) {
      expect(finished(phase)).toBe(false);
    }
  });
});
