// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  control as clientControl,
  framer,
  query,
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
  newVirtualChannel,
  rejectRequests,
  testClientParams,
} from "@synnaxlabs/client/testutil";
import { EOF, StreamClosed, Unreachable } from "@synnaxlabs/freighter";
import {
  control as xcontrol,
  DataType,
  id,
  TimeRange,
  TimeStamp,
  uuid,
} from "@synnaxlabs/x";
import { assert, describe, expect, it, type Mock, onTestFinished, vi } from "vitest";
import * as z from "zod";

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
) => {
  const handle = renderAether(control.Colors, {
    state: {},
    synnax: { props: props == null ? null : { ...testClientParams(), ...props } },
    registry: {
      [control.Controller.TYPE]: class extends control.Controller {
        constructor(props: aether.ComponentConstructorProps) {
          super(props, openWriter);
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
) => {
  const ch = await createStored();
  const mounted = await setup([ch.key], openWriter, props);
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
      expect(retrieve).toHaveBeenCalledOnce();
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

  it.each([
    ["no Core is connected", null, 1, "No Core connected"],
    ["it has no channel", {}, 0, "No command channel specified for actuator"],
  ])("should refuse a command when %s", async (_, props, channel, description) => {
    const { controller, statuses } = await setup([], undefined, props);
    commandOn(controller, channel).set(1);
    await expect
      .poll(statuses)
      .toEqual([text("Failed to command channel", description)]);
  });

  describe("a command whose first writer does not open", () => {
    const notSent = ({ name }: channel.Channel) =>
      text(
        "Failed to command channel",
        `The command to ${name} was not sent: no writer`,
      );

    it("should say that it was not sent", async () => {
      const { command, ch, status, statuses } = await setupCommand(
        async () => await Promise.reject(new Error("no writer")),
      );
      command.set(1);
      await expect.poll(statuses).toEqual([notSent(ch)]);
      expect(status()).toEqual("failed");
    });

    it("should also answer the person who asked for control meanwhile", async () => {
      const opened = Promise.withResolvers<framer.Writer>();
      const openWriter = vi.fn<control.OpenWriter>(async () => await opened.promise);
      const { controller, command, ch, statuses } = await setupCommand(openWriter);
      command.set(1);
      await expect.poll(() => openWriter).toHaveBeenCalledOnce();
      controller.acquire();
      opened.reject(new Error("no writer"));
      await expect.poll(statuses).toHaveLength(2);
      expect(statuses()).toEqual(
        expect.arrayContaining([
          notSent(ch),
          text("Failed to acquire control", "No writer"),
        ]),
      );
      expect(openWriter).toHaveBeenCalledOnce();
    });
  });

  // Another session can add a symbol to a schematic while this one holds control.
  describe("a channel added while control is held", () => {
    const setupAdded = async (
      openWriter: control.OpenWriter = async (client, config) =>
        await client.openWriter(config),
      authority = 5,
    ) => {
      const open = vi.fn(openWriter);
      const mounted = await setupCommand(open);
      const { controller, ch, status } = mounted;
      controller.setState((p) => ({ ...p, authority }));
      controller.acquire();
      await expect.poll(status).toEqual("acquired");
      const added = await createStored();
      const keys = [ch.key, added.key];
      const addedCommand = commandOn(controller, added.key);
      await expect.poll(() => controller.state.needsControlOf).toEqual(keys);
      /** The state of a channel that the client of the controller sees. */
      const seenOn = async (key: channel.Key) =>
        (await controller.client?.control.retrieve([key]))?.at(0);
      return {
        ...mounted,
        open,
        added,
        addedCommand,
        addedStored: async () => await valuesOf(added.key),
        /** The authority of the controller on both channels, or null for none. */
        authorities: async () => {
          const states = await statesOf(...keys);
          return keys.map(
            (key) =>
              states.find((s) => s.resource === key && controller.holds(s.subject))
                ?.authority ?? null,
          );
        },
        holdAdded: async (authorities: number): Promise<framer.Writer> => {
          const w = await hold(added.key, {
            controlSubject: { name: "Arc" },
            authorities,
          });
          await expect
            .poll(async () => (await seenOn(added.key))?.subject.name)
            .toEqual("Arc");
          return w;
        },
      };
    };

    it("should take a command, and keep the writer of the others", async () => {
      const { openWriter, close } = countWriters();
      const { ch, addedCommand, addedStored, authorities, statuses } =
        await setupAdded(openWriter);
      const [before] = await statesOf(ch.key);
      addedCommand.set(1);
      await expect.poll(addedStored).toEqual([1]);
      addedCommand.set(2);
      await expect.poll(addedStored).toEqual([1, 2]);
      expect(openWriter).toHaveBeenCalledTimes(2);
      expect(close).not.toHaveBeenCalled();
      const [after] = await statesOf(ch.key);
      expect(after.subject.key).toEqual(before.subject.key);
      await expect.poll(authorities).toEqual([5, 5]);
      expect(statuses()).toEqual([]);
    });

    it("should stay free until a command or a request takes it", async () => {
      const { controller, authorities } = await setupAdded();
      expect(await authorities()).toEqual([5, null]);
      controller.acquire();
      await expect.poll(authorities).toEqual([5, 5]);
    });

    it("should send the commands to many that come at once", async () => {
      const { controller, added } = await setupAdded();
      const channels = [added, await createStored(), await createStored()];
      channels.forEach(({ key }, i) => commandOn(controller, key).set(i));
      await expect
        .poll(async () => await Promise.all(channels.map(({ key }) => valuesOf(key))))
        .toEqual([[0], [1], [2]]);
    });

    it("should close every writer when control is released", async () => {
      const { controller, addedCommand, addedStored, authorities, status } =
        await setupAdded();
      addedCommand.set(1);
      await expect.poll(addedStored).toEqual([1]);
      controller.release();
      await expect.poll(status).toEqual("released");
      await expect.poll(authorities).toEqual([null, null]);
    });

    it("should close the other writer when one does not close, and name its channel", async () => {
      let opened = 0;
      const { controller, added, addedCommand, addedStored, authorities, statuses } =
        await setupAdded(async (client, config) =>
          ++opened === 1
            ? await client.openWriter(config)
            : await failClose(() => new Error("close failed"))(client, config),
        );
      addedCommand.set(1);
      await expect.poll(addedStored).toEqual([1]);
      controller.release();
      await expect.poll(authorities).toEqual([null, null]);
      await expect
        .poll(statuses)
        .toEqual([
          text(
            "Failed to release control",
            `The writer of ${added.name} did not close. Close failed`,
          ),
        ]);
    });

    it("should say that a command was not sent when its writer does not open", async () => {
      const openWriter = vi
        .fn<control.OpenWriter>(async (_, config) => await client.openWriter(config))
        .mockImplementationOnce(async (_, config) => await client.openWriter(config))
        .mockRejectedValueOnce(new Error("no writer"));
      const { added, addedCommand, addedStored, authorities, status, statuses } =
        await setupAdded(openWriter);
      addedCommand.set(1);
      const reported = [
        text(
          "Failed to command channel",
          `The command to ${added.name} was not sent: no writer`,
        ),
      ];
      await expect.poll(statuses).toEqual(reported);
      expect(await authorities()).toEqual([5, null]);
      expect(status()).toEqual("acquired");
      addedCommand.set(2);
      await expect.poll(addedStored).toEqual([2]);
      expect(statuses()).toEqual(reported);
    });

    it.each([
      { changed: "the added channel", at: 1, closed: 1, opened: [1] },
      { changed: "a first channel", at: 0, closed: 0, opened: [0, 2] },
    ])(
      "should open only the writer of $changed again when its first unit needs one",
      async ({ at, closed, opened }) => {
        const close = vi.fn();
        const openWriter: Mock<control.OpenWriter> = vi.fn(async (_, config) => {
          const call = openWriter.mock.calls.length - 1;
          return await openWrapped(client, config, (w) => ({
            close: async () => {
              close(call);
              await w.close();
            },
          }));
        });
        const first = await newVirtualChannel(client);
        const added = await newVirtualChannel(client);
        const other = await newVirtualChannel(client);
        const { controller, status, statuses } = await setup([], openWriter);
        controller.setState((p) => ({ ...p, authority: 5 }));
        commandOn(controller, first.key);
        commandOn(controller, other.key);
        controller.acquire();
        await expect.poll(status).toEqual("acquired");
        commandOn(controller, added.key);
        await expect
          .poll(() => controller.state.needsControlOf)
          .toEqual([first.key, other.key, added.key]);
        await controller.command(added.key, [1]);
        const channels = [first, added, other];
        const { key } = channels[at];
        await client.channels.dispatch(key, channel.setUnit({ unit: "psi" }));
        await expect
          .poll(async () => (await controller.client?.channels.retrieve(key))?.unit)
          .toEqual("psi");
        const streamer = await client.openStreamer(key);
        onTestFinished(() => streamer.close());
        await controller.command(key, [3.45], "bar");
        const { series } = (await streamer.read()).get(key);
        expect(series.map((s) => [Number(Number(s.at(0)).toFixed(3)), s.unit])).toEqual(
          [[50.038, "psi"]],
        );
        expect(close.mock.calls).toEqual([[closed]]);
        expect(openWriter).toHaveBeenCalledTimes(3);
        expect(openWriter.mock.calls[2][1]).toMatchObject({
          channels: opened.map((i) => channels[i].key),
          units: { [key]: "psi" },
        });
        const states = await statesOf(...channels.map(({ key }) => key));
        expect(states.map(({ authority }) => authority)).toEqual([5, 5, 5]);
        expect(states.every(({ subject }) => controller.holds(subject))).toBe(true);
        expect(statuses()).toEqual([]);
      },
    );

    it("should fail a command when another writer takes the channel before its resend", async () => {
      const openWriter: Mock<control.OpenWriter> = vi.fn(async (_, config) => {
        const isLost = openWriter.mock.calls.length === 2;
        return await openWrapped(client, config, (w) => ({
          write: async (...args: Parameters<typeof w.write>) => {
            if (isLost) throw new StreamClosed();
            await w.write(...args);
          },
          close: async () => {
            await w.close();
            // The holder gets the channel between the two writers.
            if (isLost) await hold(added.key, { authorities: 9 });
          },
        }));
      });
      const { controller, ch, added, addedStored, authorities, stored } =
        await setupAdded(openWriter);
      await expect(controller.command(added.key, [1])).rejects.toThrow(
        "Control was lost",
      );
      expect(await addedStored()).toEqual([]);
      await controller.command(ch.key, [2]);
      await expect.poll(stored).toEqual([2]);
      expect(await authorities()).toEqual([5, null]);
      expect(openWriter).toHaveBeenCalledTimes(3);
    });

    it("should name a channel by its key when its name cannot be read", async () => {
      const { ends, openWriter } = captureEnds();
      const { controller, added, addedCommand, addedStored, statuses } =
        await setupAdded(openWriter);
      addedCommand.set(1);
      await expect.poll(addedStored).toEqual([1]);
      assert(controller.client != null);
      vi.spyOn(controller.client.channels, "retrieve").mockRejectedValueOnce(
        new StreamClosed(),
      );
      ends[1](new ValidationError("refused"));
      await expect
        .poll(statuses)
        .toEqual([
          text(
            "Lost control of some channels",
            `This view no longer has control of ${added.key}. Refused`,
          ),
        ]);
    });

    it("should be taken and returned with no change of the others", async () => {
      const { controller, added, authorities, holdAdded, status } = await setupAdded();
      await holdAdded(100);
      controller.takeChannels({ channels: [added.key] });
      await expect.poll(authorities).toEqual([5, 101]);
      controller.returnChannels([added.key]);
      await expect.poll(authorities).toEqual([5, null]);
      expect(status()).toEqual("acquired");
    });

    it("should restore the wanted authority when a take opens no writer", async () => {
      const open = vi
        .fn<control.OpenWriter>(async (_, config) => await client.openWriter(config))
        .mockImplementationOnce(async (_, config) => await client.openWriter(config))
        .mockRejectedValueOnce(new Error("no writer"));
      const { controller, added, authorities, status, statuses } =
        await setupAdded(open);
      controller.takeChannels({ channels: [added.key], absolute: true });
      await expect
        .poll(statuses)
        .toEqual([
          text(
            "Failed to take control",
            `This view has no control of ${added.name}. No writer`,
          ),
        ]);
      await expect.poll(() => controller.authorityOf(added.key)).toEqual(5);
      expect(await authorities()).toEqual([5, null]);
      expect(status()).toEqual("acquired");
    });

    it("should keep the authority of one writer when the other does not open", async () => {
      const openWriter = vi
        .fn<control.OpenWriter>()
        .mockImplementationOnce(async (_, config) => await client.openWriter(config))
        .mockRejectedValueOnce(new Error("no writer"));
      const { controller, ch, added, authorities, statuses } =
        await setupAdded(openWriter);
      controller.takeChannels({ channels: [ch.key, added.key], absolute: true });
      await expect.poll(authorities).toEqual([255, null]);
      await expect
        .poll(() => [ch, added].map(({ key }) => controller.authorityOf(key)))
        .toEqual([255, 5]);
      await expect
        .poll(statuses)
        .toEqual([
          text(
            "Failed to take control",
            `This view has no control of ${added.name}. No writer`,
          ),
        ]);
    });

    it("should give each channel of a take its own reason, once", async () => {
      let opened = 0;
      const { controller, ch, added, addedCommand, addedStored, statuses } =
        await setupAdded(async (client, config) => {
          if (++opened > 2) throw new Error("no writer");
          if (opened === 1) return await client.openWriter(config);
          return await openWrapped(client, config, () => ({
            setAuthority: async () => await Promise.reject(new Error("refused")),
          }));
        });
      addedCommand.set(1);
      await expect.poll(addedStored).toEqual([1]);
      const third = await createStored();
      controller.takeChannels({
        channels: [ch.key, added.key, third.key],
        absolute: true,
      });
      await expect
        .poll(statuses)
        .toEqual([
          text(
            "Failed to take control",
            `This view has no control of ${third.name}. No writer`,
          ),
          text(
            "Failed to take control",
            `Control of ${added.name} did not change. Refused`,
          ),
        ]);
      expect([ch, added, third].map(({ key }) => controller.authorityOf(key))).toEqual([
        255, 5, 5,
      ]);
    });

    it("should be commanded at its own authority after a take of another", async () => {
      const { controller, ch, addedCommand, addedStored, authorities, status } =
        await setupAdded();
      controller.release();
      await expect.poll(status).toEqual("released");
      const late = await createStored();
      controller.takeChannels({ channels: [ch.key] });
      await expect.poll(authorities).toEqual([5, 0]);
      addedCommand.set(1);
      await expect.poll(addedStored).toEqual([1]);
      commandOn(controller, late.key).set(2);
      await expect.poll(async () => await valuesOf(late.key)).toEqual([2]);
      expect(controller.authorityOf(late.key)).toEqual(5);
    });

    describe("when the Core refuses a change on one of two writers", () => {
      const setupRefused = async () => {
        let opened = 0;
        const refusals = vi.fn(() => {
          throw new Error("refused");
        });
        const mounted = await setupAdded(async (client, config) => {
          if (++opened === 1) return await client.openWriter(config);
          return await openWrapped(client, config, () => ({
            setAuthority: async () => refusals(),
          }));
        });
        mounted.addedCommand.set(1);
        await expect.poll(mounted.addedStored).toEqual([1]);
        await expect.poll(mounted.authorities).toEqual([5, 5]);
        const { controller, ch, added } = mounted;
        return {
          ...mounted,
          keys: [ch.key, added.key],
          wanted: () => [ch, added].map(({ key }) => controller.authorityOf(key)),
        };
      };

      it("should record a take on the other one only", async () => {
        const { controller, keys, added, authorities, statuses, wanted } =
          await setupRefused();
        controller.takeChannels({ channels: keys, absolute: true });
        await expect.poll(authorities).toEqual([255, 5]);
        await expect.poll(wanted).toEqual([255, 5]);
        await expect
          .poll(statuses)
          .toEqual([
            text(
              "Failed to take control",
              `Control of ${added.name} did not change. Refused`,
            ),
          ]);
      });

      it("should record an acquire on the other one only", async () => {
        const { controller, added, authorities, statuses, wanted } =
          await setupRefused();
        controller.setState((p) => ({ ...p, authority: 50 }));
        controller.acquire();
        await expect.poll(authorities).toEqual([50, 5]);
        await expect.poll(wanted).toEqual([50, 5]);
        await expect
          .poll(statuses)
          .toEqual([
            text(
              "Failed to acquire control",
              `Control of ${added.name} did not change. Refused`,
            ),
          ]);
      });

      it("should reject a direct change, and record it on the other one only", async () => {
        const { controller, keys, wanted } = await setupRefused();
        await expect(controller.setAuthority(keys, 50)).rejects.toThrow("refused");
        expect(wanted()).toEqual([50, 5]);
      });

      it("should record a return on the other one only", async () => {
        const { controller, keys, added, authorities, statuses, wanted } =
          await setupRefused();
        // A third channel keeps the last return from being a release.
        const third = await createStored();
        commandOn(controller, third.key).set(3);
        await expect.poll(async () => await valuesOf(third.key)).toEqual([3]);
        controller.returnChannels(keys);
        await expect.poll(authorities).toEqual([0, 5]);
        await expect.poll(wanted).toEqual([0, 5]);
        await expect
          .poll(statuses)
          .toEqual([
            text(
              "Failed to return control",
              `Control of ${added.name} did not change. Refused`,
            ),
          ]);
      });
    });

    it("should release all when every channel with a writer is returned", async () => {
      const { controller, ch, status } = await setupAdded();
      controller.returnChannels([ch.key]);
      await expect.poll(status).toEqual("released");
    });

    it("should open no writer when it is returned before a command", async () => {
      const { controller, open, added, authorities, status } = await setupAdded();
      controller.returnChannels([added.key]);
      await expect.poll(() => controller.authorityOf(added.key)).toEqual(0);
      // A round trip to the Core gives a wrong open the time to start.
      expect(await authorities()).toEqual([5, null]);
      expect(open).toHaveBeenCalledOnce();
      expect(status()).toEqual("acquired");
    });

    it("should change authority with the others", async () => {
      const { controller, ch, added, addedCommand, addedStored, authorities } =
        await setupAdded();
      addedCommand.set(1);
      await expect.poll(addedStored).toEqual([1]);
      await controller.setAuthority([ch.key, added.key], 50);
      await expect.poll(authorities).toEqual([50, 50]);
    });

    it.each([
      ["more", 100],
      ["equal", 5],
    ])("should say who keeps it with %s authority", async (_, authority) => {
      const { added, addedCommand, open, holdAdded, authorities, statuses, status } =
        await setupAdded();
      await holdAdded(authority);
      addedCommand.set(1);
      await expect.poll(statuses).toEqual([
        {
          name: expect.any(String),
          message: "Failed to command channel",
          description: `Arc has control of ${added.name}, so the command was not sent. Take control of ${added.name}, then send the command again.`,
        },
      ]);
      expect(open).toHaveBeenCalledOnce();
      expect(await authorities()).toEqual([5, null]);
      expect(status()).toEqual("acquired");
    });

    it("should take it from a writer with less authority", async () => {
      const { addedCommand, addedStored, holdAdded, statuses } = await setupAdded();
      await holdAdded(1);
      addedCommand.set(1);
      await expect.poll(addedStored).toEqual([1]);
      expect(statuses()).toEqual([]);
    });

    it("should share it with a writer of equal authority when it is shared", async () => {
      const { controller, statuses } = await setupAdded();
      const shared = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
        concurrency: xcontrol.Concurrency.shared,
      });
      await hold(shared.key, { controlSubject: { name: "Arc" }, authorities: 5 });
      await expect
        .poll(async () => await controller.client?.control.retrieve([shared.key]))
        .toHaveLength(1);
      await using streamer = await client.openStreamer(shared.key);
      commandOn(controller, shared.key).set(7);
      const frame = await streamer.read();
      expect(Array.from(frame.get(shared.key))).toEqual([7]);
      expect(statuses()).toEqual([]);
    });

    it("should send a command after its symbol is removed", async () => {
      const { controller, addedCommand, addedStored, authorities } = await setupAdded();
      addedCommand.set(1);
      await expect.poll(addedStored).toEqual([1]);
      addedCommand.cleanup();
      addedCommand.set(0);
      await expect.poll(addedStored).toEqual([1, 0]);
      controller.release();
      await expect.poll(authorities).toEqual([null, null]);
    });

    it("should say that a command to a deleted channel was not sent", async () => {
      const { controller, addedCommand, authorities, statuses, status } =
        await setupAdded();
      const deleted = await createStored();
      await client.channels.delete(deleted.key);
      commandOn(controller, deleted.key).set(1);
      await expect
        .poll(statuses)
        .toEqual([
          text(
            "Failed to command channel",
            `The command to ${deleted.key} was not sent: Found no channel where key = ${deleted.key}`,
          ),
        ]);
      addedCommand.set(1);
      await expect.poll(authorities).toEqual([5, 5]);
      expect(status()).toEqual("acquired");
    });

    it("should command a symbol that another client adds, with no gap for an observer", async () => {
      const [other, observer] = [createTestClient(), createTestClient()];
      const [old, next, fence] = await Promise.all([
        createStored(),
        createStored(),
        createStored(),
      ]);
      const { key: project } = await client.projects.create({ name: id.create() });
      const button = (channel: channel.Key) => ({
        key: id.create(),
        position: { x: 0, y: 0 },
        config: { variant: "button", commandChannel: channel },
      });
      const { key } = await client.schematics.create({
        project,
        name: id.create(),
        nodes: [],
        edges: [],
      });
      const { controller, status, statuses } = await setup([old.key, next.key]);
      const { client: mounted } = controller;
      assert(mounted != null);
      const commands = new Map<channel.Key, control.SetChannelValue>();
      const live = mounted.schematics.watch(key);
      const configZ = z.object({ commandChannel: z.number() });
      const follow = (): void => {
        const cached = live.getCached();
        assert(query.isLive(cached));
        cached.nodes.forEach(({ config }) => {
          const { commandChannel: channel } = configZ.parse(config);
          if (!commands.has(channel))
            commands.set(channel, commandOn(controller, channel));
        });
      };
      onTestFinished(live.onChange(follow));
      await live.retrieve();
      await other.schematics.retrieve(key);
      await other.schematics.dispatch(
        key,
        schematic.setNode({ node: schematic.nodeZ.parse(button(old.key)) }),
      );
      await expect.poll(() => controller.state.needsControlOf).toEqual([old.key]);

      await using streamer = await observer.openStreamer("sy_control");
      controller.setState((p) => ({ ...p, authority: 5 }));
      controller.acquire();
      await expect.poll(status).toEqual("acquired");
      // The Core gives the channel to this writer in any gap, however short.
      await hold(old.key, { controlSubject: { name: "Arc" }, authorities: 1 });
      await other.schematics.dispatch(
        key,
        schematic.setNode({ node: schematic.nodeZ.parse(button(next.key)) }),
      );
      await expect.poll(() => commands.has(next.key)).toBe(true);
      commands.get(next.key)?.set(1);
      await expect.poll(async () => await valuesOf(next.key)).toEqual([1]);
      commands.get(old.key)?.set(2);
      await expect.poll(async () => await valuesOf(old.key)).toEqual([2]);

      // The observer has every earlier transfer once it has that of the fence.
      await hold(fence.key);
      const holders: [channel.Key, string | undefined][] = [];
      while (!holders.some(([key]) => key === fence.key)) {
        const frame = await streamer.read();
        frame
          .get("sy_control")
          .parseJSON(clientControl.updateZ)
          .flatMap(({ transfers }) => transfers)
          .forEach(({ from, to }) => {
            const resource = to?.resource ?? from?.resource;
            if (resource != null) holders.push([resource, to?.subject.name]);
          });
      }
      expect(holders.filter(([key]) => key === old.key)).toEqual([
        [old.key, CONTROLLER_NAME],
      ]);
      expect(holders.filter(([key]) => key === next.key)).toEqual([
        [next.key, CONTROLLER_NAME],
      ]);
      expect(statuses()).toEqual([]);
    });

    describe("when one of two writers ends", () => {
      it.each([
        ["the first", 0, [null, 5]],
        ["the added", 1, [5, null]],
      ])("should keep the other and open %s again", async (_, ended, left) => {
        const writers: framer.Writer[] = [];
        const { ends, openWriter } = captureEnds();
        const { command, addedCommand, addedStored, authorities, stored, ...rest } =
          await setupAdded(async (client, config) => {
            const w = await openWriter(client, config);
            writers.push(w);
            return w;
          });
        addedCommand.set(1);
        await expect.poll(addedStored).toEqual([1]);
        // Frees the control on the Core, as the end of the writer does.
        await writers[ended].close();
        ends[ended](new ValidationError("refused"));
        await expect.poll(authorities).toEqual(left);
        expect(rest.status()).toEqual("acquired");
        const { name } = [rest.ch, rest.added][ended];
        await expect
          .poll(rest.statuses)
          .toEqual([
            text(
              "Lost control of some channels",
              `This view no longer has control of ${name}. Refused`,
            ),
          ]);
        [command, addedCommand][ended].set(2);
        await expect
          .poll([stored, addedStored][ended])
          .toEqual(ended === 0 ? [2] : [1, 2]);
        await expect.poll(authorities).toEqual([5, 5]);
        expect(openWriter).toHaveBeenCalledTimes(3);
      });

      it("should fail only after the last writer ends", async () => {
        const { ends, openWriter } = captureEnds();
        const { addedCommand, addedStored, status } = await setupAdded(openWriter);
        addedCommand.set(1);
        await expect.poll(addedStored).toEqual([1]);
        ends[0](new StreamClosed());
        expect(status()).toEqual("acquired");
        ends[1](new StreamClosed());
        expect(status()).toEqual("failed");
      });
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

    it("should claim a channel again after the Core refused the claim of a command", async () => {
      const refuse = vi.fn().mockImplementationOnce(() => {
        throw new Error("refused");
      });
      const { controller, a, b, command, authorities, setAuthority, statuses } =
        await setupPair(
          async (client, config) =>
            await openWrapped(client, config, (w) => ({
              setAuthority: async (...args: Parameters<typeof w.setAuthority>) => {
                refuse();
                await w.setAuthority(...args);
              },
            })),
        );
      setAuthority(5);
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(authorities).toEqual([5, 0]);
      command.set(3);
      const reported = [
        text(
          "Failed to command channel",
          `The command to ${b.name} was not sent: refused`,
        ),
      ];
      await expect.poll(statuses).toEqual(reported);
      expect(controller.authorityOf(b.key)).toEqual(0);
      command.set(4);
      await expect.poll(async () => await valuesOf(b.key)).toEqual([4]);
      await expect.poll(authorities).toEqual([5, 5]);
      expect(refuse).toHaveBeenCalledTimes(2);
      expect(statuses()).toEqual(reported);
    });

    it("should keep a return that comes while a command claims the channel", async () => {
      const answered = Promise.withResolvers<void>();
      const { controller, a, b, authorities, setAuthority } = await setupPair(
        async (client, config) =>
          await openWrapped(client, config, (w) => ({
            setAuthority: async (...args: Parameters<typeof w.setAuthority>) => {
              await w.setAuthority(...args);
              await answered.promise;
            },
          })),
      );
      setAuthority(5);
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(authorities).toEqual([5, 0]);
      const sent = controller.command(b.key, [3]);
      await expect.poll(authorities).toEqual([5, 5]);
      controller.returnChannels([b.key]);
      await expect.poll(authorities).toEqual([5, 0]);
      answered.resolve();
      await sent;
      await expect.poll(() => controller.authorityOf(b.key)).toEqual(0);
    });

    describe("a command while the Core answers a change on its channel", () => {
      const setupRefusal = async (refusals: number) => {
        const answered = Promise.withResolvers<void>();
        let left = refusals;
        const change = vi.fn(async () => {
          await answered.promise;
          if (left-- > 0) throw new Error("refused");
        });
        const pair = await setupPair(
          async (client, config) =>
            await openWrapped(client, config, (w) => ({
              setAuthority: async (...args: Parameters<typeof w.setAuthority>) => {
                await change();
                await w.setAuthority(...args);
              },
            })),
        );
        pair.setAuthority(5);
        pair.controller.takeChannels({ channels: [pair.a.key] });
        await expect.poll(pair.authorities).toEqual([5, 0]);
        return { ...pair, change, answered };
      };

      it("should claim again when the Core refuses the claim of the first", async () => {
        const { controller, b, authorities, change, answered } = await setupRefusal(1);
        const first = controller.command(b.key, [3]);
        await expect.poll(() => change.mock.calls.length).toEqual(1);
        const second = controller.command(b.key, [4]);
        answered.resolve();
        await expect(first).rejects.toThrow("was not sent");
        await second;
        await expect.poll(async () => await valuesOf(b.key)).toEqual([4]);
        await expect.poll(authorities).toEqual([5, 5]);
        expect(change).toHaveBeenCalledTimes(2);
      });

      it("should fail when the Core refuses its own claim too", async () => {
        const { controller, b, change, answered } = await setupRefusal(2);
        const first = controller.command(b.key, [3]);
        await expect.poll(() => change.mock.calls.length).toEqual(1);
        const second = controller.command(b.key, [4]);
        answered.resolve();
        await expect(first).rejects.toThrow("was not sent");
        await expect(second).rejects.toThrow("was not sent");
        expect(controller.authorityOf(b.key)).toEqual(0);
      });

      it("should claim the channel when the Core refuses a take", async () => {
        const { controller, b, authorities, change, answered } = await setupRefusal(1);
        controller.takeChannels({ channels: [b.key] });
        await expect.poll(() => change.mock.calls.length).toEqual(1);
        const sent = controller.command(b.key, [4]);
        answered.resolve();
        await sent;
        await expect.poll(async () => await valuesOf(b.key)).toEqual([4]);
        await expect.poll(authorities).toEqual([5, 5]);
      });

      it("should send the commands in order when the Core accepts the claim", async () => {
        const { controller, b, change, answered } = await setupRefusal(0);
        const first = controller.command(b.key, [3]);
        await expect.poll(() => change.mock.calls.length).toEqual(1);
        const rest = [4, 5].map(async (v) => await controller.command(b.key, [v]));
        answered.resolve();
        await Promise.all([first, ...rest]);
        await expect.poll(async () => await valuesOf(b.key)).toEqual([3, 4, 5]);
        expect(change).toHaveBeenCalledTimes(1);
      });
    });

    it("should keep a take that the Core accepts after it refused a claim", async () => {
      const answered = Promise.withResolvers<void>();
      const change = vi.fn(async () => await answered.promise);
      change.mockImplementationOnce(async () => {
        await answered.promise;
        throw new Error("refused");
      });
      const { controller, a, b, authorities, setAuthority } = await setupPair(
        async (client, config) =>
          await openWrapped(client, config, (w) => ({
            setAuthority: async (...args: Parameters<typeof w.setAuthority>) => {
              await change();
              await w.setAuthority(...args);
            },
          })),
      );
      setAuthority(5);
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(authorities).toEqual([5, 0]);
      const sent = controller.command(b.key, [3]);
      await expect.poll(() => change.mock.calls.length).toEqual(1);
      controller.takeChannels({ channels: [b.key] });
      await expect.poll(() => change.mock.calls.length).toEqual(2);
      answered.resolve();
      await expect(sent).rejects.toThrow("was not sent");
      await expect.poll(authorities).toEqual([5, 5]);
      await expect.poll(() => controller.authorityOf(b.key)).toEqual(5);
    });

    it("should want what it held when a take after the end of its writer fails", async () => {
      const { ends, openWriter } = captureEnds();
      const { controller, a, b, messages, setAuthority, status } =
        await setupPair(openWriter);
      setAuthority(5);
      controller.takeChannels({ channels: [a.key] });
      await expect.poll(status).toEqual("acquired");
      ends[0](new framer.WriterClosedError());
      openWriter.mockRejectedValueOnce(new Error("no writer"));
      controller.takeChannels({ channels: [b.key] });
      await expect.poll(messages).toEqual(["Failed to take control"]);
      await expect
        .poll(() => [a, b].map(({ key }) => controller.authorityOf(key)))
        .toEqual([5, 0]);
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
          await controller.command(ch.key, [3.45], asked);
          expect(await next()).toEqual([sent]);
          expect(openWriter).toHaveBeenCalledTimes(opens);
        },
      );

      it("should refuse a unit that does not convert, and keep control", async () => {
        const { controller, ch, openWriter } = await setupLate(["psi"]);
        await expect(controller.command(ch.key, [50], "°C")).rejects.toThrow(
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
