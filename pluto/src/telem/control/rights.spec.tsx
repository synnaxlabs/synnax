// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { access, channel, framer, type Synnax } from "@synnaxlabs/client";
import {
  createEmptyRole,
  createRequestHold,
  createTestClient,
  createTestUser,
  newStoredChannel,
  testClientParams,
  type TestUser,
} from "@synnaxlabs/client/testutil";
import { Status } from "@synnaxlabs/lyra/status";
import { DataType, TimeRange, uuid } from "@synnaxlabs/x";
import { act, renderHook } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { assert, describe, expect, it, vi } from "vitest";

import { Aether } from "@/aether";
import type { aether } from "@/aether/aether";
import { synnax } from "@/synnax/aether";
import { Control } from "@/telem/control";
import { control } from "@/telem/control/aether";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

const isPolicyRead = (target: string): boolean =>
  target.endsWith("/access/policy/retrieve");

const valuesOf = async (key: channel.Key): Promise<unknown[]> =>
  Array.from(await client.read(TimeRange.MAX, key));

/** Creates a user that may write only the given channels and may read them all. */
const createOperator = async (writable: channel.Key[]): Promise<TestUser> => {
  const role = await createEmptyRole(client);
  await client.access.policies.create({
    name: uuid.create(),
    role: role.key,
    objects: [
      channel.TYPE_RESOURCE_ID,
      framer.TYPE_RESOURCE_ID,
      access.policy.TYPE_RESOURCE_ID,
    ],
    actions: ["retrieve"],
  });
  await client.access.policies.create({
    name: uuid.create(),
    role: role.key,
    objects: writable.map((key) => framer.resourceID(key.toString())),
    actions: ["create"],
  });
  return await createTestUser(client, { role: role.key });
};

describe("the rights of a view", { timeout: 30_000 }, () => {
  /** Mounts a view that commands two channels, as a user that may write the first. */
  const mount = async (middleware: Parameters<typeof createTestClient>[0] = {}) => {
    const ch = await newStoredChannel(client, DataType.FLOAT32);
    const other = await newStoredChannel(client, DataType.FLOAT32);
    const { username, password } = await createOperator([ch.key]);
    const as: Synnax = createTestClient({ ...middleware, username, password });
    const openWriter = vi.fn<control.OpenWriter>(
      async (c, config) => await c.openWriter(config),
    );
    const controllers: control.Controller[] = [];
    class TestController extends control.Controller {
      constructor(props: aether.ComponentConstructorProps) {
        super(props, openWriter);
        controllers.push(this);
      }
    }
    const Base = await createAsyncSynnaxWrapper({
      client: as,
      additionalRegistry: {
        ...control.REGISTRY,
        [control.Controller.TYPE]: TestController,
      },
      telemFactories: [],
    });
    // The wrapper connects only the UI thread.
    const Worker = ({ children }: PropsWithChildren): ReactElement => {
      const { path } = Aether.useLifecycle({
        type: synnax.Provider.TYPE,
        schema: synnax.Provider.stateZ,
        initialState: { props: { ...testClientParams(), username, password } },
      });
      return <Aether.Composite path={path}>{children}</Aether.Composite>;
    };
    const wrapper = ({ children }: PropsWithChildren): ReactElement => (
      <Base>
        <Worker>
          <Control.Controller name="Engine" authority={1}>
            {children}
          </Control.Controller>
        </Worker>
      </Base>
    );
    const seen: boolean[] = [];
    const { result } = renderHook(
      () => {
        const needed = Control.useNeeded();
        seen.push(needed);
        return {
          needed,
          context: Control.useContext(),
          statuses: Status.useNotifications().statuses,
        };
      },
      { wrapper },
    );
    await expect.poll(() => controllers).toHaveLength(1);
    const [controller] = controllers;
    assert(controller.client != null);
    await controller.client.connect();
    const commandOn = (key: channel.Key): control.SetChannelValue => {
      const sink = controller.create<control.SetChannelValue>(
        control.setChannelValue({ channel: key }),
      );
      assert(sink != null);
      return sink;
    };
    const command = commandOn(ch.key);
    const deniedCommand = commandOn(other.key);
    await expect.poll(() => controller.state.needsControlOf).toHaveLength(2);
    return {
      as,
      login: { username, password },
      ch,
      other,
      controller,
      command,
      deniedCommand,
      openWriter,
      result,
      seen,
      opened: () =>
        openWriter.mock.calls.map(([, config]) => framer.writerConfigZ.parse(config)),
    };
  };

  /** Mounts the view while the Core does not answer what the user may write. */
  const mountHeld = async () => {
    const hold = createRequestHold(isPolicyRead);
    hold.engage();
    const mounted = await mount({ middleware: [hold.middleware] });
    return { ...mounted, hold };
  };

  it("should open the writer of the view on only the channels that it may write", async () => {
    const { ch, other, command, controller, opened, result } = await mount();
    await expect
      .poll(() => controller.state.rights)
      .toEqual({ granted: [ch.key], denied: [other.key] });
    act(() => result.current.context.acquire());
    await expect.poll(() => controller.state.status).toEqual("acquired");
    expect(opened().map(({ channels }) => channels)).toEqual([[ch.key]]);
    command.set(1);
    await expect.poll(async () => await valuesOf(ch.key)).toEqual([1]);
  });

  it("should take the writable channels once the answer comes after the acquire", async () => {
    const { ch, controller, hold, opened, openWriter, result } = await mountHeld();
    act(() => result.current.context.acquire());
    // The acquire looks its channels up on the Core before it waits.
    await controller.client?.channels.retrieve([ch.key]);
    expect(openWriter).not.toHaveBeenCalled();
    hold.release();
    await expect.poll(() => controller.state.status).toEqual("acquired");
    expect(opened().map(({ channels }) => channels)).toEqual([[ch.key]]);
    expect(result.current.statuses).toEqual([]);
  });

  it("should end a command given before the answer when control is released", async () => {
    const { ch, command, controller, hold, openWriter, result } = await mountHeld();
    command.set(1);
    act(() => result.current.context.release());
    await expect
      .poll(() => result.current.statuses)
      .toMatchObject([
        {
          message: "Failed to command channel",
          description: expect.stringContaining("Control was released"),
        },
      ]);
    await expect.poll(() => controller.state.status).toEqual("released");
    hold.release();
    await expect.poll(() => controller.state.rights?.granted).toEqual([ch.key]);
    expect(openWriter).not.toHaveBeenCalled();
  });

  it("should send a command when the answer comes in less than 5 seconds", async () => {
    const { ch, command, hold, openWriter, result } = await mountHeld();
    command.set(1);
    await client.channels.retrieve(ch.key);
    expect(openWriter).not.toHaveBeenCalled();
    hold.release();
    await expect.poll(async () => await valuesOf(ch.key)).toEqual([1]);
    expect(result.current.statuses).toEqual([]);
  });

  it("should refuse a command given before the answer that denies it", async () => {
    const { deniedCommand, hold, openWriter, result } = await mountHeld();
    deniedCommand.set(1);
    expect(result.current.statuses).toEqual([]);
    hold.release();
    await expect
      .poll(() => result.current.statuses)
      .toMatchObject([
        { message: "Failed to command channel", description: control.DENIED },
      ]);
    expect(openWriter).not.toHaveBeenCalled();
  });

  it("should offer no control before the answer", async () => {
    const { hold, result, seen } = await mountHeld();
    expect(seen).not.toContain(true);
    hold.release();
    await expect.poll(() => result.current.needed).toBe(true);
  });

  it("should keep the last answer while the rights load again", async () => {
    const hold = createRequestHold(isPolicyRead);
    const { as, ch, login, other, result, seen } = await mount({
      middleware: [hold.middleware],
    });
    const rights = { granted: [ch.key], denied: [other.key] };
    await expect.poll(() => result.current.context.rights).toEqual(rights);
    seen.length = 0;
    hold.engage();
    await act(async () => {
      as.reauthenticate(login);
      await as.connect();
    });
    expect(result.current.context.rights).toEqual(rights);
    hold.release();
    await as.users.current.retrieve();
    await expect.poll(() => result.current.context.rights).toEqual(rights);
    expect(seen).not.toContain(false);
  });

  it("should leave the answer to the Core when the rights cannot load", async () => {
    const { ch, controller, other, result } = await mount({
      middleware: [
        async (ctx, next) => {
          if (isPolicyRead(ctx.target)) throw new Error("no policies");
          return await next(ctx);
        },
      ],
    });
    await expect
      .poll(() => controller.state.rights?.granted.toSorted())
      .toEqual([ch.key, other.key].toSorted());
    expect(result.current.needed).toBe(true);
  });
});
