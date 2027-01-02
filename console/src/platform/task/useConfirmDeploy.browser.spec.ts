// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, type Synnax, task } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { createIntegerCopier } from "@/platform/arc/testutil";
import { findButton, renderModalOpener } from "@/platform/modals/testutil";
import { createScale } from "@/platform/scale/testutil";
import { Task } from "@/platform/task";

describe("useConfirmDeploy", () => {
  const client = createTestClient();

  // The Core refuses the check of a task that it does not store.
  it.each([
    { button: "Deploy", options: {} },
    { button: "Cancel", options: null },
  ])(
    "should ask when the check fails, and take $button",
    async ({ button, options }) => {
      const { result } = await renderModalOpener(
        Task.useConfirmDeploy,
        [client, [uuid.create()]],
        { client },
      );
      expect(await screen.findByText("Deploy without a check?")).toBeTruthy();
      fireEvent.click(findButton(button));
      await expect(result()).resolves.toEqual(options);
    },
  );

  describe("another unit", () => {
    const createChannel = async (unit: string): Promise<channel.Channel> =>
      await client.channels.create({
        name: uniqueName("inlet"),
        dataType: "float64",
        virtual: true,
        unit,
      });

    /** Creates a stored task of type with entry, on a LabJack of its own. */
    const createTask = async (
      type: string,
      ...entries: object[]
    ): Promise<task.Task> => {
      const { key: rack } = await client.racks.create({ name: uniqueName("rack") });
      const { key: device } = await client.labjack.devices.create({
        rack,
        name: uniqueName("t7"),
        serial: Math.floor(Math.random() * 0xfffffffe) + 1,
        connection: "LJM_ctUSB",
        model: "t7",
      });
      return await client.tasks.create({
        name: uniqueName("task"),
        type,
        config: {
          device,
          channels: entries.map((entry, i) => ({
            key: `${i}`,
            type: "analog",
            ...entry,
          })),
        },
      });
    };

    const ask = async (tsk: task.Task, as: Synnax = client) =>
      await renderModalOpener(Task.useConfirmDeploy, [as, [tsk.key]], { client: as });

    /** Creates a stored task whose port gives the channel volts. */
    const createRead = async (ch: channel.Channel): Promise<task.Task> =>
      await createTask("labjack_read", { port: "AIN0", range: 10, channel: ch.key });

    it.each([
      { pick: "New samples are in V", correctUnits: false },
      { pick: "It was always V", correctUnits: true },
    ])("should ask which samples have it, and take $pick", async (entry) => {
      const ch = await createChannel("psi");
      const tsk = await createRead(ch);
      const { result } = await ask(tsk);
      expect(await screen.findByText("Change the unit of a channel?")).toBeTruthy();
      expect(screen.getByText(`${ch.name} goes from psi to V.`)).toBeTruthy();
      fireEvent.click(screen.getByText(entry.pick));
      fireEvent.click(findButton("Deploy"));
      await expect(result()).resolves.toEqual({ correctUnits: entry.correctUnits });
    });

    it("should say that no program converts a unit that Synnax does not know", async () => {
      const ch = await createChannel("psi");
      const { key: scale } = await createScale(client, { scaledUnit: "widgets" });
      await ask(
        await createTask("labjack_read", {
          port: "AIN0",
          range: 10,
          channel: ch.key,
          scale,
        }),
      );
      expect(
        await screen.findByText(
          "Stored samples stay in psi. Synnax cannot convert widgets to psi.",
        ),
      ).toBeTruthy();
    });

    it("should not deploy a first unit that an output does not take", async () => {
      const ch = await createChannel("");
      const { key: scale } = await createScale(client);
      const output = await createTask("labjack_write", {
        port: "DAC0",
        cmdChannel: ch.key,
        scale,
      });
      const tsk = await createRead(ch);
      await ask(tsk);
      expect(await screen.findByText("Cannot deploy with these units")).toBeTruthy();
      expect(screen.getByText(output.name)).toBeTruthy();
      screen.getByText(
        "takes commands in psi, so its channel needs a unit that converts to psi",
      );
      expect(findButton("Deploy")).toHaveAttribute("aria-disabled", "true");
    });

    it("should deploy only the choice that each output takes", async () => {
      const ch = await createChannel("psi");
      await createTask("labjack_write", {
        type: "digital",
        port: "DIO4",
        cmdChannel: ch.key,
      });
      const { result } = await ask(await createRead(ch));
      await screen.findByText(
        "sends the numbers as they are, so the unit of its channel must not change",
      );
      expect(findButton("Deploy")).toHaveAttribute("aria-disabled", "true");
      fireEvent.click(screen.getByText("It was always V"));
      fireEvent.click(findButton("Deploy"));
      await expect(result()).resolves.toEqual({ correctUnits: true });
    });

    /** The entry of a read that gives a channel decimals in psi. */
    const scaled = async (ch: channel.Channel, port: string): Promise<object> => {
      const { key: scale } = await createScale(client);
      return { port, range: 10, channel: ch.key, scale };
    };

    it("should name the automation that a new data type stops", async () => {
      const { arc, input } = await createIntegerCopier();
      await ask(await createTask("labjack_read", await scaled(input, "AIN0")));
      await screen.findByText("Change the data types of channels?");
      expect(screen.getByText(/^These automations .* will not start/)).toBeTruthy();
      expect(screen.getByText(arc.name)).toBeTruthy();
    });

    it("should say that only some of the records stop", async () => {
      const { arc, input } = await createIntegerCopier();
      const ch = await createChannel("");
      const { key: scale } = await createScale(client, { scaledUnit: "mV" });
      const output = await createTask("labjack_write", {
        port: "DAC0",
        cmdChannel: ch.key,
        scale,
      });
      await ask(
        await createTask("labjack_read", await scaled(input, "AIN0"), {
          port: "AIN1",
          range: 10,
          channel: ch.key,
        }),
      );
      await screen.findByText("Change channels that others use?");
      expect(screen.getByText(/^Some of these will not start/)).toBeTruthy();
      expect(screen.getByText(arc.name)).toBeTruthy();
      expect(screen.getByText(output.name)).toBeTruthy();
    });

    it("should not guess what changes for a record that the user cannot open", async () => {
      const { input } = await createIntegerCopier();
      const tsk = await createTask("labjack_read", await scaled(input, "AIN0"));
      const as = await createTestClientWithPolicy(client, {
        name: "read tasks and channels",
        objects: [task.resourceID(""), channel.resourceID(0)],
        actions: ["retrieve"],
      });
      await ask(tsk, as);
      await screen.findByText("Change channels that others use?");
      expect(screen.getByText("1 that you cannot open")).toBeTruthy();
    });

    it("should say that a unit change stops an automation", async () => {
      const { arc, input } = await createIntegerCopier();
      await client.channels.dispatch(input.key, channel.setUnit({ unit: "bar" }));
      await ask(await createTask("labjack_read", await scaled(input, "AIN0")));
      await screen.findByText("Change the unit of a channel?");
      expect(screen.getByText(arc.name)).toBeTruthy();
      expect(screen.getByText(/will not start again until you fix them/)).toBeTruthy();
    });

    it("should not ask when nothing changes", async () => {
      const tsk = await createRead(await createChannel("V"));
      const { result } = await ask(tsk);
      await expect(result()).resolves.toEqual({});
    });
  });
});
