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
import { reportTaskRunning } from "@/platform/task/testutil";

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

  const createChannel = async (unit: string): Promise<channel.Channel> =>
    await client.channels.create({
      name: uniqueName("inlet"),
      dataType: "float64",
      virtual: true,
      unit,
    });

  /** Creates a stored task of type with entry, on a LabJack of its own. */
  const createTask = async (type: string, ...entries: object[]): Promise<task.Task> => {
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

  const ask = async (
    tsk: task.Task,
    as: Synnax = client,
    options?: Task.ConfirmDeployOptions,
  ) =>
    await renderModalOpener(Task.useConfirmDeploy, [as, [tsk.key], options], {
      client: as,
    });

  /** Creates a stored task whose port gives the channel volts. */
  const createRead = async (ch: channel.Channel): Promise<task.Task> =>
    await createTask("labjack_read", { port: "AIN0", range: 10, channel: ch.key });

  describe("another unit", () => {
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

  describe("channels that another task writes", () => {
    const askToTake = async (tsk: task.Task) => await ask(tsk, client, { takes: true });

    it.each([
      { button: "Deploy", takes: true },
      { button: "Keep in both", takes: false },
      { button: "Cancel", takes: null },
    ])("should ask to take one, and take $button", async ({ button, takes }) => {
      const ch = await createChannel("V");
      const old = await createRead(ch);
      const { result } = await askToTake(await createRead(ch));
      await screen.findByText(`Take ${ch.name} from ${old.name}?`);
      screen.getByText(`Loses ${ch.name}, and has no channels left`);
      fireEvent.click(findButton(button));
      const taken = takes === true ? { takeFrom: [old.key] } : {};
      await expect(result()).resolves.toEqual(takes == null ? null : taken);
    });

    it.each([
      { left: 0, effect: "and stops, because it has no channels left" },
      { left: 1, effect: "and restarts" },
    ])(
      "should say that a running task with $left channels left loses it $effect",
      async ({ left, effect }) => {
        const [ch, other] = [await createChannel("V"), await createChannel("V")];
        const entries = [ch, other].map(({ key }, i) => ({
          port: `AIN${i}`,
          range: 10,
          channel: key,
        }));
        const old = await createTask("labjack_read", ...entries.slice(0, 1 + left));
        await reportTaskRunning(client, old);
        await askToTake(await createRead(ch));
        await screen.findByText(`Loses ${ch.name} ${effect}`);
        // The deployed task cannot start while the other one holds the channel.
        expect(screen.queryByText("Keep in both")).toBeNull();
      },
    );

    it("should count the channels and the tasks when there are several", async () => {
      const [a, b] = [await createChannel("V"), await createChannel("V")];
      const olds = [await createRead(a), await createRead(b)];
      const { result } = await askToTake(
        await createTask(
          "labjack_read",
          { port: "AIN0", range: 10, channel: a.key },
          { port: "AIN1", range: 10, channel: b.key },
        ),
      );
      await screen.findByText("Take 2 channels from other tasks?");
      fireEvent.click(findButton("Deploy"));
      const answer = await result();
      expect(new Set(answer?.takeFrom)).toEqual(new Set(olds.map(({ key }) => key)));
    });

    it("should not deploy when the other task cannot give up only one", async () => {
      const [command, state] = await client.channels.create(
        ["command", "state"].map((name) => ({
          name: uniqueName(name),
          dataType: "uint8",
          virtual: true,
        })),
      );
      const old = await createTask("labjack_write", {
        type: "digital",
        port: "DIO4",
        cmdChannel: command.key,
        stateChannel: state.key,
      });
      const tsk = await createTask("labjack_read", {
        type: "digital",
        port: "DIO4",
        channel: state.key,
      });
      await askToTake(tsk);
      await screen.findByText(`Cannot take ${state.name} from ${old.name}`);
      expect(findButton("Deploy")).toHaveAttribute("aria-disabled", "true");
      expect(findButton("Keep in both")).not.toHaveAttribute("aria-disabled", "true");
    });

    it("should ask about it below a change of the unit", async () => {
      const ch = await createChannel("psi");
      const old = await createRead(ch);
      const { result } = await askToTake(await createRead(ch));
      await screen.findByText("Change the unit of a channel?");
      screen.getByText(`Take ${ch.name} from ${old.name}?`);
      fireEvent.click(findButton("Deploy"));
      await expect(result()).resolves.toEqual({
        correctUnits: false,
        takeFrom: [old.key],
      });
    });

    // The old task loses the channel before the Core checks its new unit.
    it("should take one that gets its first unit from a running task", async () => {
      const ch = await client.channels.create({
        name: uniqueName("inlet"),
        dataType: "float64",
      });
      const old = await createTask("labjack_read", {
        type: "digital",
        port: "DIO4",
        channel: ch.key,
      });
      await reportTaskRunning(client, old);
      const { result } = await askToTake(await createRead(ch));
      await screen.findByText(`Take ${ch.name} from ${old.name}?`);
      expect(findButton("Deploy")).not.toHaveAttribute("aria-disabled", "true");
      fireEvent.click(findButton("Deploy"));
      await expect(result()).resolves.toEqual({ takeFrom: [old.key] });
    });

    it("should not ask without the option", async () => {
      const ch = await createChannel("V");
      await createRead(ch);
      const { result } = await ask(await createRead(ch));
      await expect(result()).resolves.toEqual({});
    });
  });
});
