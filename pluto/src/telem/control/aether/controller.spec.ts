// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  framer,
  schematic,
  SessionEndedError,
  ValidationError,
} from "@synnaxlabs/client";
import {
  createSeverableProxy,
  createTestClient,
  FAST_RETRY,
  isRetrieveOf,
  newStoredChannel,
  rejectRequests,
  testClientParams,
} from "@synnaxlabs/client/testutil";
import { EOF, StreamClosed } from "@synnaxlabs/freighter";
import { DataType, id, TimeRange, TimeStamp, uuid } from "@synnaxlabs/x";
import { afterEach, assert, describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import type { aether } from "@/aether/aether";
import type { status } from "@/status/aether";
import { control } from "@/telem/control/aether";
import { renderAether } from "@/testutil/internal";

const client = createTestClient();

const CONTROLLER_KEY = "controller-1";
const CONTROLLER_NAME = "Valve Controller";
const SOURCE = schematic.resourceID(uuid.create());
const POLL = { timeout: 5000 };
// Each test creates channels, connects a client, and takes control, so the default
// per-test budget is too small.
const SUITE = { timeout: 30_000 };

const openWriters: framer.Writer[] = [];

afterEach(async () => {
  await Promise.all(openWriters.splice(0).map(async (w) => await w.close()));
  vi.restoreAllMocks();
});

const createVirtual = async (): Promise<channel.Channel> =>
  await client.channels.create({
    name: `control_${id.create()}`,
    dataType: DataType.FLOAT64,
    virtual: true,
  });

/** Creates a stored channel. */
const createStored = async (): Promise<channel.Channel> =>
  await newStoredChannel(client, DataType.FLOAT32);

/** Mounts a controller against the test cluster, and waits for the client's change
 * stream. */
const setup = async (
  channels: channel.Key[],
  openWriter?: control.OpenWriter,
  props: Partial<ReturnType<typeof testClientParams>> = {},
) => {
  const h = renderAether(control.Colors, {
    state: {},
    synnax: { props: { ...testClientParams(), ...props } },
    registry:
      openWriter == null
        ? { [control.Controller.TYPE]: control.Controller }
        : registryWith(openWriter),
    children: {
      [CONTROLLER_KEY]: {
        type: control.Controller.TYPE,
        state: control.controllerStateZ.parse({ name: CONTROLLER_NAME }),
      },
    },
  });
  const controller = h.child<control.Controller>(CONTROLLER_KEY);
  const { client: mounted } = controller;
  assert(mounted != null);
  // With the cache enabled, connect() resolves only once the change stream is
  // live, so no transfer published after this point is missed.
  await mounted.connect();
  if (channels.length > 0) await mounted.control.retrieve(channels);
  /** The name of the one writer that holds every channel, or null. */
  const holder = async (): Promise<string | null> => {
    const states = await client.control.retrieve(channels);
    const names = new Set(states.map(({ subject }) => subject.name));
    if (states.length < channels.length || names.size !== 1) return null;
    return Array.from(names)[0];
  };
  // Merges, as the DOM Controller does, so the pushed state keeps the status the
  // controller reports back.
  const setState = (next: Partial<z.input<typeof control.controllerStateZ>>): void =>
    h.setChildState(CONTROLLER_KEY, control.Controller.TYPE, {
      ...controller.state,
      ...next,
    });
  return { controller, holder, setState, handle: h };
};

/** Mounts a controller with no Core behind it. */
const setupDisconnected = () => {
  const h = renderAether(control.Colors, {
    state: {},
    synnax: { props: null },
    registry: { [control.Controller.TYPE]: control.Controller },
    children: {
      [CONTROLLER_KEY]: {
        type: control.Controller.TYPE,
        state: control.controllerStateZ.parse({ name: CONTROLLER_NAME }),
      },
    },
  });
  return { controller: h.child<control.Controller>(CONTROLLER_KEY), handle: h };
};

interface StatusText {
  name: string;
  message: string;
  description?: string;
}

const statusesOf = (h: {
  providers: { status: status.Aggregator | null };
}): StatusText[] =>
  h.providers.status?.state.statuses.map(({ name, message, description }) => ({
    name,
    message,
    description,
  })) ?? [];

interface Intercept {
  openWriter: control.OpenWriter;
  openCount: () => number;
  writeCount: () => number;
}

/**
 * A writer factory that counts what the controller opens and writes, and fails the
 * writes `onWrite` picks. Each writer delegates to a real one, so everything the test
 * does not fail still reaches the Core.
 */
const interceptWrites = (
  onWrite: (attempt: number) => Error | null = () => null,
): Intercept => {
  let opens = 0;
  let writes = 0;
  const openWriter: control.OpenWriter = async (client, config) => {
    opens += 1;
    const w = await client.openWriter(config);
    const write = w.write.bind(w);
    return Object.assign(Object.create(w) as framer.Writer, {
      write: async (...args: Parameters<typeof write>) => {
        writes += 1;
        const err = onWrite(writes);
        if (err != null) throw err;
        return await write(...args);
      },
    });
  };
  return { openWriter, openCount: () => opens, writeCount: () => writes };
};

/**
 * A writer factory whose open blocks until `finishOpen` is called, counting the writes
 * that reach the Core and the closes. Lets a test change state while an acquisition is
 * in flight.
 */
const gateWriter = () => {
  const { promise: gate, resolve: finishOpen } = Promise.withResolvers<void>();
  let writes = 0;
  let closes = 0;
  const openWriter: control.OpenWriter = async (client, config) => {
    await gate;
    const w = await client.openWriter(config);
    const write = w.write.bind(w);
    const close = w.close.bind(w);
    return Object.assign(Object.create(w) as framer.Writer, {
      write: async (...args: Parameters<typeof write>) => {
        writes += 1;
        return await write(...args);
      },
      close: async () => {
        closes += 1;
        await close();
      },
    });
  };
  return {
    openWriter,
    finishOpen: () => finishOpen(),
    writeCount: () => writes,
    closeCount: () => closes,
  };
};

/**
 * A writer factory whose writers close for real on the Core, then throw a `Kind` error
 * from `close`.
 */
const failClose =
  (Kind: new (message: string) => Error): control.OpenWriter =>
  async (client, config) => {
    const w = await client.openWriter(config);
    const wrapped = Object.create(w) as framer.Writer;
    const close = w.close.bind(w);
    return Object.assign(wrapped, {
      close: async () => {
        await close();
        throw new Kind("close failed");
      },
    });
  };

/**
 * A writer factory whose first writer gives the Core no time for the samples, so the
 * Core refuses each write to a stored channel.
 */
const refuseFirst = (): Intercept => {
  const intercept = interceptWrites();
  return {
    ...intercept,
    openWriter: async (client, config) =>
      await intercept.openWriter(
        client,
        intercept.openCount() > 0
          ? config
          : {
              ...framer.writerConfigZ.parse(config),
              arrivalTimed: false,
              timeGroups: undefined,
            },
      ),
  };
};

/** Binds every Controller the harness mounts to `openWriter`. */
const registryWith = (openWriter: control.OpenWriter): aether.ComponentRegistry => ({
  [control.Controller.TYPE]: class extends control.Controller {
    constructor(props: aether.ComponentConstructorProps) {
      super(props, openWriter);
    }
  },
});

describe("control/aether/Controller", SUITE, () => {
  it("should warn and stay released when no Core is connected", async () => {
    const { controller, handle } = setupDisconnected();
    controller.acquire();
    await expect
      .poll(() => statusesOf(handle), POLL)
      .toContainEqual({
        name: CONTROLLER_NAME,
        message: "Failed to acquire control",
        description: "No Core is connected.",
      });
    expect(controller.state.status).toBeUndefined();
  });

  it("should warn when there are no channels to control", async () => {
    const { controller, handle } = await setup([]);
    controller.acquire();
    await expect
      .poll(() => statusesOf(handle), POLL)
      .toContainEqual({
        name: CONTROLLER_NAME,
        message: "Failed to acquire control",
        description: "No symbols control any channels.",
      });
    expect(controller.state.status).toBeUndefined();
  });

  it("should name its source and learn the key of its subject", async () => {
    const ch = await createStored();
    const { controller, setState } = await setup([ch.key]);
    setState({ source: SOURCE });
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
    const [state] = await client.control.retrieve([ch.key]);
    expect(state.subject).toMatchObject({ name: CONTROLLER_NAME, source: SOURCE });
    // Without the source, only the key can tell that the subject is its own.
    expect(controller.holds({ ...state.subject, source: undefined })).toBe(true);
  });

  // The control state can report the release after the writer closed.
  it("should know the subject of its last writer until it opens another", async () => {
    const ch = await createStored();
    const { controller } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
    const [{ subject }] = await client.control.retrieve([ch.key]);
    controller.release();
    await expect.poll(() => controller.state.status, POLL).toEqual("released");
    expect(controller.holds(subject)).toBe(true);
    controller.acquire();
    await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
    expect(controller.holds(subject)).toBe(false);
  });

  it("should open a single writer when acquire is called twice", async () => {
    const ch = await createStored();
    const { openWriter, openCount } = interceptWrites();
    const { controller, holder } = await setup([ch.key], openWriter);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    controller.acquire();
    await expect.poll(holder, POLL).toEqual(CONTROLLER_NAME);
    expect(openCount()).toEqual(1);
  });

  it.each([
    ["stored", true, false],
    ["virtual", false, true],
    ["stored and virtual", true, true],
  ])(
    "should open with a time group for each stored channel of a %s list",
    async (_, stored, virtual) => {
      const data = stored ? [await createStored(), await createStored()] : [];
      const channels = virtual ? [...data, await createVirtual()] : data;
      const configs: framer.WriterConfig[] = [];
      const { controller } = await setup([], async (_client, config) => {
        configs.push(config);
        throw new Error("no writer");
      });
      channels.forEach(({ key }) =>
        controller.create(control.setChannelValue({ channel: key })),
      );
      controller.acquire();
      await expect.poll(() => configs.length, POLL).toEqual(1);
      const [{ channels: opened, timeGroups, arrivalTimed }] = configs as [
        {
          channels: channel.Key[];
          timeGroups?: channel.Key[][];
          arrivalTimed?: boolean;
        },
      ];
      expect(new Set(opened)).toEqual(new Set(channels.map((c) => c.key)));
      expect(arrivalTimed).toEqual(stored ? true : undefined);
      expect(timeGroups?.toSorted((a, b) => a[0] - b[0])).toEqual(
        stored ? data.map((c) => [c.key]).toSorted((a, b) => a[0] - b[0]) : undefined,
      );
    },
  );

  it("should return the channel when control is released", async () => {
    const ch = await createStored();
    const { controller, holder } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    await expect.poll(holder, POLL).toEqual(CONTROLLER_NAME);
    controller.release();
    await expect.poll(() => controller.state.status, POLL).toEqual("released");
    await expect.poll(holder, POLL).toBeNull();
  });

  it("should close a writer that finishes opening after a release", async () => {
    const ch = await createStored();
    const { openWriter, finishOpen, closeCount } = gateWriter();
    const { controller } = await setup([ch.key], openWriter);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    controller.release();
    finishOpen();
    await expect.poll(() => closeCount(), POLL).toEqual(1);
    await expect.poll(() => controller.state.status, POLL).toEqual("released");
  });

  it("should release without an error when the writer's session ended", async () => {
    const ch = await createStored();
    const { controller, holder, handle } = await setup(
      [ch.key],
      failClose(SessionEndedError),
    );
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    await expect.poll(holder, POLL).toEqual(CONTROLLER_NAME);
    controller.release();
    await expect.poll(() => controller.state.status, POLL).toEqual("released");
    expect(statusesOf(handle)).toEqual([]);
  });

  it("should report an error when closing the writer fails", async () => {
    const ch = await createStored();
    const { controller, holder, handle } = await setup([ch.key], failClose(Error));
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    await expect.poll(holder, POLL).toEqual(CONTROLLER_NAME);
    controller.release();
    await expect
      .poll(() => statusesOf(handle), POLL)
      .toContainEqual({
        name: CONTROLLER_NAME,
        message: "Failed to release control",
        description: "close failed",
      });
    expect(controller.state.status).toEqual("released");
  });

  it("should release the control it holds when it is deleted", async () => {
    const ch = await createStored();
    const { controller, holder, handle } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    await expect.poll(holder, POLL).toEqual(CONTROLLER_NAME);
    handle.deleteChild(CONTROLLER_KEY);
    await expect.poll(holder, POLL).toBeNull();
  });

  it("should send the commands given just before it is deleted", async () => {
    const ch = await createStored();
    const { controller, holder, handle } = await setup([ch.key]);
    const command = controller.create<control.SetChannelValue>(
      control.setChannelValue({ channel: ch.key }),
    );
    assert(command != null);
    controller.acquire();
    await expect.poll(holder, POLL).toEqual(CONTROLLER_NAME);
    command.set(1);
    command.set(0);
    command.cleanup();
    handle.deleteChild(CONTROLLER_KEY);
    await expect.poll(holder, POLL).toBeNull();
    expect(Array.from(await client.read(TimeRange.MAX, ch.key))).toEqual([1, 0]);
  });

  it("should not keep control when released before a command opens its writer", async () => {
    const ch = await createStored();
    const { openWriter, finishOpen, writeCount, closeCount } = gateWriter();
    const { controller, holder } = await setup([ch.key], openWriter);
    const command = controller.create<control.SetChannelValue>(
      control.setChannelValue({ channel: ch.key }),
    );
    assert(command != null);
    await expect.poll(() => controller.state.needsControlOf, POLL).toContain(ch.key);
    command.set(1);
    controller.release();
    finishOpen();
    await expect.poll(() => closeCount(), POLL).toEqual(1);
    await expect.poll(() => controller.state.status, POLL).toEqual("released");
    expect(writeCount()).toEqual(1);
    await expect.poll(holder, POLL).toBeNull();
  });

  // A button whose channel changes during a hold releases the channel it gave up.
  it("should send a command given after its sink is cleaned up", async () => {
    const ch = await createStored();
    const { controller, holder } = await setup([ch.key]);
    const command = controller.create<control.SetChannelValue>(
      control.setChannelValue({ channel: ch.key }),
    );
    assert(command != null);
    controller.acquire();
    await expect.poll(holder, POLL).toEqual(CONTROLLER_NAME);
    command.cleanup();
    command.set(0);
    await expect
      .poll(async () => Array.from(await client.read(TimeRange.MAX, ch.key)), POLL)
      .toEqual([0]);
  });

  it("should need control of only the channel a sink writes", async () => {
    const ch = await createStored();
    const { controller } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    await expect.poll(() => controller.state.needsControlOf, POLL).toEqual([ch.key]);
  });

  it("should count a channel once when two sinks write it", async () => {
    const ch = await createStored();
    const { controller } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.create(control.setChannelValue({ channel: ch.key }));
    await expect.poll(() => controller.state.needsControlOf.length, POLL).toEqual(1);
  });

  it("should look up the channels of sinks that mount together once", async () => {
    const channels = await Promise.all(Array.from({ length: 3 }, createStored));
    const keys = channels.map(({ key }) => key);
    const { controller } = await setup(keys);
    assert(controller.client != null);
    const retrieve = vi.spyOn(controller.client.channels, "retrieve");
    for (let i = 0; i < 30; i++)
      controller.create(control.setChannelValue({ channel: keys[i % 3] }));
    await expect.poll(() => controller.state.needsControlOf, POLL).toEqual(keys);
    expect(retrieve.mock.calls).toEqual([[keys]]);
  });

  it("should keep a new channel when the lookup before it answers last", async () => {
    const [a, b] = await Promise.all([createStored(), createStored()]);
    const { controller } = await setup([a.key, b.key]);
    assert(controller.client != null);
    const { channels } = controller.client;
    const answer = Promise.withResolvers<void>();
    const answered = vi.fn();
    const retrieve = channels.retrieve.bind(channels);
    const held = async (keys: channel.Key[]): Promise<channel.Channel[]> => {
      await answer.promise;
      queueMicrotask(answered);
      return await retrieve(keys);
    };
    const spy = vi.spyOn(channels, "retrieve").mockImplementationOnce(held as never);
    controller.create(control.setChannelValue({ channel: a.key }));
    await expect.poll(() => spy.mock.calls.length, POLL).toEqual(1);
    controller.create(control.setChannelValue({ channel: b.key }));
    const both = [a.key, b.key];
    await expect.poll(() => controller.state.needsControlOf, POLL).toEqual(both);
    answer.resolve();
    await expect.poll(() => answered.mock.calls.length, POLL).toEqual(1);
    await client.channels.retrieve(both);
    expect(controller.state.needsControlOf).toEqual(both);
  });

  it("should stop needing a channel once its sink is cleaned up", async () => {
    const ch = await createStored();
    const { controller } = await setup([ch.key]);
    const sink = controller.create<control.SetChannelValue>(
      control.setChannelValue({ channel: ch.key }),
    );
    assert(sink != null);
    await expect.poll(() => controller.state.needsControlOf.length, POLL).toEqual(1);
    sink.cleanup();
    await expect.poll(() => controller.state.needsControlOf, POLL).toEqual([]);
  });

  describe("when the channel lookup fails", () => {
    const LOOKUP_FAILED: StatusText = {
      name: CONTROLLER_NAME,
      message: "Failed to retrieve the channels to control",
      description: "Core unreachable",
    };

    const lookupFailures = (h: Parameters<typeof statusesOf>[0]): number =>
      statusesOf(h).filter((s) => s.message === LOOKUP_FAILED.message).length;

    /**
     * Mounts a controller whose client fails every channel lookup. `lookups` counts the
     * failed lookups of the channels. The client also looks up the channels that it
     * caches, when its change stream goes live or misses changes.
     */
    const setupUnreachable = async (channels: channel.Key[]) => {
      const s = await setup([]);
      const { client: mounted } = s.controller;
      assert(mounted != null);
      const send = rejectRequests(
        mounted,
        (target) => target === "/channel/retrieve",
        new Error(LOOKUP_FAILED.description),
      );
      const lookups = (): number =>
        send.mock.calls.filter(([target, req]) => isRetrieveOf(target, req, channels))
          .length;
      return { ...s, lookups };
    };

    it("should report the error when a sink is added", async () => {
      const ch = await createStored();
      const { controller, handle } = await setupUnreachable([ch.key]);
      controller.create(control.setChannelValue({ channel: ch.key }));
      await expect.poll(() => statusesOf(handle), POLL).toContainEqual(LOOKUP_FAILED);
      expect(controller.state.needsControlOf).toEqual([]);
    });

    /** Adds a sink for each channel, one lookup at a time, and returns the last. */
    const addSinks = async (
      { controller, lookups }: Awaited<ReturnType<typeof setupUnreachable>>,
      channels: channel.Key[],
    ): Promise<control.SetChannelValue> => {
      let sink: control.SetChannelValue | null = null;
      for (const [i, ch] of channels.entries()) {
        sink = controller.create<control.SetChannelValue>(
          control.setChannelValue({ channel: ch }),
        );
        await expect.poll(lookups, POLL).toEqual(i + 1);
      }
      assert(sink != null);
      return sink;
    };

    it("should keep one status when the lookups fail again", async () => {
      const [a, b] = await Promise.all([createStored(), createStored()]);
      const s = await setupUnreachable([a.key, b.key]);
      const sink = await addSinks(s, [a.key, b.key]);
      sink.cleanup();
      await expect.poll(s.lookups, POLL).toEqual(3);
      await expect.poll(() => lookupFailures(s.handle), POLL).toEqual(1);
    });

    it("should not report a lookup that fails after the controller is deleted", async () => {
      const [a, b] = await Promise.all([createStored(), createStored()]);
      const s = await setupUnreachable([a.key, b.key]);
      const sink = await addSinks(s, [a.key, b.key]);
      // The operator dismisses the status, then closes the schematic, which removes its
      // symbols before the controller.
      s.handle.providers.status?.setState((p) => ({ ...p, statuses: [] }));
      sink.cleanup();
      s.handle.deleteChild(CONTROLLER_KEY);
      await expect.poll(s.lookups, POLL).toEqual(3);
      await expect.poll(() => lookupFailures(s.handle), POLL).toEqual(0);
    });
  });

  it("should control the other channels when a sink's channel was deleted", async () => {
    const ch = await createStored();
    const deleted = await createStored();
    await client.channels.delete(deleted.key);
    const { controller, holder, handle } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.create(control.setChannelValue({ channel: deleted.key }));
    controller.acquire();
    await expect.poll(holder, POLL).toEqual(CONTROLLER_NAME);
    expect(controller.state.needsControlOf).toEqual([ch.key]);
    expect(statusesOf(handle)).toContainEqual({
      name: CONTROLLER_NAME,
      message: "Skipped deleted channels",
      description: [
        "Some symbols use channels that no longer exist.",
        `Found no channel where key = ${deleted.key}`,
      ].join("\n"),
    });
    await expect(controller.set({ [deleted.key]: [1] })).rejects.toThrow();
    await controller.set({ [ch.key]: [1] });
    await expect
      .poll(async () => (await client.read(TimeRange.MAX, ch.key)).length, POLL)
      .toEqual(1);
  });

  it("should stamp writes later across a handoff from another writer", async () => {
    const ch = await createStored();
    const other = await client.openWriter({
      start: TimeStamp.now(),
      channels: [ch.key],
      timeGroups: [[ch.key]],
      arrivalTimed: true,
    });
    await other.write(ch.key, [1]);
    await other.close();
    const { controller, holder } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    await expect.poll(holder, POLL).toEqual(CONTROLLER_NAME);
    await controller.set({ [ch.key]: [2] });
    await expect
      .poll(async () => (await client.read(TimeRange.MAX, ch.key)).length, POLL)
      .toEqual(2);
    const [first, second] = Array.from(
      (await client.read(TimeRange.MAX, [ch.key])).time(ch.key),
      (t) => BigInt(t as bigint),
    );
    expect(second).toBeGreaterThan(first);
    expect(Array.from(await client.read(TimeRange.MAX, ch.key))).toEqual([1, 2]);
  });

  it("should reopen the writer and replay the write on a closed stream", async () => {
    const ch = await createStored();
    const { openWriter, openCount, writeCount } = interceptWrites((attempt) =>
      attempt === 1 ? new StreamClosed() : null,
    );
    const { controller, holder } = await setup([ch.key], openWriter);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    await expect.poll(holder, POLL).toEqual(CONTROLLER_NAME);
    await controller.set({ [ch.key]: [1] });
    expect(writeCount()).toEqual(2);
    expect(openCount()).toEqual(2);
  });

  describe("when the writer ends with no release", () => {
    const acquire = async (
      openWriter?: control.OpenWriter,
      props?: Parameters<typeof setup>[2],
    ) => {
      const ch = await createStored();
      const mounted = await setup([ch.key], openWriter, props);
      const command = mounted.controller.create<control.SetChannelValue>(
        control.setChannelValue({ channel: ch.key }),
      );
      assert(command != null);
      mounted.controller.acquire();
      await expect
        .poll(() => mounted.controller.state.status, POLL)
        .toEqual("acquired");
      const stored = async () => Array.from(await client.read(TimeRange.MAX, ch.key));
      return { ...mounted, ch, command, stored };
    };

    it("should report a refused write once and act on the next command", async () => {
      const { openWriter, openCount } = refuseFirst();
      const { controller, handle, command, stored } = await acquire(openWriter);
      command.set(1);
      await expect.poll(() => controller.state.status, POLL).toEqual("failed");
      const reported = [
        {
          name: CONTROLLER_NAME,
          message: "Lost control",
          description: expect.stringContaining("has no time in the write"),
        },
      ];
      expect(statusesOf(handle)).toEqual(reported);
      expect(openCount()).toEqual(1);
      command.set(2);
      await expect.poll(stored, POLL).toEqual([2]);
      expect(controller.state.status).toEqual("acquired");
      expect(openCount()).toEqual(2);
      expect(statusesOf(handle)).toEqual(reported);
    });

    it("should report once when a call waits for the writer that ends", async () => {
      const { openWriter } = refuseFirst();
      const { controller, handle, ch } = await acquire(openWriter);
      await Promise.all([
        controller.set(ch.key, 1),
        controller.setAuthority([ch.key], 250),
      ]);
      await expect.poll(() => controller.state.status, POLL).toEqual("failed");
      expect(statusesOf(handle).map(({ message }) => message)).toEqual([
        "Lost control",
      ]);
    });

    it("should drop a lost link without a status and act once on the next command", async () => {
      const proxy = await createSeverableProxy();
      try {
        const { controller, handle, command, stored } = await acquire(undefined, {
          host: "127.0.0.1",
          port: proxy.port,
          retry: FAST_RETRY,
        });
        await proxy.sever();
        await expect.poll(() => controller.state.status, POLL).toEqual("failed");
        expect(statusesOf(handle)).toEqual([]);
        await proxy.restore();
        command.set(1);
        await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
        await expect.poll(stored, POLL).toEqual([1]);
      } finally {
        await proxy.close();
      }
    });

    it.each([
      ["the Core ends the stream", () => new framer.WriterClosedError()],
      ["the Core ends the stream during a call", () => new EOF()],
      ["the session ends", () => new SessionEndedError("ended")],
    ])("should show no status when %s", async (_, createError) => {
      const ends: ((err: Error) => void)[] = [];
      const { controller, handle } = await acquire(async (client, config) => {
        const w = await client.openWriter(config);
        return Object.assign(Object.create(w) as framer.Writer, {
          onEnd: (handler: (err: Error) => void) => {
            ends.push(handler);
            return () => {};
          },
          close: async () => await w.close(),
        });
      });
      ends[0](createError());
      expect(controller.state.status).toEqual("failed");
      expect(statusesOf(handle)).toEqual([]);
    });

    it("should not take control when a channel is returned after the writer ended", async () => {
      const ends: ((err: Error) => void)[] = [];
      let opened = 0;
      const { controller, ch } = await acquire(async (client, config) => {
        opened++;
        const w = await client.openWriter(config);
        return Object.assign(Object.create(w) as framer.Writer, {
          onEnd: (handler: (err: Error) => void) => {
            ends.push(handler);
            return () => {};
          },
          close: async () => await w.close(),
        });
      });
      ends[0](new framer.WriterClosedError());
      controller.returnChannels([ch.key]);
      // A round trip to the Core gives a wrong acquire the time to open a writer.
      await client.control.retrieve([ch.key]);
      expect(opened).toEqual(1);
      expect(controller.state.status).toEqual("failed");
    });

    it("should return a channel whose writer still opens", async () => {
      const ch = await createStored();
      let closed = 0;
      const { controller, holder } = await setup([ch.key], async (client, config) => {
        const w = await client.openWriter(config);
        return Object.assign(Object.create(w) as framer.Writer, {
          close: async () => {
            closed++;
            await w.close();
          },
        });
      });
      controller.create<control.SetChannelValue>(
        control.setChannelValue({ channel: ch.key }),
      );
      controller.acquire();
      controller.returnChannels([ch.key]);
      await expect.poll(() => closed, POLL).toEqual(1);
      await expect.poll(holder, POLL).toBeNull();
      expect(controller.state.status).toEqual("released");
    });

    it("should keep control when an old writer ends late", async () => {
      const ends: ((err: Error) => void)[] = [];
      const { controller, handle, ch } = await acquire(async (client, config) => {
        const w = await client.openWriter(config);
        const failsFirst = ends.length === 0;
        return Object.assign(Object.create(w) as framer.Writer, {
          onEnd: (handler: (err: Error) => void) => {
            ends.push(handler);
            return () => {};
          },
          close: async () => await w.close(),
          ...(failsFirst && {
            write: async () => {
              throw new StreamClosed();
            },
          }),
        });
      });
      await controller.set(ch.key, 1);
      expect(ends).toHaveLength(2);
      ends[0](new ValidationError("late"));
      expect(controller.state.status).toEqual("acquired");
      expect(statusesOf(handle)).toEqual([]);
      ends[1](new ValidationError("refused"));
      expect(controller.state.status).toEqual("failed");
    });

    it("should stay acquired while another holds the channel with more authority", async () => {
      const { controller, holder, ch, handle } = await acquire();
      const w = await client.openWriter({
        start: TimeStamp.now(),
        channels: [ch.key],
        controlSubject: { name: "Arc" },
        authorities: 255,
      });
      openWriters.push(w);
      await expect.poll(holder, POLL).toEqual("Arc");
      await controller.set(ch.key, 1);
      expect(controller.state.status).toEqual("acquired");
      expect(statusesOf(handle)).toEqual([]);
    });

    it("should release without a status", async () => {
      const { controller, handle } = await acquire();
      controller.release();
      await expect.poll(() => controller.state.status, POLL).toEqual("released");
      expect(statusesOf(handle)).toEqual([]);
    });
  });

  describe("control of some channels", () => {
    const setupPair = async (openWriter?: control.OpenWriter) => {
      const [a, b] = [await createStored(), await createStored()];
      const mounted = await setup([a.key, b.key], openWriter);
      const { controller } = mounted;
      const command = controller.create<control.SetChannelValue>(
        control.setChannelValue({ channel: b.key }),
      );
      assert(command != null);
      controller.create(control.setChannelValue({ channel: a.key }));
      /** The authority of the controller on a channel, or null when it holds none. */
      const authorityOn = async ({ key }: channel.Channel): Promise<number | null> => {
        const states = await client.control.retrieve({ keys: [key] });
        const state = states.find(({ subject }) => controller.holds(subject));
        return state?.authority ?? null;
      };
      /** The holder that a take finds: the controller's own client can lag the Core. */
      const holderSeen = async ({ key }: channel.Channel): Promise<string | null> => {
        const states = await controller.client?.control.retrieve([key]);
        return states?.at(0)?.subject.name ?? null;
      };
      return { ...mounted, a, b, command, authorityOn, holderSeen };
    };

    const holdAt = async (key: channel.Key, authority: number): Promise<void> => {
      openWriters.push(
        await client.openWriter({
          start: TimeStamp.now(),
          channels: [key],
          controlSubject: { name: "Arc" },
          authorities: authority,
        }),
      );
    };

    it("should take one free channel and leave the others", async () => {
      const { controller, a, b, authorityOn } = await setupPair();
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(() => authorityOn(a), POLL).toEqual(1);
      expect(await authorityOn(b)).toEqual(0);
    });

    it("should take both of two channels asked for at once", async () => {
      const { controller, a, b, authorityOn } = await setupPair();
      controller.takeChannels({ channels: [a.key], absolute: true });
      controller.takeChannels({ channels: [b.key], absolute: true });
      await expect.poll(() => authorityOn(a), POLL).toEqual(255);
      await expect.poll(() => authorityOn(b), POLL).toEqual(255);
    });

    it("should take a channel asked for right after the return of the last one", async () => {
      const { controller, a, b, authorityOn } = await setupPair(
        async (client, config) => {
          const w = await client.openWriter(config);
          return Object.assign(Object.create(w) as framer.Writer, {
            close: async () => {
              // The lookups of the take end before the writer closes.
              for (let i = 0; i < 4; i++) await client.control.retrieve([a.key]);
              await w.close();
            },
          });
        },
      );
      controller.takeChannels({ channels: [a.key], absolute: true });
      await expect.poll(() => authorityOn(a), POLL).toEqual(255);
      controller.returnChannels([a.key]);
      controller.takeChannels({ channels: [b.key], absolute: true });
      await expect.poll(() => authorityOn(b), POLL).toEqual(255);
      expect(await authorityOn(a)).toEqual(0);
    });

    it("should take one step above the holder", async () => {
      const { controller, a, authorityOn, holderSeen } = await setupPair();
      await holdAt(a.key, 100);
      await expect.poll(() => holderSeen(a), POLL).toEqual("Arc");
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(() => authorityOn(a), POLL).toEqual(101);
    });

    it("should leave absolute control to an absolute take", async () => {
      const { controller, a, authorityOn } = await setupPair();
      controller.setState((p) => ({ ...p, authority: 255 }));
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(() => authorityOn(a), POLL).toEqual(254);
    });

    it("should take absolute control", async () => {
      const { controller, a, authorityOn } = await setupPair();
      await holdAt(a.key, 254);
      controller.takeChannels({ channels: [a.key], absolute: true });
      await expect.poll(() => authorityOn(a), POLL).toEqual(255);
    });

    it.each([
      [
        "absolute control",
        255,
        true,
        "Arc has absolute control, which can't be taken.",
      ],
      [
        "the highest other authority",
        254,
        false,
        "Arc has control that only absolute control can take.",
      ],
    ])(
      "should refuse to take a channel from a holder with %s",
      async (_, authority, absolute, description) => {
        const { controller, handle, a, authorityOn, holderSeen } = await setupPair();
        // The writer of the controller opens first, so the Core would give it a tie.
        controller.acquire();
        await expect.poll(() => holderSeen(a), POLL).toEqual(CONTROLLER_NAME);
        await holdAt(a.key, authority);
        await expect.poll(() => holderSeen(a), POLL).toEqual("Arc");
        controller.takeChannels({ channels: [a.key], absolute });
        await expect
          .poll(() => statusesOf(handle), POLL)
          .toContainEqual({
            name: CONTROLLER_NAME,
            message: "Failed to take control",
            description,
          });
        expect(await authorityOn(a)).toBeNull();
      },
    );

    it("should report a channel that does not exist", async () => {
      const { controller, handle, a, b } = await setupPair();
      await client.channels.delete(b.key);
      controller.takeChannels({ channels: [a.key, b.key] });
      await expect
        .poll(() => statusesOf(handle), POLL)
        .toContainEqual({
          name: CONTROLLER_NAME,
          message: "Failed to take control",
          description: `Found no channel with key ${b.key}`,
        });
    });

    it("should return one channel and keep the other", async () => {
      const { controller, a, b, authorityOn } = await setupPair();
      controller.takeChannels({ channels: [a.key, b.key], absolute: true });
      await expect.poll(() => authorityOn(b), POLL).toEqual(255);
      controller.returnChannels([a.key]);
      await expect.poll(() => authorityOn(a), POLL).toEqual(0);
      expect(await authorityOn(b)).toEqual(255);
      expect(controller.state.status).toEqual("acquired");
    });

    it("should close the writer with the last channel it returns", async () => {
      const { controller, a, authorityOn } = await setupPair();
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
      controller.returnChannels([a.key]);
      await expect.poll(() => controller.state.status, POLL).toEqual("released");
      await expect.poll(() => authorityOn(a), POLL).toBeNull();
    });

    it("should take back only its own channels after a lost connection", async () => {
      const configs: framer.WriterConfig[] = [];
      const { controller, a, b, authorityOn } = await setupPair(
        async (client, config) => {
          configs.push(config);
          const w = await client.openWriter(config);
          if (configs.length > 1) return w;
          return Object.assign(Object.create(w) as framer.Writer, {
            write: async () => {
              throw new StreamClosed();
            },
            close: async () => await w.close(),
          });
        },
      );
      controller.takeChannels({ channels: [a.key], absolute: true });
      await expect.poll(() => authorityOn(a), POLL).toEqual(255);
      await controller.set(a.key, 1);
      expect(configs).toHaveLength(2);
      expect(configs[1]).toEqual(configs[0]);
      await expect.poll(() => authorityOn(a), POLL).toEqual(255);
      expect(await authorityOn(b)).toEqual(0);
    });

    it("should take every channel again after a full release", async () => {
      const { controller, a, b, authorityOn } = await setupPair();
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
      controller.release();
      await expect.poll(() => controller.state.status, POLL).toEqual("released");
      controller.setState((p) => ({ ...p, authority: 5 }));
      controller.acquire();
      await expect.poll(() => authorityOn(b), POLL).toEqual(5);
      expect(await authorityOn(a)).toEqual(5);
    });

    it("should take every channel when asked while a take of one still opens", async () => {
      const { openWriter, finishOpen } = gateWriter();
      const configs: framer.WriterConfig[] = [];
      const { controller, a, b, authorityOn } = await setupPair(
        async (client, config) => {
          configs.push(config);
          return await openWriter(client, config);
        },
      );
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(() => configs, POLL).toHaveLength(1);
      controller.setState((p) => ({ ...p, authority: 5 }));
      controller.acquire();
      finishOpen();
      await expect.poll(() => authorityOn(b), POLL).toEqual(5);
      expect(await authorityOn(a)).toEqual(5);
      expect(configs).toHaveLength(1);
    });

    it("should keep every channel when a take before the acquire fails", async () => {
      const { promise: refusal, reject: refuse } = Promise.withResolvers<void>();
      const refused = vi.fn(async () => await refusal);
      const configs: framer.WriterConfig[] = [];
      const { controller, handle, a, b, authorityOn } = await setupPair(
        async (client, config) => {
          configs.push(config);
          const w = await client.openWriter(config);
          const setAuthority = w.setAuthority.bind(w);
          return Object.assign(Object.create(w) as framer.Writer, {
            setAuthority: async (...args: Parameters<typeof setAuthority>) => {
              if (refused.mock.calls.length === 0) await refused();
              await setAuthority(...args);
            },
            close: async () => await w.close(),
          });
        },
      );
      controller.setState((p) => ({ ...p, authority: 5 }));
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
      controller.takeChannels({ channels: [b.key] });
      await expect.poll(() => refused, POLL).toHaveBeenCalledOnce();
      controller.acquire();
      refuse(new Error("refused"));
      await expect.poll(() => statusesOf(handle), POLL).toHaveLength(1);
      await expect
        .poll(() => [a, b].map(({ key }) => controller.authorityOf(key)), POLL)
        .toEqual([5, 5]);
      await expect.poll(() => authorityOn(b), POLL).toEqual(5);
      expect(configs).toHaveLength(1);
    });

    it("should keep what it holds when the Core refuses the rest to an acquire", async () => {
      const { controller, handle, a, b } = await setupPair(async (client, config) => {
        const w = await client.openWriter(config);
        return Object.assign(Object.create(w) as framer.Writer, {
          setAuthority: async () => await Promise.reject(new Error("refused")),
          close: async () => await w.close(),
        });
      });
      controller.setState((p) => ({ ...p, authority: 5 }));
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
      controller.acquire();
      await expect
        .poll(() => statusesOf(handle).map(({ message }) => message), POLL)
        .toEqual(["Failed to acquire control"]);
      expect([a, b].map(({ key }) => controller.authorityOf(key))).toEqual([5, 0]);
    });

    describe("a request that fails", () => {
      const failOpen: control.OpenWriter = async () =>
        await Promise.reject(new Error("no writer"));
      const messagesOf = (h: Parameters<typeof statusesOf>[0]): string[] =>
        statusesOf(h).map(({ message }) => message);

      it("should say that a take failed when no writer opens", async () => {
        const { controller, handle, a } = await setupPair(failOpen);
        controller.takeChannels({ channels: [a.key] });
        await expect
          .poll(() => messagesOf(handle), POLL)
          .toEqual(["Failed to take control"]);
      });

      it("should say that an acquire failed when no writer opens", async () => {
        const { controller, handle } = await setupPair(failOpen);
        controller.acquire();
        await expect
          .poll(() => messagesOf(handle), POLL)
          .toEqual(["Failed to acquire control"]);
      });

      it("should say that a return failed when the last writer does not close", async () => {
        const { controller, handle, a } = await setupPair(failClose(Error));
        controller.takeChannels({ channels: [a.key] });
        await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
        controller.returnChannels([a.key]);
        await expect
          .poll(() => messagesOf(handle), POLL)
          .toEqual(["Failed to return control"]);
      });

      it("should say that a return failed when the lost writer does not open again", async () => {
        let opens = 0;
        const { controller, handle, a, b } = await setupPair(async (client, config) => {
          opens++;
          if (opens > 1) throw new Error("no writer");
          const w = await client.openWriter(config);
          return Object.assign(Object.create(w) as framer.Writer, {
            setAuthority: async () => await Promise.reject(new StreamClosed()),
            close: async () => await w.close(),
          });
        });
        controller.takeChannels({ channels: [a.key, b.key] });
        await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
        controller.returnChannels([a.key]);
        await expect
          .poll(() => messagesOf(handle), POLL)
          .toEqual(["Failed to return control"]);
      });
    });

    it("should not wait in line after a take that fails to open", async () => {
      let fails = true;
      const configs: framer.WriterConfig[] = [];
      const { controller, handle, a } = await setupPair(async (client, config) => {
        configs.push(config);
        if (fails) throw new Error("no writer");
        return await client.openWriter(config);
      });
      controller.takeChannels({ channels: [a.key], absolute: true });
      await expect.poll(() => statusesOf(handle), POLL).toHaveLength(1);
      fails = false;
      controller.acquire();
      await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
      expect(configs[1]).toMatchObject({ authorities: [0, 0] });
    });

    it("should take a free channel it returned before it commands it", async () => {
      const { controller, a, b, command, authorityOn } = await setupPair();
      controller.setState((p) => ({ ...p, authority: 5 }));
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(() => authorityOn(b), POLL).toEqual(0);
      command.set(3);
      await expect.poll(() => authorityOn(b), POLL).toEqual(5);
      await expect
        .poll(async () => Array.from(await client.read(TimeRange.MAX, b.key)), POLL)
        .toEqual([3]);
    });
  });

  it("should propagate a write error that is not retryable", async () => {
    const ch = await createStored();
    const { openWriter, openCount, writeCount } = interceptWrites(
      () => new ValidationError("bad frame"),
    );
    const { controller, holder } = await setup([ch.key], openWriter);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    await expect.poll(holder, POLL).toEqual(CONTROLLER_NAME);
    await expect(controller.set({ [ch.key]: [1] })).rejects.toThrow("bad frame");
    expect(writeCount()).toEqual(1);
    expect(openCount()).toEqual(1);
  });

  // A record makes each key a string, which the writer reads as the name of another
  // channel when the schematic holds one with those digits as its name.
  it("should give the writer each channel by its key, never in a record", async () => {
    const ch = await createStored();
    const calls: [string, unknown[]][] = [];
    const openWriter: control.OpenWriter = async (client, config) => {
      const w = await client.openWriter(config);
      const write = w.write.bind(w);
      const setAuthority = w.setAuthority.bind(w);
      return Object.assign(Object.create(w) as framer.Writer, {
        write: async (...args: Parameters<typeof write>) => {
          calls.push(["write", args]);
          await write(...args);
        },
        setAuthority: async (...args: Parameters<typeof setAuthority>) => {
          calls.push(["setAuthority", args]);
          await setAuthority(...args);
        },
      });
    };
    const { controller, holder } = await setup([ch.key], openWriter);
    const command = controller.create<control.SetChannelValue>(
      control.setChannelValue({ channel: ch.key }),
    );
    assert(command != null);
    controller.acquire();
    await expect.poll(holder, POLL).toEqual(CONTROLLER_NAME);
    command.set(3);
    await expect.poll(() => calls.length, POLL).toEqual(1);
    controller.takeChannels({ channels: [ch.key], absolute: true });
    await expect.poll(() => calls.length, POLL).toEqual(2);
    expect(calls).toEqual([
      ["write", [ch.key, [3]]],
      ["setAuthority", [new Map([[ch.key, 255]])]],
    ]);
    await expect
      .poll(async () => Array.from(await client.read(TimeRange.MAX, ch.key)), POLL)
      .toEqual([3]);
  });

  it("should command and take control of a channel whose key is another one's name", async () => {
    const keyed = await createStored();
    const named = await client.channels.create({
      name: String(keyed.key),
      dataType: DataType.FLOAT32,
    });
    const { controller, holder } = await setup([keyed.key, named.key]);
    const command = controller.create<control.SetChannelValue>(
      control.setChannelValue({ channel: keyed.key }),
    );
    controller.create(control.setChannelValue({ channel: named.key }));
    assert(command != null);
    controller.setState((p) => ({ ...p, authority: 5 }));
    controller.acquire();
    await expect.poll(holder, POLL).toEqual(CONTROLLER_NAME);
    command.set(3);
    await expect
      .poll(async () => Array.from(await client.read(TimeRange.MAX, keyed.key)), POLL)
      .toEqual([3]);
    expect(Array.from(await client.read(TimeRange.MAX, named.key))).toEqual([]);
    const authorities = async () => {
      const states = await client.control.retrieve([keyed.key, named.key]);
      return states.map(({ authority }) => authority);
    };
    controller.takeChannels({ channels: [keyed.key], absolute: true });
    await expect.poll(authorities, POLL).toEqual([255, 5]);
    controller.returnChannels([keyed.key]);
    await expect.poll(authorities, POLL).toEqual([0, 5]);
  });

  it("should give up the control it holds once it is disabled", async () => {
    const ch = await createStored();
    const { controller, holder, setState } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    // The stream can report the grant before the writer open answers.
    await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
    setState({ disabled: true });
    await expect.poll(() => controller.state.status, POLL).toEqual("released");
    await expect.poll(holder, POLL).toBeNull();
  });

  it("should take control when asked explicitly while disabled", async () => {
    const ch = await createStored();
    const { controller, holder, setState } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    setState({ disabled: true });
    controller.acquire();
    await expect.poll(holder, POLL).toEqual(CONTROLLER_NAME);
    await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
  });

  it("should refuse to open a writer for a write while disabled", async () => {
    const ch = await createStored();
    const { openWriter, openCount } = interceptWrites();
    const { controller, setState } = await setup([ch.key], openWriter);
    controller.create(control.setChannelValue({ channel: ch.key }));
    await expect.poll(() => controller.state.needsControlOf, POLL).toContain(ch.key);
    setState({ disabled: true });
    await controller.set({ [ch.key]: [1] });
    expect(openCount()).toEqual(0);
    expect(controller.state.status).not.toEqual("acquired");
  });

  it("should stand down when a write's writer opens after it was disabled", async () => {
    const ch = await createStored();
    const { openWriter, finishOpen, writeCount } = gateWriter();
    const { controller, setState } = await setup([ch.key], openWriter);
    controller.create(control.setChannelValue({ channel: ch.key }));
    await expect.poll(() => controller.state.needsControlOf, POLL).toContain(ch.key);
    const write = controller.set({ [ch.key]: [1] });
    setState({ disabled: true });
    finishOpen();
    await write;
    expect(writeCount()).toEqual(0);
    expect(controller.state.status).toEqual("released");
  });

  it("should keep a writer the user asks for while a write is acquiring", async () => {
    const ch = await createStored();
    const { openWriter, finishOpen } = gateWriter();
    const { controller, setState } = await setup([ch.key], openWriter);
    controller.create(control.setChannelValue({ channel: ch.key }));
    await expect.poll(() => controller.state.needsControlOf, POLL).toContain(ch.key);
    const write = controller.set({ [ch.key]: [1] });
    setState({ disabled: true });
    controller.acquire();
    finishOpen();
    await write;
    await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
  });

  it("should keep control while it is not disabled", async () => {
    const ch = await createStored();
    const { controller, setState } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
    setState({ disabled: false });
    expect(controller.state.status).toEqual("acquired");
  });
});
