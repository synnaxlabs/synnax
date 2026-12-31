// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, schematic } from "@synnaxlabs/client";
import {
  createTestClient,
  newStoredChannel,
  testClientParams,
} from "@synnaxlabs/client/testutil";
import { color, DataType, uuid } from "@synnaxlabs/x";
import { renderHook } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { assert, describe, expect, it, vi } from "vitest";

import { Aether } from "@/aether";
import type { aether } from "@/aether/aether";
import { synnax } from "@/synnax/aether";
import { Control } from "@/telem/control";
import { control } from "@/telem/control/aether";
import {
  Provider,
  type ProviderProps,
  useActions,
  type UseActionsReturn,
  usePart,
  useSnapshot,
} from "@/telem/control/parts/Provider";
import type { Holder } from "@/telem/control/parts/store";
import { createHold, openWrapped } from "@/telem/control/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();
const hold = createHold(client);

const createStored = async (): Promise<channel.Channel> =>
  await newStoredChannel(client, DataType.FLOAT32);

/** Connects the worker to the Core. The test wrapper connects only the UI thread. */
const WorkerClient = ({ children }: PropsWithChildren): ReactElement => {
  const { path } = Aether.useLifecycle({
    type: synnax.Provider.TYPE,
    schema: synnax.Provider.stateZ,
    initialState: { props: testClientParams() },
  });
  return <Aether.Composite path={path}>{children}</Aether.Composite>;
};

describe("telem/control/parts/Provider", { timeout: 30_000 }, () => {
  const source = schematic.resourceID(uuid.create());

  /** Takes a channel for another window of the same schematic, and returns the key of
   * its subject. */
  const holdElsewhere = async (
    key: channel.Key,
    authorities: number = 200,
  ): Promise<string> => {
    const controlSubject = { name: "Engine (other window)", source };
    return (await hold(key, { controlSubject, authorities })).subjectKey;
  };

  interface Mounted {
    controller: control.Controller;
    holder: () => Holder | null;
    /** Sends a command to the symbol, and returns whether it went out. */
    send: () => boolean;
    actions: () => UseActionsReturn;
    /** lost holds whether another took the valve and the bypass from the schematic. */
    lost: () => boolean[];
    /** everLost returns whether any render showed the valve as taken. */
    everLost: () => boolean;
  }

  /**
   * Mounts a schematic with a valve and a bypass that command one channel, and a pump
   * that commands the other one.
   */
  const mount = async (
    ch: channel.Channel,
    openWriter?: control.OpenWriter,
    other?: channel.Channel,
    colors?: ProviderProps["colors"],
  ): Promise<Mounted> => {
    const controllers: control.Controller[] = [];
    class TestController extends control.Controller {
      constructor(props: aether.ComponentConstructorProps) {
        super(props, openWriter);
        controllers.push(this);
      }
    }
    const Synnax = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: {
        ...control.REGISTRY,
        [control.Controller.TYPE]: TestController,
      },
      telemFactories: [],
    });
    const wrapper = ({ children }: PropsWithChildren): ReactElement => (
      <Synnax>
        <WorkerClient>
          <Control.Colors>
            <Control.Controller name="Engine" source={source} authority={1}>
              <Provider colors={colors}>{children}</Provider>
            </Control.Controller>
          </Control.Colors>
        </WorkerClient>
      </Synnax>
    );
    let everLost = false;
    const { result } = renderHook(
      () => {
        const { guard, lost } = usePart("valve", "XV-1", [ch.key]);
        everLost ||= lost;
        const bypass = usePart("bypass", "XV-2", [ch.key]);
        usePart("pump", "P-1", other == null ? [] : [other.key]);
        return {
          guard,
          holder: useSnapshot("valve").holder,
          actions: useActions(),
          lost: [lost, bypass.lost],
        };
      },
      { wrapper },
    );
    await expect.poll(() => controllers).toHaveLength(1);
    const [controller] = controllers;
    assert(controller.client != null);
    // No transfer after this point is missed.
    await controller.client.connect();
    controller.create(control.setChannelValue({ channel: ch.key }));
    if (other != null)
      controller.create(control.setChannelValue({ channel: other.key }));
    return {
      controller,
      holder: () => result.current.holder,
      send: () => result.current.guard(() => {})(),
      actions: () => result.current.actions,
      lost: () => result.current.lost,
      everLost: () => everLost,
    };
  };

  it("should name another window by its user, and not count it as its own", async () => {
    const ch = await createStored();
    const { holder } = await mount(ch);
    const key = await holdElsewhere(ch.key);
    const { name } = await client.users.current.retrieve();
    await expect.poll(holder).toMatchObject({ key, name, person: true, mine: false });
  });

  it("should give a holder the color picked for it as a hex string", async () => {
    const ch = await createStored();
    const picked = { [source.key]: "#010203" };
    const { holder } = await mount(ch, undefined, undefined, picked);
    const key = await holdElsewhere(ch.key);
    await expect.poll(holder).toMatchObject({ key, color: color.construct("#010203") });
  });

  // The control state can name the new writer before the reply to its open does.
  it("should count a holder with its source as its own only while it opens", async () => {
    const ch = await createStored();
    const { promise: gate, resolve: finishOpen } = Promise.withResolvers<void>();
    const { controller, holder } = await mount(ch, async (c, config) => {
      const writer = await c.openWriter(config);
      await gate;
      return writer;
    });
    controller.acquire();
    await expect.poll(holder).toMatchObject({ mine: true });
    expect(controller.state.status).toBeUndefined();
    const key = await holdElsewhere(ch.key);
    await expect.poll(holder).toMatchObject({ key, mine: true });
    finishOpen();
    await expect.poll(holder).toMatchObject({ key, mine: false });
  });

  it("should stop a command to a part it did not take while another has it", async () => {
    const [ch, other] = [await createStored(), await createStored()];
    const { controller, holder, send } = await mount(ch);
    controller.create(control.setChannelValue({ channel: other.key }));
    controller.setState((p) => ({ ...p, authority: 5 }));
    const key = await holdElsewhere(ch.key, 2);
    await expect.poll(holder).toMatchObject({ key });
    // A writer over every channel would take the part with authority 5.
    await expect.poll(send).toBe(true);
    controller.takeChannels({ channels: [other.key] });
    await expect.poll(() => controller.state.status).toEqual("acquired");
    await expect.poll(send).toBe(false);
    controller.release();
    await expect.poll(send).toBe(true);
  });

  it("should count its own writer as its own after it opens", async () => {
    const ch = await createStored();
    const { controller, holder } = await mount(ch);
    controller.acquire();
    await expect.poll(() => controller.state.status).toEqual("acquired");
    await expect.poll(holder).toMatchObject({ mine: true });
    controller.release();
    await expect.poll(holder).toBeNull();
  });

  describe("a return", () => {
    it("should not count another symbol on the channel as taken", async () => {
      const [ch, other] = [await createStored(), await createStored()];
      const key = await holdElsewhere(ch.key, 100);
      const { holder, actions, lost } = await mount(ch, undefined, other);
      await expect.poll(holder).toMatchObject({ key });
      actions().takeParts(["valve", "pump"]);
      await expect.poll(holder).toMatchObject({ mine: true });
      actions().returnParts(["valve"]);
      await expect.poll(holder).toMatchObject({ key, mine: false });
      expect(lost()).toEqual([false, false]);
    });

    it("should not count the last part it returns as taken", async () => {
      const ch = await createStored();
      const key = await holdElsewhere(ch.key, 100);
      const { controller, holder, actions, lost, everLost } = await mount(ch);
      await expect.poll(holder).toMatchObject({ key });
      actions().takeParts(["valve"]);
      await expect.poll(holder).toMatchObject({ mine: true });
      actions().returnParts(["valve"]);
      await expect.poll(holder).toMatchObject({ key, mine: false });
      await expect.poll(() => controller.state.status).toEqual("released");
      expect(lost()).toEqual([false, false]);
      expect(everLost()).toBe(false);
    });

    it("should count a part as taken after the return of it failed", async () => {
      const [ch, other] = [await createStored(), await createStored()];
      const failed = vi.fn(async () => await Promise.reject(new Error("refused")));
      const { holder, actions, lost } = await mount(
        ch,
        async (c, config) =>
          await openWrapped(c, config, () => ({ setAuthority: failed })),
        other,
      );
      actions().takeParts(["valve", "pump"]);
      await expect.poll(holder).toMatchObject({ mine: true });
      actions().returnParts(["valve"]);
      await expect.poll(() => failed.mock.settledResults).toHaveLength(1);
      const key = await holdElsewhere(ch.key);
      await expect.poll(holder).toMatchObject({ key, mine: false });
      expect(lost()).toEqual([true, true]);
    });
  });
});
