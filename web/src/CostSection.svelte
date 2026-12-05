<script lang="ts">
  import { loadCost } from './lib/api';
  import type { RunKey } from './lib/contract';
  import {
    amount,
    categoryLines,
    COST_REFRESH_MS,
    costState,
    coverageText,
    fetchAgain,
    totalText,
    type CostState,
  } from './lib/cost';
  import { formatCount } from './lib/format';
  import { safeHref } from './lib/links';

  let {
    key,
    fetcher = fetch,
    timer = (again: () => void, ms: number) => {
      const id = setTimeout(again, ms);
      return () => {
        clearTimeout(id);
      };
    },
  }: {
    key: RunKey;
    fetcher?: typeof fetch;
    /** Runs again after ms and returns a cancel; setTimeout by default. */
    timer?: (again: () => void, ms: number) => () => void;
  } = $props();

  let section = $state.raw<CostState>({ kind: 'loading' });

  // Fetch the cost, and again later while it is not final or could not be read.
  $effect(() => {
    const controller = new AbortController();
    let cancel: (() => void) | undefined;
    const fetchCost = async (): Promise<void> => {
      const load = await loadCost(key, fetcher, controller.signal).catch(() => null);
      if (controller.signal.aborted) return;
      // A refetch that fails keeps the figures already shown.
      const next = costState(load);
      if (!(section.kind === 'shown' && next.kind === 'unavailable')) section = next;
      if (fetchAgain(next)) cancel = timer(() => void fetchCost(), COST_REFRESH_MS);
    };
    void fetchCost();
    return () => {
      controller.abort();
      cancel?.();
    };
  });

  const cost = $derived(section.kind === 'shown' ? section.cost : undefined);
  const categories = $derived(cost ? categoryLines(cost.categories) : []);
  const breakdown = $derived(cost?.breakdownURL ? safeHref(cost.breakdownURL) : null);
</script>

{#if section.kind !== 'off'}
  <section class="cost" aria-labelledby="cost-title">
    <h2 id="cost-title">Cost</h2>
    {#if section.kind === 'loading'}
      <p class="muted" aria-live="polite">Loading the estimated cost…</p>
    {:else if section.kind === 'unavailable'}
      <p class="notice warning" role="note">
        Cost unavailable: {section.reason}.{section.retry ? ' Trying again later.' : ''}
      </p>
    {:else if cost}
      {#if !cost.final}
        <p class="notice info" role="status">
          Not final: more usage of this run may still arrive. The figures are fetched again every
          minute.
        </p>
      {/if}
      <dl>
        <dt>This run</dt>
        <dd class="amount">{amount(cost.run)}</dd>
        <dt>Task to date</dt>
        <dd class="amount">{totalText(cost)}</dd>
        {#if categories.length > 0}
          <dt>This run by category</dt>
          <dd>
            <ul class="categories">
              {#each categories as line, i (i)}
                <li>{line.name}: {line.amount} ({formatCount(line.tokens)} tokens)</li>
              {/each}
            </ul>
          </dd>
        {/if}
        <dt>Coverage</dt>
        <dd>run {coverageText(cost.run)}; task {coverageText(cost.total)}</dd>
        <dt>Prices</dt>
        <dd><code>{cost.prices.version}</code>, verified {cost.prices.verifiedAt}</dd>
        {#if cost.assumptions.length > 0}
          <dt>Assumptions</dt>
          <dd>
            <ul class="assumptions">
              {#each cost.assumptions as assumption, i (i)}
                <li><code>{assumption.code}</code>: {assumption.text}</li>
              {/each}
            </ul>
          </dd>
        {/if}
      </dl>
      <p class="note">
        Estimated API-equivalent cost at the providers' public list prices: not what was billed, not
        money saved.
      </p>
      {#if breakdown}
        <p><a href={breakdown} rel="noreferrer">The task's cost breakdown in Sillage</a></p>
      {/if}
    {/if}
  </section>
{/if}

<style>
  .cost {
    margin-top: 2rem;
    border-top: 1px solid var(--border);
    padding-top: 1rem;
  }

  dl {
    display: grid;
    grid-template-columns: max-content 1fr;
    gap: 0.25rem 1rem;
  }

  dt {
    color: var(--text-muted);
  }

  dd {
    margin: 0;
  }

  .amount {
    font-weight: 600;
  }

  ul {
    margin: 0;
    padding-left: 1.25rem;
  }
</style>
