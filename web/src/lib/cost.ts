// A finished run's estimated cost as the run page shows it, from the RunCost
// the server reads from Sillage: amounts rounded half up to the cent (lower
// bounds down, so that they never claim more than is known), never
// a zero for what is unknown, and whether to fetch it again.
import type { CostLoad } from './api';
import type { CostCategory, CostEstimate, RunCost, RunPhase } from './contract';

/** How long to wait before fetching a cost that is not final, or could not be read, again. */
export const COST_REFRESH_MS = 60_000;

const NOT_IMPLEMENTED = 501;
const CENTS_PER_DOLLAR = 100n;
const CENT_DIGITS = 2;
/** The first digit past the cents from which an amount rounds up. */
const ROUND_UP_DIGIT = 5;
const PLAIN_DECIMAL = /^(\d+)(?:\.(\d+))?$/;

/** What the cost section shows. */
export type CostState =
  | { readonly kind: 'loading' }
  /** The server reads no cost (no Sillage, or no cluster): no section at all. */
  | { readonly kind: 'off' }
  | { readonly kind: 'unavailable'; readonly reason: string; readonly retry: boolean }
  | { readonly kind: 'shown'; readonly cost: RunCost };

/** Whether a run in phase has finished, and so has a cost to show. */
export function finished(phase: RunPhase): boolean {
  return phase === 'succeeded' || phase === 'failed';
}

/** The state a load leaves the section in; null for a failure to reach the server. */
export function costState(load: CostLoad | null): CostState {
  if (load === null) return unavailable('the server could not be reached', true);
  if (load.ok) return load.cost === null ? { kind: 'off' } : { kind: 'shown', cost: load.cost };
  if (load.status === NOT_IMPLEMENTED) return { kind: 'off' };
  switch (load.code) {
    case 'cost_not_found':
      return unavailable('Sillage has no record of this run yet', true);
    case 'run_not_found':
    case 'invalid_run_key':
      return unavailable('the run is not known', false);
    case 'unavailable':
      // The server names what failed: Sillage, or the Kubernetes API before it.
      return unavailable(load.message, true);
    default:
      return unavailable(load.signIn ? 'sign-in required' : 'the cost could not be read', true);
  }
}

function unavailable(reason: string, retry: boolean): CostState {
  return { kind: 'unavailable', reason, retry };
}

/** Whether to fetch the cost again later: until it is final, or while it could not be read. */
export function fetchAgain(state: CostState): boolean {
  if (state.kind === 'shown') return !state.cost.final;
  return state.kind === 'unavailable' && state.retry;
}

/** How an amount is brought to the cent. */
type Rounding = 'half-up' | 'down';

/**
 * A decimal amount rounded half up to the cent ("$1.24"), "UNDER $0.01"
 * for one that is positive but rounds to nothing; null for what is not a
 * non-negative plain decimal.
 */
export function dollars(decimal: string): string | null {
  const c = cents(decimal, 'half-up');
  if (c === null) return null;
  return c === 0n && positive(decimal) ? 'UNDER $0.01' : centsText(c);
}

/**
 * A lower bound rounded down to the cent, so that it never claims more than
 * is known ("AT LEAST $1.24"); "MORE THAN $0.00" for one that is positive
 * but under a cent; null for what is not a non-negative plain decimal.
 */
export function lowerBound(decimal: string): string | null {
  const c = cents(decimal, 'down');
  if (c === null) return null;
  return c === 0n && positive(decimal) ? 'MORE THAN $0.00' : `AT LEAST ${centsText(c)}`;
}

function cents(decimal: string, rounding: Rounding): bigint | null {
  const match = PLAIN_DECIMAL.exec(decimal);
  if (!match) return null;
  const [, whole = '', fraction = ''] = match;
  const cut = fraction.slice(0, CENT_DIGITS).padEnd(CENT_DIGITS, '0');
  const c = BigInt(whole) * CENTS_PER_DOLLAR + BigInt(cut);
  const roundsUp =
    rounding === 'half-up' && Number(fraction.charAt(CENT_DIGITS) || '0') >= ROUND_UP_DIGIT;
  return roundsUp ? c + 1n : c;
}

function positive(decimal: string): boolean {
  return /[1-9]/.test(decimal);
}

function centsText(c: bigint): string {
  const units = (c / CENTS_PER_DOLLAR).toString();
  const rest = (c % CENTS_PER_DOLLAR).toString().padStart(CENT_DIGITS, '0');
  return `$${units}.${rest}`;
}

/**
 * An estimate as shown: NO MODEL USAGE, UNKNOWN (never $0), a lower bound
 * when partial, or $x.
 */
export function amount(estimate: CostEstimate): string {
  if (estimate.status === 'none') return 'NO MODEL USAGE';
  if (estimate.status === 'unknown' || estimate.estimatedUSD === undefined) return 'UNKNOWN';
  const shown =
    estimate.status === 'partial'
      ? lowerBound(estimate.estimatedUSD)
      : dollars(estimate.estimatedUSD);
  return shown ?? 'UNKNOWN';
}

/** The task's total to date and how many runs it covers. */
export function totalText(cost: RunCost): string {
  return `${amount(cost.total)} over ${String(cost.runs)} ${cost.runs === 1 ? 'run' : 'runs'}`;
}

const CATEGORY_NAMES: Readonly<Record<string, string>> = {
  uncachedInput: 'uncached input',
  cacheRead: 'cache reads',
  cacheWrite5m: 'cache writes (5m TTL)',
  cacheWrite1h: 'cache writes (1h TTL)',
  cacheWriteUnknownTTL: 'cache writes (TTL unknown)',
  output: 'output',
};

/** One category of the run's estimate as shown. */
export interface CategoryLine {
  readonly name: string;
  readonly tokens: number;
  readonly amount: string;
}

/**
 * The run's categories that hold tokens, by name, with their amounts:
 * UNPRICED when none of it has a price, AT LEAST $x when some has none.
 */
export function categoryLines(categories: readonly CostCategory[]): CategoryLine[] {
  return categories
    .filter((c) => c.tokens > 0)
    .map((c) => ({
      name: CATEGORY_NAMES[c.category] ?? c.category,
      tokens: c.tokens,
      amount: categoryAmount(c),
    }));
}

function categoryAmount(c: CostCategory): string {
  if (c.estimatedUSD === undefined) return c.unpriced ? 'UNPRICED' : 'UNKNOWN';
  return amount({
    status: c.unpriced ? 'partial' : 'complete',
    estimatedUSD: c.estimatedUSD,
    notes: [],
  });
}

/** An estimate's coverage: its status, with the notes that lower it. */
export function coverageText(estimate: CostEstimate): string {
  return estimate.notes.length === 0
    ? estimate.status
    : `${estimate.status} (${estimate.notes.join(', ')})`;
}
