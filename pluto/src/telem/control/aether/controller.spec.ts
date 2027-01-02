// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type access,
  channel,
  framer,
  type resource,
  schematic,
  SessionEndedError,
  ValidationError,
} from "@synnaxlabs/client";
import {
  createEmptyRole,
  createSeverableProxy,
  createTestClient,
  createTestUser,
  FAST_RETRY,
  isRetrieveOf,
  newStoredChannel,
  newVirtualChannel,
  rejectRequests,
  testClientParams,
} from "@synnaxlabs/client/testutil";
import { EOF, StreamClosed, Unreachable } from "@synnaxlabs/freighter";
import {
  type breaker,
  DataType,
  id,
  TimeRange,
  TimeSpan,
  TimeStamp,
  uuid,
} from "@synnaxlabs/x";
import { assert, describe, expect, it, type Mock, onTestFinished, vi } from "vitest";
import type { z } from "zod";

import type { aether } from "@/aether/aether";
import { control } from "@/telem/control/aether";
import { createHold, openWrapped } from "@/telem/control/testutil";
import { renderAether } from "@/testutil/internal";

// Keeps no change stream, so nothing races with the answers of `statesOf`.
const client = createTestClient({ cache: false });
const hold = createHold(client);

const CONTROLLER_KEY = "controller-1";
const CONTROLLER_NAME = "Valve Controller";
const SOURCE = schematic.resourceID(uuid.create());

const createStored = async (): Promise<channel.Channel> =>
  await newStoredChannel(client, DataType.FLOAT32);

/** The control state of channels that the Core has now. The state that a client follows
 * can lag the Core, and lag another client. */
const statesOf = async (...keys: channel.Key[]) =>
  await client.control.store.retrieve(keys, { refresh: true });

const valuesOf = async (key: channel.Key): Promise<unknown[]> =>
  Array.from(await client.read(TimeRange.MAX, key));

/** The text of a status of the controller. */
const text = (message: string, description: unknown) => ({
  name: CONTROLLER_NAME,
  message,
  description,
});

const commandOn = (
  controller: control.Controller,
  channel: channel.Key,
  units?: string,
): control.SetChannelValue => {
  const command = controller.create<control.SetChannelValue>(
    control.setChannelValue({ channel, units }),
  );
  assert(command != null);
  return command;
};

/** Mounts a controller, with no Core when props is null. With a Core, it waits for the
 * change stream of the client. */
const setup = async (
  channels: channel.Key[],
  openWriter?: control.OpenWriter,
  props: Partial<ReturnType<typeof testClientParams>> | null = {},
  startWait?: control.StartWait,
  retry?: breaker.Config,
) => {
  const handle = renderAether(control.Colors, {
    state: {},
    synnax: { props: props == null ? null : { ...testClientParams(), ...props } },
    registry: {
      [control.Controller.TYPE]: class extends control.Controller {
        constructor(props: aether.ComponentConstructorProps) {
          super(props, openWriter, startWait, retry);
        }
      },
    },
    children: {
      [CONTROLLER_KEY]: {
        type: control.Controller.TYPE,
        state: control.controllerStateZ.parse({ name: CONTROLLER_NAME }),
      },
    },
  });
  const controller = handle.child<control.Controller>(CONTROLLER_KEY);
  if (props != null) {
    const { client: mounted } = controller;
    assert(mounted != null);
    // With the cache enabled, connect() resolves only once the change stream is
    // live, so no transfer published after this point is missed.
    await mounted.connect();
    if (channels.length > 0) await mounted.control.retrieve(channels);
  }
  return {
    controller,
    handle,
    status: () => controller.state.status,
    statuses: () =>
      handle.providers.status?.state.statuses.map(({ name, message, description }) => ({
        name,
        message,
        description,
      })) ?? [],
    /** The name of the one writer that holds every channel, or null. */
    holder: async (): Promise<string | null> => {
      const states = await statesOf(...channels);
      const names = new Set(states.map(({ subject }) => subject.name));
      if (states.length < channels.length || names.size !== 1) return null;
      return Array.from(names)[0];
    },
    // Merges, as the DOM Controller does, so the pushed state keeps the status the
    // controller reports back.
    setState: (next: Partial<z.input<typeof control.controllerStateZ>>): void =>
      handle.setChildState(CONTROLLER_KEY, control.Controller.TYPE, {
        ...controller.state,
        ...next,
      }),
  };
};

/** Mounts a controller with a command for a new stored channel. */
const setupCommand = async (
  openWriter?: control.OpenWriter,
  props?: Parameters<typeof setup>[2],
  startWait?: control.StartWait,
  retry?: breaker.Config,
) => {
  const ch = await createStored();
  const mounted = await setup([ch.key], openWriter, props, startWait, retry);
  const command = commandOn(mounted.controller, ch.key);
  return { ...mounted, ch, command, stored: async () => await valuesOf(ch.key) };
};

/** Mounts a controller that holds the channel of its command. */
const setupHeld = async (...args: Parameters<typeof setupCommand>) => {
  const mounted = await setupCommand(...args);
  mounted.controller.acquire();
  await expect.poll(mounted.status).toEqual("acquired");
  await expect.poll(mounted.holder).toEqual(CONTROLLER_NAME);
  return mounted;
};

/** Opens writers that count each open, write, and close. A `write` that throws fails
 * the write before it reaches the Core. */
const countWriters = (write = vi.fn(), opened: Promise<void> = Promise.resolve()) => {
  const close = vi.fn();
  const openWriter = vi.fn<control.OpenWriter>(async (client, config) => {
    await opened;
    return await openWrapped(client, config, (w) => ({
      write: async (...args: Parameters<typeof w.write>) => {
        write();
        await w.write(...args);
      },
      close: async () => {
        close();
        await w.close();
      },
    }));
  });
  return { openWriter, write, close };
};

/** Counts writers whose opens wait for `finishOpen`. */
const gateWriters = () => {
  const { promise, resolve } = Promise.withResolvers<void>();
  return { ...countWriters(vi.fn(), promise), finishOpen: () => resolve() };
};

/** Opens writers whose ends the spec reports in place of the Core. */
const captureEnds = (override: () => object = () => ({})) => {
  const ends: ((err: Error) => void)[] = [];
  const openWriter = vi.fn<control.OpenWriter>(
    async (client, config) =>
      await openWrapped(client, config, () => ({
        onEnd: (handler: (err: Error) => void) => {
          ends.push(handler);
          return () => {};
        },
        ...override(),
      })),
  );
  return { ends, openWriter };
};

/** Opens writers that close on the Core, then throw the created error from `close`. */
const failClose =
  (createError: () => Error): control.OpenWriter =>
  async (client, config) =>
    await openWrapped(client, config, (w) => ({
      close: async () => {
        await w.close();
        throw createError();
      },
    }));

/** Opens writers as `failClose` does. The first one also loses its connection when it
 * writes. */
const loseFirst = (createError: () => Error): Mock<control.OpenWriter> => {
  const openWriter: Mock<control.OpenWriter> = vi.fn(async (client, config) => {
    const lost = openWriter.mock.calls.length === 1;
    return await openWrapped(client, config, (w) => ({
      write: async (...args: Parameters<typeof w.write>) => {
        if (lost) throw new StreamClosed();
        await w.write(...args);
      },
      close: async () => {
        await w.close();
        throw createError();
      },
    }));
  });
  return openWriter;
};

/** Gives the first writer no time for the samples, so the Core refuses each write of it
 * to a stored channel. */
const refuseFirst = (): Mock<control.OpenWriter> => {
  const openWriter: Mock<control.OpenWriter> = vi.fn(
    async (client, config) =>
      await client.openWriter(
        openWriter.mock.calls.length > 1
          ? config
          : {
              ...framer.writerConfigZ.parse(config),
              arrivalTimed: false,
              timeGroups: undefined,
            },
      ),
  );
  return openWriter;
};

// Each case creates channels, connects a client, and takes control, so the default
// budget is too small.
describe("control/aether/Controller", { timeout: 30_000 }, () => {
  it.each([
    ["no Core is connected", null, "No Core is connected."],
    ["there are no channels to control", {}, "No symbols control any channels."],
  ])("should warn and stay released when %s", async (_, props, description) => {
    const { controller, status, statuses } = await setup([], undefined, props);
    controller.acquire();
    await expect
      .poll(statuses)
      .toContainEqual(text("Failed to acquire control", description));
    expect(status()).toBeUndefined();
  });

  it("should name its source and learn the key of its subject", async () => {
    const { controller, setState, ch, status } = await setupCommand();
    setState({ source: SOURCE });
    controller.acquire();
    await expect.poll(status).toEqual("acquired");
    const [state] = await statesOf(ch.key);
    expect(state.subject).toMatchObject({ name: CONTROLLER_NAME, source: SOURCE });
    // Without the source, only the key can tell that the subject is its own.
    expect(controller.holds({ ...state.subject, source: undefined })).toBe(true);
  });

  // The control state can report the release after the writer closed.
  it("should know the subject of its last writer until it opens another", async () => {
    const { controller, ch, status } = await setupHeld();
    const [{ subject }] = await statesOf(ch.key);
    controller.release();
    await expect.poll(status).toEqual("released");
    expect(controller.holds(subject)).toBe(true);
    controller.acquire();
    await expect.poll(status).toEqual("acquired");
    expect(controller.holds(subject)).toBe(false);
  });

  it("should open a single writer when acquire is called twice", async () => {
    const { openWriter } = countWriters();
    const { controller, holder } = await setupCommand(openWriter);
    controller.acquire();
    controller.acquire();
    await expect.poll(holder).toEqual(CONTROLLER_NAME);
    expect(openWriter).toHaveBeenCalledOnce();
  });

  it.each([
    ["stored", true, false],
    ["virtual", false, true],
    ["stored and virtual", true, true],
  ])(
    "should open with a time group for each stored channel of a %s list",
    async (_, stored, virtual) => {
      const data = stored ? [await createStored(), await createStored()] : [];
      const channels = [...data];
      if (virtual) channels.push(await newVirtualChannel(client));
      const configs: framer.WriterConfig[] = [];
      const { controller } = await setup([], async (_client, config) => {
        configs.push(config);
        throw new Error("no writer");
      });
      channels.forEach(({ key }) => commandOn(controller, key));
      controller.acquire();
      await expect.poll(() => configs).toHaveLength(1);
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
    const { controller, holder, status, statuses } = await setupHeld();
    controller.release();
    await expect.poll(status).toEqual("released");
    await expect.poll(holder).toBeNull();
    expect(statuses()).toEqual([]);
  });

  it("should close a writer that finishes opening after a release", async () => {
    const { openWriter, finishOpen, close } = gateWriters();
    const { controller, status } = await setupCommand(openWriter);
    controller.acquire();
    controller.release();
    finishOpen();
    await expect.poll(() => close).toHaveBeenCalledOnce();
    await expect.poll(status).toEqual("released");
  });

  it.each([
    [
      "no status when the session of the writer ended",
      () => new SessionEndedError("ended"),
      [],
    ],
    [
      "no status when the connection dropped, as in a Core restart",
      () => new StreamClosed(),
      [],
    ],
    [
      "no status when the connection stalled",
      () => new Unreachable({ message: "close failed" }),
      [],
    ],
    [
      "an error when the writer does not close",
      () => new Error("close failed"),
      [text("Failed to release control", "Close failed")],
    ],
  ])("should release with %s", async (_, createError, expected) => {
    const { controller, status, statuses } = await setupHeld(failClose(createError));
    controller.release();
    await expect.poll(status).toEqual("released");
    await expect.poll(statuses).toEqual(expected);
  });

  it("should release the control it holds when it is deleted", async () => {
    const { handle, holder } = await setupHeld();
    handle.deleteChild(CONTROLLER_KEY);
    await expect.poll(holder).toBeNull();
  });

  it("should send the commands given just before it is deleted", async () => {
    const { command, holder, handle, stored } = await setupHeld();
    command.set(1);
    command.set(0);
    command.cleanup();
    handle.deleteChild(CONTROLLER_KEY);
    await expect.poll(holder).toBeNull();
    expect(await stored()).toEqual([1, 0]);
  });

  it("should not keep control when released before a command opens its writer", async () => {
    const { openWriter, finishOpen, write, close } = gateWriters();
    const { controller, command, ch, holder, status } = await setupCommand(openWriter);
    await expect.poll(() => controller.state.needsControlOf).toContain(ch.key);
    command.set(1);
    controller.release();
    finishOpen();
    await expect.poll(() => close).toHaveBeenCalledOnce();
    await expect.poll(status).toEqual("released");
    expect(write).toHaveBeenCalledOnce();
    await expect.poll(holder).toBeNull();
  });

  // A button whose channel changes during a hold releases the channel it gave up.
  it("should send a command given after its sink is cleaned up", async () => {
    const { command, stored } = await setupHeld();
    command.cleanup();
    command.set(0);
    await expect.poll(stored).toEqual([0]);
  });

  it("should look up the channels of sinks that mount together once", async () => {
    const channels = await Promise.all(Array.from({ length: 3 }, createStored));
    const keys = channels.map(({ key }) => key);
    const { controller } = await setup(keys);
    assert(controller.client != null);
    const retrieve = vi.spyOn(controller.client.channels, "retrieve");
    for (let i = 0; i < 30; i++) commandOn(controller, keys[i % 3]);
    await expect.poll(() => controller.state.needsControlOf).toEqual(keys);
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
    commandOn(controller, a.key);
    await expect.poll(() => spy.mock.calls.length).toEqual(1);
    commandOn(controller, b.key);
    const both = [a.key, b.key];
    await expect.poll(() => controller.state.needsControlOf).toEqual(both);
    answer.resolve();
    await expect.poll(() => answered.mock.calls.length).toEqual(1);
    await client.channels.retrieve(both);
    expect(controller.state.needsControlOf).toEqual(both);
  });

  it("should need control of each channel once, while a sink writes it", async () => {
    const [a, b] = [await createStored(), await createStored()];
    const { controller } = await setup([a.key, b.key]);
    const needs = () => controller.state.needsControlOf.toSorted((x, y) => x - y);
    const sinks = [a, a, b].map(({ key }) => commandOn(controller, key));
    await expect.poll(needs).toEqual([a.key, b.key].toSorted((x, y) => x - y));
    sinks[2].cleanup();
    await expect.poll(needs).toEqual([a.key]);
    sinks[0].cleanup();
    sinks[1].cleanup();
    await expect.poll(needs).toEqual([]);
  });

  describe("when the channel lookup fails", () => {
    const LOOKUP_FAILED = text(
      "Failed to retrieve the channels to control",
      "Core unreachable",
    );

    /**
     * Mounts a controller whose client fails every channel lookup, and adds a sink for
     * each of `count` channels, one lookup at a time. `lookups` counts the failed
     * lookups of the channels. The client also looks up the channels that it caches,
     * when its change stream goes live or misses changes.
     */
    const setupUnreachable = async (count: number) => {
      const channels = await Promise.all(Array.from({ length: count }, createStored));
      const keys = channels.map(({ key }) => key);
      const mounted = await setup([]);
      const { controller, statuses } = mounted;
      assert(controller.client != null);
      const send = rejectRequests(
        controller.client,
        (target) => target === "/channel/retrieve",
        new Error("Core unreachable"),
      );
      const lookups = (): number =>
        send.mock.calls.filter(([target, req]) => isRetrieveOf(target, req, keys))
          .length;
      const sinks: control.SetChannelValue[] = [];
      for (const key of keys) {
        sinks.push(commandOn(controller, key));
        await expect.poll(lookups).toEqual(sinks.length);
      }
      const failures = () =>
        statuses().filter(({ message }) => message === LOOKUP_FAILED.message);
      return { ...mounted, lookups, failures, last: sinks[count - 1] };
    };

    it("should report the error when a sink is added", async () => {
      const { controller, statuses } = await setupUnreachable(1);
      await expect.poll(statuses).toContainEqual(LOOKUP_FAILED);
      expect(controller.state.needsControlOf).toEqual([]);
    });

    it("should keep one status when the lookups fail again", async () => {
      const { last, lookups, failures } = await setupUnreachable(2);
      last.cleanup();
      await expect.poll(lookups).toEqual(3);
      await expect.poll(failures).toHaveLength(1);
    });

    it("should not report a lookup that fails after the controller is deleted", async () => {
      const { last, lookups, failures, handle } = await setupUnreachable(2);
      // The operator dismisses the status, then closes the schematic, which removes its
      // symbols before the controller.
      handle.providers.status?.setState((p) => ({ ...p, statuses: [] }));
      last.cleanup();
      handle.deleteChild(CONTROLLER_KEY);
      await expect.poll(lookups).toEqual(3);
      await expect.poll(failures).toHaveLength(0);
    });
  });

  it("should control the other channels when a sink's channel was deleted", async () => {
    const deleted = await createStored();
    await client.channels.delete(deleted.key);
    const { controller, ch, holder, statuses, stored } = await setupCommand();
    commandOn(controller, deleted.key);
    controller.acquire();
    await expect.poll(holder).toEqual(CONTROLLER_NAME);
    expect(controller.state.needsControlOf).toEqual([ch.key]);
    expect(statuses()).toContainEqual(
      text(
        "Skipped deleted channels",
        [
          "Some symbols use channels that no longer exist.",
          `Found no channel where key = ${deleted.key}`,
        ].join("\n"),
      ),
    );
    await expect(controller.set({ [deleted.key]: [1] })).rejects.toThrow();
    await controller.set({ [ch.key]: [1] });
    await expect.poll(stored).toEqual([1]);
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
    commandOn(controller, ch.key);
    controller.acquire();
    await expect.poll(holder).toEqual(CONTROLLER_NAME);
    await controller.set({ [ch.key]: [2] });
    await expect.poll(async () => await valuesOf(ch.key)).toEqual([1, 2]);
    const [first, second] = Array.from(
      (await client.read(TimeRange.MAX, [ch.key])).time(ch.key),
      (t) => BigInt(t as bigint),
    );
    expect(second).toBeGreaterThan(first);
  });

  it("should reopen the writer and replay the write on a closed stream", async () => {
    const { openWriter, write } = countWriters(
      vi.fn().mockImplementationOnce(() => {
        throw new StreamClosed();
      }),
    );
    const { controller, ch } = await setupHeld(openWriter);
    await controller.set({ [ch.key]: [1] });
    expect(write).toHaveBeenCalledTimes(2);
    expect(openWriter).toHaveBeenCalledTimes(2);
  });

  describe("when a command waits to be sent", () => {
    /** A clock that moves only when the spec advances it. */
    const manualWait = () => {
      let now = TimeSpan.ZERO;
      const startWait: control.StartWait = () => {
        const start = now;
        return () => now.sub(start);
      };
      const advance = (by: TimeSpan): void => {
        now = now.add(by);
      };
      return { startWait, advance };
    };

    /** Mounts a controller whose first write takes wait, and then ends its writer. */
    const setupLost = async (
      wait: TimeSpan,
      createError: () => Error = () => new StreamClosed(),
    ) => {
      const { startWait, advance } = manualWait();
      const { openWriter, write } = countWriters(
        vi.fn().mockImplementationOnce(() => {
          advance(wait);
          throw createError();
        }),
      );
      const mounted = await setupHeld(openWriter, undefined, startWait);
      return { ...mounted, openWriter, write };
    };

    it("should drop a command that waited more than 5 seconds", async () => {
      const { ch, command, statuses, stored, write } = await setupLost(
        TimeSpan.milliseconds(5001),
      );
      command.set(1);
      await expect
        .poll(statuses)
        .toEqual([text("Command not sent", expect.stringContaining(ch.name))]);
      expect(write).toHaveBeenCalledOnce();
      command.set(2);
      await expect.poll(stored).toEqual([2]);
    });

    it("should drop an old command that the Core ended the writer of", async () => {
      const { ch, command, openWriter, statuses, stored, write } = await setupLost(
        TimeSpan.milliseconds(5001),
        () => new framer.WriterClosedError(),
      );
      command.set(1);
      await expect
        .poll(statuses)
        .toEqual([text("Command not sent", expect.stringContaining(ch.name))]);
      expect(openWriter).toHaveBeenCalledTimes(2);
      expect(write).toHaveBeenCalledOnce();
      command.set(2);
      await expect.poll(stored).toEqual([2]);
    });

    it("should name a dropped command by its key when the link drops again", async () => {
      const { ch, command, controller, openWriter, statuses } = await setupLost(
        TimeSpan.seconds(6),
      );
      const { client: mounted } = controller;
      assert(mounted != null);
      const open = openWriter.getMockImplementation();
      assert(open != null);
      openWriter.mockImplementation(async (...args) => {
        const writer = await open(...args);
        vi.spyOn(mounted.channels, "retrieve").mockRejectedValue(new Unreachable());
        return writer;
      });
      command.set(1);
      await expect
        .poll(statuses)
        .toEqual([
          text("Command not sent", expect.stringContaining(ch.key.toString())),
        ]);
      expect(openWriter).toHaveBeenCalledTimes(2);
    });

    it("should send a command that waited 5 seconds", async () => {
      const { command, statuses, stored } = await setupLost(TimeSpan.seconds(5));
      command.set(1);
      await expect.poll(stored).toEqual([1]);
      expect(statuses()).toEqual([]);
    });

    it("should send the end of a hold however long it waited", async () => {
      const { command, statuses, stored } = await setupLost(TimeSpan.minutes(1));
      command.endHold(0);
      await expect.poll(stored).toEqual([0]);
      expect(statuses()).toEqual([]);
    });

    it("should drop a command whose writer took too long to open", async () => {
      const { startWait, advance } = manualWait();
      const { openWriter, finishOpen, write } = gateWriters();
      const { command, statuses } = await setupCommand(
        openWriter,
        undefined,
        startWait,
      );
      command.set(1);
      await expect.poll(() => openWriter).toHaveBeenCalledOnce();
      advance(TimeSpan.seconds(6));
      finishOpen();
      await expect
        .poll(statuses)
        .toEqual([text("Command not sent", expect.any(String))]);
      expect(write).not.toHaveBeenCalled();
    });

    describe("by the real clocks", () => {
      /** Mounts a controller that loses its stream when the clocks move. */
      const setupMoved = async (wall: TimeSpan, monotonic: TimeSpan) => {
        const wallNow = TimeStamp.now.bind(TimeStamp);
        const monotonicNow = performance.now.bind(performance);
        const { openWriter } = countWriters(
          vi.fn().mockImplementationOnce(() => {
            const spies = [
              vi.spyOn(TimeStamp, "now").mockImplementation(() => wallNow().add(wall)),
              vi
                .spyOn(performance, "now")
                .mockImplementation(() => monotonicNow() + monotonic.milliseconds),
            ];
            onTestFinished(() => spies.forEach((spy) => spy.mockRestore()));
            throw new StreamClosed();
          }),
        );
        return await setupHeld(openWriter);
      };

      it.each([
        ["only the wall clock moves", TimeSpan.minutes(1), TimeSpan.ZERO],
        ["the wall clock is set back", TimeSpan.hours(-1), TimeSpan.seconds(6)],
      ])("should drop an old command when %s", async (_, wall, monotonic) => {
        const { command, statuses, stored } = await setupMoved(wall, monotonic);
        command.set(1);
        await expect
          .poll(statuses)
          .toEqual([text("Command not sent", expect.any(String))]);
        expect(await stored()).toEqual([]);
      });

      it("should send a new command when the wall clock is set back", async () => {
        const { command, statuses, stored } = await setupMoved(
          TimeSpan.hours(-1),
          TimeSpan.ZERO,
        );
        command.set(1);
        await expect.poll(stored).toEqual([1]);
        expect(statuses()).toEqual([]);
      });
    });

    describe("while it looks up the unit of its channel", () => {
      /** Mounts a command in bar on a psi channel. Its next lookup takes 6 seconds. */
      const setupSlowLookup = async () => {
        const { startWait, advance } = manualWait();
        const ch = await client.channels.create({
          name: id.create(),
          dataType: DataType.FLOAT64,
          unit: "psi",
        });
        const { openWriter, write } = countWriters();
        const mounted = await setup([ch.key], openWriter, undefined, startWait);
        const command = commandOn(mounted.controller, ch.key, "bar");
        mounted.controller.acquire();
        await expect.poll(mounted.status).toEqual("acquired");
        const { client: mountedClient } = mounted.controller;
        assert(mountedClient != null);
        const { channels } = mountedClient;
        const retrieve = channels.retrieve.bind(channels);
        vi.spyOn(channels, "retrieve").mockImplementationOnce(async (...args) => {
          advance(TimeSpan.seconds(6));
          return await retrieve(...args);
        });
        return { ...mounted, ch, command, write };
      };

      it("should drop a command", async () => {
        const { ch, command, statuses, write } = await setupSlowLookup();
        command.set(1);
        await expect
          .poll(statuses)
          .toEqual([text("Command not sent", expect.stringContaining(ch.name))]);
        expect(write).not.toHaveBeenCalled();
      });

      it("should send the end of a hold in the unit of the channel", async () => {
        const { ch, command, statuses } = await setupSlowLookup();
        command.endHold(1);
        await expect
          .poll(async () => (await valuesOf(ch.key)).map(Number))
          .toEqual([expect.closeTo(14.503774, 5)]);
        expect(statuses()).toEqual([]);
      });
    });
  });

  describe("when no writer takes the end of a hold", () => {
    const waiting = (ch: channel.Channel) =>
      text(
        "Off command not sent",
        expect.stringContaining(`${ch.name} waits for the Core`),
      );

    /** Holds a button at 1, on a link that the spec drops and brings back. */
    const setupHold = async () => {
      let down = false;
      const openWriter = vi.fn<control.OpenWriter>(async (client, config) => {
        if (down) throw new Unreachable();
        return await openWrapped(client, config, (w) => ({
          write: async (...args: Parameters<typeof w.write>) => {
            if (down) throw new StreamClosed();
            await w.write(...args);
          },
        }));
      });
      const mounted = await setupHeld(openWriter, undefined, undefined, {
        baseInterval: TimeSpan.milliseconds(1),
        scale: 1,
      });
      mounted.command.set(1);
      await expect.poll(mounted.stored).toEqual([1]);
      return {
        ...mounted,
        openWriter,
        setDown: (next: boolean) => {
          down = next;
        },
      };
    };

    it("should send it once when the link is back after more than two tries", async () => {
      const { ch, command, openWriter, setDown, statuses, stored } = await setupHold();
      setDown(true);
      command.endHold(0);
      await expect.poll(statuses).toContainEqual(waiting(ch));
      await expect.poll(() => openWriter.mock.calls.length).toBeGreaterThan(4);
      setDown(false);
      await expect.poll(stored).toEqual([1, 0]);
      await expect
        .poll(statuses)
        .toContainEqual(text("Off command sent", expect.stringContaining(ch.name)));
      expect(statuses().map(({ message }) => message)).not.toContain(
        "Off command not sent",
      );
      command.set(2);
      await expect.poll(stored).toEqual([1, 0, 2]);
    });

    it("should send only the newer command to the channel", async () => {
      const { ch, command, setDown, statuses, stored } = await setupHold();
      setDown(true);
      command.endHold(0);
      await expect.poll(statuses).toContainEqual(waiting(ch));
      setDown(false);
      command.set(2);
      await expect
        .poll(statuses)
        .toContainEqual(text("Off command replaced", expect.stringContaining(ch.name)));
      await expect.poll(stored).toEqual([1, 2]);
      command.set(3);
      await expect.poll(stored).toEqual([1, 2, 3]);
    });

    it("should keep only the newest end of a hold", async () => {
      const { ch, command, setDown, statuses, stored } = await setupHold();
      setDown(true);
      command.endHold(0);
      await expect.poll(statuses).toContainEqual(waiting(ch));
      command.endHold(0);
      setDown(false);
      await expect.poll(stored).toEqual([1, 0]);
      command.set(2);
      await expect.poll(stored).toEqual([1, 0, 2]);
    });

    it.each<[string, (c: control.Controller, key: channel.Key) => void]>([
      ["all control", (c) => c.release()],
      ["its channel", (c, key) => c.returnChannels([key])],
    ])("should not send it after a release of %s", async (_, release) => {
      const { ch, command, controller, setDown, status, statuses, stored } =
        await setupHold();
      setDown(true);
      command.endHold(0);
      await expect.poll(statuses).toContainEqual(waiting(ch));
      release(controller, ch.key);
      setDown(false);
      await expect
        .poll(statuses)
        .toContainEqual(
          text("Off command not sent", expect.stringContaining("Control was returned")),
        );
      // The requests go in order, so this one ends after the release.
      controller.acquire();
      await expect.poll(status).toEqual("acquired");
      command.set(2);
      await expect.poll(stored).toEqual([1, 2]);
    });

    it("should stop when the Core refuses the writer", async () => {
      const { ch, command, openWriter, setDown, statuses, stored } = await setupHold();
      setDown(true);
      command.endHold(0);
      await expect.poll(statuses).toContainEqual(waiting(ch));
      openWriter.mockRejectedValueOnce(new ValidationError("refused"));
      await expect
        .poll(statuses)
        .toContainEqual(text("Off command not sent", "Refused"));
      const calls = openWriter.mock.calls.length;
      setDown(false);
      command.set(2);
      await expect.poll(stored).toEqual([1, 2]);
      expect(openWriter).toHaveBeenCalledTimes(calls + 1);
    });

    it("should not send it again after a newer command", async () => {
      const lost = Promise.withResolvers<void>();
      const write = vi.fn<(value: unknown) => void>();
      let first = true;
      const { command, statuses, stored } = await setupHeld(async (client, config) => {
        const dies = first;
        first = false;
        return await openWrapped(client, config, (w) => ({
          write: async (...args: Parameters<typeof w.write>) => {
            write(args[1]);
            if (!dies) return await w.write(...args);
            // The newer command finds the lost link before the end of the hold does.
            if (write.mock.calls.length === 1) await lost.promise;
            throw new StreamClosed();
          },
        }));
      });
      command.endHold(0);
      await expect.poll(() => write).toHaveBeenCalledOnce();
      command.set(2);
      await expect.poll(stored).toEqual([2]);
      lost.resolve();
      command.set(3);
      await expect.poll(stored).toEqual([2, 3]);
      expect(statuses()).toEqual([]);
    });

    it("should fail when another writer takes control before its resend", async () => {
      const openWriter = loseFirst(() => new StreamClosed());
      const { controller, ch, statuses, stored } = await setupHeld(openWriter);
      await hold(ch.key, { authorities: 0 });
      await expect(controller.command(ch.key, [0], { anyAge: true })).rejects.toThrow(
        "Control was lost",
      );
      expect(openWriter).toHaveBeenCalledTimes(2);
      expect(statuses()).toEqual([]);
      expect(await stored()).toEqual([]);
    });

    it("should say that it was not sent when another took control meanwhile", async () => {
      const { ch, command, setDown, statuses, stored } = await setupHold();
      setDown(true);
      command.endHold(0);
      await expect.poll(statuses).toContainEqual(waiting(ch));
      await hold(ch.key, { authorities: 0 });
      setDown(false);
      await expect
        .poll(statuses)
        .toContainEqual(
          text("Off command not sent", expect.stringContaining("Control was lost")),
        );
      expect(await stored()).toEqual([1]);
    });

    it("should send it again when the writer ends before the Core confirms it", async () => {
      const died = Promise.withResolvers<void>();
      const write = vi.fn<(value: unknown) => void>();
      let frozen = false;
      const openWriter = vi.fn<control.OpenWriter>(async (client, config) => {
        const first = openWriter.mock.calls.length === 1;
        return await openWrapped(client, config, (w) => ({
          // A frozen link takes the frame, and the Core never gets it.
          write: async (...args: Parameters<typeof w.write>) => {
            write(args[1]);
            if (!first || !frozen) await w.write(...args);
          },
          commitResult: async () => {
            if (!first || !frozen) return await w.commitResult();
            await died.promise;
            throw new StreamClosed();
          },
        }));
      });
      const { command, stored } = await setupHeld(openWriter, undefined, undefined, {
        baseInterval: TimeSpan.milliseconds(1),
      });
      command.set(1);
      await expect.poll(stored).toEqual([1]);
      frozen = true;
      command.endHold(0);
      await expect.poll(() => write).toHaveBeenLastCalledWith([0]);
      frozen = false;
      died.resolve();
      await expect.poll(stored).toEqual([1, 0]);
    });

    it("should not hold back a newer command while the Core confirms it", async () => {
      const answer = Promise.withResolvers<void>();
      const openWriter: control.OpenWriter = async (client, config) =>
        await openWrapped(client, config, (w) => ({
          commitResult: async () => {
            const res = w.commitResult();
            await answer.promise;
            return await res;
          },
        }));
      const { command, statuses, stored } = await setupHeld(openWriter);
      command.set(1);
      command.endHold(0);
      command.set(2);
      await expect.poll(stored).toEqual([1, 0, 2]);
      answer.resolve();
      expect(statuses()).toEqual([]);
    });

    it("should not fail for a write to another channel that the Core refused", async () => {
      const [ch, other] = await Promise.all([createStored(), createStored()]);
      const { controller, status } = await setup([ch.key, other.key]);
      commandOn(controller, ch.key);
      commandOn(controller, other.key);
      await expect.poll(() => controller.state.needsControlOf).toHaveLength(2);
      controller.acquire();
      await expect.poll(status).toEqual("acquired");
      await hold(other.key, { authorities: 255 });
      await controller.command(other.key, [1]);
      await controller.command(ch.key, [0], { anyAge: true });
      expect(await valuesOf(ch.key)).toEqual([0]);
      expect(await valuesOf(other.key)).toEqual([]);
    });

    it("should fail when another has control of its channel", async () => {
      const { controller, ch, statuses, stored } = await setupHeld();
      await controller.command(ch.key, [1]);
      await hold(ch.key, { authorities: 255 });
      await expect(controller.command(ch.key, [0], { anyAge: true })).rejects.toThrow(
        "Control was lost",
      );
      expect(await stored()).toEqual([1]);
      expect(statuses()).toEqual([]);
    });

    it("should end its wait when the controller is disabled", async () => {
      const { ch, command, setDown, setState, statuses } = await setupHold();
      setDown(true);
      command.endHold(0);
      await expect.poll(statuses).toContainEqual(waiting(ch));
      setState({ disabled: true });
      await expect
        .poll(statuses)
        .toContainEqual(
          text("Off command not sent", expect.stringContaining("Control was returned")),
        );
    });

    it("should still show why a command to another channel fails", async () => {
      const { ch, command, controller, openWriter, setDown, statuses } =
        await setupHold();
      const other = commandOn(controller, (await createStored()).key);
      const failures = () =>
        statuses().filter(({ message }) => message === "Failed to acquire control")
          .length;
      setDown(true);
      command.endHold(0);
      await expect.poll(statuses).toContainEqual(waiting(ch));
      const before = failures();
      const open = Promise.withResolvers<void>();
      const calls = openWriter.mock.calls.length;
      openWriter.mockImplementation(async () => {
        await open.promise;
        throw new Unreachable();
      });
      // The command joins a try of the release that is under way.
      await expect.poll(() => openWriter.mock.calls.length).toBeGreaterThan(calls);
      other.set(1);
      // A round trip to the Core gives the command the time to join.
      await statesOf(ch.key);
      open.resolve();
      await expect.poll(failures).toBeGreaterThan(before);
    });

    it("should say why when its value cannot be sent on the new writer", async () => {
      const ch = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT64,
        unit: "psi",
      });
      const { openWriter } = countWriters();
      openWriter.mockRejectedValueOnce(new Unreachable());
      const { controller, statuses } = await setup(
        [ch.key],
        openWriter,
        undefined,
        undefined,
        { baseInterval: TimeSpan.milliseconds(1) },
      );
      commandOn(controller, ch.key, "V").endHold(0);
      await expect
        .poll(statuses)
        .toContainEqual(
          text("Off command not sent", expect.stringContaining("does not convert")),
        );
      expect(statuses()).not.toContainEqual(waiting(ch));
      expect(openWriter).toHaveBeenCalledTimes(2);
    });

    it("should send it at once when the client connects again", async () => {
      const proxy = await createSeverableProxy();
      try {
        const { ch, command, controller, status, statuses, stored } = await setupHeld(
          undefined,
          { host: "127.0.0.1", port: proxy.port, retry: FAST_RETRY },
          undefined,
          // Only the connection can end the wait.
          { baseInterval: TimeSpan.hours(1) },
        );
        command.set(1);
        await expect.poll(stored).toEqual([1]);
        await proxy.sever();
        await expect.poll(status).toEqual("failed");
        await expect
          .poll(() => controller.client?.connection.status.variant)
          .not.toEqual("success");
        command.endHold(0);
        await expect.poll(statuses).toContainEqual(waiting(ch));
        await proxy.restore();
        await expect.poll(stored).toEqual([1, 0]);
      } finally {
        await proxy.close();
      }
    });
  });

  it("should replay the write when the lost writer also fails to close", async () => {
    const openWriter = loseFirst(() => new StreamClosed());
    const { controller, ch, stored } = await setupHeld(openWriter);
    await controller.set({ [ch.key]: [1] });
    expect(openWriter).toHaveBeenCalledTimes(2);
    await expect.poll(stored).toEqual([1]);
  });

  it.each(["command", "set"] as const)(
    "should fail a %s when another writer takes control before its resend",
    async (method) => {
      const openWriter = loseFirst(() => new StreamClosed());
      const { controller, ch, stored } = await setupHeld(openWriter);
      await hold(ch.key, { authorities: 0 });
      await expect(controller[method](ch.key, [1])).rejects.toThrow("Control was lost");
      expect(await stored()).toEqual([]);
    },
  );

  it("should change an authority on a new writer that drops another write", async () => {
    const openWriter: Mock<control.OpenWriter> = vi.fn(async (client, config) => {
      const lost = openWriter.mock.calls.length === 1;
      return await openWrapped(client, config, (w) => ({
        setAuthority: async (...args: Parameters<typeof w.setAuthority>) => {
          if (lost) throw new StreamClosed();
          await w.write(ch.key, [1]);
          await w.setAuthority(...args);
        },
      }));
    });
    const { controller, ch } = await setupHeld(openWriter);
    await hold(ch.key, { authorities: 0 });
    await controller.setAuthority([ch.key], 0);
    expect(openWriter).toHaveBeenCalledTimes(2);
  });

  it("should propagate another error from the close of a lost writer", async () => {
    const openWriter = loseFirst(() => new Error("close failed"));
    const { controller, ch } = await setupHeld(openWriter);
    await expect(controller.set({ [ch.key]: [1] })).rejects.toThrow("close failed");
    expect(openWriter).toHaveBeenCalledOnce();
  });

  it("should propagate a write error that is not retryable", async () => {
    const { openWriter, write } = countWriters(
      vi.fn(() => {
        throw new ValidationError("bad frame");
      }),
    );
    const { controller, ch } = await setupHeld(openWriter);
    await expect(controller.set({ [ch.key]: [1] })).rejects.toThrow("bad frame");
    expect(write).toHaveBeenCalledOnce();
    expect(openWriter).toHaveBeenCalledOnce();
  });

  describe("when the Core ends the stream of the writer during a command", () => {
    const ENDS: [string, () => Error][] = [
      ["no call waits", () => new framer.WriterClosedError()],
      ["another call waits", () => new EOF()],
    ];

    it.each(ENDS)("should send the command again when %s", async (_, createError) => {
      const openWriter: Mock<control.OpenWriter> = vi.fn(async (client, config) => {
        if (openWriter.mock.calls.length > 1) return await client.openWriter(config);
        let handleEnd: (err: Error) => void = () => {};
        return await openWrapped(client, config, (w) => ({
          onEnd: (handler: typeof handleEnd) => {
            handleEnd = handler;
            return () => {};
          },
          write: async () => {
            // Frees the control on the Core, as the end of the stream does.
            await w.close();
            const err = createError();
            handleEnd(err);
            throw err;
          },
        }));
      });
      const { command, status, statuses, stored } = await setupHeld(openWriter);
      command.set(1);
      await expect.poll(stored).toEqual([1]);
      expect(openWriter).toHaveBeenCalledTimes(2);
      expect(status()).toEqual("acquired");
      expect(statuses()).toEqual([]);
    });

    it("should open one writer for two commands", async () => {
      const { openWriter } = countWriters(
        vi
          .fn()
          .mockImplementationOnce(() => {
            throw new framer.WriterClosedError();
          })
          .mockImplementationOnce(() => {
            throw new framer.WriterClosedError();
          }),
      );
      const { command, stored } = await setupHeld(openWriter);
      command.set(1);
      command.set(2);
      await expect.poll(stored).toHaveLength(2);
      expect(openWriter).toHaveBeenCalledTimes(2);
    });
  });

  describe("a command during a release", () => {
    it("should be refused with a status, and the next one after it sent", async () => {
      const closing = Promise.withResolvers<void>();
      const close = vi.fn();
      const openWriter = vi.fn<control.OpenWriter>(
        async (client, config) =>
          await openWrapped(client, config, (w) => ({
            close: async () => {
              close();
              await w.close();
              // Only the release waits, so a command can finish its own close first.
              if (close.mock.calls.length === 1) await closing.promise;
            },
          })),
      );
      const { controller, command, ch, holder, status, statuses, stored } =
        await setupHeld(openWriter);
      controller.release();
      await expect.poll(() => close).toHaveBeenCalledOnce();
      const refused = text(
        "Failed to command channel",
        expect.stringContaining("Control was released"),
      );
      command.set(1);
      await expect.poll(statuses).toHaveLength(1);
      await expect(controller.command(ch.key, [2])).rejects.toThrow(
        "Control was released",
      );
      expect(statuses()).toEqual([{ ...refused, name: expect.any(String) }]);
      closing.resolve();
      await expect.poll(status).toEqual("released");
      await expect.poll(holder).toBeNull();
      expect(openWriter).toHaveBeenCalledOnce();
      command.set(3);
      await expect.poll(stored).toEqual([3]);
      expect(openWriter).toHaveBeenCalledTimes(2);
      expect(status()).toEqual("acquired");
    });

    it.each([
      ["its writer is closed", () => new framer.WriterClosedError()],
      ["the connection drops", () => new StreamClosed()],
    ])("should not take control back when %s", async (_, createError) => {
      const [first, second] = [
        Promise.withResolvers<void>(),
        Promise.withResolvers<void>(),
      ];
      const write = vi
        .fn()
        .mockImplementationOnce(async () => await first.promise)
        .mockImplementationOnce(async () => await second.promise);
      const openWriter = vi.fn<control.OpenWriter>(
        async (client, config) => await openWrapped(client, config, () => ({ write })),
      );
      const { controller, ch, holder, status } = await setupHeld(openWriter);
      const sent = controller.command(ch.key, [1]);
      controller.release();
      // The release now waits for the first command, and not for the second.
      await statesOf(ch.key);
      const refused = expect(controller.command(ch.key, [2])).rejects.toThrow(
        "Control was released",
      );
      await expect.poll(() => write).toHaveBeenCalledTimes(2);
      first.resolve();
      await sent;
      await expect.poll(status).toEqual("released");
      second.reject(createError());
      await refused;
      await expect.poll(holder).toBeNull();
      expect(openWriter).toHaveBeenCalledOnce();
      expect(status()).toEqual("released");
    });

    it("should not take control back when it looked up the holder first", async () => {
      const first = Promise.withResolvers<void>();
      const lookup = Promise.withResolvers<[]>();
      const write = vi.fn(async () => await first.promise);
      const openWriter = vi.fn<control.OpenWriter>(
        async (client, config) => await openWrapped(client, config, () => ({ write })),
      );
      const { controller, ch, holder, status } = await setupHeld(openWriter);
      const { client: mounted } = controller;
      assert(mounted != null);
      const sent = controller.command(ch.key, [1]);
      controller.release();
      // The release now waits for the first command, and not for the second.
      await statesOf(ch.key);
      // The writer holds the channel with less authority than the controller wants.
      controller.setState((p) => ({ ...p, authority: 5 }));
      vi.spyOn(controller, "authorityOf").mockReturnValueOnce(0);
      const retrieve = vi
        .spyOn(mounted.control, "retrieve")
        .mockReturnValueOnce(lookup.promise);
      const refused = expect(controller.command(ch.key, [2])).rejects.toThrow(
        "Control was released",
      );
      await expect.poll(() => retrieve).toHaveBeenCalledOnce();
      first.resolve();
      await sent;
      await expect.poll(status).toEqual("released");
      lookup.resolve([]);
      await refused;
      await expect.poll(holder).toBeNull();
      expect(openWriter).toHaveBeenCalledOnce();
    });
  });

  describe("when the writer ends with no release", () => {
    it("should report a refused write once and act on the next command", async () => {
      const openWriter = refuseFirst();
      const { command, status, statuses, stored } = await setupHeld(openWriter);
      command.set(1);
      await expect.poll(status).toEqual("failed");
      const reported = [
        text("Lost control", expect.stringContaining("has no time in the write")),
      ];
      expect(statuses()).toEqual(reported);
      expect(openWriter).toHaveBeenCalledOnce();
      command.set(2);
      await expect.poll(stored).toEqual([2]);
      expect(status()).toEqual("acquired");
      expect(openWriter).toHaveBeenCalledTimes(2);
      expect(statuses()).toEqual(reported);
    });

    it("should report once when a call waits for the writer that ends", async () => {
      const { controller, ch, status, statuses } = await setupHeld(refuseFirst());
      await Promise.all([
        controller.set(ch.key, 1),
        controller.setAuthority([ch.key], 250),
      ]);
      await expect.poll(status).toEqual("failed");
      expect(statuses().map(({ message }) => message)).toEqual(["Lost control"]);
    });

    it("should drop a lost link without a status and act once on the next command", async () => {
      const proxy = await createSeverableProxy();
      try {
        const { command, status, statuses, stored } = await setupHeld(undefined, {
          host: "127.0.0.1",
          port: proxy.port,
          retry: FAST_RETRY,
        });
        await proxy.sever();
        await expect.poll(status).toEqual("failed");
        expect(statuses()).toEqual([]);
        await proxy.restore();
        command.set(1);
        await expect.poll(status).toEqual("acquired");
        await expect.poll(stored).toEqual([1]);
      } finally {
        await proxy.close();
      }
    });

    it.each([
      ["the Core ends the stream", new framer.WriterClosedError()],
      ["the Core ends the stream during a call", new EOF()],
      ["the session ends", new SessionEndedError("ended")],
    ])("should show no status when %s", async (_, err) => {
      const { ends, openWriter } = captureEnds();
      const { status, statuses } = await setupHeld(openWriter);
      ends[0](err);
      expect(status()).toEqual("failed");
      expect(statuses()).toEqual([]);
    });

    it("should not take control when a channel is returned after the writer ended", async () => {
      const { ends, openWriter } = captureEnds();
      const { controller, ch, status } = await setupHeld(openWriter);
      ends[0](new framer.WriterClosedError());
      controller.returnChannels([ch.key]);
      // A round trip to the Core gives a wrong acquire the time to open a writer.
      await statesOf(ch.key);
      expect(openWriter).toHaveBeenCalledOnce();
      expect(status()).toEqual("failed");
    });

    it("should keep control when an old writer ends late", async () => {
      const { ends, openWriter } = captureEnds(() =>
        ends.length > 0
          ? {}
          : {
              write: async () => {
                throw new StreamClosed();
              },
            },
      );
      const { controller, ch, status, statuses } = await setupHeld(openWriter);
      await controller.set(ch.key, 1);
      expect(ends).toHaveLength(2);
      ends[0](new ValidationError("late"));
      expect(status()).toEqual("acquired");
      expect(statuses()).toEqual([]);
      ends[1](new ValidationError("refused"));
      expect(status()).toEqual("failed");
    });

    it("should stay acquired while another holds the channel with more authority", async () => {
      const { controller, ch, holder, status, statuses } = await setupHeld();
      await hold(ch.key, { controlSubject: { name: "Arc" }, authorities: 255 });
      await expect.poll(holder).toEqual("Arc");
      await controller.set(ch.key, 1);
      expect(status()).toEqual("acquired");
      expect(statuses()).toEqual([]);
    });
  });

  describe("control of some channels", () => {
    const setupPair = async (openWriter?: control.OpenWriter) => {
      const [a, b] = [await createStored(), await createStored()];
      const mounted = await setup([a.key, b.key], openWriter);
      const { controller } = mounted;
      const command = commandOn(controller, b.key);
      commandOn(controller, a.key);
      /** The authority of the controller on a channel, or null when it holds none. */
      const authorityOn = async ({ key }: channel.Channel): Promise<number | null> => {
        const states = await statesOf(key);
        const state = states.find(({ subject }) => controller.holds(subject));
        return state?.authority ?? null;
      };
      /** The holder that a take finds: the controller's own client can lag the Core. */
      const holderSeen = async (): Promise<string | null> => {
        const states = await controller.client?.control.retrieve([a.key]);
        return states?.at(0)?.subject.name ?? null;
      };
      /** Holds the first channel with a writer named Arc, and waits for the client of
       * the controller to see it. */
      const holdFirst = async (authorities: number): Promise<void> => {
        await hold(a.key, { controlSubject: { name: "Arc" }, authorities });
        await expect.poll(holderSeen).toEqual("Arc");
      };
      return {
        ...mounted,
        a,
        b,
        command,
        /** The authority of the controller on both channels. */
        authorities: async () => [await authorityOn(a), await authorityOn(b)],
        holderSeen,
        holdFirst,
        messages: () => mounted.statuses().map(({ message }) => message),
        setAuthority: (authority: number): void =>
          controller.setState((p) => ({ ...p, authority })),
      };
    };

    it.each([
      ["a free channel with no authority of its own", {}, 1],
      ["a free channel at its own authority", { own: 5 }, 5],
      ["one step above the holder", { held: 100 }, 101],
      ["all but absolute control", { own: 255 }, 254],
      ["absolute control", { held: 254, absolute: true }, 255],
    ])("should take %s, and leave the other channel", async (_, args, expected) => {
      const { own, held, absolute } = { own: 0, held: null, absolute: false, ...args };
      const { controller, a, authorities, holdFirst, setAuthority } = await setupPair();
      setAuthority(own);
      if (held != null) await holdFirst(held);
      controller.takeChannels({ channels: [a.key], absolute });
      await expect.poll(authorities).toEqual([expected, 0]);
    });

    it("should take both of two channels asked for at once", async () => {
      const { controller, a, b, authorities } = await setupPair();
      controller.takeChannels({ channels: [a.key], absolute: true });
      controller.takeChannels({ channels: [b.key], absolute: true });
      await expect.poll(authorities).toEqual([255, 255]);
    });

    it("should take a channel asked for right after the return of the last one", async () => {
      const { controller, a, b, authorities } = await setupPair(
        async (client, config) =>
          await openWrapped(client, config, (w) => ({
            close: async () => {
              // The lookups of the take end before the writer closes.
              for (let i = 0; i < 4; i++) await statesOf(a.key);
              await w.close();
            },
          })),
      );
      controller.takeChannels({ channels: [a.key], absolute: true });
      await expect.poll(authorities).toEqual([255, 0]);
      controller.returnChannels([a.key]);
      controller.takeChannels({ channels: [b.key], absolute: true });
      await expect.poll(authorities).toEqual([0, 255]);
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
        const { controller, a, authorities, holderSeen, holdFirst, statuses } =
          await setupPair();
        // The writer of the controller opens first, so the Core would give it a tie.
        controller.acquire();
        await expect.poll(holderSeen).toEqual(CONTROLLER_NAME);
        await holdFirst(authority);
        controller.takeChannels({ channels: [a.key], absolute });
        await expect
          .poll(statuses)
          .toContainEqual(text("Failed to take control", description));
        expect((await authorities())[0]).toBeNull();
      },
    );

    it("should report a channel that does not exist", async () => {
      const { controller, a, b, statuses } = await setupPair();
      await client.channels.delete(b.key);
      // The client of the controller can lag the Core.
      await expect
        .poll(async () => await controller.client?.channels.retrieve([b.key]))
        .toEqual([]);
      controller.takeChannels({ channels: [a.key, b.key] });
      await expect
        .poll(statuses)
        .toContainEqual(
          text("Failed to take control", `Found no channel with key ${b.key}`),
        );
    });

    it("should return one channel and keep the other", async () => {
      const { controller, a, b, authorities, status } = await setupPair();
      controller.takeChannels({ channels: [a.key, b.key], absolute: true });
      await expect.poll(authorities).toEqual([255, 255]);
      controller.returnChannels([a.key]);
      await expect.poll(authorities).toEqual([0, 255]);
      expect(status()).toEqual("acquired");
    });

    it("should close the writer with the last channel it returns", async () => {
      const { controller, a, authorities, status } = await setupPair();
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(status).toEqual("acquired");
      controller.returnChannels([a.key]);
      await expect.poll(status).toEqual("released");
      await expect.poll(authorities).toEqual([null, null]);
    });

    it("should return a channel whose writer still opens", async () => {
      const { openWriter, close } = countWriters();
      const { controller, ch, holder, status } = await setupCommand(openWriter);
      controller.acquire();
      controller.returnChannels([ch.key]);
      await expect.poll(() => close).toHaveBeenCalledOnce();
      await expect.poll(holder).toBeNull();
      expect(status()).toEqual("released");
    });

    it("should take back only its own channels after a lost connection", async () => {
      const { openWriter } = countWriters(
        vi.fn().mockImplementationOnce(() => {
          throw new StreamClosed();
        }),
      );
      const { controller, a, authorities } = await setupPair(openWriter);
      controller.takeChannels({ channels: [a.key], absolute: true });
      await expect.poll(authorities).toEqual([255, 0]);
      await controller.set(a.key, 1);
      expect(openWriter).toHaveBeenCalledTimes(2);
      const [[, first], [, second]] = openWriter.mock.calls;
      expect(second).toEqual(first);
      await expect.poll(authorities).toEqual([255, 0]);
    });

    it("should take every channel again after a full release", async () => {
      const { controller, a, authorities, setAuthority, status } = await setupPair();
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(status).toEqual("acquired");
      controller.release();
      await expect.poll(status).toEqual("released");
      setAuthority(5);
      controller.acquire();
      await expect.poll(authorities).toEqual([5, 5]);
    });

    it("should take every channel when asked while a take of one still opens", async () => {
      const { openWriter, finishOpen } = gateWriters();
      const { controller, a, authorities, setAuthority } = await setupPair(openWriter);
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(() => openWriter).toHaveBeenCalledOnce();
      setAuthority(5);
      controller.acquire();
      finishOpen();
      await expect.poll(authorities).toEqual([5, 5]);
      expect(openWriter).toHaveBeenCalledOnce();
    });

    it("should keep every channel when a take before the acquire fails", async () => {
      const { promise: refusal, reject: refuse } = Promise.withResolvers<void>();
      const refused = vi.fn(async () => await refusal);
      const openWriter = vi.fn<control.OpenWriter>(
        async (client, config) =>
          await openWrapped(client, config, (w) => ({
            setAuthority: async (...args: Parameters<typeof w.setAuthority>) => {
              if (refused.mock.calls.length === 0) await refused();
              await w.setAuthority(...args);
            },
          })),
      );
      const { controller, a, b, authorities, setAuthority, status, statuses } =
        await setupPair(openWriter);
      setAuthority(5);
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(status).toEqual("acquired");
      controller.takeChannels({ channels: [b.key] });
      await expect.poll(() => refused).toHaveBeenCalledOnce();
      controller.acquire();
      refuse(new Error("refused"));
      await expect.poll(statuses).toHaveLength(1);
      await expect
        .poll(() => [a, b].map(({ key }) => controller.authorityOf(key)))
        .toEqual([5, 5]);
      await expect.poll(authorities).toEqual([5, 5]);
      expect(openWriter).toHaveBeenCalledOnce();
    });

    it.each([
      ["a take that failed to open", true],
      ["the release of a take", false],
    ])(
      "should open with its own authority for a command after %s",
      async (_, fails) => {
        const openWriter = vi.fn<control.OpenWriter>(
          async (client, config) => await client.openWriter(config),
        );
        if (fails) openWriter.mockRejectedValueOnce(new Error("no writer"));
        const { controller, a, command, authorities, setAuthority, status } =
          await setupPair(openWriter);
        setAuthority(5);
        controller.takeChannels({ channels: [a.key], absolute: true });
        await expect.poll(status).toEqual(fails ? "failed" : "acquired");
        if (!fails) controller.release();
        await expect.poll(status).toEqual(fails ? "failed" : "released");
        command.set(3);
        await expect.poll(authorities).toEqual([5, 5]);
      },
    );

    it.each([
      ["an acquire", "acquire", (c: control.Controller) => c.acquire()],
      [
        "a take",
        "take",
        (c: control.Controller, channels: channel.Key[]) =>
          c.takeChannels({ channels }),
      ],
    ])(
      "should keep what it holds when the Core refuses the rest to %s",
      async (_, verb, request) => {
        const { controller, a, b, messages, setAuthority, status } = await setupPair(
          async (client, config) =>
            await openWrapped(client, config, () => ({
              setAuthority: async () => await Promise.reject(new Error("refused")),
            })),
        );
        setAuthority(5);
        controller.takeChannels({ channels: [a.key] });
        await expect.poll(status).toEqual("acquired");
        request(controller, [b.key]);
        await expect.poll(messages).toEqual([`Failed to ${verb} control`]);
        expect([a, b].map(({ key }) => controller.authorityOf(key))).toEqual([5, 0]);
      },
    );

    describe("a request that fails", () => {
      it.each([
        [
          "a take",
          "take",
          (c: control.Controller, channels: channel.Key[]) =>
            c.takeChannels({ channels }),
        ],
        ["an acquire", "acquire", (c: control.Controller) => c.acquire()],
      ])("should say that %s failed when no writer opens", async (_, verb, request) => {
        const { controller, a, messages } = await setupPair(
          async () => await Promise.reject(new Error("no writer")),
        );
        request(controller, [a.key]);
        await expect.poll(messages).toEqual([`Failed to ${verb} control`]);
      });

      it("should say that a return failed when the last writer does not close", async () => {
        const { controller, a, messages, status } = await setupPair(
          failClose(() => new Error("close failed")),
        );
        controller.takeChannels({ channels: [a.key] });
        await expect.poll(status).toEqual("acquired");
        controller.returnChannels([a.key]);
        await expect.poll(messages).toEqual(["Failed to return control"]);
      });

      it("should say that a return failed when the lost writer does not open again", async () => {
        const openWriter = vi
          .fn<control.OpenWriter>()
          .mockImplementationOnce(
            async (client, config) =>
              await openWrapped(client, config, () => ({
                setAuthority: async () => await Promise.reject(new StreamClosed()),
              })),
          )
          .mockRejectedValue(new Error("no writer"));
        const { controller, a, b, messages, status } = await setupPair(openWriter);
        controller.takeChannels({ channels: [a.key, b.key] });
        await expect.poll(status).toEqual("acquired");
        controller.returnChannels([a.key]);
        await expect.poll(messages).toEqual(["Failed to return control"]);
      });
    });

    it("should not wait in line after a take that fails to open", async () => {
      const openWriter = vi
        .fn<control.OpenWriter>(
          async (client, config) => await client.openWriter(config),
        )
        .mockRejectedValueOnce(new Error("no writer"));
      const { controller, a, status, statuses } = await setupPair(openWriter);
      controller.takeChannels({ channels: [a.key], absolute: true });
      await expect.poll(statuses).toHaveLength(1);
      controller.acquire();
      await expect.poll(status).toEqual("acquired");
      expect(openWriter.mock.calls[1][1]).toMatchObject({ authorities: [0, 0] });
    });

    it("should take a free channel it returned before it commands it", async () => {
      const { controller, a, b, command, authorities, setAuthority } =
        await setupPair();
      setAuthority(5);
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(authorities).toEqual([5, 0]);
      command.set(3);
      await expect.poll(authorities).toEqual([5, 5]);
      await expect.poll(async () => await valuesOf(b.key)).toEqual([3]);
      expect(controller.authorityOf(b.key)).toEqual(5);
    });

    it("should leave a channel to the writer that holds it when it commands it", async () => {
      const { controller, a, b, authorities, setAuthority } = await setupPair();
      setAuthority(5);
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(authorities).toEqual([5, 0]);
      await hold(b.key, { authorities: 1 });
      await expect
        .poll(async () => {
          const states = await controller.client?.control.retrieve([b.key]);
          return states?.map(({ authority }) => authority);
        })
        .toEqual([1]);
      await controller.command(b.key, [3]);
      expect(await authorities()).toEqual([5, null]);
    });
  });

  // A record makes each key a string, which the writer reads as the name of another
  // channel when the schematic holds one with those digits as its name.
  describe("units", () => {
    /** Mounts a controller that holds a new channel in a unit, with a command. */
    const setupIn = async (
      unit: string,
      units?: string,
      dataType = DataType.FLOAT64,
    ) => {
      const ch = await client.channels.create({ name: id.create(), dataType, unit });
      const mounted = await setup([ch.key]);
      const command = commandOn(mounted.controller, ch.key, units);
      mounted.controller.acquire();
      await expect.poll(mounted.status).toEqual("acquired");
      const stored = async (): Promise<number[]> =>
        (await valuesOf(ch.key)).map((v) => Math.round(Number(v) * 1e6) / 1e6);
      return { ...mounted, ch, command, stored };
    };

    it("should write a command in the unit of the channel", async () => {
      const { command, stored } = await setupIn("psi", "bar");
      command.set(50);
      await expect.poll(stored).toEqual([725.188689]);
    });

    it.each([
      ["no unit", "psi", undefined],
      ["the unit of the channel", "psi", "PSI"],
      ["a text that names no unit", "psi", "of water"],
      ["a unit, on a channel with none", "", "bar"],
    ])("should write a command in %s as it is", async (_, unit, units) => {
      const { command, stored } = await setupIn(unit, units);
      command.set(50.5);
      await expect.poll(stored).toEqual([50.5]);
    });

    it("should round a converted command for a whole-number channel", async () => {
      const { command, stored } = await setupIn("psi", "bar", DataType.INT32);
      command.set(50);
      await expect.poll(stored).toEqual([725]);
    });

    it("should refuse a command whose unit does not convert, and write nothing", async () => {
      const { ch, command, statuses, stored } = await setupIn("psi", "°C");
      command.set(50);
      await expect
        .poll(() => statuses().at(-1))
        .toMatchObject({
          message: "Failed to command channel",
          description:
            `${ch.name} takes psi, and °C does not convert to it. ` +
            "Pick another unit for the control.",
        });
      expect(await stored()).toEqual([]);
    });

    it("should follow a corrected label of the unit that its writer opened in", async () => {
      const { ch, command, controller, stored } = await setupIn("psi", "bar");
      command.set(1);
      await expect.poll(stored).toEqual([14.503774]);
      const label = channel.labelUnit({ key: ch.unitKey, unit: "kPa" });
      await client.channels.dispatch(ch.key, label);
      await expect
        .poll(async () => (await controller.client?.channels.retrieve(ch.key))?.unit)
        .toEqual("kPa");
      command.set(1);
      await expect.poll(stored).toEqual([14.503774, 100]);
    });

    describe("of a channel that had none when its writer opened", () => {
      /** Mounts a controller that holds a channel, which gets each of had before that,
       * and each of units after it. */
      const setupLate = async (units: string[], had: string[] = []) => {
        const ch = await newVirtualChannel(client);
        for (const unit of had)
          await client.channels.dispatch(ch.key, channel.setUnit({ unit }));
        const { openWriter } = countWriters();
        const { controller, status } = await setup([ch.key], openWriter);
        commandOn(controller, ch.key);
        controller.acquire();
        await expect.poll(status).toEqual("acquired");
        for (const unit of units)
          await client.channels.dispatch(ch.key, channel.setUnit({ unit }));
        await expect
          .poll(async () => (await controller.client?.channels.retrieve(ch.key))?.unit)
          .toEqual(units.at(-1));
        const streamer = await client.openStreamer(ch.key);
        onTestFinished(() => streamer.close());
        const next = async () => {
          const { series } = (await streamer.read()).get(ch.key);
          return series.map((s) => [Number(Number(s.at(0)).toFixed(3)), s.unit]);
        };
        return { controller, ch, next, openWriter };
      };

      it.each([
        ["its only unit", "psi", [], ["psi"], [3.45, ""], 1],
        ["the unit that it had before", "psi", ["psi", ""], ["psi"], [3.45, ""], 1],
        ["another unit", "bar", [], ["psi"], [50.038, "psi"], 2],
        ["a later unit", "bar", [], ["psi", "bar"], [3.45, "bar"], 2],
        ["the first of two units", "psi", [], ["psi", "bar", "psi"], [3.45, "psi"], 2],
      ])(
        "should send a command in %s, with a new writer only when it needs one",
        async (_, asked, had, units, sent, opens) => {
          const { controller, ch, next, openWriter } = await setupLate(units, had);
          await controller.command(ch.key, [3.45], { units: asked });
          expect(await next()).toEqual([sent]);
          expect(openWriter).toHaveBeenCalledTimes(opens);
        },
      );

      it("should refuse a unit that does not convert, and keep control", async () => {
        const { controller, ch, openWriter } = await setupLate(["psi"]);
        await expect(controller.command(ch.key, [50], { units: "°C" })).rejects.toThrow(
          `${ch.name} takes psi, and °C does not convert to it.`,
        );
        expect(openWriter).toHaveBeenCalledOnce();
      });
    });

    it("should take a new unit in place, and keep its writer", async () => {
      const { ch, command, stored } = await setupIn("psi", "bar");
      expect(command.update({ channel: ch.key, units: "psi" })).toBe(true);
      command.set(3);
      await expect.poll(stored).toEqual([3]);
      expect(command.update({ channel: ch.key + 1, units: "psi" })).toBe(false);
    });
  });

  it("should command and take control of a channel whose key is another one's name", async () => {
    const keyed = await createStored();
    const named = await client.channels.create({
      name: String(keyed.key),
      dataType: DataType.FLOAT32,
    });
    const { controller, holder } = await setup([keyed.key, named.key]);
    const command = commandOn(controller, keyed.key);
    commandOn(controller, named.key);
    controller.setState((p) => ({ ...p, authority: 5 }));
    controller.acquire();
    await expect.poll(holder).toEqual(CONTROLLER_NAME);
    command.set(3);
    await expect.poll(async () => await valuesOf(keyed.key)).toEqual([3]);
    expect(await valuesOf(named.key)).toEqual([]);
    const authorities = async () => {
      const states = await statesOf(keyed.key, named.key);
      return states.map(({ authority }) => authority);
    };
    controller.takeChannels({ channels: [keyed.key], absolute: true });
    await expect.poll(authorities).toEqual([255, 5]);
    command.set(4);
    await expect.poll(async () => await valuesOf(keyed.key)).toEqual([3, 4]);
    expect(await authorities()).toEqual([255, 5]);
    controller.returnChannels([keyed.key]);
    await expect.poll(authorities).toEqual([0, 5]);
  });

  describe("channels that the user may not write", () => {
    /** Mounts commands for a channel the user may write, and for one it may not. */
    const setupRole = async (
      startWait?: control.StartWait,
      openWriter = vi.fn<control.OpenWriter>(
        async (c, config) => await c.openWriter(config),
      ),
    ) => {
      const [ch, other] = [await createStored(), await createStored()];
      const role = await createEmptyRole(client);
      const grant = async (action: access.Action, objects: resource.ID[]) =>
        await client.access.policies.create({
          name: uuid.create(),
          role: role.key,
          objects,
          actions: [action],
        });
      await grant("retrieve", [
        channel.TYPE_RESOURCE_ID,
        framer.TYPE_RESOURCE_ID,
        schematic.TYPE_RESOURCE_ID,
      ]);
      await grant("create", [framer.resourceID(ch.key.toString())]);
      const { username, password } = await createTestUser(client, { role: role.key });
      const login = { username, password };
      const mounted = await setup([ch.key], openWriter, login, startWait);
      const { controller, setState } = mounted;
      const command = commandOn(controller, ch.key);
      const deniedCommand = commandOn(controller, other.key);
      await expect.poll(() => controller.state.needsControlOf).toHaveLength(2);
      setState({ rights: { granted: [ch.key], denied: [other.key] } });
      return { ...mounted, ch, other, command, deniedCommand, openWriter };
    };

    it("should send a command to the one channel of a role", async () => {
      const { ch, command, status } = await setupRole();
      command.set(1);
      await expect.poll(async () => await valuesOf(ch.key)).toEqual([1]);
      expect(status()).toEqual("acquired");
    });

    it("should say why it sends no command to the other channel", async () => {
      const { other, deniedCommand, status, statuses } = await setupRole();
      deniedCommand.set(1);
      await expect.poll(statuses).toContainEqual(
        expect.objectContaining({
          message: "Failed to command channel",
          description: control.DENIED,
        }),
      );
      expect(await valuesOf(other.key)).toEqual([]);
      expect(status()).not.toEqual("acquired");
    });

    it("should refuse to take only a channel that the user may not write", async () => {
      const { other, controller, status, statuses } = await setupRole();
      controller.takeChannels({ channels: [other.key] });
      await expect
        .poll(statuses)
        .toContainEqual(text("Failed to take control", control.DENIED));
      expect(status()).not.toEqual("acquired");
    });

    it("should refuse to acquire when the user may write no channel", async () => {
      const { ch, other, controller, setState, status, statuses } = await setupRole();
      setState({ rights: { granted: [], denied: [ch.key, other.key] } });
      controller.acquire();
      await expect
        .poll(statuses)
        .toContainEqual(text("Failed to acquire control", control.DENIED));
      expect(status()).toEqual("failed");
    });

    describe("before the view knows the rights", () => {
      const NOT_SENT = "Command not sent";
      const RELEASED = expect.stringContaining("Control was released");
      const COMMAND_RELEASED = {
        ...text("Failed to command channel", RELEASED),
        name: expect.any(String),
      };

      /** Mounts the commands with no answer for the writable channel. */
      const setupUnknown = async (openWriter?: Mock<control.OpenWriter>) => {
        let now = TimeSpan.ZERO;
        const startWait = () => {
          const start = now;
          return () => now.sub(start);
        };
        const mounted = await setupRole(startWait, openWriter);
        const { ch, other, setState } = mounted;
        setState({ rights: { granted: [], denied: [other.key] } });
        return {
          ...mounted,
          advance: (by: TimeSpan) => {
            now = now.add(by);
          },
          answer: () =>
            setState({ rights: { granted: [ch.key], denied: [other.key] } }),
          stored: async () => await valuesOf(ch.key),
        };
      };

      it("should send a command when the answer comes in time", async () => {
        const { advance, answer, command, statuses, stored } = await setupUnknown();
        command.set(1);
        advance(TimeSpan.seconds(5));
        answer();
        await expect.poll(stored).toEqual([1]);
        expect(statuses()).toEqual([]);
      });

      it("should drop a command when the answer comes after 5 seconds", async () => {
        const { advance, answer, ch, command, openWriter, statuses, stored } =
          await setupUnknown();
        command.set(1);
        advance(TimeSpan.milliseconds(5001));
        answer();
        await expect
          .poll(statuses)
          .toEqual([text(NOT_SENT, expect.stringContaining(ch.name))]);
        expect(openWriter).not.toHaveBeenCalled();
        command.set(2);
        await expect.poll(stored).toEqual([2]);
      });

      it("should drop a command after 5 seconds with no answer", async () => {
        const { answer, ch, command, openWriter, statuses, stored } =
          await setupUnknown();
        vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
        try {
          command.set(1);
          await vi.advanceTimersByTimeAsync(5000);
        } finally {
          vi.useRealTimers();
        }
        await expect
          .poll(statuses)
          .toEqual([text(NOT_SENT, expect.stringContaining(ch.name))]);
        answer();
        expect(openWriter).not.toHaveBeenCalled();
        command.set(2);
        await expect.poll(stored).toEqual([2]);
      });

      it("should send the end of a hold however late the answer comes", async () => {
        const { advance, answer, command, statuses, stored } = await setupUnknown();
        command.endHold(0);
        advance(TimeSpan.minutes(1));
        answer();
        await expect.poll(stored).toEqual([0]);
        expect(statuses()).toEqual([]);
      });

      it.each<[string, (c: control.Controller, key: channel.Key) => void]>([
        ["all control", (c) => c.release()],
        ["its channel", (c, key) => c.returnChannels([key])],
      ])("should end a command on a release of %s", async (_, release) => {
        const { answer, ch, command, controller, openWriter, statuses } =
          await setupUnknown();
        command.set(1);
        release(controller, ch.key);
        await expect.poll(statuses).toEqual([COMMAND_RELEASED]);
        answer();
        // The requests go in order, so this one ends after the release.
        controller.acquire();
        await expect.poll(() => controller.state.status).toEqual("acquired");
        expect(openWriter).toHaveBeenCalledOnce();
        expect(await valuesOf(ch.key)).toEqual([]);
      });

      it("should end a command when the last held channel is returned", async () => {
        const { answer, ch, controller, deniedCommand, setState, status, statuses } =
          await setupUnknown();
        answer();
        controller.takeChannels({ channels: [ch.key] });
        await expect.poll(status).toEqual("acquired");
        setState({ rights: { granted: [ch.key], denied: [] } });
        deniedCommand.set(1);
        controller.returnChannels([ch.key]);
        await expect.poll(status).toEqual("released");
        expect(statuses()).toEqual([COMMAND_RELEASED]);
      });

      it.each([
        ["the Core ends its writer", () => new framer.WriterClosedError()],
        ["the connection drops", () => new StreamClosed()],
      ])(
        "should not take control back after a release when %s",
        async (_, createError) => {
          const [first, second] = [
            Promise.withResolvers<void>(),
            Promise.withResolvers<void>(),
          ];
          const write = vi
            .fn()
            .mockImplementationOnce(async () => await first.promise)
            .mockImplementationOnce(async () => await second.promise);
          const openWriter = vi.fn<control.OpenWriter>(
            async (c, config) => await openWrapped(c, config, () => ({ write })),
          );
          const { answer, ch, controller, status } = await setupUnknown(openWriter);
          const sent = controller.command(ch.key, [1]);
          answer();
          await expect.poll(() => write).toHaveBeenCalledOnce();
          controller.release();
          // The release now waits for the first command, and not for the second.
          await statesOf(ch.key);
          const refused = expect(controller.command(ch.key, [2])).rejects.toThrow(
            "Control was released",
          );
          await expect.poll(() => write).toHaveBeenCalledTimes(2);
          first.resolve();
          await sent;
          await expect.poll(status).toEqual("released");
          second.reject(createError());
          await refused;
          expect(openWriter).toHaveBeenCalledOnce();
          expect(status()).toEqual("released");
        },
      );

      it("should let a release end an acquire", async () => {
        const { answer, controller, openWriter, status, statuses } =
          await setupUnknown();
        controller.acquire();
        controller.release();
        await expect.poll(status).toEqual("released");
        expect(statuses()).toEqual([text("Failed to acquire control", RELEASED)]);
        answer();
        expect(openWriter).not.toHaveBeenCalled();
      });

      it("should end a command when it is deleted", async () => {
        const { ch, command, handle, statuses } = await setupUnknown();
        command.set(1);
        handle.deleteChild(CONTROLLER_KEY);
        await expect.poll(statuses).toEqual([COMMAND_RELEASED]);
        expect(await valuesOf(ch.key)).toEqual([]);
      });
    });

    it("should close the writer with the last channel that the user may write", async () => {
      const { ch, controller, status } = await setupRole();
      controller.takeChannels({ channels: [ch.key] });
      await expect.poll(status).toEqual("acquired");
      controller.returnChannels([ch.key]);
      await expect.poll(status).toEqual("released");
    });
  });

  describe("disabled", () => {
    it("should give up the control it holds only once it is disabled", async () => {
      const { openWriter, close } = countWriters();
      const { holder, setState, status } = await setupHeld(openWriter);
      setState({ disabled: false });
      // A round trip to the Core gives a wrong release the time to call close.
      expect(await holder()).toEqual(CONTROLLER_NAME);
      expect(close).not.toHaveBeenCalled();
      expect(status()).toEqual("acquired");
      setState({ disabled: true });
      await expect.poll(status).toEqual("released");
      await expect.poll(holder).toBeNull();
    });

    it("should take control when asked explicitly", async () => {
      const { controller, holder, setState, status } = await setupCommand();
      setState({ disabled: true });
      controller.acquire();
      await expect.poll(holder).toEqual(CONTROLLER_NAME);
      await expect.poll(status).toEqual("acquired");
    });

    it("should refuse to open a writer for a write", async () => {
      const { openWriter } = countWriters();
      const { controller, ch, setState, status } = await setupCommand(openWriter);
      await expect.poll(() => controller.state.needsControlOf).toContain(ch.key);
      setState({ disabled: true });
      await controller.set({ [ch.key]: [1] });
      expect(openWriter).not.toHaveBeenCalled();
      expect(status()).not.toEqual("acquired");
    });

    it.each([
      ["stand down when the writer of a write opens late", false, "released"],
      ["keep a writer that is asked for while a write opens it", true, "acquired"],
    ])("should %s", async (_, asked, expected) => {
      const { openWriter, finishOpen, write } = gateWriters();
      const { controller, ch, setState, status } = await setupCommand(openWriter);
      await expect.poll(() => controller.state.needsControlOf).toContain(ch.key);
      const sent = controller.set({ [ch.key]: [1] });
      setState({ disabled: true });
      if (asked) controller.acquire();
      finishOpen();
      await sent;
      if (!asked) expect(write).not.toHaveBeenCalled();
      expect(status()).toEqual(expected);
    });
  });
});
