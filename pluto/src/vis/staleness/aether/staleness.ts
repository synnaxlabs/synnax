// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax } from "@synnaxlabs/client";
import { type destructor, TimeSpan } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { synnax } from "@/synnax/aether";
import type { telem } from "@/telem/aether";

const CONTEXT_KEY = aether.createContextKey<Provider>("pluto-vis-staleness");

/** Nanoseconds without a sample before a source is considered stale. */
export const DEFAULT_TIMEOUT = TimeSpan.seconds(30).nanoseconds;

// How many usual gaps a channel can stay quiet for before it counts as stopped.
const GAPS = 3;

/**
 * @returns how long a channel can stay quiet before it counts as stopped, given the
 * usual time between its samples. Both are in nanoseconds.
 */
export const timeoutOf = (spacing: number): number =>
  Math.max(DEFAULT_TIMEOUT, GAPS * spacing);

/** The opacity of stale data that keeps its own color. */
export const OPACITY = 0.4;

/**
 * stateZ is the staleness config and reported staleness that every source-backed
 * component adds to its state. The staleness crosses to the DOM on every transition.
 */
export const stateZ = z.object({
  // A non-positive timeout would pin a source stale from its first sample onward.
  stalenessTimeout: z.number().positive().default(DEFAULT_TIMEOUT),
  // stale reports that no sample has arrived within stalenessTimeout.
  stale: z.boolean().default(false),
  // received reports that a sample has arrived, so a source with no data yet differs
  // from one with fresh data.
  received: z.boolean().default(false),
});

export interface EntryProps {
  /** Returns the current staleness timeout, in nanoseconds. */
  timeout: () => number;
  /** Returns the staleness the source currently reports. */
  stale: () => boolean;
  /** Receives each staleness transition. */
  onChange: (stale: boolean) => void;
  /** Runs when the first sample of the source arrives. */
  onFirstSample?: () => void;
}

export interface Registration {
  /**
   * Records a change of the source. A change that grows the source's appended count, or
   * comes from a source with no count, is an arrival. A change with no time carries no
   * sample when its count is 0, or when it has no count and a status other than
   * success, as when a source fails to load or recovers from a failure. The sample's
   * time dates it. A source that reports no time dates it from now.
   */
  received: () => void;
  /** Releases the registration. */
  cleanup: destructor.Destructor;
  /** The source this registration counts arrivals for. Arrival state belongs to one
   * source, so a caller holding a registration for a different one must replace it. */
  readonly source: telem.Source<unknown>;
}

interface Entry {
  props: EntryProps;
  // The newest sample's time on the monotonic clock. Null until a sample arrives.
  lastReceived: number | null;
  // The greatest appended count of the source. A history change can lower the count
  // until its read lands, so the samples it counts again are no arrival.
  appended?: number;
}

// The source itself holds the last reported staleness, so a transition is a change
// against that instead of against a copy the Provider keeps.
const setStale = ({ props }: Entry, stale: boolean): void => {
  if (stale === props.stale()) return;
  props.onChange(stale);
};

// TimeSpan.z reads a bare number as nanoseconds. Take the number branch first so a
// plain number means milliseconds here, matching how the rest of Pluto accepts a
// CrudeTimeSpan.
const sweepIntervalZ = z.union([
  z.number().transform((ms) => TimeSpan.milliseconds(ms)),
  TimeSpan.z,
]);

const providerStateZ = z.object({
  // Bounds how late a transition can be reported. Keep it well under the shortest
  // staleness timeout in use.
  sweepInterval: sweepIntervalZ,
});

/**
 * Provider turns a registered source stale when its newest sample is older than its
 * timeout. Age runs from the sample's time, so a source that streams old data reads
 * stale. A source that reports no time ages from arrival. A source that sends more
 * slowly than its timeout reads stale even while it is healthy. Give a source that
 * sends on change a timeout longer than the longest gap you expect between changes. One
 * periodic sweep serves every source below the Provider, so the cost stays flat as
 * sources and sample rates grow. The sweep compares against the monotonic clock, so a
 * throttled or suspended worker resolves to the correct state when it wakes.
 */
export class Provider extends aether.Composite<typeof providerStateZ> {
  static readonly TYPE = "staleness.Provider";
  static readonly z = providerStateZ;
  override schema = Provider.z;

  private readonly entries = new Set<Entry>();
  private readonly handlers = new Set<() => void>();
  private interval?: ReturnType<typeof setInterval>;
  // The interval the running timer was started with. Null until the first sweep starts.
  private sweepInterval: TimeSpan | null = null;
  private client: Synnax | null = null;

  override afterUpdate(ctx: aether.Context): void {
    this.client = synnax.use(ctx);
    this.updateSweepInterval();
    ctx.set(CONTEXT_KEY, this, false);
  }

  override afterDelete(): void {
    this.entries.clear();
    this.handlers.clear();
    this.stop();
  }

  /** Calls handler on each sweep, until a call of the returned function. */
  onSweep(handler: () => void): destructor.Destructor {
    this.handlers.add(handler);
    this.start();
    return () => {
      this.handlers.delete(handler);
      this.stopIdle();
    };
  }

  /** @returns a registration for `source`. Cleanup releases it. */
  register(props: EntryProps, source: telem.Source<unknown>): Registration {
    const entry: Entry = { props, lastReceived: null };
    this.entries.add(entry);
    this.start();
    // A source that has not sent cannot be stale, so a caller that registers while
    // reporting stale is carrying the state of a source it no longer reads.
    setStale(entry, false);
    return {
      source,
      received: () => {
        const { end, appended, status } = source.value();
        if (
          end == null &&
          (appended === 0 || (appended == null && status.variant !== "success"))
        )
          return;
        if (appended != null) {
          if (entry.appended != null && appended <= entry.appended) return;
          entry.appended = appended;
        }
        const elapsed =
          end == null ? 0n : synnax.now(this.client).valueOf() - end.valueOf();
        const age = Math.max(0, new TimeSpan(elapsed).milliseconds);
        const first = entry.lastReceived == null;
        entry.lastReceived = performance.now() - age;
        if (first) props.onFirstSample?.();
        setStale(entry, age >= new TimeSpan(props.timeout()).milliseconds);
      },
      cleanup: () => this.release(entry),
    };
  }

  // A new interval takes effect on the next sweep.
  private updateSweepInterval(): void {
    if (this.interval == null) return;
    if (this.sweepInterval?.equals(this.state.sweepInterval) === true) return;
    this.stop();
    this.start();
  }

  private start(): void {
    if (this.interval != null) return;
    this.sweepInterval = this.state.sweepInterval;
    // Floor the delay: a sub-millisecond interval would peg the worker.
    const delay = Math.max(1, this.sweepInterval.milliseconds);
    this.interval = setInterval(() => this.sweep(), delay);
  }

  private stop(): void {
    clearInterval(this.interval);
    this.interval = undefined;
  }

  private release(entry: Entry): void {
    this.entries.delete(entry);
    this.stopIdle();
  }

  private stopIdle(): void {
    if (this.entries.size === 0 && this.handlers.size === 0) this.stop();
  }

  private sweep(): void {
    const now = performance.now();
    this.entries.forEach((e) => {
      // A source that has never sent reads as empty, not stale. Staleness means data
      // stopped, which cannot be true before any arrived.
      if (e.lastReceived == null) return;
      setStale(e, now - e.lastReceived >= new TimeSpan(e.props.timeout()).milliseconds);
    });
    this.handlers.forEach((handler) => handler());
  }
}

const use = (ctx: aether.Context): Provider => ctx.get(CONTEXT_KEY);

/**
 * Registers `source` with the nearest {@link Provider}, reusing `prev` when it already
 * covers that source. A source swap gets a new registration, because arrival state
 * belongs to the source that produced it: carrying it over reports a channel stale that
 * the caller has never read a sample from.
 * @param prev - The registration returned by an earlier call, if any. A reused
 * registration keeps the props it was created with, so pass accessors that read live
 * values rather than props captured on this call.
 * @throws {NotFoundError} if no {@link Provider} is mounted above the caller.
 */
export const useRegistration = (
  ctx: aether.Context,
  prev: Registration | undefined,
  props: EntryProps,
  source: telem.Source<unknown>,
): Registration => {
  if (prev != null && prev.source === source) return prev;
  const next = use(ctx).register(props, source);
  prev?.cleanup();
  return next;
};

/**
 * Calls handler on each sweep of the nearest {@link Provider}, until a call of the
 * returned function.
 * @param prev - The function returned by an earlier call, if any. With one, the handler
 * of that call stays.
 * @throws {NotFoundError} if no {@link Provider} is mounted above the caller.
 */
export const useSweep = (
  ctx: aether.Context,
  prev: destructor.Destructor | undefined,
  handler: () => void,
): destructor.Destructor => prev ?? use(ctx).onSweep(handler);

/** The leaf surface {@link useStateRegistration} drives. */
interface StatefulLeaf<S extends z.infer<typeof stateZ>> {
  readonly state: S;
  setState: (next: (prev: S) => S) => void;
}

/**
 * Registers a source that reports staleness through its Aether state, where the DOM
 * half reads it. See {@link useRegistration} for reuse semantics.
 * @param onTransition - Runs after each transition. A component that draws itself must
 * ask for a repaint here: with the source quiet, nothing else asks the canvas to
 * redraw.
 */
export const useStateRegistration = <S extends z.infer<typeof stateZ>>(
  ctx: aether.Context,
  prev: Registration | undefined,
  leaf: StatefulLeaf<S>,
  source: telem.Source<unknown>,
  onTransition?: () => void,
): Registration => {
  const next = useRegistration(
    ctx,
    prev,
    {
      timeout: () => leaf.state.stalenessTimeout,
      stale: () => leaf.state.stale,
      onChange: (stale) => {
        leaf.setState((p) => ({ ...p, stale }));
        onTransition?.();
      },
      onFirstSample: () => leaf.setState((p) => ({ ...p, received: true })),
    },
    source,
  );
  if (next !== prev && leaf.state.received)
    leaf.setState((p) => ({ ...p, received: false }));
  return next;
};

export const REGISTRY: aether.ComponentRegistry = { [Provider.TYPE]: Provider };
