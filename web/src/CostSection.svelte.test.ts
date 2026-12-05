import { flushSync, mount, unmount } from 'svelte';
import { describe, expect, it } from 'vitest';
import finalPartial from '../../contract/v1/examples/RunCost/final-partial.json';
import notFinal from '../../contract/v1/examples/RunCost/not-final-unknown.json';
import costNotFound from '../../contract/v1/examples/ErrorResponse/cost-not-found.json';
import type { CostEstimate, RunCost } from './lib/contract';
import { COST_REFRESH_MS } from './lib/cost';
import { FIXTURE_KEY } from './dev/fixtures';
import { fakeServer, NO_COST, type CostAnswer } from './dev/server';
import { render } from './render';
import CostSection from './CostSection.svelte';

// The examples are valid RunCost documents (contract.test.ts checks them against the schema).
const FINAL = finalPartial as RunCost;
const NOT_FINAL = notFinal as RunCost;
const UNAVAILABLE = {
  status: 503,
  body: { error: { code: 'unavailable', message: "Sillage's cost of this run could not be read" } },
};

/** A timer that runs nothing until fire. */
class ManualTimer {
  readonly delays: number[] = [];
  private pending: (() => void)[] = [];
  readonly timer = (again: () => void, ms: number): (() => void) => {
    this.delays.push(ms);
    this.pending.push(again);
    return () => {
      this.pending = this.pending.filter((p) => p !== again);
    };
  };
  fire(): void {
    for (const again of this.pending.splice(0)) again();
  }
  get waiting(): number {
    return this.pending.length;
  }
}

function show(costs: readonly CostAnswer[]) {
  const server = fakeServer([], FIXTURE_KEY, costs);
  const timers = new ManualTimer();
  const root = render(CostSection, {
    key: FIXTURE_KEY,
    fetcher: server.fetcher,
    timer: timers.timer,
  });
  return { root, server, timers };
}

/** show, with an unmount of the section instead of the page's cleanup. */
function showUnmountable(costs: readonly CostAnswer[]) {
  const server = fakeServer([], FIXTURE_KEY, costs);
  const timers = new ManualTimer();
  const target = document.createElement('div');
  document.body.append(target);
  const instance = mount(CostSection, {
    target,
    props: { key: FIXTURE_KEY, fetcher: server.fetcher, timer: timers.timer },
  });
  flushSync();
  const unmountSection = () => {
    void unmount(instance);
    flushSync();
    target.remove();
  };
  return { server, timers, unmount: unmountSection };
}

/** The section's figures, by their term; a list's items joined with " | ". */
function figures(root: HTMLElement): Record<string, string> {
  return Object.fromEntries(
    [...root.querySelectorAll('dt')].map((dt) => {
      const dd = dt.nextElementSibling;
      const items = [...(dd?.querySelectorAll('li') ?? [])].map((li) => li.textContent.trim());
      return [
        dt.textContent.trim(),
        items.length > 0 ? items.join(' | ') : (dd?.textContent.trim() ?? ''),
      ];
    }),
  );
}

const section = (root: HTMLElement) => root.querySelector('section.cost');
const text = (root: HTMLElement) => section(root)?.textContent.replace(/\s+/g, ' ') ?? '';

function withRun(run: CostEstimate): RunCost {
  return { ...FINAL, run, categories: [] };
}

describe('CostSection', () => {
  it('shows every figure of a final cost', async () => {
    const { root, timers } = show([FINAL]);
    await expect.poll(() => figures(root)['This run']).toBe('AT LEAST $4.26');
    expect(figures(root)).toEqual({
      'This run': 'AT LEAST $4.26',
      'Task to date': 'AT LEAST $11.50 over 3 runs',
      'This run by category':
        'uncached input: $0.09 (18,250 tokens) | cache reads: $1.20 (2,400,000 tokens) | ' +
        'cache writes (5m TTL): $0.75 (120,000 tokens) | ' +
        'cache writes (TTL unknown): UNPRICED (4,000 tokens) | output: $2.22 (88,825 tokens)',
      Coverage:
        'run partial (cache-write-ttl-unknown); task partial (cache-write-ttl-unknown, attributed-by-task-name)',
      Prices: '2026-11-22.1, verified 2026-11-22',
      Assumptions:
        'no-batch: Batch pricing is not modelled. | no-server-tools: Server-side tool charges are not reported.',
    });
    expect(text(root)).toContain(
      "Estimated API-equivalent cost at the providers' public list prices: not what was billed, not money saved.",
    );
    expect(text(root)).not.toContain('Not final');
    const link = root.querySelector<HTMLAnchorElement>('section.cost a');
    expect(link?.getAttribute('href')).toBe(FINAL.breakdownURL);
    expect(timers.waiting).toBe(0);
  });

  it.each([
    [{ status: 'complete', estimatedUSD: '12.345678', notes: [] }, '$12.35'],
    [{ status: 'complete', estimatedUSD: '0.004', notes: [] }, 'UNDER $0.01'],
    [{ status: 'partial', estimatedUSD: '1.005', notes: [] }, 'AT LEAST $1.00'],
    [{ status: 'partial', estimatedUSD: '0.004', notes: [] }, 'MORE THAN $0.00'],
    [{ status: 'unknown', notes: ['no-usage-events'] }, 'UNKNOWN'],
    [{ status: 'none', notes: [] }, 'NO MODEL USAGE'],
  ] satisfies [CostEstimate, string][])('shows a %o run as %s', async (run, want) => {
    const { root } = show([withRun(run)]);
    await expect.poll(() => figures(root)['This run']).toBe(want);
    expect(figures(root)['This run by category']).toBeUndefined();
  });

  it('says a cost is not final, and fetches it again until it is', async () => {
    const { root, server, timers } = show([NOT_FINAL, FINAL]);
    await expect
      .poll(() => text(root))
      .toContain('Not final: more usage of this run may still arrive.');
    expect(figures(root)['This run']).toBe('UNKNOWN');
    expect(figures(root)['Task to date']).toBe('UNKNOWN over 1 run');
    expect(timers.delays).toEqual([COST_REFRESH_MS]);
    timers.fire();
    await expect.poll(() => figures(root)['This run']).toBe('AT LEAST $4.26');
    expect(text(root)).not.toContain('Not final');
    expect(server.costRequests()).toBe(2);
    expect(timers.waiting).toBe(0);
  });

  it('keeps the figures shown when fetching them again fails, and tries again', async () => {
    const { root, server, timers } = show([NOT_FINAL, UNAVAILABLE]);
    await expect.poll(() => text(root)).toContain('Not final');
    timers.fire();
    await expect.poll(() => server.costRequests()).toBe(2);
    await expect.poll(() => timers.waiting).toBe(1);
    expect(figures(root)['This run']).toBe('UNKNOWN');
    expect(text(root)).not.toContain('Cost unavailable');
  });

  it.each([
    [
      'Sillage has not seen the run',
      { status: 404, body: costNotFound },
      'Sillage has no record of this run yet',
    ],
    ['Sillage failed', UNAVAILABLE, "Sillage's cost of this run could not be read"],
  ])(
    'says the cost is unavailable when %s, never $0, and tries again',
    async (_name, answer, reason) => {
      const { root, timers } = show([answer]);
      await expect
        .poll(() => text(root))
        .toContain(`Cost unavailable: ${reason}. Trying again later.`);
      expect(text(root)).not.toContain('$');
      expect(timers.delays).toEqual([COST_REFRESH_MS]);
    },
  );

  it('cancels the pending refetch when it is unmounted', async () => {
    const { server, timers, unmount } = showUnmountable([NOT_FINAL, FINAL]);
    await expect.poll(() => timers.waiting).toBe(1);
    unmount();
    expect(timers.waiting).toBe(0);
    expect(server.costRequests()).toBe(1);
  });

  it('shows no section when the server reads no cost', async () => {
    const { root, server, timers } = show([NO_COST]);
    await expect.poll(() => server.costRequests()).toBe(1);
    await expect.poll(() => section(root)).toBeNull();
    expect(timers.waiting).toBe(0);
  });

  it('leaves out a breakdown link the server did not give', async () => {
    const unlinked: RunCost = { ...FINAL };
    delete (unlinked as { breakdownURL?: string }).breakdownURL;
    const { root } = show([unlinked]);
    await expect.poll(() => figures(root)['This run']).toBe('AT LEAST $4.26');
    expect(root.querySelector('section.cost a')).toBeNull();
  });
});
