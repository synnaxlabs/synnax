// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type CrudeTimeSpan,
  type destructor,
  type state,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { aetherTest } from "@/aether/testutil";
import { telem } from "@/telem/aether";
import { buildStack } from "@/testutil/internal";
import { staleness } from "@/vis/staleness/aether";

const { mockUse } = vi.hoisted(() => ({ mockUse: vi.fn() }));

// The stack mounts a synnax provider with no client. Skew specs swap in a client whose
// connection reports one.
vi.mock("@/synnax/aether", async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>();
  return { synnax: { ...(actual.synnax as object), use: mockUse } };
});

const createSource = (): telem.Source<unknown> => ({
  value: () => telem.success(null),
  onChange: () => () => {},
});

// A minimal source-backed component. Real leaves drive `received` from a telem
// subscription; this one exposes it so specs can emit samples directly.
class Leaf extends aether.Leaf<
  typeof staleness.stateZ,
  { registration: staleness.Registration }
> {
  static readonly TYPE = "stalenessTestLeaf";
  static readonly z = staleness.stateZ;
  override schema = Leaf.z;

  readonly transitions: boolean[] = [];
  // The staleness each onTransition call sees.
  readonly repaints: boolean[] = [];
  // Stands in for the telem source. Specs reassign it to model the user picking a
  // different channel, which builds a new source under the same leaf.
  source: telem.Source<unknown> = createSource();

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    i.registration = staleness.useStateRegistration(
      ctx,
      i.registration,
      this,
      this.source,
      () => this.repaints.push(this.state.stale),
    );
  }

  override setState(next: state.SetArg<z.infer<typeof staleness.stateZ>>): void {
    const prev = this.state.stale;
    super.setState(next);
    if (this.state.stale !== prev) this.transitions.push(this.state.stale);
  }

  received(): void {
    this.internal.registration.received();
  }

  override afterDelete(): void {
    this.internal.registration?.cleanup();
  }
}

// Listens to the sweep and registers no source, as a line plot does.
class Listener extends aether.Leaf<z.ZodObject, { stop?: destructor.Destructor }> {
  static readonly TYPE = "stalenessListenerTestLeaf";
  override schema = z.object({});
  sweeps = 0;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    i.stop = staleness.useSweep(ctx, i.stop, () => this.sweeps++);
  }

  override afterDelete(): void {
    this.internal.stop?.();
  }
}

// Registers but never releases, so specs can reach the Provider's cleanup backstop.
class LeakyLeaf extends aether.Leaf<
  typeof staleness.stateZ,
  { registration: staleness.Registration }
> {
  static readonly TYPE = "stalenessLeakyTestLeaf";
  static readonly z = staleness.stateZ;
  override schema = LeakyLeaf.z;

  readonly source = createSource();

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    i.registration = staleness.useStateRegistration(
      ctx,
      i.registration,
      this,
      this.source,
    );
  }
}

const SWEEP_INTERVAL = TimeSpan.milliseconds(250);

interface SetupOptions {
  sweepInterval?: CrudeTimeSpan;
  /** The staleness timeout of each leaf, in seconds. */
  timeouts?: number[];
}

// Mounts `timeouts.length` leaves under a single staleness Provider, so specs can
// assert on the sweep the whole tree shares.
const setup = ({
  sweepInterval = SWEEP_INTERVAL,
  timeouts = [5],
}: SetupOptions = {}) => {
  // The leaf's source is a plain object, so no telem provider is needed, and the skew
  // specs' stub client has no feed for one to open.
  const stack = buildStack({
    registry: { [Leaf.TYPE]: Leaf },
    telem: false,
    staleness: { sweepInterval },
  });
  const leaves = timeouts.map((stalenessTimeout, i) => {
    const path = [...stack.basePath, `leaf${i}`];
    stack.driver.update(
      path,
      Leaf.TYPE,
      staleness.stateZ.parse({
        stalenessTimeout: TimeSpan.seconds(stalenessTimeout).nanoseconds,
      }),
    );
    return stack.driver.find<Leaf>(path);
  });
  return {
    stack,
    leaves,
    leaf: leaves[0],
    deleteLeaf: (i: number) => stack.driver.delete([...stack.basePath, `leaf${i}`]),
    // Models the user picking a different channel: a new source is built, then the leaf
    // updates and registers again.
    swapSource: (i: number) => {
      const path = [...stack.basePath, `leaf${i}`];
      const leaf = stack.driver.find<Leaf>(path);
      leaf.source = createSource();
      stack.driver.update(path, Leaf.TYPE, leaf.state);
    },
    // basePath is the deepest mounted provider, which is staleness while render is off.
    setSweepInterval: (next: CrudeTimeSpan) =>
      stack.driver.update(stack.basePath, staleness.Provider.TYPE, {
        sweepInterval: next,
      }),
  };
};

describe("staleness", () => {
  let teardown: (() => void) | null = null;

  beforeEach(() => {
    vi.useFakeTimers();
    mockUse.mockReturnValue(null);
  });
  afterEach(() => {
    teardown?.();
    teardown = null;
    vi.useRealTimers();
  });

  const mount = (options?: SetupOptions) => {
    const res = setup(options);
    teardown = () => res.stack.driver.delete([aetherTest.ROOT_KEY]);
    return res;
  };

  // Staleness only starts counting at the first sample, so specs about going stale need
  // a live source to begin with.
  const mountLive = (options?: SetupOptions) => {
    const res = mount(options);
    res.leaves.forEach((l) => l.received());
    return res;
  };

  describe("transitions", () => {
    it("should stay live until the first sample arrives", () => {
      const { leaf } = mount({ timeouts: [1] });
      vi.advanceTimersByTime(10000);
      expect(leaf.transitions).toEqual([]);
      expect(leaf.state.stale).toBe(false);
    });

    it("should start the countdown at the first sample", () => {
      const { leaf } = mount({ timeouts: [1] });
      vi.advanceTimersByTime(10000);
      leaf.received();
      vi.advanceTimersByTime(750);
      expect(leaf.transitions).toEqual([]);
      vi.advanceTimersByTime(500);
      expect(leaf.transitions).toEqual([true]);
    });

    it("should turn stale when no sample arrives within the timeout", () => {
      const { leaf } = mountLive({ timeouts: [5] });
      vi.advanceTimersByTime(5250);
      expect(leaf.transitions).toEqual([true]);
      expect(leaf.state.stale).toBe(true);
    });

    it("should stay live while samples keep arriving", () => {
      const { leaf } = mountLive({ timeouts: [5] });
      for (let i = 0; i < 10; i++) {
        vi.advanceTimersByTime(1000);
        leaf.received();
      }
      expect(leaf.transitions).toEqual([]);
    });

    it("should turn stale one window after the last sample", () => {
      const { leaf } = mountLive({ timeouts: [5] });
      vi.advanceTimersByTime(3000);
      leaf.received();
      vi.advanceTimersByTime(4750);
      expect(leaf.transitions).toEqual([]);
      vi.advanceTimersByTime(500);
      expect(leaf.transitions).toEqual([true]);
    });

    it("should clear staleness when a sample arrives again", () => {
      const { leaf } = mountLive({ timeouts: [5] });
      vi.advanceTimersByTime(5250);
      leaf.received();
      expect(leaf.transitions).toEqual([true, false]);
      expect(leaf.state.stale).toBe(false);
    });

    it("should run onTransition after the state reports each transition", () => {
      const { leaf } = mountLive({ timeouts: [5] });
      vi.advanceTimersByTime(5250);
      leaf.received();
      expect(leaf.repaints).toEqual([true, false]);
    });

    it("should report each transition once", () => {
      const { leaf } = mountLive({ timeouts: [5] });
      vi.advanceTimersByTime(10500);
      leaf.received();
      leaf.received();
      expect(leaf.transitions).toEqual([true, false]);
    });

    it("should turn a source live again when its timeout grows past the gap", () => {
      const { leaf } = mountLive({ timeouts: [5] });
      vi.advanceTimersByTime(5250);
      expect(leaf.transitions).toEqual([true]);
      leaf.setState((p) => ({
        ...p,
        stalenessTimeout: TimeSpan.seconds(30).nanoseconds,
      }));
      vi.advanceTimersByTime(250);
      expect(leaf.transitions).toEqual([true, false]);
    });

    it("should track each source independently", () => {
      const { leaves } = mountLive({ timeouts: [1, 10] });
      vi.advanceTimersByTime(1250);
      expect(leaves[0].transitions).toEqual([true]);
      expect(leaves[1].transitions).toEqual([]);
    });
  });

  describe("sweep", () => {
    it("should run one sweep for every source in the tree", () => {
      mount({ timeouts: [5, 5, 5, 5] });
      expect(vi.getTimerCount()).toEqual(1);
    });

    it("should not allocate timers as samples arrive", () => {
      const { leaf } = mount({ timeouts: [5] });
      const spy = vi.spyOn(globalThis, "setInterval");
      for (let i = 0; i < 100; i++) leaf.received();
      expect(spy).not.toHaveBeenCalled();
      expect(vi.getTimerCount()).toEqual(1);
    });

    it("should stop sweeping once the last source is deleted", () => {
      const { deleteLeaf } = mount({ timeouts: [5, 5] });
      deleteLeaf(0);
      expect(vi.getTimerCount()).toEqual(1);
      deleteLeaf(1);
      expect(vi.getTimerCount()).toEqual(0);
    });

    it("should stop sweeping when a deleted provider still holds a source", () => {
      const stack = buildStack({ registry: { [LeakyLeaf.TYPE]: LeakyLeaf } });
      teardown = () => stack.driver.delete([aetherTest.ROOT_KEY]);
      stack.driver.update(
        [...stack.basePath, "leaf"],
        LeakyLeaf.TYPE,
        staleness.stateZ.parse({}),
      );
      expect(vi.getTimerCount()).toEqual(1);
      stack.driver.delete(stack.basePath);
      expect(vi.getTimerCount()).toEqual(0);
    });

    it("should stop reporting transitions for a deleted source", () => {
      const { leaf, deleteLeaf } = mount({ timeouts: [5] });
      deleteLeaf(0);
      vi.advanceTimersByTime(10000);
      expect(leaf.transitions).toEqual([]);
    });
  });

  describe("useSweep", () => {
    // Mounts listeners under one provider that holds no source.
    const listen = (count = 1) => {
      const stack = buildStack({
        registry: { [Listener.TYPE]: Listener, [Leaf.TYPE]: Leaf },
        telem: false,
      });
      teardown = () => stack.driver.delete([aetherTest.ROOT_KEY]);
      const paths = Array.from({ length: count }, (_, i) => {
        const path = [...stack.basePath, `listener${i}`];
        stack.driver.update(path, Listener.TYPE, {});
        return path;
      });
      return {
        stack,
        paths,
        listeners: paths.map((path) => stack.driver.find<Listener>(path)),
      };
    };

    it("should call a handler on each sweep with no source registered", () => {
      const { listeners } = listen();
      vi.advanceTimersByTime(750);
      expect(listeners[0].sweeps).toBe(3);
    });

    it("should call a handler once for a caller that updates again", () => {
      const { stack, paths, listeners } = listen();
      stack.driver.update(paths[0], Listener.TYPE, {});
      vi.advanceTimersByTime(250);
      expect(listeners[0].sweeps).toBe(1);
    });

    it("should share one sweep, and stop it with the last handler", () => {
      const { stack, paths, listeners } = listen(2);
      expect(vi.getTimerCount()).toBe(1);
      stack.driver.delete(paths[0]);
      vi.advanceTimersByTime(250);
      expect(listeners.map(({ sweeps }) => sweeps)).toEqual([0, 1]);
      stack.driver.delete(paths[1]);
      expect(vi.getTimerCount()).toBe(0);
    });

    it("should keep calling a handler after the last source is deleted", () => {
      const { stack, listeners } = listen();
      const source = [...stack.basePath, "source"];
      stack.driver.update(source, Leaf.TYPE, staleness.stateZ.parse({}));
      stack.driver.delete(source);
      vi.advanceTimersByTime(250);
      expect(listeners[0].sweeps).toBe(1);
    });

    it("should stop with its provider", () => {
      const { stack, listeners } = listen();
      const [{ internal }] = listeners;
      stack.driver.delete(stack.basePath);
      expect(vi.getTimerCount()).toBe(0);
      expect(internal.stop).toBeDefined();
    });
  });

  describe("timeoutOf", () => {
    it.each([
      ["a channel with no gap", TimeSpan.ZERO, TimeSpan.seconds(30)],
      ["a fast channel", TimeSpan.milliseconds(20), TimeSpan.seconds(30)],
      ["a gap that is just short", TimeSpan.seconds(9.9), TimeSpan.seconds(30)],
      ["a gap that is just long", TimeSpan.seconds(10.5), TimeSpan.seconds(31.5)],
      ["an hourly channel", TimeSpan.hours(1), TimeSpan.hours(3)],
    ])("should give %s its limit", (_, spacing, expected) => {
      expect(staleness.timeoutOf(spacing.nanoseconds)).toBe(expected.nanoseconds);
    });
  });

  describe("sweep interval", () => {
    it("should default to a quarter second", () => {
      const { leaf } = mountLive({ timeouts: [1] });
      vi.advanceTimersByTime(1250);
      expect(leaf.transitions).toEqual([true]);
    });

    it("should read a bare number as milliseconds", () => {
      const { leaf } = mountLive({ sweepInterval: 1000, timeouts: [1] });
      // A quarter second sweep would have reported by now.
      vi.advanceTimersByTime(999);
      expect(leaf.transitions).toEqual([]);
      vi.advanceTimersByTime(1);
      expect(leaf.transitions).toEqual([true]);
    });

    it("should accept a TimeSpan", () => {
      const { leaf } = mountLive({ sweepInterval: TimeSpan.seconds(1), timeouts: [1] });
      vi.advanceTimersByTime(999);
      expect(leaf.transitions).toEqual([]);
      vi.advanceTimersByTime(1);
      expect(leaf.transitions).toEqual([true]);
    });

    it("should bound how late a transition is reported", () => {
      const { leaf } = mountLive({
        sweepInterval: TimeSpan.milliseconds(50),
        timeouts: [1],
      });
      vi.advanceTimersByTime(1050);
      expect(leaf.transitions).toEqual([true]);
    });

    it("should adopt a new interval without adding a timer", () => {
      const { leaf, setSweepInterval } = mountLive({
        sweepInterval: TimeSpan.seconds(10),
        timeouts: [1],
      });
      setSweepInterval(TimeSpan.milliseconds(100));
      vi.advanceTimersByTime(1100);
      expect(leaf.transitions).toEqual([true]);
      expect(vi.getTimerCount()).toEqual(1);
    });

    it("should keep sweeping on the old interval until it is changed", () => {
      const { leaf, setSweepInterval } = mountLive({
        sweepInterval: TimeSpan.seconds(10),
        timeouts: [1],
      });
      vi.advanceTimersByTime(5000);
      expect(leaf.transitions).toEqual([]);
      setSweepInterval(TimeSpan.milliseconds(100));
      vi.advanceTimersByTime(100);
      expect(leaf.transitions).toEqual([true]);
    });
  });

  // Arrival state belongs to the source that produced it. A leaf that swaps sources has
  // never read a sample from the new one, so it must start over as empty.
  describe("received", () => {
    it("should say when the first sample of a source arrives", () => {
      const { leaf, swapSource } = mount();
      expect(leaf.state.received).toBe(false);
      leaf.received();
      expect(leaf.state.received).toBe(true);
      swapSource(0);
      expect(leaf.state.received).toBe(false);
    });
  });

  describe("source swap", () => {
    it("should not carry the old source's arrivals into the new one", () => {
      const { leaf, swapSource } = mountLive({ timeouts: [5] });
      vi.advanceTimersByTime(4000);
      swapSource(0);
      // The old source would have crossed its timeout here. The new one has never sent.
      vi.advanceTimersByTime(2000);
      expect(leaf.transitions).toEqual([]);
      expect(leaf.state.stale).toBe(false);
    });

    it("should never turn a source that has not sent stale", () => {
      const { leaf, swapSource } = mountLive({ timeouts: [1] });
      swapSource(0);
      vi.advanceTimersByTime(10000);
      expect(leaf.state.stale).toBe(false);
    });

    it("should report live again when a stale leaf swaps sources", () => {
      const { leaf, swapSource } = mountLive({ timeouts: [1] });
      vi.advanceTimersByTime(1250);
      expect(leaf.state.stale).toBe(true);
      swapSource(0);
      expect(leaf.transitions).toEqual([true, false]);
      expect(leaf.state.stale).toBe(false);
    });

    it("should count arrivals from the new source", () => {
      const { leaf, swapSource } = mountLive({ timeouts: [1] });
      swapSource(0);
      leaf.received();
      vi.advanceTimersByTime(1250);
      expect(leaf.state.stale).toBe(true);
    });

    it("should keep one entry per leaf across a swap", () => {
      const { swapSource } = mountLive({ timeouts: [5] });
      swapSource(0);
      expect(vi.getTimerCount()).toEqual(1);
    });

    it("should reuse the registration while the source is unchanged", () => {
      const { leaf } = mountLive({ timeouts: [5] });
      const before = leaf.internal.registration;
      leaf.setState((p) => ({
        ...p,
        stalenessTimeout: TimeSpan.seconds(10).nanoseconds,
      }));
      expect(leaf.internal.registration).toBe(before);
    });
  });

  describe("sample time", () => {
    const stamp = (leaf: Leaf, offset: CrudeTimeSpan): void => {
      leaf.source.value = () => telem.success(null, TimeStamp.now().add(offset));
    };

    it("should date the sample from its sample time", () => {
      const { leaf } = mount({ timeouts: [5] });
      stamp(leaf, TimeSpan.seconds(-3));
      leaf.received();
      vi.advanceTimersByTime(1750);
      expect(leaf.transitions).toEqual([]);
      vi.advanceTimersByTime(500);
      expect(leaf.transitions).toEqual([true]);
    });

    it("should turn stale at once when the sample is older than the timeout", () => {
      const { leaf } = mount({ timeouts: [5] });
      stamp(leaf, TimeSpan.seconds(-10));
      leaf.received();
      expect(leaf.transitions).toEqual([true]);
      expect(leaf.state.stale).toBe(true);
    });

    it("should stay stale on the next sweep after an old sample", () => {
      const { leaf } = mount({ timeouts: [5] });
      stamp(leaf, TimeSpan.seconds(-10));
      leaf.received();
      vi.advanceTimersByTime(1000);
      expect(leaf.transitions).toEqual([true]);
    });

    it("should read a sample without a time as arriving now", () => {
      const { leaf } = mount({ timeouts: [5] });
      leaf.source.value = () => telem.success(null);
      leaf.received();
      vi.advanceTimersByTime(4750);
      expect(leaf.transitions).toEqual([]);
      vi.advanceTimersByTime(500);
      expect(leaf.transitions).toEqual([true]);
    });

    it("should not age a sample stamped ahead of the clock", () => {
      const { leaf } = mount({ timeouts: [5] });
      stamp(leaf, TimeSpan.seconds(10));
      leaf.received();
      vi.advanceTimersByTime(4750);
      expect(leaf.transitions).toEqual([]);
      vi.advanceTimersByTime(500);
      expect(leaf.transitions).toEqual([true]);
    });

    it("should date every arrival from its sample time", () => {
      const { leaf } = mount({ timeouts: [5] });
      stamp(leaf, TimeSpan.seconds(-3));
      leaf.received();
      vi.advanceTimersByTime(1000);
      stamp(leaf, TimeSpan.seconds(-10));
      leaf.received();
      expect(leaf.transitions).toEqual([true]);
      expect(leaf.state.stale).toBe(true);
    });

    it("should turn a stale source live when a fresh sample arrives", () => {
      const { leaf } = mount({ timeouts: [5] });
      stamp(leaf, TimeSpan.seconds(-10));
      leaf.received();
      stamp(leaf, TimeSpan.ZERO);
      leaf.received();
      expect(leaf.transitions).toEqual([true, false]);
      expect(leaf.state.stale).toBe(false);
    });
  });

  describe("clock skew", () => {
    // Mounts a client whose connection reports `skew`.
    const useSkew = (skew: TimeSpan): void => {
      mockUse.mockReturnValue({
        connection: { status: { details: { clockSkew: skew } } },
      });
    };

    // Stamps the next sample `offset` from now, with the skew removed.
    const stampSkewed = (leaf: Leaf, skew: TimeSpan, offset: TimeSpan): void => {
      leaf.source.value = () =>
        telem.success(null, TimeStamp.now().sub(skew).add(offset));
    };

    it("should not age a fresh sample under a positive skew", () => {
      const skew = TimeSpan.seconds(10);
      useSkew(skew);
      const { leaf } = mount({ timeouts: [5] });
      stampSkewed(leaf, skew, TimeSpan.ZERO);
      leaf.received();
      vi.advanceTimersByTime(4750);
      expect(leaf.transitions).toEqual([]);
      vi.advanceTimersByTime(500);
      expect(leaf.transitions).toEqual([true]);
    });

    it("should age an old sample under a negative skew", () => {
      const skew = TimeSpan.seconds(-10);
      useSkew(skew);
      const { leaf } = mount({ timeouts: [5] });
      stampSkewed(leaf, skew, TimeSpan.seconds(-3));
      leaf.received();
      vi.advanceTimersByTime(1750);
      expect(leaf.transitions).toEqual([]);
      vi.advanceTimersByTime(500);
      expect(leaf.transitions).toEqual([true]);
    });

    // The connection re-measures the skew on every check, with no provider update.
    it("should read the skew measured after mount", () => {
      const status = { details: { clockSkew: TimeSpan.ZERO } };
      mockUse.mockReturnValue({ connection: { status } });
      const { leaf } = mount({ timeouts: [5] });
      const skew = TimeSpan.seconds(10);
      status.details = { clockSkew: skew };
      stampSkewed(leaf, skew, TimeSpan.ZERO);
      leaf.received();
      expect(leaf.transitions).toEqual([]);
    });
  });

  // A source notifies when it fails to load or its channel is deleted, with no sample.
  describe("status", () => {
    const fail = (leaf: Leaf, status: telem.Result<unknown>["status"]): void => {
      leaf.source.value = () => ({ data: null, status });
    };

    it("should not count a failure with no sample as the first sample", () => {
      const { leaf } = mount({ timeouts: [5] });
      fail(leaf, { ...telem.LOADING_STATUS, variant: "error" });
      leaf.received();
      expect(leaf.state.received).toBe(false);
    });

    it("should not count a delete as an arrival", () => {
      const { leaf } = mountLive({ timeouts: [5] });
      vi.advanceTimersByTime(4000);
      fail(leaf, telem.DELETED_STATUS);
      leaf.received();
      vi.advanceTimersByTime(1250);
      expect(leaf.transitions).toEqual([true]);
    });

    it("should not count a recovery with a count of 0 as the first sample", () => {
      const { leaf } = mount({ timeouts: [5] });
      fail(leaf, { ...telem.LOADING_STATUS, variant: "error" });
      leaf.received();
      leaf.source.value = () => ({
        data: null,
        status: telem.LOADING_STATUS,
        appended: 0,
      });
      leaf.received();
      expect(leaf.state.received).toBe(false);
    });

    it("should count a sample that arrives with a failure", () => {
      const { leaf } = mount({ timeouts: [5] });
      leaf.source.value = () => ({
        data: null,
        status: { ...telem.LOADING_STATUS, variant: "error" },
        appended: 1,
      });
      leaf.received();
      expect(leaf.state.received).toBe(true);
    });
  });

  describe("appended", () => {
    const append = (leaf: Leaf, appended: number, time: TimeStamp): void => {
      leaf.source.value = () => ({ ...telem.success(null, time), appended });
    };

    it("should not count a change that keeps the appended count", () => {
      const { leaf } = mount({ timeouts: [5] });
      append(leaf, 1, TimeStamp.now());
      leaf.received();
      vi.advanceTimersByTime(4000);
      leaf.received();
      vi.advanceTimersByTime(1250);
      expect(leaf.transitions).toEqual([true]);
    });

    it("should count a change that grows the appended count", () => {
      const { leaf } = mount({ timeouts: [5] });
      append(leaf, 1, TimeStamp.now());
      leaf.received();
      vi.advanceTimersByTime(4000);
      append(leaf, 2, TimeStamp.now());
      leaf.received();
      vi.advanceTimersByTime(4000);
      expect(leaf.transitions).toEqual([]);
    });

    it("should not count a count that falls and returns to its greatest", () => {
      const { leaf } = mount({ timeouts: [5] });
      const time = TimeStamp.now();
      append(leaf, 3, time);
      leaf.received();
      vi.advanceTimersByTime(4000);
      append(leaf, 2, time);
      leaf.received();
      append(leaf, 3, time);
      leaf.received();
      vi.advanceTimersByTime(1250);
      expect(leaf.transitions).toEqual([true]);
    });
  });

  describe("stalenessTimeout", () => {
    it("should default an absent timeout", () => {
      expect(staleness.stateZ.parse({}).stalenessTimeout).toEqual(
        staleness.DEFAULT_TIMEOUT,
      );
    });

    it("should keep a positive timeout", () => {
      expect(
        staleness.stateZ.parse({ stalenessTimeout: TimeSpan.seconds(30).nanoseconds })
          .stalenessTimeout,
      ).toEqual(TimeSpan.seconds(30).nanoseconds);
    });

    // A non-positive timeout would pin a source stale from its first sample onward.
    it.each([0, -1])("should reject a non-positive timeout of %s", (t) => {
      expect(() => staleness.stateZ.parse({ stalenessTimeout: t })).toThrow(z.ZodError);
    });
  });

  describe("Provider", () => {
    it("should require a sweep interval", () => {
      expect(() => staleness.Provider.z.parse({})).toThrow(z.ZodError);
    });

    // TimeSpan.z alone would read this as nanoseconds, leaving a sweep so short it pegs
    // the worker.
    it("should read a bare number as milliseconds", () => {
      const parsed = staleness.Provider.z.parse({ sweepInterval: 500 });
      expect(parsed.sweepInterval.equals(TimeSpan.milliseconds(500))).toBe(true);
    });

    it("should keep an explicit TimeSpan unit", () => {
      const parsed = staleness.Provider.z.parse({ sweepInterval: TimeSpan.seconds(2) });
      expect(parsed.sweepInterval.equals(TimeSpan.seconds(2))).toBe(true);
    });

    it("should recover a TimeSpan that crossed the worker boundary", () => {
      // Structured clone strips the prototype, leaving the bare value object.
      const cloned = structuredClone(TimeSpan.seconds(1));
      const parsed = staleness.Provider.z.parse({ sweepInterval: cloned });
      expect(parsed.sweepInterval).toBeInstanceOf(TimeSpan);
      expect(parsed.sweepInterval.equals(TimeSpan.seconds(1))).toBe(true);
    });
  });
});
