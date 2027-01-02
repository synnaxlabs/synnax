// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, framer } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { Status } from "@synnaxlabs/lyra/status";
import { act, renderHook, screen, within } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { PartItems } from "@/telem/control/menu/PartItems";
import { Icon } from "@/telem/control/parts/Icon";
import { useActions, usePart } from "@/telem/control/parts/Provider";
import {
  click,
  createControl,
  type TestControl,
  TestProvider,
} from "@/telem/control/parts/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("a role that may write one channel", () => {
  let control: TestControl;
  beforeEach(() => {
    control = createControl();
  });

  /** Mounts a valve on channel 1, which the role may write, and a pump on channel 2. */
  const mount = async (ui?: ReactElement) => {
    const as = await createTestClientWithPolicy(client, [
      {
        name: "read",
        objects: [channel.TYPE_RESOURCE_ID, framer.TYPE_RESOURCE_ID],
        actions: ["retrieve"],
      },
      { name: "command", objects: [framer.resourceID("1")], actions: ["create"] },
    ]);
    const Synnax = await createAsyncSynnaxWrapper({
      client: as,
      additionalRegistry: control.registry,
    });
    const wrapper = ({ children }: PropsWithChildren): ReactElement => (
      <Synnax>
        <TestProvider>
          {children}
          {ui}
        </TestProvider>
      </Synnax>
    );
    const { result } = renderHook(
      () => ({
        valve: usePart("valve", "XV-1", [1]),
        pump: usePart("pump", "P-1", [2]),
        actions: useActions(),
        statuses: Status.useNotifications().statuses,
      }),
      { wrapper },
    );
    await control.need(1, 2);
    await expect.poll(() => result.current.actions.isDenied(["pump"])).toBe(true);
    return result;
  };

  it("should send a command to the channel it may write", async () => {
    const result = await mount();
    const send = vi.fn();
    expect(result.current.valve.guard(send)(1)).toBe(true);
    expect(send).toHaveBeenCalledWith(1);
    expect(result.current.actions.isDenied(["valve"])).toBe(false);
  });

  it("should say why it sends no command to the other channel", async () => {
    const result = await mount();
    const send = vi.fn();
    let sent = true;
    act(() => {
      sent = result.current.pump.guard(send)(1);
    });
    expect(sent).toBe(false);
    expect(send).not.toHaveBeenCalled();
    expect(result.current.statuses).toContainEqual(
      expect.objectContaining({
        variant: "error",
        name: "P-1",
        message: "Failed to command channel",
        description: "Your role cannot write to this channel. Ask an admin for access.",
      }),
    );
  });

  it("should say who has control of a part that it may not command, and offer no take", async () => {
    await mount(
      <>
        <Icon part="valve" />
        <Icon part="pump" />
      </>,
    );
    await control.hold(
      { channel: 1, key: "purge", name: "Purge" },
      { channel: 2, key: "purge", name: "Purge" },
    );
    expect(
      screen.getByRole("button", { name: "Purge has control. Click to take control." }),
    ).toBeDefined();
    await click(screen.getByRole("button", { name: "Purge has control." }));
    expect(control.takes).toEqual([]);
  });

  it("should show the control items of only the part that it may command", async () => {
    await mount(
      <>
        <div data-testid="valve">
          <PartItems part="valve" />
        </div>
        <div data-testid="pump">
          <PartItems part="pump" />
        </div>
      </>,
    );
    expect(within(screen.getByTestId("valve")).getByText("Take control")).toBeDefined();
    expect(screen.getByTestId("pump").childElementCount).toBe(0);
  });

  it("should take control of only the channel it may write", async () => {
    const result = await mount();
    act(() => result.current.actions.takeParts(["valve", "pump"]));
    await expect
      .poll(() => control.takes)
      .toEqual([{ channels: [1], absolute: false }]);
  });
});
