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
  type framer,
  SessionEndedError,
  ValidationError,
} from "@synnaxlabs/client";
import {
  createTestClient,
  rejectRequests,
  testClientParams,
} from "@synnaxlabs/client/testutil";
import { StreamClosed } from "@synnaxlabs/freighter";
import { color, DataType, id, TimeRange, TimeStamp } from "@synnaxlabs/x";
import { afterEach, assert, describe, expect, it, vi } from "vitest";
import type { z } from "zod";

import type { aether } from "@/aether/aether";
import type { status } from "@/status/aether";
import { telem } from "@/telem/aether";
import { control } from "@/telem/control/aether";
import { renderAether } from "@/testutil/internal";

const client = createTestClient();

const CONTROLLER_KEY = "controller-1";
const CONTROLLER_NAME = "Valve Controller";
const AUTHORITY = 200;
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

/** Creates an index and a data channel, which is what a controller writes through. */
const createIndexed = async (): Promise<channel.Channel> => {
  const index = await client.channels.create({
    name: `control_index_${id.create()}`,
    dataType: DataType.TIMESTAMP,
    isIndex: true,
  });
  return await client.channels.create({
    name: `control_data_${id.create()}`,
    dataType: DataType.FLOAT32,
    index: index.key,
  });
};

const valuesOf = async (key: channel.Key): Promise<number[]> =>
  Array.from(await client.read(TimeRange.MAX, key), Number);

interface Holder {
  subject: string;
  release: () => Promise<void>;
}

/** Takes control of the channel under the given subject. Any writer left open at the
 * end of the test is closed. */
const hold = async (key: channel.Key, subject: string): Promise<Holder> => {
  const w = await client.openWriter({
    start: TimeStamp.now(),
    channels: [key],
    controlSubject: { key: subject, name: subject },
    authorities: AUTHORITY,
  });
  openWriters.push(w);
  return {
    subject,
    release: async () => {
      openWriters.splice(openWriters.indexOf(w), 1);
      await w.close();
    },
  };
};

/** Mounts a controller against the test cluster with a status source bound to the
 * channels, and waits for the client's change stream. */
const setup = async (channels: channel.Key[], openWriter?: control.OpenWriter) => {
  const h = renderAether(control.Colors, {
    state: {},
    synnax: { props: testClientParams() },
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
  const source = controller.create<control.AuthoritySource>(
    control.authoritySource({ channels }),
  );
  assert(source != null);
  // Merges, as the DOM Controller does, so the pushed state keeps the status the
  // controller reports back.
  const setState = (next: Partial<z.input<typeof control.controllerStateZ>>): void =>
    h.setChildState(CONTROLLER_KEY, control.Controller.TYPE, {
      ...controller.state,
      ...next,
    });
  return { colors: h.component, controller, source, setState, handle: h };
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
    const close = w.close.bind(wrapped);
    return Object.assign(wrapped, {
      close: async () => {
        await close();
        throw new Kind("close failed");
      },
    });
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

  it("should open a single writer when acquire is called twice", async () => {
    const ch = await createIndexed();
    const { openWriter, openCount } = interceptWrites();
    const { controller, source } = await setup([ch.key], openWriter);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    controller.acquire();
    await expect.poll(() => source.value().data.variant, POLL).toEqual("success");
    expect(openCount()).toEqual(1);
  });

  it("should return the channel when control is released", async () => {
    const ch = await createIndexed();
    const { controller, source } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    await expect.poll(() => source.value().data.variant, POLL).toEqual("success");
    controller.release();
    await expect.poll(() => controller.state.status, POLL).toEqual("released");
    await expect.poll(() => source.value().data.message, POLL).toEqual("Uncontrolled");
  });

  it("should close a writer that finishes opening after a release", async () => {
    const ch = await createIndexed();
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
    const ch = await createIndexed();
    const { controller, source, handle } = await setup(
      [ch.key],
      failClose(SessionEndedError),
    );
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    await expect.poll(() => source.value().data.variant, POLL).toEqual("success");
    controller.release();
    await expect.poll(() => controller.state.status, POLL).toEqual("released");
    expect(statusesOf(handle)).toEqual([]);
  });

  it("should report an error when closing the writer fails", async () => {
    const ch = await createIndexed();
    const { controller, source, handle } = await setup([ch.key], failClose(Error));
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    await expect.poll(() => source.value().data.variant, POLL).toEqual("success");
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
    const ch = await createIndexed();
    const { controller, source, handle } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    await expect.poll(() => source.value().data.variant, POLL).toEqual("success");
    handle.deleteChild(CONTROLLER_KEY);
    await expect.poll(() => source.value().data.message, POLL).toEqual("Uncontrolled");
  });

  it("should need control of the channel a sink writes and its index", async () => {
    const ch = await createIndexed();
    const { controller } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    await expect
      .poll(() => [...controller.state.needsControlOf].sort(), POLL)
      .toEqual([ch.key, ch.index].sort());
  });

  it("should count a channel once when two sinks write it", async () => {
    const ch = await createIndexed();
    const { controller } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.create(control.setChannelValue({ channel: ch.key }));
    await expect.poll(() => controller.state.needsControlOf.length, POLL).toEqual(2);
  });

  it("should stop needing a channel once its sink is cleaned up", async () => {
    const ch = await createIndexed();
    const { controller } = await setup([ch.key]);
    const sink = controller.create<control.SetChannelValue>(
      control.setChannelValue({ channel: ch.key }),
    );
    assert(sink != null);
    await expect.poll(() => controller.state.needsControlOf.length, POLL).toEqual(2);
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
     * lookups that reached the Core.
     */
    const setupUnreachable = async () => {
      const s = await setup([]);
      const { client: mounted } = s.controller;
      assert(mounted != null);
      const isLookup = (target: string): boolean => target === "/channel/retrieve";
      const send = rejectRequests(
        mounted,
        isLookup,
        new Error(LOOKUP_FAILED.description),
      );
      const lookups = (): number =>
        send.mock.calls.filter(([target]) => isLookup(target)).length;
      return { ...s, lookups };
    };

    it("should report the error when a sink is added", async () => {
      const ch = await createIndexed();
      const { controller, handle } = await setupUnreachable();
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
      const [a, b] = await Promise.all([createIndexed(), createIndexed()]);
      const s = await setupUnreachable();
      const sink = await addSinks(s, [a.key, b.key]);
      sink.cleanup();
      await expect.poll(s.lookups, POLL).toEqual(3);
      await expect.poll(() => lookupFailures(s.handle), POLL).toEqual(1);
    });

    it("should not report a lookup that fails after the controller is deleted", async () => {
      const [a, b] = await Promise.all([createIndexed(), createIndexed()]);
      const s = await setupUnreachable();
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
    const ch = await createIndexed();
    const deleted = await createIndexed();
    await client.channels.delete(deleted.key);
    const { controller, source, handle } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.create(control.setChannelValue({ channel: deleted.key }));
    controller.acquire();
    await expect.poll(() => source.value().data.variant, POLL).toEqual("success");
    expect([...controller.state.needsControlOf].sort()).toEqual(
      [ch.key, ch.index].sort(),
    );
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

  it("should reopen the writer and replay the write on a closed stream", async () => {
    const ch = await createIndexed();
    const { openWriter, openCount, writeCount } = interceptWrites((attempt) =>
      attempt === 1 ? new StreamClosed() : null,
    );
    const { controller, source } = await setup([ch.key], openWriter);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    await expect.poll(() => source.value().data.variant, POLL).toEqual("success");
    await controller.set({ [ch.key]: [1] });
    expect(writeCount()).toEqual(2);
    expect(openCount()).toEqual(2);
  });

  it("should propagate a write error that is not retryable", async () => {
    const ch = await createIndexed();
    const { openWriter, openCount, writeCount } = interceptWrites(
      () => new ValidationError("bad frame"),
    );
    const { controller, source } = await setup([ch.key], openWriter);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    await expect.poll(() => source.value().data.variant, POLL).toEqual("success");
    await expect(controller.set({ [ch.key]: [1] })).rejects.toThrow("bad frame");
    expect(writeCount()).toEqual(1);
    expect(openCount()).toEqual(1);
  });

  it("should give up the control it holds once it is disabled", async () => {
    const ch = await createIndexed();
    const { controller, source, setState } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    // The stream can report the grant before the writer open answers.
    await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
    setState({ disabled: true });
    await expect.poll(() => controller.state.status, POLL).toEqual("released");
    await expect.poll(() => source.value().data.message, POLL).toEqual("Uncontrolled");
  });

  it("should take control when asked explicitly while disabled", async () => {
    const ch = await createIndexed();
    const { controller, source, setState } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    setState({ disabled: true });
    controller.acquire();
    await expect.poll(() => source.value().data.variant, POLL).toEqual("success");
    await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
  });

  it("should refuse to open a writer for a write while disabled", async () => {
    const ch = await createIndexed();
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
    const ch = await createIndexed();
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
    const ch = await createIndexed();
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
    const ch = await createIndexed();
    const { controller, setState } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
    setState({ disabled: false });
    expect(controller.state.status).toEqual("acquired");
  });

  describe("held presses", () => {
    /** Takes control and holds 1 on the channel, with 0 as the rest value. */
    const holdPress = async (openWriter?: control.OpenWriter) => {
      const ch = await createIndexed();
      const mounted = await setup([ch.key], openWriter);
      const sink = mounted.controller.create<telem.NumberSink>(
        control.setChannelValue({ channel: ch.key }),
      );
      assert(sink != null);
      mounted.controller.acquire();
      await expect
        .poll(() => mounted.source.value().data.variant, POLL)
        .toEqual("success");
      const end = telem.hold(sink, 1, 0);
      await expect.poll(async () => await valuesOf(ch.key), POLL).toEqual([1]);
      return { ...mounted, ch, end };
    };

    it("should write the rest value when the hold ends", async () => {
      const { controller, ch, end } = await holdPress();
      end();
      await expect.poll(async () => await valuesOf(ch.key), POLL).toEqual([1, 0]);
      expect(controller.state.status).toEqual("acquired");
    });

    it("should take control again to write the rest value after an error dropped the writer", async () => {
      const intercept = interceptWrites((attempt) =>
        attempt === 2 ? new StreamClosed() : null,
      );
      let opens = 0;
      const openWriter: control.OpenWriter = async (c, config) => {
        opens += 1;
        if (opens === 2) throw new Error("Core unreachable");
        return await intercept.openWriter(c, config);
      };
      const { controller, ch, end } = await holdPress(openWriter);
      await controller.set({ [ch.key]: [1] });
      expect(controller.state.status).toEqual("failed");
      end();
      await expect.poll(async () => await valuesOf(ch.key), POLL).toEqual([1, 0]);
      expect(controller.state.status).toEqual("acquired");
    });

    it("should write the rest value before it releases control", async () => {
      const { controller, ch } = await holdPress();
      controller.release();
      await expect.poll(() => controller.state.status, POLL).toEqual("released");
      await expect.poll(async () => await valuesOf(ch.key), POLL).toEqual([1, 0]);
    });

    it("should write the rest value before it gives up control once disabled", async () => {
      const { controller, ch, setState } = await holdPress();
      setState({ disabled: true });
      await expect.poll(() => controller.state.status, POLL).toEqual("released");
      await expect.poll(async () => await valuesOf(ch.key), POLL).toEqual([1, 0]);
    });

    it("should write the rest value before it releases control at delete", async () => {
      const { ch, handle } = await holdPress();
      handle.deleteChild(CONTROLLER_KEY);
      await expect.poll(async () => await valuesOf(ch.key), POLL).toEqual([1, 0]);
    });

    it("should not write or open a writer when a hold ends after a release", async () => {
      const { openWriter, openCount, writeCount } = interceptWrites();
      const { controller, ch, end } = await holdPress(openWriter);
      controller.release();
      await expect.poll(() => controller.state.status, POLL).toEqual("released");
      end();
      await expect.poll(async () => await valuesOf(ch.key), POLL).toEqual([1, 0]);
      expect(writeCount()).toEqual(2);
      expect(openCount()).toEqual(1);
      expect(controller.state.status).toEqual("released");
    });

    it("should write nothing at release once another operator took control", async () => {
      const { controller, source, ch } = await holdPress();
      const other = await client.openWriter({
        start: TimeStamp.now(),
        channels: [ch.key, ch.index],
        controlSubject: { key: "other", name: "other" },
        authorities: AUTHORITY,
        autoIndex: true,
      });
      openWriters.push(other);
      await expect.poll(() => source.value().data.variant, POLL).toEqual("error");
      controller.release();
      await expect.poll(() => controller.state.status, POLL).toEqual("released");
      await other.write({ [ch.key]: [5] });
      await expect.poll(async () => await valuesOf(ch.key), POLL).toEqual([1, 5]);
    });

    it("should write nothing at release when the writer's session ended", async () => {
      const { openWriter } = interceptWrites((attempt) =>
        attempt === 2 ? new SessionEndedError("session ended") : null,
      );
      const { controller, ch, handle } = await holdPress(openWriter);
      controller.release();
      await expect.poll(() => controller.state.status, POLL).toEqual("released");
      expect(await valuesOf(ch.key)).toEqual([1]);
      expect(statusesOf(handle)).toEqual([]);
    });
  });
});

describe("control/aether/AuthoritySource", SUITE, () => {
  it("should report no channel when the source has no channels", async () => {
    const { source, controller } = await setup([]);
    const status = source.value().data;
    expect(status.variant).toEqual("disabled");
    expect(status.message).toEqual("No channel");
    expect(status.key).toEqual(controller.key);
    expect(status.details).toEqual({ valid: false, authority: 0 });
  });

  it("should report uncontrolled when no subject holds the channel", async () => {
    const ch = await createVirtual();
    const { source } = await setup([ch.key]);
    const status = source.value().data;
    expect(status.variant).toEqual("disabled");
    expect(status.message).toEqual("Uncontrolled");
    expect(status.details).toEqual({ valid: true, color: undefined, authority: 0 });
  });

  it("should succeed when the controller itself holds the channel", async () => {
    const ch = await createIndexed();
    const { source, controller } = await setup([ch.key]);
    controller.create(control.setChannelValue({ channel: ch.key }));
    controller.acquire();
    await expect.poll(() => source.value().data.variant, POLL).toEqual("success");
    expect(source.value().data.message).toEqual(`Controlled by ${CONTROLLER_NAME}`);
    expect(source.value().data.key).toEqual(controller.key);
  });

  it("should error when another subject holds the channel", async () => {
    const ch = await createVirtual();
    const { source } = await setup([ch.key]);
    const { subject } = await hold(ch.key, "another_operator");
    await expect.poll(() => source.value().data.variant, POLL).toEqual("error");
    expect(source.value().data.message).toEqual(`Controlled by ${subject}`);
    expect(source.value().data.key).toEqual(subject);
  });

  it("should carry the holder's authority and assigned color", async () => {
    const ch = await createVirtual();
    const { source, colors } = await setup([ch.key]);
    const { subject } = await hold(ch.key, "another_operator");
    await expect.poll(() => source.value().data.variant, POLL).toEqual("error");
    const { details } = source.value().data;
    expect(details.authority).toEqual(AUTHORITY);
    assert(details.color != null);
    expect(color.equals(details.color, colors.get(subject))).toBe(true);
  });

  it("should show another holder, else uncontrolled, while the controller holds some channels", async () => {
    const [a, b] = await Promise.all([createIndexed(), createIndexed()]);
    const { source, controller } = await setup([a.key, b.key]);
    controller.create(control.setChannelValue({ channel: a.key }));
    controller.acquire();
    const holder = await hold(b.key, "another_operator");
    await expect
      .poll(() => source.value().data.message, POLL)
      .toEqual(`Controlled by ${holder.subject}`);
    expect(source.value().data.variant).toEqual("error");
    await holder.release();
    await expect.poll(() => source.value().data.message, POLL).toEqual("Uncontrolled");
  });

  it("should succeed when the controller holds every channel", async () => {
    const [a, b] = await Promise.all([createIndexed(), createIndexed()]);
    const { source, controller } = await setup([a.key, b.key]);
    controller.create(control.setChannelValue({ channel: a.key }));
    controller.create(control.setChannelValue({ channel: b.key }));
    controller.acquire();
    await expect.poll(() => source.value().data.variant, POLL).toEqual("success");
    expect(source.value().data.message).toEqual(`Controlled by ${CONTROLLER_NAME}`);
  });

  it("should follow a channel from uncontrolled to held to released", async () => {
    const ch = await createVirtual();
    const { source } = await setup([ch.key]);
    expect(source.value().data.message).toEqual("Uncontrolled");
    const holder = await hold(ch.key, "another_operator");
    await expect
      .poll(() => source.value().data.message, POLL)
      .toEqual(`Controlled by ${holder.subject}`);
    await holder.release();
    await expect.poll(() => source.value().data.message, POLL).toEqual("Uncontrolled");
  });

  it("should notify subscribers when control transfers", async () => {
    const ch = await createVirtual();
    const { source } = await setup([ch.key]);
    const handler = vi.fn();
    source.onChange(handler);
    source.value();
    await hold(ch.key, "another_operator");
    await expect.poll(() => handler.mock.calls.length > 0, POLL).toBe(true);
  });

  it("should stop notifying subscribers after cleanup", async () => {
    const ch = await createVirtual();
    const { source, colors } = await setup([ch.key]);
    // The first read is what subscribes the source to the channel's control state.
    source.value();
    const handler = vi.fn();
    source.onChange(handler);
    source.cleanup();
    // Colors sees every transfer this client observes, so it witnesses the acquire the
    // cleaned-up source must not report.
    const witness = vi.fn();
    colors.onChange(witness);
    await hold(ch.key, "another_operator");
    await expect.poll(() => witness.mock.calls.length > 0, POLL).toBe(true);
    expect(handler).not.toHaveBeenCalled();
  });
});

describe("control/aether/AcquireChannelControl", SUITE, () => {
  it("should set the authority of every channel", async () => {
    const [a, b] = await Promise.all([createIndexed(), createIndexed()]);
    const { controller } = await setup([a.key, b.key]);
    const sink = controller.create<control.AcquireChannelControl>(
      control.acquireChannelControl({ channels: [a.key, b.key], authority: 250 }),
    );
    assert(sink != null);
    controller.create(control.setChannelValue({ channel: a.key }));
    controller.create(control.setChannelValue({ channel: b.key }));
    controller.acquire();
    await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
    sink.set(true);
    await expect
      .poll(async () => {
        const states = await client.control.retrieve([a.key, b.key]);
        return states.map(({ authority }) => authority);
      }, POLL)
      .toEqual([250, 250]);
  });

  it("should release the authority of every channel", async () => {
    const [a, b] = await Promise.all([createIndexed(), createIndexed()]);
    const { controller } = await setup([a.key, b.key]);
    const sink = controller.create<control.AcquireChannelControl>(
      control.acquireChannelControl({ channels: [a.key, b.key], authority: 250 }),
    );
    assert(sink != null);
    controller.create(control.setChannelValue({ channel: a.key }));
    controller.create(control.setChannelValue({ channel: b.key }));
    controller.acquire();
    await expect.poll(() => controller.state.status, POLL).toEqual("acquired");
    const authorities = async () => {
      const states = await client.control.retrieve([a.key, b.key]);
      return states.map(({ authority }) => authority);
    };
    sink.set(true);
    await expect.poll(authorities, POLL).toEqual([250, 250]);
    sink.set(false);
    await expect.poll(authorities, POLL).toEqual([0, 0]);
  });

  it("should report a channel that does not exist", async () => {
    const [a, b] = await Promise.all([createIndexed(), createIndexed()]);
    await client.channels.delete(b.key);
    const { controller, handle } = await setup([a.key]);
    const sink = controller.create<control.AcquireChannelControl>(
      control.acquireChannelControl({ channels: [a.key, b.key], authority: 250 }),
    );
    assert(sink != null);
    sink.set(true);
    await expect
      .poll(() => statusesOf(handle), POLL)
      .toContainEqual({
        name: "",
        message: "Failed to set channel authority",
        description: `Found no channel with key ${b.key}`,
      });
  });
});
